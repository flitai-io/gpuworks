//go:build linux

package ccguest

import (
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"syscall"
	"time"
)

// self is this executable, whatever name the container has it under.
const self = "/proc/self/exe"

const (
	// sshRestart is the wait before an SSH server that ended starts again.
	sshRestart = time.Second
	// stopGrace is how long everything in the container has to end after a
	// stop. The node kills the container 10 seconds after it asked for it.
	stopGrace = 8 * time.Second
)

// Exit codes of a program that could not be started, as a shell gives them.
const (
	exitNotExecutable = 126
	exitNotFound      = 127
)

// runInit is the init process of a container: it runs the SSH server and the
// program, passes signals on to the program, reaps what is left to it, and
// stays when the program ends, so that its files can be looked at. It returns
// once the container is to stop.
func runInit(log *slog.Logger, program []string) int {
	if os.Getpid() != 1 {
		// What it does at a stop would end every process of whoever runs it.
		log.Error("not the init process of a container")
		return 1
	}
	setName("gpuworks-init")
	onHost := listenAddress() != ""
	if err := prepareDocker(os.Getenv(VolumeDirEnv), os.Getenv(DNSEnv), onHost); err != nil {
		log.Warn("Docker may not run in this container", "err", err)
	}
	if onHost {
		if err := introducePeers(sshClientConfig); err != nil {
			log.Warn("ssh does not know the other containers by name", "err", err)
		}
	}
	i := &initProcess{log: log, spawn: spawn, signal: syscall.Kill, name: setName}
	return i.run(program)
}

// initProcess is runInit's state. The functions are the ones that reach beyond
// this process.
type initProcess struct {
	log    *slog.Logger
	spawn  func(argv []string, input bool) (int, error)
	signal func(pid int, sig syscall.Signal) error
	name   func(string)

	ssh, program int // process IDs, 0 for none
	code         int // the program's exit code
	stopping     bool
}

func (i *initProcess) run(program []string) int {
	children, asked := make(chan os.Signal, 1), make(chan os.Signal, 16)
	signal.Notify(children, syscall.SIGCHLD)
	signal.Notify(asked, append(stopSignals(), syscall.SIGHUP, syscall.SIGUSR1, syscall.SIGUSR2, syscall.SIGWINCH)...)

	i.startSSH()
	i.startProgram(program)
	var sshAgain <-chan time.Time
	for {
		select {
		case <-children:
			if i.reap() {
				sshAgain = time.After(sshRestart)
			}
		case <-sshAgain:
			sshAgain = nil
			i.startSSH()
		case sig := <-asked:
			s := sig.(syscall.Signal)
			if i.program != 0 {
				_ = i.signal(i.program, s)
			}
			if isStop(s) {
				i.stop(children)
				return i.code
			}
		}
	}
}

// stopSignals ask a container to stop: a runtime sends the one its image names.
func stopSignals() []os.Signal {
	return []os.Signal{syscall.SIGTERM, syscall.SIGINT, syscall.SIGQUIT, syscall.SIGPWR, sigRTMin3}
}

// sigRTMin3 is SIGRTMIN+3, which images made for systemd name.
const sigRTMin3 = syscall.Signal(37)

func isStop(s syscall.Signal) bool {
	for _, stop := range stopSignals() {
		if stop == s {
			return true
		}
	}
	return false
}

// stop lets the program end first, then everything else, and returns when
// nothing is left or stopGrace is over. What remains then dies with init.
func (i *initProcess) stop(children <-chan os.Signal) {
	i.stopping = true
	over := time.After(stopGrace)
	told := false
	for {
		i.reap()
		if i.program == 0 && !told {
			told = true
			// A shell that waits for input ends at a hangup only.
			_ = i.signal(-1, syscall.SIGTERM)
			_ = i.signal(-1, syscall.SIGHUP)
			_ = i.signal(-1, syscall.SIGCONT)
		}
		if told && !hasChildren() {
			return
		}
		select {
		case <-children:
		case <-over:
			return
		}
	}
}

func hasChildren() bool {
	_, err := syscall.Wait4(-1, nil, syscall.WNOHANG, nil)
	return !errors.Is(err, syscall.ECHILD)
}

// reap takes the exit of every child that ended and reports whether the SSH
// server was one.
func (i *initProcess) reap() (sshEnded bool) {
	for {
		var status syscall.WaitStatus
		pid, err := syscall.Wait4(-1, &status, syscall.WNOHANG, nil)
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		if err != nil || pid <= 0 {
			return sshEnded
		}
		switch pid {
		case i.ssh:
			i.ssh, sshEnded = 0, true
		case i.program:
			i.program = 0
			i.ended(exitCode(status))
		}
	}
}

func exitCode(status syscall.WaitStatus) int {
	if status.Signaled() {
		return 128 + int(status.Signal())
	}
	return status.ExitStatus()
}

func (i *initProcess) ended(code int) {
	i.code = code
	if i.stopping {
		return
	}
	i.name(endedName(code))
	i.log.Info("the program ended; the container stays up", "exit_code", code)
}

func (i *initProcess) startSSH() {
	pid, err := i.spawn([]string{self, Subcommand, partSSH}, false)
	if err != nil {
		i.log.Error("start the SSH server", "err", err)
		return
	}
	i.ssh = pid
}

func (i *initProcess) startProgram(argv []string) {
	if len(argv) == 0 {
		return
	}
	pid, err := i.spawn(argv, true)
	if err != nil {
		i.log.Error("start the program", "program", argv[0], "err", err)
		code := exitNotExecutable
		if errors.Is(err, exec.ErrNotFound) || errors.Is(err, os.ErrNotExist) {
			code = exitNotFound
		}
		i.ended(code)
		return
	}
	expendable(pid)
	i.program = pid
}

// spawn starts argv in a session of its own, with this process's output and,
// if asked, its input. Nothing waits for it but reap.
func spawn(argv []string, input bool) (int, error) {
	path, err := exec.LookPath(argv[0])
	if err != nil && !errors.Is(err, exec.ErrDot) {
		return 0, err
	}
	in := os.Stdin
	if !input {
		if in, err = os.Open(os.DevNull); err != nil {
			return 0, err
		}
		defer in.Close()
	}
	return syscall.ForkExec(path, argv, &syscall.ProcAttr{
		Env: os.Environ(), Files: []uintptr{in.Fd(), os.Stdout.Fd(), os.Stderr.Fd()}, Sys: &syscall.SysProcAttr{Setsid: true},
	})
}

// expendable gives a process of the user's, and what it starts from now on,
// the usual chance to be killed when memory runs out (OOMScoreAdj).
func expendable(pid int) {
	_ = os.WriteFile("/proc/"+strconv.Itoa(pid)+"/oom_score_adj", []byte("0"), 0)
}

// setName names this process, as ps and the node see it (endedPrefix).
func setName(name string) {
	// The write names the whole process, prctl only the calling thread.
	_ = os.WriteFile("/proc/self/comm", []byte(name), 0)
}
