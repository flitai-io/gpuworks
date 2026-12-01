package runkit

import (
	"context"
	"errors"
	"io"
	"os/exec"
	"os/signal"
	"sync"
	"syscall"
	"time"
)

// SignalContext is cancelled when the job receives SIGTERM (the platform or
// `docker stop` cancelling it) or SIGINT (Ctrl-C under `docker compose run`).
func SignalContext(parent context.Context) (context.Context, context.CancelFunc) {
	return signal.NotifyContext(parent, syscall.SIGTERM, syscall.SIGINT)
}

// Command is the wrapped tool to run.
type Command struct {
	Path string
	Args []string
	// Env is the complete environment of the tool.
	Env []string
	// Dir is the working directory; empty for the job's own.
	Dir string
}

// Outcome is how the tool ended.
type Outcome struct {
	// Started is false when the tool could not be started; Err says why.
	Started bool
	Err     error
	// ExitCode is the tool's exit code, -1 when a signal ended it.
	ExitCode int
	// Cancelled is true when ctx was cancelled before the tool exited.
	Cancelled bool
}

// ExitCodePtr is the exit code for Header.ToolExitCode: nil when the tool
// did not start or a signal ended it.
func (o Outcome) ExitCodePtr() *int {
	if !o.Started || o.ExitCode < 0 {
		return nil
	}
	c := o.ExitCode
	return &c
}

// Runner runs a tool in a process group of its own, so that cancelling it
// reaches the processes it forks (gpu-burn forks one per GPU).
type Runner struct {
	// Grace is how long the tool has to exit after SIGTERM before the group
	// is killed. Keep it short of the 10 s `docker stop` waits by default.
	Grace time.Duration
	// Drain bounds how long the output is read after the tool exits, in case
	// an orphaned grandchild still holds the pipe.
	Drain time.Duration
}

// DefaultRunner gives the tool 5 s to stop after SIGTERM.
var DefaultRunner = Runner{Grace: 5 * time.Second, Drain: 5 * time.Second}

// Run starts c with stdout and stderr merged into out, waits for it, and on
// ctx cancellation sends SIGTERM to its process group, then SIGKILL after
// Grace. Whatever is left of the group when the tool exits is killed too.
func (r Runner) Run(ctx context.Context, c Command, out io.Writer) Outcome {
	cmd := exec.Command(c.Path, c.Args...)
	cmd.Env = c.Env
	cmd.Dir = c.Dir
	cmd.Stdin = nil
	// One writer for both streams: exec then shares one pipe and one copying
	// goroutine, so lines keep their order and out needs no locking.
	cmd.Stdout = out
	cmd.Stderr = out
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = r.Drain
	if err := cmd.Start(); err != nil {
		return Outcome{Err: err, ExitCode: -1}
	}
	pgid := cmd.Process.Pid

	exited := make(chan struct{})
	var cancelled bool
	var mu sync.Mutex
	var watch sync.WaitGroup
	watch.Add(1)
	go func() {
		defer watch.Done()
		select {
		case <-exited:
			return
		case <-ctx.Done():
		}
		mu.Lock()
		cancelled = true
		mu.Unlock()
		_ = syscall.Kill(-pgid, syscall.SIGTERM)
		t := time.NewTimer(r.Grace)
		defer t.Stop()
		select {
		case <-exited:
		case <-t.C:
			_ = syscall.Kill(-pgid, syscall.SIGKILL)
		}
	}()

	err := cmd.Wait()
	close(exited)
	watch.Wait()
	// Leftovers of the group (a temperature poller the tool forked) must not
	// outlive the run.
	_ = syscall.Kill(-pgid, syscall.SIGKILL)

	o := Outcome{Started: true, ExitCode: cmd.ProcessState.ExitCode()}
	mu.Lock()
	o.Cancelled = cancelled
	mu.Unlock()
	var exitErr *exec.ExitError
	if err != nil && !errors.As(err, &exitErr) && !errors.Is(err, exec.ErrWaitDelay) {
		o.Err = err
	}
	return o
}

// ToolEnv is the job's own environment with the given overrides applied:
// each "NAME=value" replaces NAME, and each name in drop is removed.
func ToolEnv(base []string, set []string, drop ...string) []string {
	remove := map[string]bool{}
	for _, d := range drop {
		remove[d] = true
	}
	for _, kv := range set {
		remove[envName(kv)] = true
	}
	var out []string
	for _, kv := range base {
		if !remove[envName(kv)] {
			out = append(out, kv)
		}
	}
	return append(out, set...)
}

func envName(kv string) string {
	for i := 0; i < len(kv); i++ {
		if kv[i] == '=' {
			return kv[:i]
		}
	}
	return kv
}

// LookupEnv finds name in an environment list; the last setting wins, as
// in exec.
func LookupEnv(env []string, name string) (string, bool) {
	for i := len(env) - 1; i >= 0; i-- {
		if envName(env[i]) == name && len(env[i]) > len(name) {
			return env[i][len(name)+1:], true
		}
	}
	return "", false
}

// EnvLookup is LookupEnv over env, in the shape lookups take.
func EnvLookup(env []string) func(string) (string, bool) {
	return func(name string) (string, bool) { return LookupEnv(env, name) }
}

// LineFunc receives each line of the tool's output.
type LineFunc func(line string)

// LineWriter splits what is written to it into lines at '\n' and '\r' (a
// progress line the tool rewrites in place with '\r' is one line per
// rewrite) and hands each non-empty one to fn. Close flushes the last line.
// It is not safe for concurrent writes; Runner.Run writes from one goroutine.
type LineWriter struct {
	fn  LineFunc
	buf []byte
}

// maxLine bounds a line held back while waiting for its end.
const maxLine = 64 << 10

// NewLineWriter returns a LineWriter calling fn.
func NewLineWriter(fn LineFunc) *LineWriter { return &LineWriter{fn: fn} }

func (w *LineWriter) Write(p []byte) (int, error) {
	for _, b := range p {
		if b == '\n' || b == '\r' {
			w.emit()
			continue
		}
		if len(w.buf) < maxLine {
			w.buf = append(w.buf, b)
		}
	}
	return len(p), nil
}

// Close hands over a last line that had no terminator.
func (w *LineWriter) Close() error {
	w.emit()
	return nil
}

func (w *LineWriter) emit() {
	if len(w.buf) > 0 {
		w.fn(string(w.buf))
		w.buf = w.buf[:0]
	}
}
