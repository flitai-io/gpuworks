//go:build linux

package sshd

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// ServeSCP is the scp command that a client older than OpenSSH 9, and VS Code
// with one, runs in the container to copy a file: most images do not have it.
// args are scp's own: -t (receive) or -f (send), -r, -p, -d and the paths. The
// protocol is on standard input and output.
func ServeSCP(args []string) error { return serveSCP(args, os.Stdin, os.Stdout) }

func serveSCP(args []string, in io.Reader, out io.Writer) error {
	s := &scp{in: bufio.NewReader(in), out: out}
	var send, receive, directory bool
	for len(args) > 0 && len(args[0]) > 1 && args[0][0] == '-' {
		flags := args[0][1:]
		args = args[1:]
		if flags == "-" {
			break
		}
		for _, f := range flags {
			switch f {
			case 't':
				receive = true
			case 'f':
				send = true
			case 'd':
				directory = true
			case 'r':
				s.recursive = true
			case 'p':
				s.preserve = true
			case 'v', 'q':
			default:
				return s.fatal(fmt.Errorf("unknown option -%c", f))
			}
		}
	}
	var err error
	switch {
	case receive == send || len(args) == 0 || (receive && len(args) > 1):
		return s.fatal(errors.New("only the remote side of a copy runs here"))
	case receive:
		err = s.receive(args[0], directory)
	default:
		err = s.send(args)
	}
	if err == nil && s.failed {
		err = errors.New("not everything was copied")
	}
	return err
}

type scp struct {
	in                  *bufio.Reader
	out                 io.Writer
	recursive, preserve bool
	failed              bool // something was not copied; the rest goes on
}

// Answers of either side; a message and a newline follow the last two.
const (
	scpOK    = 0
	scpError = 1
	scpFatal = 2
)

// scpLine bounds a line of the protocol: a mode, a size and a name.
const scpLine = 8 << 10

func (s *scp) ok() error {
	_, err := s.out.Write([]byte{scpOK})
	return err
}

// problem tells the client what was not copied.
func (s *scp) problem(err error) error {
	s.failed = true
	_, werr := fmt.Fprintf(s.out, "%cscp: %s\n", scpError, oneLine(err))
	return werr
}

func (s *scp) fatal(err error) error {
	_, _ = fmt.Fprintf(s.out, "%cscp: %s\n", scpFatal, oneLine(err))
	return err
}

func oneLine(err error) string { return strings.ReplaceAll(err.Error(), "\n", " ") }

func (s *scp) line() (string, error) {
	var b strings.Builder
	for b.Len() < scpLine {
		c, err := s.in.ReadByte()
		if err != nil {
			return "", err
		}
		if c == '\n' {
			return b.String(), nil
		}
		b.WriteByte(c)
	}
	return "", errors.New("scp: line too long")
}

// answer reads the client's; refused says that it does not want what was offered.
func (s *scp) answer() (refused bool, err error) {
	c, err := s.in.ReadByte()
	if err != nil {
		return false, err
	}
	switch c {
	case scpOK:
		return false, nil
	case scpError, scpFatal:
		text, err := s.line()
		if err != nil {
			return false, err
		}
		s.failed = true
		if c == scpFatal {
			return false, errors.New(text)
		}
		return true, nil
	}
	return false, fmt.Errorf("scp: unexpected answer %q", c)
}

// scpTimes are those of the next file or directory (a T line).
type scpTimes struct{ modified, accessed time.Time }

func (t *scpTimes) apply(path string) error {
	if t == nil {
		return nil
	}
	return os.Chtimes(path, t.accessed, t.modified)
}

func (s *scp) receive(target string, directory bool) error {
	if directory && !isDir(target) {
		return s.fatal(fmt.Errorf("%s: not a directory", target))
	}
	if err := s.ok(); err != nil {
		return err
	}
	return s.receiveInto(target, 0)
}

// receiveInto takes what the client sends for target until the directory it is
// for ends, or at depth 0 the client.
func (s *scp) receiveInto(target string, depth int) error {
	var times *scpTimes
	for {
		text, err := s.line()
		switch {
		case errors.Is(err, io.EOF) && depth == 0:
			return nil
		case err != nil:
			return err
		case text == "":
			return s.fatal(errors.New("empty line"))
		}
		kind, rest := text[0], text[1:]
		switch kind {
		case scpError:
			s.failed = true
			continue
		case scpFatal:
			return errors.New(rest)
		case 'E':
			if depth == 0 {
				return s.fatal(errors.New("unexpected end of a directory"))
			}
			return s.ok()
		case 'T':
			if times, err = parseTimes(rest); err != nil {
				return s.fatal(err)
			}
			if err := s.ok(); err != nil {
				return err
			}
			continue
		case 'C', 'D':
		default:
			return s.fatal(fmt.Errorf("unexpected line %q", text))
		}
		mode, size, name, err := parseEntry(rest)
		if err != nil {
			return s.fatal(err)
		}
		at := target
		if isDir(target) {
			at = filepath.Join(target, name)
		}
		if kind == 'C' {
			err = s.receiveFile(at, mode, size, times)
		} else {
			err = s.receiveDir(at, mode, times, depth)
		}
		if err != nil {
			return err
		}
		times = nil
	}
}

func (s *scp) receiveDir(at string, mode os.FileMode, times *scpTimes, depth int) error {
	if !s.recursive {
		return s.fatal(errors.New("a directory without -r"))
	}
	if !isDir(at) {
		// Writable for what goes into it, whatever its mode is to be.
		if err := os.Mkdir(at, mode|0o700); err != nil {
			return s.problem(err)
		}
	}
	if err := s.ok(); err != nil {
		return err
	}
	if err := s.receiveInto(at, depth+1); err != nil {
		return err
	}
	if s.preserve {
		if err := errors.Join(os.Chmod(at, mode), times.apply(at)); err != nil {
			return s.problem(err)
		}
	}
	return nil
}

func (s *scp) receiveFile(at string, mode os.FileMode, size int64, times *scpTimes) error {
	f, err := os.OpenFile(at, os.O_WRONLY|os.O_CREATE, mode)
	if err != nil {
		return s.problem(err)
	}
	defer f.Close()
	if err := s.ok(); err != nil {
		return err
	}
	content := io.LimitReader(s.in, size)
	n, failed := io.Copy(f, content)
	// The client sends the whole file whatever became of it here.
	rest, err := io.Copy(io.Discard, content)
	if err != nil {
		return err
	}
	if n+rest < size {
		return io.ErrUnexpectedEOF
	}
	if failed == nil {
		failed = f.Truncate(size)
	}
	if s.preserve {
		failed = errors.Join(failed, f.Chmod(mode))
	}
	failed = errors.Join(failed, f.Close(), times.apply(at))
	if _, err := s.answer(); err != nil {
		return err
	}
	if failed != nil {
		return s.problem(failed)
	}
	return s.ok()
}

func (s *scp) send(paths []string) error {
	if _, err := s.answer(); err != nil {
		return err
	}
	for _, path := range paths {
		if err := s.sendPath(path); err != nil {
			return err
		}
	}
	return nil
}

func (s *scp) sendPath(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return s.problem(err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return s.problem(err)
	}
	switch {
	case info.IsDir() && !s.recursive:
		return s.problem(fmt.Errorf("%s: a directory, without -r", path))
	case !info.IsDir() && !info.Mode().IsRegular():
		return s.problem(fmt.Errorf("%s: not a regular file", path))
	}
	if s.preserve {
		at := info.ModTime().Unix()
		if refused, err := s.offer("T%d 0 %d 0\n", at, at); refused || err != nil {
			return err
		}
	}
	if info.IsDir() {
		return s.sendDir(f, info)
	}
	if refused, err := s.offer("C%04o %d %s\n", info.Mode().Perm(), info.Size(), filepath.Base(path)); refused || err != nil {
		return err
	}
	n, failed := io.Copy(s.out, io.LimitReader(f, info.Size()))
	// A file that became shorter is filled up: its size was said already.
	if _, err := io.CopyN(s.out, zeros{}, info.Size()-n); err != nil {
		return err
	}
	if failed == nil && n < info.Size() {
		failed = fmt.Errorf("%s: became shorter while it was read", path)
	}
	if failed != nil {
		err = s.problem(failed)
	} else {
		err = s.ok()
	}
	if err != nil {
		return err
	}
	_, err = s.answer()
	return err
}

func (s *scp) sendDir(f *os.File, info os.FileInfo) error {
	name := filepath.Base(f.Name())
	if refused, err := s.offer("D%04o 0 %s\n", info.Mode().Perm(), name); refused || err != nil {
		return err
	}
	names, err := f.Readdirnames(-1)
	if err != nil {
		if err := s.problem(err); err != nil {
			return err
		}
	}
	for _, name := range names {
		if err := s.sendPath(filepath.Join(f.Name(), name)); err != nil {
			return err
		}
	}
	_, err = s.offer("E\n")
	return err
}

func (s *scp) offer(format string, args ...any) (refused bool, err error) {
	if _, err := fmt.Fprintf(s.out, format, args...); err != nil {
		return false, err
	}
	return s.answer()
}

type zeros struct{}

func (zeros) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// parseEntry reads "<mode> <size> <name>". The name is one in the directory:
// a client cannot leave it that way.
func parseEntry(text string) (mode os.FileMode, size int64, name string, err error) {
	parts := strings.SplitN(text, " ", 3)
	if len(parts) != 3 {
		return 0, 0, "", fmt.Errorf("unexpected entry %q", text)
	}
	m, merr := strconv.ParseUint(parts[0], 8, 32)
	size, serr := strconv.ParseInt(parts[1], 10, 64)
	name = parts[2]
	if merr != nil || serr != nil || size < 0 || name == "" || name == "." || name == ".." || strings.Contains(name, "/") {
		return 0, 0, "", fmt.Errorf("unexpected entry %q", text)
	}
	return os.FileMode(m) & os.ModePerm, size, name, nil
}

func parseTimes(text string) (*scpTimes, error) {
	var modified, accessed, ignored int64
	if _, err := fmt.Sscanf(text, "%d %d %d %d", &modified, &ignored, &accessed, &ignored); err != nil {
		return nil, fmt.Errorf("unexpected times %q", text)
	}
	return &scpTimes{modified: time.Unix(modified, 0), accessed: time.Unix(accessed, 0)}, nil
}
