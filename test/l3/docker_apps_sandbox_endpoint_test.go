//go:build docker

package l3

import (
	"archive/tar"
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	dockerdrv "gpuworks.ai/gpuworks/internal/agent/runtime/docker"
	"gpuworks.ai/gpuworks/internal/agent/sandboxapi"
	"gpuworks.ai/gpuworks/internal/proto"
)

// TestDockerAppSandboxEndpointRunsAnExecRound drives the restricted
// Docker API endpoint against the real daemon the way the evaluation sandbox
// does (create → start → archive → exec over a hijacked connection → stop →
// delete), and checks that a dangerous create never reaches the daemon and
// Stop leaves no container behind.
//
//	go test -tags=docker -run TestDockerAppSandboxEndpointRunsAnExecRound -v ./test/l3/
func TestDockerAppSandboxEndpointRunsAnExecRound(t *testing.T) {
	image := l3AlpineImage(t)
	socket, ok := dockerdrv.LocalSocket()
	if !ok {
		skipDocker(t, errNoLocalSocket)
	}
	// The socket path must stay short, so the state directory is under /tmp.
	state := scratchDir(t, "gwsbx-l3-", false)
	id := newAppID(t)
	p := sandboxapi.New(state, socket, nil, slog.Default())
	dir, err := p.Start(id, &proto.SandboxLimits{MemoryBytes: 256 << 20, NanoCPUs: 5e8, PidsLimit: 64, MaxContainers: 2})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = p.Stop(id)
		// Belt and braces: never leave a labelled container on the host.
		out, _ := exec.Command("docker", "ps", "-aq", "--filter", "label="+proto.SandboxLabel+"="+id).Output()
		for _, c := range strings.Fields(string(out)) {
			_ = exec.Command("docker", "rm", "-f", c).Run()
		}
	})
	sock := filepath.Join(dir, sandboxapi.SocketName)
	hc := &http.Client{Timeout: time.Minute, Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "unix", sock)
	}}}
	call := func(method, path string, body any, want int) []byte {
		t.Helper()
		var rd io.Reader
		switch b := body.(type) {
		case nil:
		case []byte:
			rd = bytes.NewReader(b)
		default:
			raw, _ := json.Marshal(b)
			rd = bytes.NewReader(raw)
		}
		req, _ := http.NewRequest(method, "http://docker"+path, rd)
		if rd != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := hc.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != want {
			t.Fatalf("%s %s = %d %s, want %d", method, path, resp.StatusCode, raw, want)
		}
		return raw
	}

	call(http.MethodGet, "/_ping", nil, 200)
	var version struct{ ApiVersion string }
	_ = json.Unmarshal(call(http.MethodGet, "/version", nil, 200), &version)
	v := "/v" + version.ApiVersion
	call(http.MethodGet, v+"/images/"+image+"/json", nil, 200)
	call(http.MethodGet, v+"/info", nil, 403)

	for name, hostConfig := range map[string]map[string]any{
		"privileged":   {"Privileged": true},
		"host bind":    {"Binds": []string{"/:/host"}},
		"host network": {"NetworkMode": "host"},
		"host pid":     {"PidMode": "host"},
	} {
		raw := call(http.MethodPost, v+"/containers/create", map[string]any{"Image": image, "HostConfig": hostConfig}, 403)
		if !bytes.Contains(raw, []byte("gpuworks sandbox")) {
			t.Fatalf("%s refusal = %s", name, raw)
		}
	}

	name := "sandbox-l3-" + fmt.Sprint(time.Now().UnixNano()%1e8)
	var created struct{ Id string }
	_ = json.Unmarshal(call(http.MethodPost, v+"/containers/create?name="+name, map[string]any{
		"Image": image, "Tty": true, "OpenStdin": true, "WorkingDir": "/tmp",
		"HostConfig":       map[string]any{"Memory": 4 << 30, "NetworkMode": "bridge", "CpuQuota": 200000, "CpuPeriod": 100000},
		"NetworkingConfig": map[string]any{"bridge": nil},
	}, 201), &created)
	if created.Id == "" {
		t.Fatal("no container id")
	}
	inspect := exec.Command("docker", "inspect", "--format", "{{.HostConfig.Memory}} {{.HostConfig.NanoCpus}} {{.HostConfig.PidsLimit}} {{index .Config.Labels \""+proto.SandboxLabel+"\"}}", created.Id)
	out, err := inspect.CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != fmt.Sprintf("%d %d %d %s", 256<<20, int64(5e8), 64, id) {
		t.Fatalf("daemon-side limits/label = %q %v", out, err)
	}
	call(http.MethodPost, v+"/containers/"+created.Id+"/start", nil, 204)

	var tb bytes.Buffer
	tw := tar.NewWriter(&tb)
	script := []byte("echo sandbox-ok\n")
	_ = tw.WriteHeader(&tar.Header{Name: "run.sh", Mode: 0o644, Size: int64(len(script))})
	_, _ = tw.Write(script)
	_ = tw.Close()
	call(http.MethodPut, v+"/containers/"+created.Id+"/archive?path=/tmp", tb.Bytes(), 200)
	got := call(http.MethodGet, v+"/containers/"+created.Id+"/archive?path=/tmp/run.sh", nil, 200)
	if !bytes.Contains(got, script) {
		t.Fatalf("archive download lacks the script")
	}

	// exec with stdin over a hijacked connection, half-closed after writing.
	var execCreated struct{ Id string }
	_ = json.Unmarshal(call(http.MethodPost, v+"/containers/"+created.Id+"/exec", map[string]any{
		"AttachStdin": true, "AttachStdout": true, "AttachStderr": true, "Cmd": []string{"sh", "-c", "tr a-z A-Z; sh /tmp/run.sh"},
	}, 201), &execCreated)
	conn, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	body := `{"Tty":false,"Detach":false}`
	fmt.Fprintf(conn, "POST %s/exec/%s/start HTTP/1.1\r\nHost: docker\r\nContent-Type: application/json\r\nConnection: Upgrade\r\nUpgrade: tcp\r\nContent-Length: %d\r\n\r\n%s", v, execCreated.Id, len(body), body)
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, nil)
	if err != nil || resp.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("exec start = %v %v", resp, err)
	}
	_, _ = io.WriteString(conn, "hello\n")
	_ = conn.(*net.UnixConn).CloseWrite()
	_ = conn.SetReadDeadline(time.Now().Add(30 * time.Second))
	var stdout bytes.Buffer
	for {
		h := make([]byte, 8)
		if _, err := io.ReadFull(br, h); err != nil {
			break
		}
		if _, err := io.CopyN(&stdout, br, int64(binary.BigEndian.Uint32(h[4:]))); err != nil {
			break
		}
	}
	if stdout.String() != "HELLO\nsandbox-ok\n" {
		t.Fatalf("exec output = %q", stdout.String())
	}
	var execInfo struct{ ExitCode int }
	_ = json.Unmarshal(call(http.MethodGet, v+"/exec/"+execCreated.Id+"/json", nil, 200), &execInfo)
	if execInfo.ExitCode != 0 {
		t.Fatalf("exec exit = %d", execInfo.ExitCode)
	}

	var list []struct{ Id string }
	_ = json.Unmarshal(call(http.MethodGet, v+"/containers/json?all=1", nil, 200), &list)
	if len(list) != 1 || list[0].Id != created.Id {
		t.Fatalf("list = %+v", list)
	}
	call(http.MethodPost, v+"/containers/"+created.Id+"/stop?t=1", nil, 204)
	call(http.MethodDelete, v+"/containers/"+created.Id+"?v=False&link=False&force=True", nil, 204)

	// Stop removes whatever the app left running.
	_ = json.Unmarshal(call(http.MethodPost, v+"/containers/create", map[string]any{"Image": image, "Tty": true, "OpenStdin": true}, 201), &created)
	call(http.MethodPost, v+"/containers/"+created.Id+"/start", nil, 204)
	if err := p.Stop(id); err != nil {
		t.Fatal(err)
	}
	out, _ = exec.Command("docker", "ps", "-aq", "--filter", "label="+proto.SandboxLabel+"="+id).Output()
	if strings.TrimSpace(string(out)) != "" {
		t.Fatalf("containers left after Stop: %s", out)
	}
}
