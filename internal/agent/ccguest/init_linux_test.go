//go:build linux

package ccguest

import (
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

func TestTheEndOfAProgramIsTold(t *testing.T) {
	for _, code := range []int{0, 1, 137, 255} {
		name := endedName(code)
		if got, ended := Ended(name + "\n"); !ended || got != code || len(name) > 15 {
			t.Errorf("%q tells %d, %v", name, got, ended)
		}
	}
	for _, name := range []string{"", "init", "gw-ended:", "gw-ended:x", "gw-ended:-1", "gw-ended:999"} {
		if code, ended := Ended(name); ended {
			t.Errorf("%q tells the end %d", name, code)
		}
	}
}

// initRig runs an initProcess in the test's own process: a signal for every
// process of the container goes to the processes it spawned only.
type initRig struct {
	*initProcess
	mu     sync.Mutex
	pids   []int
	ssh    int // how often the SSH server was started
	names  []string
	result chan int
}

func startInit(t *testing.T, program ...string) *initRig {
	t.Helper()
	r := &initRig{result: make(chan int, 1)}
	r.initProcess = &initProcess{log: slog.New(slog.DiscardHandler)}
	r.spawn = func(argv []string, input bool) (int, error) {
		server := argv[0] == self
		if server {
			argv = []string{"sleep", "60"}
		}
		pid, err := spawn(argv, input)
		r.mu.Lock()
		defer r.mu.Unlock()
		if server {
			r.ssh++
		}
		if err == nil {
			r.pids = append(r.pids, pid)
		}
		return pid, err
	}
	r.signal = func(pid int, sig syscall.Signal) error {
		if pid != -1 {
			return syscall.Kill(pid, sig)
		}
		r.mu.Lock()
		defer r.mu.Unlock()
		for _, p := range r.pids {
			_ = syscall.Kill(p, sig)
		}
		return nil
	}
	r.name = func(name string) { r.mu.Lock(); defer r.mu.Unlock(); r.names = append(r.names, name) }
	go func() { r.result <- r.run(program) }()
	return r
}

func (r *initRig) until(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		r.mu.Lock()
		yes := ok()
		r.mu.Unlock()
		if yes {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("never saw %s", what)
		}
	}
}

func (r *initRig) stopped(t *testing.T) int {
	t.Helper()
	if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case code := <-r.result:
		return code
	case <-time.After(stopGrace / 2):
		t.Fatal("still running after a stop")
		return 0
	}
}

func TestInitOutlivesItsProgram(t *testing.T) {
	r := startInit(t, "sh", "-c", "exit 3")
	r.until(t, "the program's end", func() bool { return slices.Equal(r.names, []string{"gw-ended:3"}) })
	select {
	case <-r.result:
		t.Fatal("the container ended with its program")
	case <-time.After(200 * time.Millisecond):
	}
	r.stopped(t)
}

func TestInitSaysWhyAProgramDidNotStart(t *testing.T) {
	file := filepath.Join(t.TempDir(), "not-executable")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	for program, want := range map[string]string{"no-such-program": "gw-ended:127", file: "gw-ended:126"} {
		r := startInit(t, program)
		r.until(t, want, func() bool { return slices.Equal(r.names, []string{want}) })
		r.stopped(t)
	}
}

func TestInitStartsAnSSHServerThatEndedAgain(t *testing.T) {
	r := startInit(t)
	r.until(t, "the SSH server", func() bool { return len(r.pids) == 1 })
	if err := syscall.Kill(r.pids[0], syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	r.until(t, "it again", func() bool { return r.ssh == 2 })
	if len(r.names) != 0 {
		t.Errorf("named %v, although no program ended", r.names)
	}
	r.stopped(t)
}

// The program hears of the stop first and may take its time; the rest is told
// once it is done.
func TestAStopLetsTheProgramFinish(t *testing.T) {
	file := filepath.Join(t.TempDir(), "log")
	r := startInit(t, "sh", "-c", "trap 'sleep 0.5; echo saved >> "+file+"; exit 5' TERM; echo ready >> "+file+"; while :; do sleep 0.05; done")
	r.until(t, "the program", func() bool { b, _ := os.ReadFile(file); return string(b) == "ready\n" })
	if code := r.stopped(t); code != 5 {
		t.Errorf("code = %d, want the program's 5", code)
	}
	if b, _ := os.ReadFile(file); !strings.Contains(string(b), "saved") {
		t.Errorf("the program could not finish: %q", b)
	}
}

// It ends every process it can signal, so only a container's init may run it.
func TestInitRefusesToRunOutsideAContainer(t *testing.T) {
	if code := Main([]string{partInit, "true"}); code == 0 {
		t.Fatal("it ran")
	}
}
