package cubesandbox

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// This regression leaves the original gateway alive while replacing its config.
// Readiness must identify a new owned listener; the old healthy process cannot
// count as successful application of the newly issued broker credential.
func TestGatewayRestartUsesNewCredentialAndOwnedListener(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("Python3 required for sandbox supervisor regression")
	}
	root := t.TempDir()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	listener.Close()
	executable := filepath.Join(root, "openclaw")
	fake := fmt.Sprintf("#!%s\nimport json,pathlib\nfrom http.server import BaseHTTPRequestHandler,HTTPServer\ntoken=json.loads(pathlib.Path(%q).read_text())['token']\nclass H(BaseHTTPRequestHandler):\n def do_GET(self):\n  self.send_response(200);self.end_headers();self.wfile.write(token.encode())\n def log_message(self,*args):pass\nHTTPServer(('127.0.0.1',%d),H).serve_forever()\n", python, filepath.Join(root, "openclaw.json"), port)
	if err = os.WriteFile(executable, []byte(fake), 0700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		raw, e := os.ReadFile(filepath.Join(root, "gateway-process.json"))
		if e != nil {
			return
		}
		var record struct {
			PID int `json:"pid"`
		}
		if json.Unmarshal(raw, &record) == nil && record.PID > 0 {
			syscall.Kill(-record.PID, syscall.SIGKILL)
		}
	})
	run := func(script string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, python, "-c", script)
		out, e := cmd.CombinedOutput()
		if e != nil {
			t.Fatalf("supervisor: %v: %s", e, out)
		}
	}
	restartTemplate := strings.ReplaceAll(strings.ReplaceAll(restartGateway, "/root/.openclaw", root), "/usr/local/bin/openclaw", executable)
	restartTemplate = strings.ReplaceAll(restartTemplate, "/run/cloud-agent", filepath.Join(root, "cloud-agent"))
	ready := strings.ReplaceAll(fmt.Sprintf(gatewayReady, port), "/root/.openclaw", root)
	ready = strings.ReplaceAll(ready, "/run/cloud-agent", filepath.Join(root, "cloud-agent"))
	for _, token := range []string{"old-workspace-broker-token-that-is-long", "new-token"} {
		raw, _ := json.Marshal(struct {
			Token string `json:"token"`
		}{token})
		if err = os.WriteFile(filepath.Join(root, "openclaw.json"), append(append([]byte{}, raw...), make([]byte, 4096)...), 0600); err != nil {
			t.Fatal(err)
		}
		run(fmt.Sprintf(restartTemplate, base64.StdEncoding.EncodeToString(raw)))
		run(ready)
		onDisk, e := os.ReadFile(filepath.Join(root, "openclaw.json"))
		if e != nil || !bytes.Equal(onDisk, raw) {
			t.Fatal("atomic config replacement retained stale tail or NUL bytes")
		}
		client := http.Client{Timeout: time.Second}
		resp, e := client.Get(fmt.Sprintf("http://127.0.0.1:%d/health", port))
		if e != nil {
			t.Fatal(e)
		}
		body, e := io.ReadAll(io.LimitReader(resp.Body, 1024))
		resp.Body.Close()
		if e != nil || string(body) != token {
			t.Fatalf("gateway used stale credential: %q %v", body, e)
		}
	}
}
