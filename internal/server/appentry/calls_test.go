package appentry

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/appspec"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/apps"
	"gpuworks.ai/gpuworks/internal/server/tunnelerr"
)

// fakeParties answers call lookups as apps.Service does.
type fakeParties struct {
	mu     sync.Mutex
	byName map[string]apps.CallParty
	byID   map[string]apps.CallParty
	dir    []dto.AppDirectoryEntry
	dirErr error
}

func (f *fakeParties) CallPartyByName(name string) (apps.CallParty, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p, ok := f.byName[name]
	return p, ok
}

func (f *fakeParties) CallPartyByID(id string) (apps.CallParty, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p, ok := f.byID[id]
	return p, ok
}

func (f *fakeParties) RunParty(runID, nodeUUID string) (apps.CallParty, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p, ok := f.byID[runID]
	return p, ok && p.RunID == runID && p.NodeUUID == nodeUUID
}

func (f *fakeParties) Directory(context.Context) ([]dto.AppDirectoryEntry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.dir, f.dirErr
}

func (f *fakeParties) put(p apps.CallParty) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.byName[p.Name], f.byID[p.ID] = p, p
}

const (
	callerID   = "app-caller000001"
	callerNode = "node-uuid-2"
	targetID   = "app-target000001"
)

func callerParty(calls bool) apps.CallParty {
	return apps.CallParty{
		EntryTarget: apps.EntryTarget{ID: callerID, Name: "pipeline", NodeUUID: callerNode, Generation: 3, Mode: apps.EntryNone, Running: true},
		App:         "flows", State: "running", Calls: calls,
	}
}

func targetParty(mode string, running bool) apps.CallParty {
	return apps.CallParty{
		EntryTarget: apps.EntryTarget{ID: targetID, Name: "burn", NodeUUID: testNode, WebPort: testWebPort, Generation: 1, Mode: mode, Running: running},
		App:         "acceptance", State: "running",
		APIs: []appspec.API{
			{Name: "runs", Path: "/api/runs", Methods: []string{"GET"}},
			{Name: "hooks", Path: "/hooks"},
		},
	}
}

// callRig is an entry whose calls reach a fake upstream app through the
// fake tunnel; app is the node-local endpoint as one instance's stream
// reaches it, admin the /api/v1/apps route for one user.
type callRig struct {
	*harness
	parties *fakeParties
	keys    CallKeys
	app     *httptest.Server
	user    User
	admin   *httptest.Server
	from    apps.CallFrom
}

func newCallRig(t *testing.T, upstream http.Handler) *callRig {
	t.Helper()
	h := &harness{
		t:         t,
		instances: &fakeInstances{byPort: map[int]apps.EntryTarget{}, byName: map[string]apps.EntryTarget{}, portOf: map[string]int{}},
		sessions:  &fakeSessions{users: map[string]User{}},
		tunnel:    &fakeTunnel{},
		clock:     &fakeClock{t: time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)},
		logs:      &syncBuffer{},
	}
	h.upstream = httptest.NewServer(upstream)
	t.Cleanup(h.upstream.Close)
	h.tunnel.upstream = h.upstream.Listener.Addr().String()
	c := &callRig{harness: h, parties: &fakeParties{byName: map[string]apps.CallParty{}, byID: map[string]apps.CallParty{}},
		keys: NewCallKeys(testMaster), user: testAdmin, from: apps.CallFrom{InstanceID: callerID, NodeUUID: callerNode}}
	svc, err := New(Options{
		Instances: h.instances, Tunneler: h.tunnel, Sessions: h.sessions,
		Key: bytes.Repeat([]byte("k"), 32), Identity: NewIdentityKeys(testMaster), CookieTTL: time.Hour,
		Calls: c.parties, CallKeys: c.keys,
		Log: slog.New(slog.NewTextHandler(h.logs, &slog.HandlerOptions{Level: slog.LevelDebug})), Now: h.clock.now,
	})
	if err != nil {
		t.Fatal(err)
	}
	h.svc = svc
	c.parties.put(callerParty(true))
	c.parties.put(targetParty(apps.EntryPort, true))
	c.app = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { svc.ServeCall(w, r, c.from) }))
	t.Cleanup(c.app.Close)
	c.admin = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		svc.ServeAdminCall(w, r, c.user, strings.TrimPrefix(r.URL.EscapedPath(), "/api/v1/apps"))
	}))
	t.Cleanup(c.admin.Close)
	return c
}

func (c *callRig) token() string { return c.keys.Token(callerID, 3) }

// call sends method path (below /apps) to the node-local endpoint with the
// caller's token and extra headers; it returns the status, the error code
// and the response.
func (c *callRig) call(method, path string, body io.Reader, header map[string]string) (int, string, *http.Response) {
	c.t.Helper()
	req, err := http.NewRequest(method, c.app.URL+"/apps"+path, body)
	if err != nil {
		c.t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+c.token())
	for k, v := range header {
		req.Header.Set(k, v)
	}
	return send(c.t, req)
}

func send(t *testing.T, req *http.Request) (int, string, *http.Response) {
	t.Helper()
	resp, err := client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	resp.Body = io.NopCloser(bytes.NewReader(raw))
	var e struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(raw, &e)
	return resp.StatusCode, e.Code, resp
}

// seen is one request as the upstream app saw it.
type seen struct {
	method, path, rawPath, query, auth, cookie, identity, depth, body string
}

func recorder() (http.Handler, func() []seen) {
	var mu sync.Mutex
	var got []seen
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		got = append(got, seen{r.Method, r.URL.Path, r.URL.RawPath, r.URL.RawQuery, r.Header.Get("Authorization"), r.Header.Get("Cookie"),
			r.Header.Get(IdentityHeader), r.Header.Get(CallDepthHeader), string(b)})
		mu.Unlock()
		http.SetCookie(w, &http.Cookie{Name: "app", Value: "1"})
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
	return h, func() []seen {
		mu.Lock()
		defer mu.Unlock()
		return append([]seen(nil), got...)
	}
}

// A call reaches the target's declared API with its path and query, none of
// the caller's credentials, and an identity the target verifies with its own
// secret that names the calling app.
func TestCallReachesTheDeclaredAPI(t *testing.T) {
	up, got := recorder()
	c := newCallRig(t, up)
	status, _, resp := c.call(http.MethodGet, "/burn/api/runs/42?full=1&x=%2F", nil, map[string]string{
		"Cookie": "gpuworks_session=s; app=1", "x-gpuworks-identity": "forged", CallDepthHeader: "1",
	})
	if status != http.StatusOK || resp.Header.Get("Set-Cookie") != "" {
		t.Fatalf("status %d, set-cookie %q", status, resp.Header.Get("Set-Cookie"))
	}
	if b, _ := io.ReadAll(resp.Body); string(b) != `{"ok":true}` {
		t.Fatalf("body %s", b)
	}
	s := got()
	if len(s) != 1 || s[0].path != "/api/runs/42" || s[0].query != "full=1&x=%2F" || s[0].auth != "" || s[0].cookie != "" || s[0].depth != "2" {
		t.Fatalf("upstream saw %+v", s)
	}
	if calls := c.tunnel.calls(); len(calls) != 1 || calls[0] != fmt.Sprintf("%s→127.0.0.1:%d", testNode, testWebPort) {
		t.Fatalf("tunnel %v", calls)
	}
	id, err := VerifyIdentity(s[0].identity, NewIdentityKeys(testMaster).Secret(targetID), c.clock.now())
	want := Identity{Subject: SubjectApp, App: "flows", From: "pipeline", Instance: "burn",
		IssuedAt: c.clock.now().Unix(), Expires: c.clock.now().Add(IdentityTTL).Unix()}
	if err != nil || id != want {
		t.Fatalf("identity %+v %v", id, err)
	}
	// A verifier that predates sub sees no account and no role in it.
	payload, _, _ := strings.Cut(s[0].identity, ".")
	raw, _ := base64.RawURLEncoding.DecodeString(payload)
	var old struct {
		UserID   uint   `json:"uid"`
		Username string `json:"usr"`
		Role     string `json:"role"`
	}
	if err := json.Unmarshal(raw, &old); err != nil || old.UserID != 0 || old.Username != "" || old.Role != "" {
		t.Fatalf("an old verifier reads %+v %v from %s", old, err, raw)
	}
	if strings.Contains(string(raw), `"uid"`) || strings.Contains(string(raw), `"role"`) {
		t.Fatalf("payload %s carries account keys", raw)
	}
	// The caller's other headers pass; a body is passed untouched.
	if status, _, _ := c.call(http.MethodPost, "/burn/hooks/a%20b", strings.NewReader("raw body"), map[string]string{"Content-Type": "text/plain"}); status != http.StatusOK {
		t.Fatalf("post: %d", status)
	}
	if s := got(); s[1].method != http.MethodPost || s[1].path != "/hooks/a b" || s[1].rawPath != "" && s[1].rawPath != "/hooks/a%20b" || s[1].body != "raw body" || s[1].depth != "1" {
		t.Fatalf("post seen %+v", s[1])
	}
	// The log line names caller, target and API, never the token or query.
	logs := c.logs.String()
	if !strings.Contains(logs, `msg="app call" caller=app:pipeline target=burn api=runs method=GET status=200`) ||
		strings.Contains(logs, c.token()) || strings.Contains(logs, "full=1") {
		t.Fatalf("logs:\n%s", logs)
	}
}

// A target in entry mode path serves below /app/<name>; the call's path is
// put below it.
func TestCallBelowTheTargetsBasePath(t *testing.T) {
	up, got := recorder()
	c := newCallRig(t, up)
	c.parties.put(targetParty(apps.EntryPath, true))
	if status, _, _ := c.call(http.MethodGet, "/burn/api/runs", nil, nil); status != http.StatusOK {
		t.Fatalf("status %d", status)
	}
	if s := got(); len(s) != 1 || s[0].path != "/app/burn/api/runs" {
		t.Fatalf("seen %+v", s)
	}
}

func TestCallAuthentication(t *testing.T) {
	up, got := recorder()
	c := newCallRig(t, up)
	gatewayKeyLike := "gw-0123456789abcdef"
	for _, tc := range []struct {
		name, auth string
		from       apps.CallFrom
	}{
		{"no token", "", c.from},
		{"another scheme", "Basic " + c.token(), c.from},
		{"a gateway key", "Bearer " + gatewayKeyLike, c.from},
		{"an old generation's token", "Bearer " + c.keys.Token(callerID, 2), c.from},
		{"another instance's token", "Bearer " + c.keys.Token(targetID, 1), c.from},
		{"from another node", "Bearer " + c.token(), apps.CallFrom{InstanceID: callerID, NodeUUID: testNode}},
		{"an unknown instance", "Bearer " + c.keys.Token("app-000000000000", 1), apps.CallFrom{InstanceID: "app-000000000000", NodeUUID: callerNode}},
	} {
		c.from = tc.from
		req, _ := http.NewRequest(http.MethodGet, c.app.URL+"/apps/burn/api/runs", nil)
		if tc.auth != "" {
			req.Header.Set("Authorization", tc.auth)
		}
		if status, code, _ := send(t, req); status != http.StatusUnauthorized || code != "APP_CALL_TOKEN_INVALID" {
			t.Errorf("%s: %d %s", tc.name, status, code)
		}
	}
	c.from = apps.CallFrom{InstanceID: callerID, NodeUUID: callerNode}
	c.parties.put(callerParty(false))
	if status, code, _ := c.call(http.MethodGet, "/burn/api/runs", nil, nil); status != http.StatusForbidden || code != "APP_CALL_NOT_PERMITTED" {
		t.Fatalf("without calls: %d %s", status, code)
	}
	// Declared but not granted: refused as a missing grant.
	revoked := callerParty(false)
	revoked.Ungranted = []string{appspec.CapCalls}
	c.parties.put(revoked)
	if status, code, _ := c.call(http.MethodGet, "/burn/api/runs", nil, nil); status != http.StatusForbidden || code != "APP_GRANT_MISSING" {
		t.Fatalf("calls not granted: %d %s", status, code)
	}
	if len(got()) != 0 {
		t.Fatal("a refused call reached the app")
	}
	// An entry without call lookups refuses every call.
	empty := &Service{log: slog.New(slog.DiscardHandler)}
	rec := httptest.NewRecorder()
	empty.ServeCall(rec, httptest.NewRequest(http.MethodGet, "/apps/", nil), c.from)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("no calls: %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	empty.ServeAdminCall(rec, httptest.NewRequest(http.MethodGet, "/api/v1/apps/", nil), testAdmin, "/")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("no calls (admin): %d", rec.Code)
	}
	if (CallKeys{}).Token(callerID, 1) != "" {
		t.Fatal("keys without a root gave a token")
	}
}

func TestCallKeyDerivation(t *testing.T) {
	keys := NewCallKeys("master-1")
	a := keys.Token("app-0123456789ab", 1)
	if !strings.HasPrefix(a, CallTokenPrefix) {
		t.Fatalf("token = %s", a)
	}
	if len(a) != len(CallTokenPrefix)+64 || a != NewCallKeys("master-1").Token("app-0123456789ab", 1) {
		t.Fatal("derivation is not stable")
	}
	for _, other := range []string{keys.Token("app-0123456789ab", 2), keys.Token("app-0123456789ac", 1), NewCallKeys("master-2").Token("app-0123456789ab", 1)} {
		if other == a {
			t.Fatal("tokens collide across generations, instances or servers")
		}
	}
	// Not the identity secret of the same instance: two scopes, two keys.
	if strings.TrimPrefix(a, CallTokenPrefix) == NewIdentityKeys("master-1").Secret("app-0123456789ab") {
		t.Fatal("the token is the identity secret")
	}
}

func TestCallRefusals(t *testing.T) {
	up, got := recorder()
	c := newCallRig(t, up)
	for _, tc := range []struct {
		name, method, path string
		header             map[string]string
		status             int
		code               string
	}{
		{"unknown instance", "GET", "/nothing/api/runs", nil, 404, "APP_INSTANCE_NAME_UNKNOWN"},
		{"malformed name", "GET", "/Burn/api/runs", nil, 400, "APP_CALL_PATH_INVALID"},
		{"name only", "GET", "/burn", nil, 404, "APP_CALL_API_NOT_OFFERED"},
		{"a sibling of the prefix", "GET", "/burn/api/runsx", nil, 404, "APP_CALL_API_NOT_OFFERED"},
		{"a parent of the prefix", "GET", "/burn/api", nil, 404, "APP_CALL_API_NOT_OFFERED"},
		{"undeclared path", "GET", "/burn/admin/reset", nil, 404, "APP_CALL_API_NOT_OFFERED"},
		{"encoded slash", "GET", "/burn/api%2Fruns", nil, 400, "APP_CALL_PATH_INVALID"},
		{"encoded slash below", "GET", "/burn/api/runs/a%2fb", nil, 400, "APP_CALL_PATH_INVALID"},
		{"encoded backslash", "GET", "/burn/api/runs/a%5Cb", nil, 400, "APP_CALL_PATH_INVALID"},
		{"dot dot", "GET", "/burn/api/runs/../../admin", nil, 400, "APP_CALL_PATH_INVALID"},
		{"encoded dot dot", "GET", "/burn/api/runs/%2e%2e/x", nil, 400, "APP_CALL_PATH_INVALID"},
		{"dot", "GET", "/burn/api/./runs", nil, 400, "APP_CALL_PATH_INVALID"},
		{"double slash", "GET", "/burn/api//runs", nil, 400, "APP_CALL_PATH_INVALID"},

		{"method not declared", "POST", "/burn/api/runs", nil, 405, "APP_CALL_METHOD_NOT_ALLOWED"},
		{"loop", "GET", "/burn/api/runs", map[string]string{CallDepthHeader: "4"}, 508, "APP_CALL_LOOP"},
		{"directory takes GET", "POST", "/", nil, 405, "APP_CALL_METHOD_NOT_ALLOWED"},
	} {
		if status, code, resp := c.call(tc.method, tc.path, nil, tc.header); status != tc.status || code != tc.code {
			t.Errorf("%s: %d %s", tc.name, status, code)
		} else if tc.status == 405 && tc.path != "/" && resp.Header.Get("Allow") != "GET" {
			t.Errorf("%s: Allow %q", tc.name, resp.Header.Get("Allow"))
		}
	}
	if len(got()) != 0 {
		t.Fatalf("a refused call reached the app: %+v", got())
	}
	// The hop below the limit passes, carrying the next depth.
	if status, _, _ := c.call("GET", "/burn/api/runs", nil, map[string]string{CallDepthHeader: "3"}); status != 200 || got()[0].depth != "4" {
		t.Fatalf("depth 3: %d %+v", status, got())
	}

	c.parties.put(targetParty(apps.EntryPort, false))
	status, code, resp := c.call("GET", "/burn/api/runs", nil, nil)
	if status != 503 || code != "APP_CALL_NOT_RUNNING" || resp.Header.Get("Retry-After") == "" {
		t.Fatalf("not running: %d %s", status, code)
	}
}

func TestCallUpstreamFailures(t *testing.T) {
	old := callHeaderTimeout
	callHeaderTimeout = 200 * time.Millisecond
	t.Cleanup(func() { callHeaderTimeout = old })
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	c := newCallRig(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/hooks/slow" {
			select {
			case <-release:
			case <-r.Context().Done():
			}
		}
	}))
	if status, code, _ := c.call("GET", "/burn/hooks/slow", nil, nil); status != 504 || code != "APP_CALL_UPSTREAM_TIMEOUT" {
		t.Fatalf("slow: %d %s", status, code)
	}
	c.tunnel.fail(fmt.Errorf("open: %w", tunnelerr.ErrDataLaneUnavailable))
	if status, code, resp := c.call("GET", "/burn/hooks/x", nil, nil); status != 503 || code != "APP_CALL_UNAVAILABLE" || resp.Header.Get("Retry-After") != "2" {
		t.Fatalf("data lane: %d %s", status, code)
	}
	c.tunnel.fail(errTunnel)
	if status, code, _ := c.call("GET", "/burn/hooks/x", nil, nil); status != 502 || code != "APP_CALL_UPSTREAM_FAILED" {
		t.Fatalf("tunnel: %d %s", status, code)
	}
}

func TestCallLimits(t *testing.T) {
	oldLimit := callBodyLimit
	callBodyLimit = 1024
	t.Cleanup(func() { callBodyLimit = oldLimit })
	hold := make(chan struct{})
	entered := make(chan struct{}, CallsPerCaller)
	c := newCallRig(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/hooks/hold" {
			entered <- struct{}{}
			<-hold
		}
		_, _ = io.Copy(io.Discard, r.Body)
	}))
	// A declared length over the limit is refused before anything is sent;
	// a chunked body is cut at the limit.
	if status, code, _ := c.call("POST", "/burn/hooks/x", strings.NewReader(strings.Repeat("a", 1025)), nil); status != 413 || code != "APP_CALL_BODY_TOO_LARGE" {
		t.Fatalf("length: %d %s", status, code)
	}
	if status, code, _ := c.call("POST", "/burn/hooks/x", io.MultiReader(strings.NewReader(strings.Repeat("a", 4096))), nil); status != 413 || code != "APP_CALL_BODY_TOO_LARGE" {
		t.Fatalf("chunked: %d %s", status, code)
	}
	if status, _, _ := c.call("POST", "/burn/hooks/x", strings.NewReader(strings.Repeat("a", 1024)), nil); status != 200 {
		t.Fatalf("at the limit: %d", status)
	}

	var wg sync.WaitGroup
	for i := 0; i < CallsPerCaller; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req, _ := http.NewRequest("GET", c.app.URL+"/apps/burn/hooks/hold", nil)
			req.Header.Set("Authorization", "Bearer "+c.token())
			if resp, err := client().Do(req); err == nil {
				resp.Body.Close()
			}
		}()
	}
	for i := 0; i < CallsPerCaller; i++ {
		<-entered
	}
	status, code, resp := c.call("GET", "/burn/hooks/x", nil, nil)
	if status != 429 || code != "APP_CALL_BUSY" || resp.Header.Get("Retry-After") != "1" {
		t.Fatalf("over the limit: %d %s", status, code)
	}
	// Another caller (an administrator) has slots of its own.
	req, _ := http.NewRequest("GET", c.admin.URL+"/api/v1/apps/burn/hooks/x", nil)
	if status, _, _ := send(t, req); status != 200 {
		t.Fatalf("another caller: %d", status)
	}
	close(hold)
	wg.Wait()
	if status, _, _ := c.call("GET", "/burn/hooks/x", nil, nil); status != 200 {
		t.Fatalf("after the calls ended: %d", status)
	}
}

// A response streams to the caller as the target writes it.
func TestCallStreamsTheResponse(t *testing.T) {
	next := make(chan struct{})
	c := newCallRig(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: one\n\n")
		w.(http.Flusher).Flush()
		<-next
		_, _ = io.WriteString(w, "data: two\n\n")
	}))
	req, _ := http.NewRequest("GET", c.app.URL+"/apps/burn/hooks/events", nil)
	req.Header.Set("Authorization", "Bearer "+c.token())
	resp, err := client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	reader := bufio.NewReader(resp.Body)
	line, err := reader.ReadString('\n')
	if err != nil || line != "data: one\n" {
		t.Fatalf("first event %q %v", line, err)
	}
	close(next)
	rest, _ := io.ReadAll(reader)
	if string(rest) != "\ndata: two\n\n" {
		t.Fatalf("rest %q", rest)
	}
}

func TestDirectory(t *testing.T) {
	c := newCallRig(t, http.NotFoundHandler())
	c.parties.dir = []dto.AppDirectoryEntry{{Name: "burn", App: "acceptance", State: "running", Running: true,
		APIs: []dto.AppDirectoryAPI{}, Pages: []dto.AppDirectoryPage{}, OpenURL: "/apps/open/burn"}}
	for _, path := range []string{"", "/"} {
		status, _, resp := c.call("GET", path, nil, nil)
		b, _ := io.ReadAll(resp.Body)
		if status != 200 || string(b) != `{"items":[{"name":"burn","app":"acceptance","state":"running","running":true,"apis":[],"pages":[],"open_url":"/apps/open/burn"}],"total":1}` {
			t.Fatalf("%q: %d %s", path, status, b)
		}
	}
	c.parties.dirErr = errors.New("database is locked")
	if status, code, _ := c.call("GET", "/", nil, nil); status != 503 || code != "APP_CALL_UNAVAILABLE" {
		t.Fatalf("failed read: %d %s", status, code)
	}
}

// An administrator's call carries the user's identity, and its response
// cannot run as a console page.
func TestAdminCall(t *testing.T) {
	c := newCallRig(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src *")
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, r.Header.Get(IdentityHeader))
	}))
	req, _ := http.NewRequest("GET", c.admin.URL+"/api/v1/apps/burn/hooks/page", nil)
	req.Header.Set("Authorization", "Bearer console-jwt")
	status, _, resp := send(t, req)
	header, _ := io.ReadAll(resp.Body)
	if status != 200 || resp.Header.Get("Content-Security-Policy") != adminCallPolicy || resp.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("status %d headers %v", status, resp.Header)
	}
	id, err := VerifyIdentity(string(header), NewIdentityKeys(testMaster).Secret(targetID), c.clock.now())
	if err != nil || id.UserID != testAdmin.ID || id.Username != "alice" || id.Role != "admin" || id.Subject != "" || id.Instance != "burn" {
		t.Fatalf("identity %+v %v", id, err)
	}
	c.user = User{ID: 9, Username: "bob", Role: "user"}
	if status, code, _ := send(t, req.Clone(context.Background())); status != 403 || code != "FORBIDDEN" {
		t.Fatalf("non-admin: %d %s", status, code)
	}
	c.user = testAdmin
	c.parties.dir = []dto.AppDirectoryEntry{}
	dir, _ := http.NewRequest("GET", c.admin.URL+"/api/v1/apps", nil)
	if status, _, resp := send(t, dir); status != 200 {
		t.Fatalf("directory: %d", status)
	} else if b, _ := io.ReadAll(resp.Body); string(b) != `{"items":[],"total":0}` {
		t.Fatalf("directory: %s", b)
	}
	if !strings.Contains(c.logs.String(), "caller=user:alice target=burn api=hooks") {
		t.Fatalf("logs:\n%s", c.logs.String())
	}
}

func TestCleanCallPath(t *testing.T) {
	for in, want := range map[string][2]string{
		"/a/b":      {"/a/b", ""},
		"/a/b/":     {"/a/b/", ""},
		"/":         {"/", ""},
		"/a%20b":    {"/a b", ""},
		"a":         {"", "relative"},
		"/a//b":     {"", "empty_segment"},
		"/a/../b":   {"", "dot_segment"},
		"/a/%2E/b":  {"", "dot_segment"},
		"/a%2Fb":    {"", "encoded_separator"},
		"/a\\b":     {"", "encoded_separator"},
		"/a%5cb":    {"", "encoded_separator"},
		"/a%g0":     {"", "escape"},
		"/a/b/.":    {"", "dot_segment"},
		"/a/b/../":  {"", "dot_segment"},
		"//a":       {"", "empty_segment"},
		"/a/b%3Fc":  {"/a/b?c", ""},
		"/runs/1/x": {"/runs/1/x", ""},
	} {
		got, reason := cleanCallPath(in)
		if got != want[0] || reason != want[1] {
			t.Errorf("%q: %q %q, want %q %q", in, got, reason, want[0], want[1])
		}
	}
}
