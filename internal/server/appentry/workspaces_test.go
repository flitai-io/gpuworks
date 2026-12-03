package appentry

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"gpuworks.ai/gpuworks/internal/server/apps"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

const (
	testWorkspace = "ws-0123456789ab"
	testHostPort  = 42001
)

// fakeWorkspaces answers as apps.Service does for workspace ports.
type fakeWorkspaces struct {
	mu      sync.Mutex
	entry   map[string]int // port name -> entry port
	err     error
	touches []string
}

func (f *fakeWorkspaces) WorkspaceEntryFor(scope, id, name string) (apps.EntryTarget, int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return apps.EntryTarget{}, 0, f.err
	}
	if scope != "" && scope != testInst {
		return apps.EntryTarget{}, 0, messages.NewProductError(messages.ErrorWorkspaceNotFound, "no workspace", nil)
	}
	return workspaceTarget(), f.entry[name], nil
}

func (f *fakeWorkspaces) WorkspaceTunnelTarget(scope, id, name string) (string, int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return "", 0, f.err
	}
	if id != testWorkspace || name != "ssh" {
		return "", 0, messages.NewProductError(messages.ErrorWorkspacePortNotFound, "no port", nil)
	}
	return testNode, testHostPort, nil
}

func (f *fakeWorkspaces) TouchWorkspace(id, kind string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.touches = append(f.touches, id+":"+kind)
}

func (f *fakeWorkspaces) touched(kind string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, t := range f.touches {
		if t == testWorkspace+":"+kind {
			return true
		}
	}
	return false
}

type fakeAccounts struct {
	mu    sync.Mutex
	users map[uint]User
}

func (f *fakeAccounts) AccountUser(id uint) (User, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	u, ok := f.users[id]
	return u, ok
}

func workspaceTarget() apps.EntryTarget {
	return apps.EntryTarget{ID: testWorkspace, Name: testName, NodeUUID: testNode, WebPort: testHostPort, Generation: 1,
		Mode: apps.EntryPort, Running: true, Workspace: true, Owner: testInst, PortName: "web"}
}

// workspaceHarness is a harness whose entry port serves a workspace's http
// port.
func workspaceHarness(t *testing.T, upstream http.Handler) (*harness, *fakeWorkspaces, *fakeAccounts) {
	h := newHarness(t, upstream)
	ws := &fakeWorkspaces{entry: map[string]int{"web": h.port}}
	accounts := &fakeAccounts{users: map[uint]User{testAdmin.ID: testAdmin}}
	h.svc.workspaces, h.svc.accounts = ws, accounts
	h.instances.setPort(h.port, workspaceTarget())
	return h, ws, accounts
}

func ticketOfURL(t *testing.T, raw string) string {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u.Query().Get(TicketParam)
}

// An app opens a workspace's http port for the account it serves: the
// ticket is bound to the account alone, its cookie is good while the
// account is an administrator, the request reaches the port's host port
// and is recorded as a use. It carries no identity header: the workspace's
// content is untrusted and could replay one to the owning app as the
// administrator; a client's own header is stripped as well.
func TestPlatformTicketOpensAWorkspacePortForTheAccount(t *testing.T) {
	var gotIdentity []string
	var gotCookie string
	h, ws, accounts := workspaceHarness(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotIdentity = r.Header.Values(IdentityHeader)
		gotCookie = r.Header.Get("Cookie")
		_, _ = io.WriteString(w, "jupyter:"+r.URL.Path)
	}))
	open, err := h.svc.PlatformWorkspaceTicket(context.Background(), testInst, testWorkspace, "web", testConsole, testAdmin.ID)
	if err != nil || open.EntryPort != h.port || !strings.HasPrefix(open.URL, "http://console.example:") {
		t.Fatalf("open = %+v %v", open, err)
	}
	resp := h.get("/?" + TicketParam + "=" + url.QueryEscape(ticketOfURL(t, open.URL)))
	resp.Body.Close()
	var cookie *http.Cookie
	for _, c := range resp.Cookies() {
		if c.Name == cookieName(testWorkspace) {
			cookie = c
		}
	}
	if resp.StatusCode != http.StatusFound || cookie == nil {
		t.Fatalf("redeem = %d %v", resp.StatusCode, resp.Cookies())
	}
	forged := http.Header{IdentityHeader: {"forged.value"}}
	if got := body(t, getWith(t, h.base()+"/lab", forged, cookie, &http.Cookie{Name: "_xsrf", Value: "x"})); got != "jupyter:/lab" {
		t.Fatalf("page = %q", got)
	}
	if len(gotIdentity) != 0 {
		t.Fatalf("a workspace received an identity header: %q", gotIdentity)
	}
	if gotCookie != "_xsrf=x" {
		t.Fatalf("cookies reaching the workspace = %q, want only its own", gotCookie)
	}
	if calls := h.tunnel.calls(); len(calls) == 0 || !strings.HasSuffix(calls[len(calls)-1], "127.0.0.1:42001") {
		t.Fatalf("tunnel = %v", calls)
	}
	if !ws.touched(apps.ActivityHTTP) {
		t.Fatal("the use was not recorded")
	}
	// Demoted: the cookie stops working once the cached answer expires.
	accounts.mu.Lock()
	accounts.users[testAdmin.ID] = User{ID: testAdmin.ID, Username: "alice", Role: "user"}
	accounts.mu.Unlock()
	h.clock.advance(SessionCacheTTL + time.Second)
	if resp := h.get("/lab", cookie); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("a demoted account still opens the port: %d", resp.StatusCode)
	}
	// A console ticket still needs its session.
	if _, err := h.svc.IssueTicket(TicketRequest{InstanceID: testWorkspace, EntryPort: h.port, ConsoleOrigin: testConsole, UserID: 7}); err == nil {
		t.Fatal("a ticket without a session or AccountOnly was issued")
	}
}

// Without entry ports a ticket says the pool is not configured.
func TestWorkspaceTicketWithoutAPool(t *testing.T) {
	h, ws, _ := workspaceHarness(t, nil)
	empty := h.newService(nil)
	empty.workspaces = ws
	_, err := empty.WorkspaceTicket(context.Background(), testWorkspace, "web", testConsole, testSession, testAdmin.ID)
	var p *messages.ProductError
	if !errors.As(err, &p) || p.Code() != messages.ErrorAppEntryNotConfigured {
		t.Fatalf("no pool: %v", err)
	}
	none := h.newService([]int{h.port})
	if _, err := none.WorkspaceTicket(context.Background(), testWorkspace, "web", testConsole, testSession, testAdmin.ID); !errors.As(err, &p) ||
		p.Code() != messages.ErrorWorkspaceNotFound {
		t.Fatalf("no workspaces: %v", err)
	}
}

// A WebSocket (Jupyter's kernels, code-server) passes through a
// workspace's entry port.
func TestWorkspaceEntryCarriesWebSockets(t *testing.T) {
	h, _, _ := workspaceHarness(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		defer c.CloseNow()
		typ, msg, err := c.Read(r.Context())
		if err != nil {
			return
		}
		_ = c.Write(r.Context(), typ, append([]byte("echo:"), msg...))
	}))
	open, err := h.svc.WorkspaceTicket(context.Background(), testWorkspace, "web", testConsole, testSession, testAdmin.ID)
	if err != nil {
		t.Fatal(err)
	}
	resp := h.get("/?" + TicketParam + "=" + url.QueryEscape(ticketOfURL(t, open.URL)))
	resp.Body.Close()
	var cookie *http.Cookie
	for _, c := range resp.Cookies() {
		if c.Name == cookieName(testWorkspace) {
			cookie = c
		}
	}
	if cookie == nil {
		t.Fatal("no cookie")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, "ws://127.0.0.1:"+strconv.Itoa(h.port)+"/api/kernels/1/channels",
		&websocket.DialOptions{HTTPHeader: http.Header{"Cookie": {cookie.Name + "=" + cookie.Value}}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	if err := c.Write(ctx, websocket.MessageText, []byte("hi")); err != nil {
		t.Fatal(err)
	}
	_, msg, err := c.Read(ctx)
	if err != nil || string(msg) != "echo:hi" {
		t.Fatalf("echo = %q %v", msg, err)
	}
}

// tcpEcho is a TCP echo server; it returns its address.
func tcpEcho(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); _, _ = io.Copy(c, c) }()
		}
	}()
	return ln.Addr().String()
}

// tunnelServer serves ServeWorkspaceTunnel the way the API route does.
func tunnelServer(t *testing.T, h *harness) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
		if err := h.svc.ServeWorkspaceTunnel(w, r, "", parts[0], parts[1], "user:alice"); err != nil {
			var p *messages.ProductError
			status := http.StatusBadGateway
			if errors.As(err, &p) {
				status = messages.WorkspaceHTTPStatus[p.Code()]
			}
			http.Error(w, err.Error(), status)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func dialTunnel(t *testing.T, srv *httptest.Server, path string) (net.Conn, *http.Response, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	c, resp, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+path, nil)
	if err != nil {
		return nil, resp, err
	}
	return websocket.NetConn(context.Background(), c, websocket.MessageBinary), resp, nil
}

// A tcp port's bytes go both ways through the tunnel, to the port's host
// port on the node; a workspace carries at most TunnelsPerWorkspace
// connections; an unknown port is refused before the upgrade; every
// connection ends in an audit line and records a use.
func TestWorkspaceTunnelCarriesBytesWithinItsCap(t *testing.T) {
	h, ws, _ := workspaceHarness(t, nil)
	h.tunnel.upstream = tcpEcho(t)
	srv := tunnelServer(t, h)
	conn, _, err := dialTunnel(t, srv, "/"+testWorkspace+"/ssh")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Write([]byte("SSH-2.0-test\r\n")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 64)
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	n, err := io.ReadAtLeast(conn, buf, len("SSH-2.0-test\r\n"))
	if err != nil || string(buf[:n]) != "SSH-2.0-test\r\n" {
		t.Fatalf("echo = %q %v", buf[:n], err)
	}
	if calls := h.tunnel.calls(); !strings.HasSuffix(calls[len(calls)-1], "127.0.0.1:42001") {
		t.Fatalf("tunnel = %v", calls)
	}
	if !ws.touched(apps.ActivityTunnel) {
		t.Fatal("the tunnel's use was not recorded")
	}
	if _, resp, err := dialTunnel(t, srv, "/"+testWorkspace+"/web"); err == nil || resp == nil || resp.StatusCode != http.StatusNotFound {
		t.Fatalf("an unknown port: %v %v", resp, err)
	}
	conns := []net.Conn{conn}
	for i := 1; i < TunnelsPerWorkspace; i++ {
		c, _, err := dialTunnel(t, srv, "/"+testWorkspace+"/ssh")
		if err != nil {
			t.Fatalf("tunnel %d: %v", i, err)
		}
		conns = append(conns, c)
	}
	if _, resp, err := dialTunnel(t, srv, "/"+testWorkspace+"/ssh"); err == nil || resp == nil || resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("past the cap: %v %v", resp, err)
	}
	for _, c := range conns {
		_ = c.Close()
	}
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(h.logs.String(), "workspace tunnel") && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if logs := h.logs.String(); !strings.Contains(logs, "workspace=ws-0123456789ab") || !strings.Contains(logs, "by=user:alice") {
		t.Fatalf("audit = %s", logs)
	}
}

// A tunnel that carries nothing either way for the idle timeout is closed.
func TestWorkspaceTunnelIdlesOut(t *testing.T) {
	old := tunnelIdle.Load()
	tunnelIdle.Store(int64(200 * time.Millisecond))
	t.Cleanup(func() { tunnelIdle.Store(old) })
	h, _, _ := workspaceHarness(t, nil)
	h.tunnel.upstream = tcpEcho(t)
	srv := tunnelServer(t, h)
	conn, _, err := dialTunnel(t, srv, "/"+testWorkspace+"/ssh")
	if err != nil {
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := conn.Read(make([]byte, 8)); err == nil {
		t.Fatal("an idle tunnel stayed open")
	}
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(h.logs.String(), "end=idle") && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if !strings.Contains(h.logs.String(), "end=idle") {
		t.Fatalf("audit = %s", h.logs.String())
	}
}
