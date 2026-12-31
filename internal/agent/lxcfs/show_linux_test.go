package lxcfs

import (
	"errors"
	"os"
	"runtime"
	"testing"

	"golang.org/x/sys/unix"
)

// The process's first thread is never given up, also when it is the one that
// is asked: with one processor and the test's own thread busy, it often is.
func TestTheFirstThreadIsNeverGivenUp(t *testing.T) {
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(1))
	for range 200 {
		var tid int
		if err := onSpareThread(func() error { tid = unix.Gettid(); return nil }); err != nil {
			t.Fatal(err)
		}
		if tid == unix.Getpid() {
			t.Fatal("ran on the first thread")
		}
	}
}

// A process in the agent's own mount namespace is no container.
func TestNothingIsDoneToAProcessOfTheNode(t *testing.T) {
	asked := false
	refused := errors.New("not the container's")
	if _, err := new(Viewer).Show(os.Getpid(), func() error { asked = true; return refused }); asked && !errors.Is(err, refused) {
		t.Fatalf("a refused process = %v", err)
	}
	if _, err := new(Viewer).Show(1<<30, func() error { return nil }); err == nil {
		t.Fatal("a process that is gone is no error")
	}
}
