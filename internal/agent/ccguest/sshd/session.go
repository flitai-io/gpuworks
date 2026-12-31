//go:build linux

package sshd

import (
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/crypto/ssh"

	"gpuworks.ai/gpuworks/internal/agent/ptyio"
)

// client is one connection that logged in.
type client struct {
	conn *ssh.ServerConn
	user account
	cfg  Config

	mu        sync.Mutex
	listeners map[string]net.Listener // those the client asked for, by their name
	closed    bool
}

// session is one session channel: at most one shell or command.
type session struct {
	*client
	ch     ssh.Channel
	env    []string
	master *os.File // of the terminal, nil without one
	slave  *os.File
	proc   *os.Process
	pipes  []*os.File // this end of the command's, without a terminal
	closes []func()
}

func (c *client) session(nch ssh.NewChannel) {
	ch, requests, err := nch.Accept()
	if err != nil {
		return
	}
	s := &session{client: c, ch: ch}
	defer s.close()
	for req := range requests {
		ok := s.request(req)
		if req.WantReply {
			_ = req.Reply(ok, nil)
		}
	}
}

// close ends what the session holds once the client let go of it. A terminal
// that closes hangs up its shell; a command without one goes on, as it does
// under any SSH server.
func (s *session) close() {
	_ = s.ch.Close()
	for _, f := range append(s.pipes, s.master, s.slave) {
		if f != nil {
			_ = f.Close()
		}
	}
	for _, f := range s.closes {
		f()
	}
}

func (s *session) request(req *ssh.Request) bool {
	switch req.Type {
	case "env":
		var m struct{ Name, Value string }
		if ssh.Unmarshal(req.Payload, &m) != nil || !accepted(m.Name) {
			return false
		}
		s.env = append(s.env, m.Name+"="+m.Value)
		return true
	case "pty-req":
		return s.terminal(req.Payload)
	case "window-change":
		var m struct{ Columns, Rows, Width, Height uint32 }
		return s.master != nil && ssh.Unmarshal(req.Payload, &m) == nil && ptyio.SetSize(s.master, uint16(m.Rows), uint16(m.Columns)) == nil
	case "auth-agent-req@openssh.com":
		return s.forwardAgent()
	case "signal":
		var m struct{ Name string }
		sig, known := syscall.Signal(0), false
		if ssh.Unmarshal(req.Payload, &m) == nil {
			sig, known = signals[m.Name]
		}
		return known && s.proc != nil && syscall.Kill(-s.proc.Pid, sig) == nil
	case "shell":
		return s.start(nil)
	case "exec":
		var m struct{ Command string }
		return ssh.Unmarshal(req.Payload, &m) == nil && s.start([]string{"-c", s.command(m.Command)})
	case "subsystem":
		var m struct{ Name string }
		return ssh.Unmarshal(req.Payload, &m) == nil && m.Name == "sftp" && s.run(s.cfg.SFTP[0], s.cfg.SFTP)
	}
	return false
}

// command is what the shell gets for the client's: scp is this program's where
// the image has none (ServeSCP).
func (s *session) command(text string) string {
	args, isSCP := strings.CutPrefix(text, "scp ")
	if !isSCP || len(s.cfg.SCP) == 0 || s.user.has("scp") {
		return text
	}
	return strings.Join(s.cfg.SCP, " ") + " " + args
}

// accepted are the variables a client may set, those a stock sshd accepts and
// the terminal's colours.
func accepted(name string) bool {
	return name == "LANG" || name == "COLORTERM" || strings.HasPrefix(name, "LC_")
}

var signals = map[string]syscall.Signal{
	"ABRT": syscall.SIGABRT, "ALRM": syscall.SIGALRM, "FPE": syscall.SIGFPE, "HUP": syscall.SIGHUP, "ILL": syscall.SIGILL,
	"INT": syscall.SIGINT, "KILL": syscall.SIGKILL, "PIPE": syscall.SIGPIPE, "QUIT": syscall.SIGQUIT, "SEGV": syscall.SIGSEGV,
	"TERM": syscall.SIGTERM, "USR1": syscall.SIGUSR1, "USR2": syscall.SIGUSR2,
}

func signalName(sig syscall.Signal) string {
	for name, s := range signals {
		if s == sig {
			return name
		}
	}
	return "TERM"
}

func (s *session) terminal(payload []byte) bool {
	var m struct {
		Term                         string
		Columns, Rows, Width, Height uint32
		Modes                        string
	}
	if s.master != nil || s.proc != nil || ssh.Unmarshal(payload, &m) != nil {
		return false
	}
	master, slave, err := ptyio.Open()
	if err != nil {
		return false
	}
	s.master, s.slave = master, slave
	_ = ptyio.SetSize(master, uint16(m.Rows), uint16(m.Columns))
	_ = s.user.give(slave.Name(), 0o620)
	s.env = append(s.env, "SSH_TTY="+slave.Name())
	if m.Term != "" {
		s.env = append(s.env, "TERM="+m.Term)
	}
	return true
}

// start runs the user's shell with args. It is not a login shell: /etc/profile
// of the common distributions sets PATH anew, and the image's own, with its
// Python and CUDA, would be gone.
func (s *session) start(args []string) bool {
	if s.user.shell == "" {
		_, _ = io.WriteString(s.ch.Stderr(), "this image has no shell\r\n")
		return false
	}
	return s.run(s.user.shell, append([]string{filepath.Base(s.user.shell)}, args...))
}

// run starts the session's one process and hands its end to the client.
func (s *session) run(path string, argv []string) bool {
	if s.proc != nil {
		return false
	}
	remote, local := s.conn.RemoteAddr().String(), s.conn.LocalAddr().String()
	connection := strings.ReplaceAll(remote+" "+local, ":", " ")
	cmd := &exec.Cmd{Path: path, Args: argv, Dir: s.user.dir(), SysProcAttr: s.user.attributes(),
		Env: s.user.environment(append(s.env, "SSH_CONNECTION="+connection)...)}
	copied, err := s.connect(cmd)
	if err != nil {
		_, _ = io.WriteString(s.ch.Stderr(), err.Error()+"\r\n")
		return false
	}
	s.proc = cmd.Process
	if s.cfg.Started != nil {
		s.cfg.Started(s.proc.Pid)
	}
	go func() {
		err := cmd.Wait()
		if s.master != nil {
			_ = s.master.SetReadDeadline(time.Now()) // see drain
		}
		if s.master != nil {
			copied.Wait() // all output comes before the status
		}
		s.exited(cmd.ProcessState, err)
		copied.Wait()
		_ = s.ch.CloseWrite()
		_ = s.ch.Close()
	}()
	return true
}

// connect starts cmd on the terminal, or on pipes without one. The group is
// done when all output has been passed on.
func (s *session) connect(cmd *exec.Cmd) (*sync.WaitGroup, error) {
	copied := &sync.WaitGroup{}
	if s.master != nil {
		slave := s.slave
		cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
		cmd.SysProcAttr.Setctty = true
		err := cmd.Start()
		// Held here, the terminal would never report its end.
		_ = slave.Close()
		s.slave = nil
		if err != nil {
			return nil, err
		}
		master := s.master
		go func() { _, _ = io.Copy(master, s.ch) }()
		copied.Go(func() { drain(s.ch, master) })
		return copied, nil
	}
	var theirs []*os.File
	defer func() {
		for _, f := range theirs {
			_ = f.Close()
		}
	}()
	var ours [3]*os.File
	for i := range ours {
		r, w, err := os.Pipe()
		if err != nil {
			return nil, err
		}
		if i == 0 {
			r, w = w, r
		}
		ours[i], theirs, s.pipes = r, append(theirs, w), append(s.pipes, r)
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = theirs[0], theirs[1], theirs[2]
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	go func() {
		_, _ = io.Copy(ours[0], s.ch)
		_ = ours[0].Close() // the client's end of input is the command's
	}()
	copied.Go(func() { _, _ = io.Copy(s.ch, ours[1]) })
	copied.Go(func() { _, _ = io.Copy(s.ch.Stderr(), ours[2]) })
	return copied, nil
}

// After its shell ended a terminal can stay open: something left in the
// background still has it. What is there by then is passed on, up to
// lateOutput, and nothing newer is waited for longer than lateWait.
const (
	lateWait   = 100 * time.Millisecond
	lateOutput = 1 << 20
)

// drain passes a terminal's output on until it closes, or until its shell
// ended, which a read deadline tells it.
func drain(to io.Writer, master *os.File) {
	buf := make([]byte, 32<<10)
	ended, late := false, 0
	for {
		n, err := master.Read(buf)
		if n > 0 {
			if _, err := to.Write(buf[:n]); err != nil {
				return
			}
		}
		if ended {
			late += n
		}
		switch {
		case err == nil && late < lateOutput:
			if ended {
				_ = master.SetReadDeadline(time.Now().Add(lateWait))
			}
		case errors.Is(err, os.ErrDeadlineExceeded) && !ended:
			ended = true
			_ = master.SetReadDeadline(time.Now().Add(lateWait))
		default:
			return // closed (EIO), or done
		}
	}
}

// exited tells the client how the process ended.
func (s *session) exited(state *os.ProcessState, err error) {
	if state == nil {
		_, _ = io.WriteString(s.ch.Stderr(), err.Error()+"\r\n")
		_, _ = s.ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{255}))
		return
	}
	if status, ok := state.Sys().(syscall.WaitStatus); ok && status.Signaled() {
		_, _ = s.ch.SendRequest("exit-signal", false, ssh.Marshal(struct {
			Signal     string
			CoreDumped bool
			Message    string
			Language   string
		}{Signal: signalName(status.Signal()), CoreDumped: status.CoreDump()}))
		return
	}
	_, _ = s.ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{uint32(state.ExitCode())}))
}
