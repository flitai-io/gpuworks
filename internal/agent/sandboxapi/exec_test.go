package sandboxapi

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
)

// runningContainer creates and starts a sandbox container through c.
func runningContainer(c *client) string {
	id := c.create("", nil)
	c.mustCall(http.MethodPost, "/v1.55/containers/"+id+"/start", nil, 204)
	return id
}

func createExec(c *client, containerID string, cmd ...string) string {
	raw := c.mustCall(http.MethodPost, "/v1.55/containers/"+containerID+"/exec", map[string]any{
		"User": "", "Privileged": false, "Tty": false, "AttachStdin": true, "AttachStdout": true, "AttachStderr": true, "Cmd": cmd,
	}, http.StatusCreated)
	var out struct{ Id string }
	if err := json.Unmarshal(raw, &out); err != nil || out.Id == "" {
		c.t.Fatalf("exec create answer %s", raw)
	}
	return out.Id
}

// startExecHijacked does what docker-py's exec_start does: POST with
// Connection: Upgrade / Upgrade: tcp and keep the connection.
func startExecHijacked(t *testing.T, socket, execID string) (net.Conn, *bufio.Reader, *http.Response) {
	t.Helper()
	conn, err := net.Dial("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	body := `{"Tty": false, "Detach": false}`
	req := "POST /v1.55/exec/" + execID + "/start HTTP/1.1\r\nHost: docker\r\nContent-Type: application/json\r\nConnection: Upgrade\r\nUpgrade: tcp\r\nContent-Length: " +
		itoa(len(body)) + "\r\n\r\n" + body
	if _, err := io.WriteString(conn, req); err != nil {
		t.Fatal(err)
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		t.Fatal(err)
	}
	return conn, br, resp
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

// readFrames decodes Docker's multiplexed stream until EOF.
func readFrames(t *testing.T, r io.Reader) string {
	t.Helper()
	var out bytes.Buffer
	for {
		h := make([]byte, 8)
		if _, err := io.ReadFull(r, h); err != nil {
			if err == io.EOF {
				return out.String()
			}
			t.Fatalf("frame header: %v", err)
		}
		n := binary.BigEndian.Uint32(h[4:])
		if _, err := io.CopyN(&out, r, int64(n)); err != nil {
			t.Fatalf("frame body: %v", err)
		}
	}
}

func TestExecStartIsSplicedBothWaysWithHalfClose(t *testing.T) {
	h := newHarness(t)
	c := h.start(appA, nil)
	id := runningContainer(c)
	execID := createExec(c, id, "upper")

	conn, br, resp := startExecHijacked(t, c.socket, execID)
	defer conn.Close()
	if resp.StatusCode != http.StatusSwitchingProtocols || resp.Status != "101 UPGRADED" ||
		resp.Header.Get("Upgrade") != "tcp" || resp.Header.Get("Content-Type") != "application/vnd.docker.raw-stream" ||
		resp.Header.Get("Content-Length") != "" {
		t.Fatalf("upgrade answer = %s %v", resp.Status, resp.Header)
	}
	// stdin, then half-close: the exec answers only after it sees EOF, so
	// the output proves the half-close reached the daemon while the read
	// direction stayed open.
	if _, err := io.WriteString(conn, "print('hi')\n"); err != nil {
		t.Fatal(err)
	}
	if err := conn.(*net.UnixConn).CloseWrite(); err != nil {
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	if got := readFrames(t, br); got != "PRINT('HI')\n" {
		t.Fatalf("exec output = %q", got)
	}
	raw := c.mustCall(http.MethodGet, "/v1.55/exec/"+execID+"/json", nil, 200)
	var info struct {
		ContainerID string
		ExitCode    int
		Running     bool
	}
	_ = json.Unmarshal(raw, &info)
	if info.ContainerID != id || info.Running || info.ExitCode != 0 {
		t.Fatalf("exec json = %s", raw)
	}
	c.mustCall(http.MethodPost, "/v1.55/exec/"+execID+"/resize?h=10&w=10", nil, 201)
}

func TestExecStartWithoutUpgradeAndUpstreamRefusalsAreRelayed(t *testing.T) {
	h := newHarness(t)
	c := h.start(appA, nil)
	id := runningContainer(c)
	execID := createExec(c, id, "echo", "hello")
	raw := c.mustCall(http.MethodPost, "/v1.55/exec/"+execID+"/start", map[string]any{"Detach": false, "Tty": false}, 200)
	if got := readFrames(t, bytes.NewReader(raw)); got != "hello\n" {
		t.Fatalf("plain exec start = %q", got)
	}

	// An upgrade the daemon refuses is a plain response, not a splice.
	execID = createExec(c, id, "echo", "late")
	c.mustCall(http.MethodPost, "/v1.55/containers/"+id+"/stop", nil, 204)
	conn, br, resp := startExecHijacked(t, c.socket, execID)
	defer conn.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusConflict || !strings.Contains(errorMessage(t, body), "is not running") {
		t.Fatalf("refused upgrade = %d %s", resp.StatusCode, body)
	}
	_ = br
	raw = c.mustCall(http.MethodPost, "/v1.55/containers/"+id+"/exec", map[string]any{"Cmd": []string{"id"}}, http.StatusConflict)
	if !strings.Contains(errorMessage(t, raw), "is not running") {
		t.Fatalf("exec on stopped = %s", raw)
	}
}

func TestPrivilegedExecIsRefused(t *testing.T) {
	h := newHarness(t)
	c := h.start(appA, nil)
	id := runningContainer(c)
	raw := c.mustCall(http.MethodPost, "/v1.55/containers/"+id+"/exec", map[string]any{"Privileged": true, "Cmd": []string{"sh"}}, http.StatusForbidden)
	if !strings.Contains(errorMessage(t, raw), "privileged exec") {
		t.Fatalf("message %s", raw)
	}
	c.mustCall(http.MethodPost, "/v1.55/containers/"+id+"/exec", "{", http.StatusBadRequest)
}

func TestExecOwnershipFallsBackToTheDaemonAndRefusesForeignExecs(t *testing.T) {
	h := newHarness(t)
	c := h.start(appA, nil)
	id := runningContainer(c)
	execID := createExec(c, id, "echo", "x")

	// A restarted agent has no memory of the exec: it asks the daemon.
	if err := h.p.Stop(appA); err != nil {
		t.Fatal(err)
	}
	// Stop removed the containers; recreate a container + exec as the
	// previous endpoint would have, then restart.
	ctr := h.docker.addContainer("sandbox-old", map[string]string{proto.SandboxLabel: appA}, true)
	execID = h.docker.addExec(ctr.ID, "echo", "again")
	c = h.start(appA, nil)
	before := len(h.docker.callLog())
	c.mustCall(http.MethodGet, "/v1.55/exec/"+execID+"/json", nil, 200)
	if !h.docker.called("GET /exec/" + execID + "/json") {
		t.Fatalf("no fallback lookup: %v", h.docker.callLog()[before:])
	}
	// Remembered now: the next call goes straight through.
	before = len(h.docker.callLog())
	c.mustCall(http.MethodGet, "/v1.55/exec/"+execID+"/json", nil, 200)
	if got := h.docker.callLog()[before:]; len(got) != 1 {
		t.Fatalf("remembered exec looked up again: %v", got)
	}

	foreign := h.docker.addContainer("sandbox-b", map[string]string{proto.SandboxLabel: appB}, true)
	foreignExec := h.docker.addExec(foreign.ID, "upper")
	plainExec := h.docker.addExec(h.docker.addContainer("gwapp-"+appA, nil, true).ID, "upper")
	for _, e := range []string{foreignExec, plainExec, "deadbeef", ".."} {
		for _, call := range []struct{ method, action string }{{http.MethodGet, "json"}, {http.MethodPost, "start"}, {http.MethodPost, "resize"}} {
			status, raw := c.call(call.method, "/v1.55/exec/"+e+"/"+call.action, nil)
			if status != http.StatusNotFound || errorMessage(t, raw) != "No such exec instance: "+e {
				t.Fatalf("%s exec %s/%s = %d %s", call.method, e, call.action, status, raw)
			}
		}
	}
	if h.docker.called("POST /v1.55/exec/" + foreignExec + "/start") {
		t.Fatalf("a foreign exec was started")
	}
	// An exec whose container is gone reads as missing too.
	orphan := h.docker.addExec("0000", "echo")
	c.mustCall(http.MethodGet, "/v1.55/exec/"+orphan+"/json", nil, 404)
}

func TestExecMapIsBoundedAndForgetsRemovedContainers(t *testing.T) {
	ep := newEndpoint(appA, DefaultLimits, newUpstream(""), nil, nil)
	for i := 0; i < maxExecs; i++ {
		ep.rememberExec(itoa(i), "c1")
	}
	ep.rememberExec("last", "c2")
	if len(ep.execs) != 1 {
		t.Fatalf("map not reset at the bound: %d", len(ep.execs))
	}
	ep.rememberExec("other", "c1")
	ep.forgetContainer("c2")
	if _, ok := ep.execOwner("last"); ok {
		t.Fatalf("exec of a removed container kept")
	}
	if _, ok := ep.execOwner("other"); !ok {
		t.Fatalf("unrelated exec dropped")
	}
}

func TestStopDropsLiveExecStreams(t *testing.T) {
	h := newHarness(t)
	c := h.start(appA, nil)
	id := runningContainer(c)
	execID := createExec(c, id, "upper")
	conn, br, resp := startExecHijacked(t, c.socket, execID)
	defer conn.Close()
	if resp.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("upgrade = %d", resp.StatusCode)
	}
	done := make(chan error, 1)
	go func() { done <- h.p.Stop(appA) }()
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := br.ReadByte(); err == nil {
		t.Fatalf("stream still open after Stop")
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("Stop waited on a live exec stream")
	}
}
