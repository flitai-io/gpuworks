package sandboxapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
)

const (
	appA = "app-aaaaaaaaaaaa"
	appB = "app-bbbbbbbbbbbb"
)

type fakePuller struct {
	mu    sync.Mutex
	refs  []string
	lines []string
	err   error
}

func (p *fakePuller) Pull(_ context.Context, ref string, progress func(string)) error {
	p.mu.Lock()
	p.refs = append(p.refs, ref)
	lines, err := p.lines, p.err
	p.mu.Unlock()
	for _, l := range lines {
		progress(l)
	}
	return err
}

func (p *fakePuller) pulled() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.refs...)
}

type harness struct {
	t      *testing.T
	docker *fakeDocker
	puller *fakePuller
	state  string
	p      *provider
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	state, err := os.MkdirTemp("/tmp", "gwsbx-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(state) })
	h := &harness{t: t, docker: newFakeDocker(t), puller: &fakePuller{}, state: state}
	h.p = New(state, h.docker.socket, h.puller, slog.New(slog.NewTextHandler(io.Discard, nil))).(*provider)
	t.Cleanup(func() {
		for _, id := range []string{appA, appB} {
			_ = h.p.Stop(id)
		}
	})
	return h
}

// start starts an endpoint and returns a client speaking to its socket.
func (h *harness) start(id string, limits *proto.SandboxLimits) *client {
	h.t.Helper()
	dir, err := h.p.Start(id, limits)
	if err != nil {
		h.t.Fatalf("start %s: %v", id, err)
	}
	if want := filepath.Join(h.state, "sandbox", id); dir != want {
		h.t.Fatalf("dir = %q, want %q", dir, want)
	}
	return newClient(h.t, filepath.Join(dir, SocketName))
}

type client struct {
	t      *testing.T
	socket string
	http   *http.Client
}

func newClient(t *testing.T, socket string) *client {
	return &client{t: t, socket: socket, http: &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", socket)
		},
	}, Timeout: 10 * time.Second}}
}

// call sends a request and returns the status, decoded JSON (when the answer
// is JSON) and raw body.
func (c *client) call(method, path string, body any) (int, []byte) {
	c.t.Helper()
	var rd io.Reader
	switch b := body.(type) {
	case nil:
	case []byte:
		rd = bytes.NewReader(b)
	case string:
		rd = bytes.NewReader([]byte(b))
	default:
		raw, err := json.Marshal(b)
		if err != nil {
			c.t.Fatal(err)
		}
		rd = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, "http://docker"+path, rd)
	if err != nil {
		c.t.Fatal(err)
	}
	if rd != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		c.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, raw
}

func (c *client) mustCall(method, path string, body any, want int) []byte {
	c.t.Helper()
	status, raw := c.call(method, path, body)
	if status != want {
		c.t.Fatalf("%s %s = %d %s, want %d", method, path, status, raw, want)
	}
	return raw
}

// create creates a container through the endpoint and returns its ID.
func (c *client) create(name string, body map[string]any) string {
	c.t.Helper()
	if body == nil {
		body = map[string]any{"Image": "python:3.11-slim"}
	}
	path := "/v1.55/containers/create"
	if name != "" {
		path += "?name=" + name
	}
	raw := c.mustCall(http.MethodPost, path, body, http.StatusCreated)
	var out struct{ Id string }
	if err := json.Unmarshal(raw, &out); err != nil || out.Id == "" {
		c.t.Fatalf("create answer %s: %v", raw, err)
	}
	return out.Id
}

func errorMessage(t *testing.T, raw []byte) string {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("not Docker's error shape: %s", raw)
	}
	if len(m) != 1 {
		t.Fatalf("Docker's error shape has only message: %s", raw)
	}
	msg, ok := m["message"].(string)
	if !ok || msg == "" {
		t.Fatalf("no message in %s", raw)
	}
	return msg
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

var errPull = errors.New("manifest unknown")
