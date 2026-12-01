package appentry

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"sync"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/apps"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// fakeInstances answers as apps.Service does: lookups by entry port and by
// name, and the entry port of an instance in entry mode port.
type fakeInstances struct {
	mu     sync.Mutex
	byPort map[int]apps.EntryTarget
	byName map[string]apps.EntryTarget
	// portOf is EntryPortFor's answer per instance ID; portErr fails it.
	portOf  map[string]int
	portErr error
}

func (f *fakeInstances) EntryByPort(port int) (apps.EntryTarget, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	inst, ok := f.byPort[port]
	return inst, ok
}

func (f *fakeInstances) EntryByName(name string) (apps.EntryTarget, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	inst, ok := f.byName[name]
	return inst, ok
}

func (f *fakeInstances) EntryPortFor(id string) (apps.EntryTarget, int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.portErr != nil {
		return apps.EntryTarget{}, 0, f.portErr
	}
	port, ok := f.portOf[id]
	if !ok {
		return apps.EntryTarget{}, 0, messages.NewProductError(messages.ErrorAppInstanceNotFound, "no app instance "+id, map[string]any{"id": id})
	}
	return f.byPort[port], port, nil
}

func (f *fakeInstances) setPort(port int, inst apps.EntryTarget) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.byPort[port] = inst
	f.portOf[inst.ID] = port
}

func (f *fakeInstances) setName(inst apps.EntryTarget) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.byName[inst.Name] = inst
}

// fakeSessions is the management sessions: each hash signed in as a user,
// or gone.
type fakeSessions struct {
	mu    sync.Mutex
	users map[string]User
	calls int
}

func (f *fakeSessions) SessionUser(hash string) (User, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	u, ok := f.users[hash]
	return u, ok
}

func (f *fakeSessions) set(hash string, u *User) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if u == nil {
		delete(f.users, hash)
		return
	}
	f.users[hash] = *u
}

func (f *fakeSessions) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

// fakeTunnel dials the upstream test server the way hub.OpenTunnel reaches a
// node's loopback port, recording what was asked; err makes it fail like a
// node that is offline or whose data lane is detached.
type fakeTunnel struct {
	mu       sync.Mutex
	upstream string
	err      error
	opened   []string
}

func (f *fakeTunnel) OpenTunnel(ctx context.Context, nodeUUID, dst string) (net.Conn, error) {
	f.mu.Lock()
	f.opened = append(f.opened, nodeUUID+"→"+dst)
	err, upstream := f.err, f.upstream
	f.mu.Unlock()
	if err != nil {
		return nil, err
	}
	var d net.Dialer
	return d.DialContext(ctx, "tcp", upstream)
}

func (f *fakeTunnel) fail(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.err = err
}

func (f *fakeTunnel) calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.opened...)
}

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

const (
	testConsole = "http://console.example:8800"
	testSession = "session-hash-1"
	testInst    = "app-0123456789ab"
	testName    = "chat"
	testNode    = "node-uuid-1"
	testWebPort = 41001
	testMaster  = "entry-test-master-secret"
)

var testAdmin = User{ID: 7, Username: "alice", Role: "admin"}

type harness struct {
	t         *testing.T
	svc       *Service
	instances *fakeInstances
	sessions  *fakeSessions
	tunnel    *fakeTunnel
	clock     *fakeClock
	logs      *syncBuffer
	entry     *httptest.Server
	port      int
	upstream  *httptest.Server
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

func portInstance(generation int64, running bool) apps.EntryTarget {
	return apps.EntryTarget{ID: testInst, Name: testName, NodeUUID: testNode, WebPort: testWebPort,
		Generation: generation, Mode: apps.EntryPort, Running: running}
}

// newHarness starts an upstream app and an entry whose port is assigned to a
// running instance on a node reached through the fake tunnel.
func newHarness(t *testing.T, upstream http.Handler) *harness {
	t.Helper()
	h := &harness{
		t:         t,
		instances: &fakeInstances{byPort: map[int]apps.EntryTarget{}, byName: map[string]apps.EntryTarget{}, portOf: map[string]int{}},
		sessions:  &fakeSessions{users: map[string]User{testSession: testAdmin}},
		tunnel:    &fakeTunnel{},
		clock:     &fakeClock{t: time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)},
		logs:      &syncBuffer{},
	}
	if upstream == nil {
		upstream = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("app:" + r.URL.Path)) })
	}
	h.upstream = httptest.NewServer(upstream)
	t.Cleanup(h.upstream.Close)
	h.tunnel.upstream = h.upstream.Listener.Addr().String()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	h.port = ln.Addr().(*net.TCPAddr).Port
	h.svc = h.newService([]int{h.port, h.port + 1})
	h.instances.setPort(h.port, portInstance(1, true))
	h.entry = httptest.NewUnstartedServer(h.svc.Handler())
	_ = h.entry.Listener.Close()
	h.entry.Listener = ln
	h.entry.Start()
	t.Cleanup(h.entry.Close)
	return h
}

func (h *harness) newService(ports []int) *Service {
	h.t.Helper()
	svc, err := New(Options{
		Instances: h.instances, Tunneler: h.tunnel, Sessions: h.sessions,
		Ports: ports, Key: bytes.Repeat([]byte("k"), 32), Identity: NewIdentityKeys(testMaster),
		CookieTTL: 7 * 24 * time.Hour, SessionCookie: "gpuworks_session",
		Log: slog.New(slog.NewTextHandler(h.logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
		Now: h.clock.now,
	})
	if err != nil {
		h.t.Fatal(err)
	}
	return svc
}

func (h *harness) base() string { return "http://127.0.0.1:" + strconv.Itoa(h.port) }

func (h *harness) ticket() string {
	h.t.Helper()
	raw, err := h.svc.IssueTicket(TicketRequest{InstanceID: testInst, EntryPort: h.port, ConsoleOrigin: testConsole, SessionHash: testSession, UserID: testAdmin.ID})
	if err != nil {
		h.t.Fatal(err)
	}
	u, err := url.Parse(raw)
	if err != nil {
		h.t.Fatal(err)
	}
	return u.Query().Get(TicketParam)
}

// client does not follow redirects, so each hop can be checked.
func client() *http.Client {
	return &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func (h *harness) get(path string, cookies ...*http.Cookie) *http.Response {
	h.t.Helper()
	return getWith(h.t, h.base()+path, nil, cookies...)
}

func getWith(t *testing.T, rawURL string, header http.Header, cookies ...*http.Cookie) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, rawURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range header {
		req.Header[k] = v
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	resp, err := client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

// login redeems a fresh ticket and returns the entry cookie.
func (h *harness) login() *http.Cookie {
	h.t.Helper()
	resp := h.get("/?" + TicketParam + "=" + url.QueryEscape(h.ticket()))
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		h.t.Fatalf("redeem status %d", resp.StatusCode)
	}
	for _, c := range resp.Cookies() {
		if c.Name == cookieName(testInst) {
			return c
		}
	}
	h.t.Fatal("no entry cookie")
	return nil
}

func body(t *testing.T, resp *http.Response) string {
	t.Helper()
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return string(raw)
}

var errTunnel = errors.New("node is offline")

// isPlatform is the platform cookie test of an entry whose session cookie
// is renamed "console_sid".
func isPlatform(name string) bool {
	return (&Service{sessionCookie: "console_sid"}).isPlatformCookie(name)
}
