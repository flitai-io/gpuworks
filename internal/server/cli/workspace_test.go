package cli

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// tunnelEchoServer answers the tunnel route as the server does: a bearer
// token is required, and the WebSocket echoes every binary message back.
func tunnelEchoServer(t *testing.T) (*httptest.Server, *[]string) {
	t.Helper()
	var mu sync.Mutex
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.Path)
		mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer gpuworks_admin_key" {
			http.Error(w, `{"code":"AUTHENTICATION_REQUIRED"}`, http.StatusUnauthorized)
			return
		}
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		conn := websocket.NetConn(r.Context(), c, websocket.MessageBinary)
		_, _ = io.Copy(conn, conn)
	}))
	t.Cleanup(srv.Close)
	return srv, &paths
}

// proxy joins stdin and stdout to the port: what goes in comes back
// through the server's tunnel, to the route of the workspace and port.
func TestWorkspaceProxyJoinsStdioToTheTunnel(t *testing.T) {
	srv, paths := tunnelEchoServer(t)
	stdinR, stdinW := io.Pipe()
	var stdout, stderr bytes.Buffer
	var outMu sync.Mutex
	out := writerFunc(func(p []byte) (int, error) { outMu.Lock(); defer outMu.Unlock(); return stdout.Write(p) })
	done := make(chan int, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		done <- workspaceCommand(ctx, []string{"proxy", "--server", srv.URL, "--token", "gpuworks_admin_key", "ws-0123456789ab", "ssh"}, stdinR, out, &stderr)
	}()
	_, _ = stdinW.Write([]byte("SSH-2.0-OpenSSH_9.6\r\n"))
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		outMu.Lock()
		got := stdout.String()
		outMu.Unlock()
		if got == "SSH-2.0-OpenSSH_9.6\r\n" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	outMu.Lock()
	got := stdout.String()
	outMu.Unlock()
	if got != "SSH-2.0-OpenSSH_9.6\r\n" {
		t.Fatalf("echo = %q (stderr %s)", got, stderr.String())
	}
	cancel()
	_ = stdinW.Close()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("proxy did not end")
	}
	if (*paths)[0] != "/api/v1/app-workspaces/ws-0123456789ab/tunnel/ssh" {
		t.Fatalf("path = %v", *paths)
	}
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

// A refused tunnel says why and exits 1; missing arguments, a token or a
// server address are usage errors (2).
func TestWorkspaceProxyRefusalsAndUsage(t *testing.T) {
	srv, _ := tunnelEchoServer(t)
	var stderr bytes.Buffer
	code := workspaceCommand(context.Background(), []string{"proxy", "--server", srv.URL, "--token", "wrong", "ws-0123456789ab", "ssh"},
		strings.NewReader(""), io.Discard, &stderr)
	if code != 1 || !strings.Contains(stderr.String(), "401") {
		t.Fatalf("refused: %d %s", code, stderr.String())
	}
	for _, args := range [][]string{
		{"proxy", "--server", srv.URL, "--token", "t", "ws-0123456789ab"},
		{"proxy", "--server", srv.URL, "ws-0123456789ab", "ssh"},
		{"proxy", "--server", "ftp://h", "--token", "t", "ws-0123456789ab", "ssh"},
		{"forward", "--server", srv.URL, "--token", "t", "ws-0123456789ab", "ssh", "notaport"},
		{"nope"},
		{},
	} {
		t.Setenv("GPUWORKS_TOKEN", "")
		if code := workspaceCommand(context.Background(), args, strings.NewReader(""), io.Discard, io.Discard); code != 2 {
			t.Fatalf("%v: %d", args, code)
		}
	}
	if u, err := tunnelURL("https://h:8800/", "ws-1", "ssh"); err != nil || u != "wss://h:8800/api/v1/app-workspaces/ws-1/tunnel/ssh" {
		t.Fatalf("url = %s %v", u, err)
	}
}

// forward listens on a local port and carries each connection.
func TestWorkspaceForwardCarriesConnections(t *testing.T) {
	srv, _ := tunnelEchoServer(t)
	t.Setenv("GPUWORKS_SERVER", srv.URL)
	t.Setenv("GPUWORKS_TOKEN", "gpuworks_admin_key")
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	target, _, code := workspaceFlags("forward", []string{"ws-0123456789ab", "ssh"}, io.Discard, new(string))
	if code >= 0 {
		t.Fatalf("flags: %d", code)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan int, 1)
	go func() { done <- serveForward(ctx, ln, target, io.Discard) }()
	for i := 0; i < 2; i++ {
		c, err := net.Dial("tcp", ln.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		_, _ = c.Write([]byte("ping"))
		buf := make([]byte, 4)
		_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
		if _, err := io.ReadFull(c, buf); err != nil || string(buf) != "ping" {
			t.Fatalf("connection %d: %q %v", i, buf, err)
		}
		_ = c.Close()
	}
	cancel()
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("forward ended %d", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("forward did not end")
	}
}
