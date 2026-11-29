package cubesandbox

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func phaseTestScript(t *testing.T) (string, string, string) {
	t.Helper()
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("Python3 required")
	}
	root := t.TempDir()
	executable := filepath.Join(root, "openclaw")
	if err := os.WriteFile(executable, []byte("#!"+python+"\nimport time\ntime.sleep(120)\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		b, err := os.ReadFile(filepath.Join(root, "gateway-process.json"))
		if err != nil {
			return
		}
		var r struct {
			PID int `json:"pid"`
		}
		if json.Unmarshal(b, &r) == nil && r.PID > 0 {
			syscall.Kill(-r.PID, syscall.SIGKILL)
		}
	})
	script := strings.ReplaceAll(restartGateway, "/root/.openclaw", root)
	script = strings.ReplaceAll(script, "/usr/local/bin/openclaw", executable)
	script = strings.ReplaceAll(script, "/run/cloud-agent", filepath.Join(root, "cloud-agent"))
	return python, root, fmt.Sprintf(script, base64.StdEncoding.EncodeToString([]byte(`{"token":"test"}`)))
}

func runPhaseScript(t *testing.T, python, script string) ([]byte, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, python, "-c", script).CombinedOutput()
}

func TestGatewayConfigureLockRefusesConcurrent(t *testing.T) {
	python, root, script := phaseTestScript(t)
	lock := filepath.Join(root, "cloud-agent-gateway.lock")
	signal := filepath.Join(root, "lock-held")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	holder := exec.CommandContext(ctx, python, "-c", fmt.Sprintf("import fcntl,time,pathlib\nf=open(%q,'w');fcntl.flock(f,fcntl.LOCK_EX);pathlib.Path(%q).touch();time.sleep(9)", lock, signal))
	if err := holder.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { holder.Process.Kill(); holder.Wait() }()
	for i := 0; i < 100; i++ {
		if _, err := os.Stat(signal); err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	out, err := runPhaseScript(t, python, script)
	if err == nil || !strings.Contains(string(out), "configuration already running") {
		t.Fatalf("lock rejection: %v %s", err, out)
	}
	if _, err := os.Stat(filepath.Join(root, "openclaw.json")); !os.IsNotExist(err) {
		t.Fatal("contender modified configuration")
	}
}

func TestGatewayConfigureSlowDurableWrite(t *testing.T) {
	python, root, script := phaseTestScript(t)
	// Simulate the observed persistent-write delay beyond the old 20s limit.
	injection := "real_fsync=os.fsync\nslow_once=True\ndef slow_sync(fd):\n    global slow_once\n    if slow_once:slow_once=False;time.sleep(21)\n    return real_fsync(fd)\nos.fsync=slow_sync\n"
	script = strings.Replace(script, "phase('write_config')", injection+"phase('write_config')", 1)
	out, err := runPhaseScript(t, python, script)
	if err != nil {
		t.Fatalf("slow durable write: %v %s", err, out)
	}
	b, err := os.ReadFile(filepath.Join(root, "cloud-agent-gateway-state.json"))
	if err != nil {
		t.Fatal(err)
	}
	var state struct {
		Phase   string  `json:"phase"`
		Elapsed float64 `json:"elapsed_seconds"`
	}
	if err = json.Unmarshal(b, &state); err != nil {
		t.Fatal(err)
	}
	if state.Phase != "started" || state.Elapsed < 21 {
		t.Fatalf("incorrect phase/timing: %s", b)
	}
	if strings.Contains(string(b), "test") || strings.Contains(string(b), "ready") {
		t.Fatal("state leaked payload or claimed readiness")
	}
}

func TestGatewayConfigurePartialWriteDoesNotStart(t *testing.T) {
	python, root, script := phaseTestScript(t)
	path := filepath.Join(root, "openclaw.json")
	if err := os.WriteFile(path, []byte(`{"token":"old"}`), 0600); err != nil {
		t.Fatal(err)
	}
	injection := "def fail_sync(fd):raise OSError('injected durable write failure')\nos.fsync=fail_sync\n"
	script = strings.Replace(script, "phase('write_config')", injection+"phase('write_config')", 1)
	out, err := runPhaseScript(t, python, script)
	if err == nil {
		t.Fatalf("write failure succeeded: %s", out)
	}
	b, _ := os.ReadFile(path)
	if string(b) != `{"token":"old"}` {
		t.Fatal("failed write replaced prior config")
	}
	if _, err := os.Stat(filepath.Join(root, "gateway-process.json")); !os.IsNotExist(err) {
		t.Fatal("failed config started a gateway")
	}
	b, _ = os.ReadFile(filepath.Join(root, "cloud-agent-gateway-state.json"))
	if !strings.Contains(string(b), "write_config_failed") || strings.Contains(string(b), "ready") {
		t.Fatalf("false completion after failure: %s", b)
	}
}
