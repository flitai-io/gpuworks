//go:build linux

package udocker

import (
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/agent/runtime"
)

func TestStopUsesPersistedWorkloadGrace(t *testing.T) {
	d := New(t.TempDir())
	if err := os.MkdirAll(d.stateDir, 0o755); err != nil {
		t.Fatal(err)
	}
	const id = "strata-workload"
	if err := d.rememberSpec(id, runtime.WorkloadSpec{DockerArgs: []string{"--stop-timeout=20"}}); err != nil {
		t.Fatal(err)
	}
	// A fresh driver has to recover the workload arguments from disk.
	restarted := New(t.TempDir())
	restarted.stateDir = d.stateDir
	ready := filepath.Join(t.TempDir(), "ready")
	stopped := filepath.Join(t.TempDir(), "stopped")
	// The handler needs longer than the legacy three-second grace.
	child := exec.Command("/bin/sh", "-c", `trap 'sleep 4; : > "$2"; exit 0' TERM; : > "$1"; while :; do sleep 0.1; done`, "child", ready, stopped)
	child.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Kill(-child.Process.Pid, syscall.SIGKILL) })
	if err := restarted.procs().Track(id, child, nil); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("workload did not install its handler")
		}
	}
	if err := restarted.Stop(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stopped); err != nil {
		t.Fatalf("workload did not finish its SIGTERM handler: %v", err)
	}
}
