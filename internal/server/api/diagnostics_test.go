package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/debuglog"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/diagnostics"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/testenv/memdb"
)

type offlineNodes struct{}

func (offlineNodes) CallNode(context.Context, string, string, any) (json.RawMessage, error) {
	return nil, io.EOF
}
func (offlineNodes) Online(string) bool { return false }

type testScope struct{ st *store.Store }

func (s testScope) DeploymentNodes([]uint) ([]string, error) { return nil, nil }
func (s testScope) UnknownDeployment(ids []uint) (uint, bool) {
	for _, id := range ids {
		if _, err := s.st.GetDeployment(id); err != nil {
			return id, true
		}
	}
	return 0, false
}
func (s testScope) UnknownNode(uuids []string) (string, bool) {
	for _, u := range uuids {
		if _, err := s.st.NodeByUUID(u); err != nil {
			return u, true
		}
	}
	return "", false
}

func TestDebugSessionRoutes(t *testing.T) {
	st, err := store.Open(memdb.DSN(t, ""), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	node, _, err := st.CreateNodePending("gpu-01")
	if err != nil {
		t.Fatal(err)
	}
	signer, member := roleTestToken(t, st, "member")
	_, admin := roleTestToken(t, st, "admin")
	manager := diagnostics.NewManager(t.TempDir(), debuglog.New(slog.NewTextHandler(io.Discard, nil)), offlineNodes{}, testScope{st}, slog.New(slog.DiscardHandler))
	router := Router(Deps{Store: st, AuthSigner: signer, Diagnostics: manager})
	call := func(token, method, body string) (int, string) {
		t.Helper()
		req := httptest.NewRequest(method, "/api/v1/diagnostics/debug-session", strings.NewReader(body))
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec.Code, rec.Body.String()
	}
	const limits = `"limits":{"default_duration_seconds":600,"min_duration_seconds":60,"max_duration_seconds":3600,"default_max_bytes":10737418240,"max_max_bytes":53687091200,"max_nodes":64,"node_max_bytes":209715200,"request_max_bytes":16777216,"keep_days":7}`

	for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodDelete} {
		if code, _ := call("", method, `{}`); code != http.StatusUnauthorized {
			t.Fatalf("anonymous %s = %d", method, code)
		}
		if code, _ := call(member, method, `{}`); code != http.StatusForbidden {
			t.Fatalf("member %s = %d", method, code)
		}
	}
	if code, body := call(admin, http.MethodGet, ""); code != http.StatusOK || strings.TrimSpace(body) != `{"session":null,`+limits+`}` {
		t.Fatalf("before any session = %d %s", code, body)
	}
	for body, want := range map[string]string{
		`nope`:                         `"code":"DEBUG_SESSION_INVALID"`,
		`{"duration_seconds":-1}`:      `"code":"DEBUG_SESSION_INVALID"`,
		`{"duration_seconds":7200}`:    `"params":{"field":"duration","max":3600}`,
		`{"max_bytes":60000000000}`:    `"params":{"field":"max_bytes","max":53687091200}`,
		`{"deployment_ids":[99]}`:      `"code":"DIAGNOSTICS_SCOPE_UNKNOWN","error":"no such deployment","params":{"id":"99"}`,
		`{"node_uuids":["not-there"]}`: `"params":{"id":"not-there"}`,
	} {
		if code, got := call(admin, http.MethodPost, body); code != http.StatusBadRequest || !strings.Contains(got, want) {
			t.Fatalf("POST %s = %d %s", body, code, got)
		}
	}

	code, body := call(admin, http.MethodPost, `{"duration_seconds":120,"max_bytes":1048576,"node_uuids":["`+node.UUID+`"]}`)
	if code != http.StatusCreated {
		t.Fatalf("start = %d %s", code, body)
	}
	var state struct {
		Session map[string]any `json:"session"`
	}
	if err := json.Unmarshal([]byte(body), &state); err != nil {
		t.Fatal(err)
	}
	s := state.Session
	if s["open"] != true || s["started_by"] != "admin" || s["max_bytes"] != float64(1048576) || s["ended"] != nil || s["ended_at"] != nil {
		t.Fatalf("session = %v", s)
	}
	if nodes, _ := json.Marshal(s["nodes"]); string(nodes) != `[{"name":"gpu-01","reason":"offline","state":"skipped","uuid":"`+node.UUID+`"}]` {
		t.Fatalf("nodes = %s", nodes)
	}
	if deps, _ := json.Marshal(s["deployment_ids"]); string(deps) != `[]` {
		t.Fatalf("deployment_ids = %s", deps)
	}
	if code, got := call(admin, http.MethodPost, `{}`); code != http.StatusConflict || !strings.Contains(got, `"code":"DEBUG_SESSION_OPEN"`) {
		t.Fatalf("second start = %d %s", code, got)
	}
	if code, got := call(admin, http.MethodDelete, ""); code != http.StatusOK || !strings.Contains(got, `"open":false,"ended":"stopped","ended_at":"`) {
		t.Fatalf("stop = %d %s", code, got)
	}
	if code, got := call(admin, http.MethodDelete, ""); code != http.StatusOK || !strings.Contains(got, `"ended":"stopped"`) {
		t.Fatalf("second stop answers the last session = %d %s", code, got)
	}
	if code, _ := call(admin, http.MethodPut, `{}`); code != http.StatusMethodNotAllowed {
		t.Fatalf("PUT = %d", code)
	}

	// Without diagnostics the server says so instead of pretending.
	router = Router(Deps{Store: st, AuthSigner: signer})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/diagnostics/debug-session", strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer "+admin)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), `"code":"DIAGNOSTICS_UNAVAILABLE"`) {
		t.Fatalf("unavailable = %d %s", rec.Code, rec.Body.String())
	}
}

// Regression test for GWKS-1283: after a server restart (new Manager over the
// same diagnostics directory and database), GET /api/v1/diagnostics/debug-session
// preserves max_bytes, deployment_ids, nodes (with display names), request
// counts, and byte counters from session.json instead of zeroing them out.
func TestDebugSessionRoutePreservesMetadataAfterRestart(t *testing.T) {
	st, err := store.Open(memdb.DSN(t, ""), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	node, _, err := st.CreateNodePending("gpu-01")
	if err != nil {
		t.Fatal(err)
	}
	dep, err := createDeployment(st, &store.Deployment{Name: "dv-main", ServedName: "dv-main", Engine: "vllm", Image: "img:1", Replicas: 1})
	if err != nil {
		t.Fatal(err)
	}
	signer, admin := roleTestToken(t, st, "admin")
	diagDir := t.TempDir()

	m1 := diagnostics.NewManager(diagDir, debuglog.New(slog.NewTextHandler(io.Discard, nil)), offlineNodes{}, st.DiagnosticsRepo(), slog.New(slog.DiscardHandler))
	m1.SetRecords(st.DiagnosticsRepo())
	r1 := Router(Deps{Store: st, AuthSigner: signer, Diagnostics: m1})

	postBody := fmt.Sprintf(`{"duration_seconds":120,"max_bytes":2097152,"deployment_ids":[%d],"node_uuids":[%q]}`, dep.ID, node.UUID)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/diagnostics/debug-session", strings.NewReader(postBody))
	req.Header.Set("Authorization", "Bearer "+admin)
	rec := httptest.NewRecorder()
	r1.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST debug-session = %d %s", rec.Code, rec.Body.String())
	}

	rw := m1.Begin(dep.ID, "r-1")
	if rw == nil {
		t.Fatal("expected request recorder")
	}
	payload := `{"t":"request","prompt":"hi"}` + "\n"
	_, _ = rw.Write([]byte(payload))
	_ = rw.Close()

	req = httptest.NewRequest(http.MethodDelete, "/api/v1/diagnostics/debug-session", nil)
	req.Header.Set("Authorization", "Bearer "+admin)
	rec = httptest.NewRecorder()
	r1.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("DELETE debug-session = %d %s", rec.Code, rec.Body.String())
	}

	// Simulate restart: brand-new Manager on the same diagDir and DB store.
	m2 := diagnostics.NewManager(diagDir, debuglog.New(slog.NewTextHandler(io.Discard, nil)), offlineNodes{}, st.DiagnosticsRepo(), slog.New(slog.DiscardHandler))
	m2.SetRecords(st.DiagnosticsRepo())
	r2 := Router(Deps{Store: st, AuthSigner: signer, Diagnostics: m2})

	req = httptest.NewRequest(http.MethodGet, "/api/v1/diagnostics/debug-session", nil)
	req.Header.Set("Authorization", "Bearer "+admin)
	rec = httptest.NewRecorder()
	r2.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET after restart = %d %s", rec.Code, rec.Body.String())
	}
	var got struct {
		Session struct {
			ID            string `json:"id"`
			MaxBytes      int64  `json:"max_bytes"`
			DeploymentIDs []uint `json:"deployment_ids"`
			Nodes         []struct {
				UUID  string `json:"uuid"`
				Name  string `json:"name"`
				State string `json:"state"`
			} `json:"nodes"`
			Open           bool   `json:"open"`
			Ended          string `json:"ended"`
			EndedAt        string `json:"ended_at"`
			ServerLogBytes int64  `json:"server_log_bytes"`
			RequestBytes   int64  `json:"request_bytes"`
			Requests       int64  `json:"requests"`
		} `json:"session"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	s := got.Session
	if s.ID == "" || s.Open || s.Ended != "stopped" || s.EndedAt == "" {
		t.Fatalf("lifecycle after restart = %+v", s)
	}
	if s.MaxBytes != 2097152 {
		t.Errorf("max_bytes = %d, want 2097152", s.MaxBytes)
	}
	if len(s.DeploymentIDs) != 1 || s.DeploymentIDs[0] != dep.ID {
		t.Errorf("deployment_ids = %v, want [%d]", s.DeploymentIDs, dep.ID)
	}
	if len(s.Nodes) != 1 || s.Nodes[0].UUID != node.UUID || s.Nodes[0].Name != "gpu-01" {
		t.Errorf("nodes = %+v, want [{UUID:%s Name:gpu-01}]", s.Nodes, node.UUID)
	}
	requestInfo, err := os.Stat(filepath.Join(m2.DebugDir(), s.ID, "requests", fmt.Sprintf("%d-r-1.jsonl", dep.ID)))
	if err != nil {
		t.Fatal(err)
	}
	if s.Requests != 1 || s.RequestBytes != requestInfo.Size() {
		t.Errorf("requests/request_bytes = %d/%d, want 1/%d", s.Requests, s.RequestBytes, requestInfo.Size())
	}
}

type apiBundleSources struct {
	logFile string
	startup diagnostics.StartupRecords
}

func (s apiBundleSources) OpenNodeFiles(context.Context, string, []string) (io.ReadCloser, error) {
	return nil, io.EOF
}
func (s apiBundleSources) InstanceLogs(context.Context, string, time.Time, time.Time, io.Writer, int64) (bool, error) {
	return false, nil
}
func (s apiBundleSources) InstanceNodes([]string) ([]string, error)     { return nil, nil }
func (s apiBundleSources) DeploymentInstances([]uint) ([]string, error) { return nil, nil }
func (s apiBundleSources) DeploymentStartup(uint) (diagnostics.StartupRecords, error) {
	return s.startup, nil
}
func (s apiBundleSources) EventInstances(uint, time.Time, time.Time, int) ([]diagnostics.StartupInstance, error) {
	return nil, nil
}
func (s apiBundleSources) SuggestScope(context.Context, time.Time, int, int) (diagnostics.SuggestedScope, error) {
	return diagnostics.SuggestedScope{
		WindowSeconds:       int(diagnostics.SuggestedScopeWindow.Seconds()),
		DeploymentIDs:       []uint{7},
		FailedDeploymentIDs: []uint{7},
		NodeUUIDs:           []string{"n-1"},
	}, nil
}
func (s apiBundleSources) Snapshot(context.Context, diagnostics.SnapshotScope) (map[string]any, error) {
	return map[string]any{"settings": map[string]string{"k": "v"}}, nil
}
func (s apiBundleSources) ServerLogFiles() []string            { return []string{s.logFile} }
func (s apiBundleSources) ServerDirs() []diagnostics.ServerDir { return nil }
func (s apiBundleSources) Version() string                     { return "v-api" }

func TestDiagnosticsBundleRoutes(t *testing.T) {
	st, err := store.Open(memdb.DSN(t, ""), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	signer, member := roleTestToken(t, st, "member")
	_, admin := roleTestToken(t, st, "admin")
	manager := diagnostics.NewManager(t.TempDir(), debuglog.New(slog.NewTextHandler(io.Discard, nil)), offlineNodes{}, testScope{st}, slog.New(slog.DiscardHandler))
	logFile := t.TempDir() + "/gpuworks-server.log"
	_ = os.WriteFile(logFile, []byte("time="+time.Now().UTC().Format(time.RFC3339Nano)+" level=INFO msg=hello\n"), 0o600)
	manager.SetSources(apiBundleSources{logFile: logFile})
	router := Router(Deps{Store: st, AuthSigner: signer, Diagnostics: manager})
	call := func(token, method, path, body string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}
	for _, r := range []struct{ method, path string }{
		{http.MethodGet, "/api/v1/diagnostics/bundles"}, {http.MethodPost, "/api/v1/diagnostics/bundles"},
		{http.MethodGet, "/api/v1/diagnostics/bundles/x"}, {http.MethodGet, "/api/v1/diagnostics/bundles/x/download"},
		{http.MethodGet, "/api/v1/diagnostics/request-scope"}, {http.MethodGet, "/api/v1/diagnostics/debug-session/x/download"},
		{http.MethodGet, "/api/v1/diagnostics/background-policy"}, {http.MethodPut, "/api/v1/diagnostics/background-policy"},
	} {
		if rec := call("", r.method, r.path, `{}`); rec.Code != http.StatusUnauthorized {
			t.Fatalf("anonymous %s %s = %d", r.method, r.path, rec.Code)
		}
		if rec := call(member, r.method, r.path, `{}`); rec.Code != http.StatusForbidden {
			t.Fatalf("member %s %s = %d", r.method, r.path, rec.Code)
		}
	}
	const scopeURL = "/api/v1/diagnostics/request-scope"
	if rec := call(admin, http.MethodGet, scopeURL, ""); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"code":"DIAGNOSTICS_BUNDLE_INVALID"`) {
		t.Fatalf("missing scope window: %d %s", rec.Code, rec.Body)
	}
	if rec := call(admin, http.MethodGet, scopeURL+"?from=2026-11-02T11:00:00Z&to=2026-11-02T12:00:00Z", ""); rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"deployment_ids":[]}` {
		t.Fatalf("empty request scope: %d %s", rec.Code, rec.Body)
	}
	if rec := call(admin, http.MethodPost, scopeURL, `{}`); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST request scope: %d", rec.Code)
	}
	if rec := call(admin, http.MethodGet, "/api/v1/diagnostics/debug-session/missing/download", ""); rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), `"code":"DEBUG_SESSION_NOT_FOUND"`) {
		t.Fatalf("missing session archive: %d %s", rec.Code, rec.Body)
	}
	startSession := call(admin, http.MethodPost, "/api/v1/diagnostics/debug-session", `{}`)
	var session dto.DebugSessionState
	if startSession.Code != http.StatusCreated || json.Unmarshal(startSession.Body.Bytes(), &session) != nil || session.Session == nil {
		t.Fatalf("start session: %d %s", startSession.Code, startSession.Body)
	}
	download := "/api/v1/diagnostics/debug-session/" + session.Session.ID + "/download"
	const ticket = "0123456789abcdef0123456789abcdef"
	tracked := download + "?download_id=" + ticket
	checkStatus := func(rec *httptest.ResponseRecorder, status string) {
		t.Helper()
		for _, c := range rec.Result().Cookies() {
			if c.Name == "gpuworks_debug_download_"+ticket && c.Value == status && c.MaxAge == 60 && c.SameSite == http.SameSiteStrictMode && c.Path == "/" && !c.HttpOnly {
				return
			}
		}
		t.Errorf("missing short-lived preparation status %q", status)
	}
	if rec := call(admin, http.MethodGet, download+"?download_id=invalid", ""); strings.Contains(rec.Header().Get("Set-Cookie"), "gpuworks_debug_download_") {
		t.Fatal("invalid download id set a cookie")
	}
	checkStatus(call(admin, http.MethodGet, tracked, ""), "DEBUG_SESSION_NOT_FOUND")
	if rec := call(admin, http.MethodGet, download, ""); rec.Code != http.StatusNotFound {
		t.Fatalf("active download: %d", rec.Code)
	}
	if rec := call(admin, http.MethodDelete, "/api/v1/diagnostics/debug-session", ""); rec.Code != http.StatusOK {
		t.Fatalf("stop session: %d", rec.Code)
	}
	held, err := manager.OpenSessionArchive(t.Context(), session.Session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if rec := call(admin, http.MethodGet, download, ""); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"code":"DEBUG_SESSION_DOWNLOAD_BUSY"`) {
		t.Fatalf("overlapping download = %d %s", rec.Code, rec.Body)
	}
	checkStatus(call(admin, http.MethodGet, tracked, ""), "DEBUG_SESSION_DOWNLOAD_BUSY")
	if err := held.Close(); err != nil {
		t.Fatal(err)
	}
	recSession := call(admin, http.MethodGet, tracked, "")
	checkStatus(recSession, "ready")
	if recSession.Code != http.StatusOK || recSession.Header().Get("Content-Type") != "application/gzip" || !strings.Contains(recSession.Header().Get("Content-Disposition"), session.Session.ID+".tar.gz") || !strings.HasPrefix(recSession.Body.String(), "\x1f\x8b") {
		t.Fatalf("session download status %d headers %v", recSession.Code, recSession.Header())
	}
	limits := `{"bundles":[],"limits":{"default_window_seconds":86400,"max_window_seconds":604800,"max_nodes":64,"max_instances":64,"keep_days":7}`
	for path, want := range map[string]string{
		"/api/v1/diagnostics/bundles": limits + `}`,
		"/api/v1/diagnostics/bundles?include=suggested_scope": limits +
			`,"suggested_scope":{"window_seconds":86400,"deployment_ids":[7],"failed_deployment_ids":[7],"node_uuids":["n-1"]}}`,
	} {
		if rec := call(admin, http.MethodGet, path, ""); rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != want {
			t.Fatalf("empty list %s = %d %s", path, rec.Code, rec.Body.String())
		}
	}
	// No leadership term has begun: no collection starts, and the answer
	// says to ask again, a retryable refusal before work (ADR 0147
	// decision 2).
	if rec := call(admin, http.MethodPost, "/api/v1/diagnostics/bundles", `{"doctor":false}`); rec.Code != http.StatusServiceUnavailable ||
		!strings.Contains(rec.Body.String(), `"code":"DIAGNOSTICS_COLLECTION_TERM_ENDED"`) || !strings.Contains(rec.Body.String(), `"retry":true`) || rec.Header().Get("Retry-After") != "2" {
		t.Fatalf("start between terms = %d %s", rec.Code, rec.Body.String())
	}
	termCtx, endTerm := context.WithCancel(context.Background())
	termDone := make(chan struct{})
	go func() {
		defer close(termDone)
		manager.RunTerm(termCtx, time.Second)
	}()
	t.Cleanup(func() { endTerm(); <-termDone })
	for begun := time.Now().Add(5 * time.Second); ; {
		// A request refused before anything starts tells when the term holds.
		rec := call(admin, http.MethodPost, "/api/v1/diagnostics/bundles", `{"deployment_ids":[42]}`)
		if rec.Code != http.StatusServiceUnavailable {
			break
		}
		if time.Now().After(begun) {
			t.Fatalf("the term did not begin: %s", rec.Body.String())
		}
		time.Sleep(5 * time.Millisecond)
	}
	for body, want := range map[string]string{
		`nope`:                            `"code":"DIAGNOSTICS_BUNDLE_INVALID"`,
		`{"from":"yesterday"}`:            `"params":{"field":"window"}`,
		`{"from":"2026-11-02T00:00:00Z"}`: `"error":"give both from and to, or neither"`,
		`{"from":"2026-11-02T00:00:00Z","to":"2026-11-01T00:00:00Z"}`: `"params":{"field":"window","max":604800}`,
		`{"deployment_ids":[42]}`:                                     `"code":"DIAGNOSTICS_SCOPE_UNKNOWN"`,
	} {
		if rec := call(admin, http.MethodPost, "/api/v1/diagnostics/bundles", body); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), want) {
			t.Fatalf("POST %s = %d %s", body, rec.Code, rec.Body.String())
		}
	}
	rec := call(admin, http.MethodPost, "/api/v1/diagnostics/bundles", `{"doctor":false}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("start = %d %s", rec.Code, rec.Body.String())
	}
	var started struct {
		ID     string `json:"id"`
		State  string `json:"state"`
		Doctor bool   `json:"doctor"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &started)
	if started.State != "running" || started.Doctor || started.ID == "" {
		t.Fatalf("started = %s", rec.Body.String())
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		rec = call(admin, http.MethodGet, "/api/v1/diagnostics/bundles/"+started.ID, "")
		if strings.Contains(rec.Body.String(), `"state":"ready"`) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("not ready: %s", rec.Body.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !strings.Contains(rec.Body.String(), `"requested_by":"admin"`) || !strings.Contains(rec.Body.String(), `{"id":"server_log","path":"server/gpuworks-server.log","status":"pass","bytes":`) {
		t.Fatalf("bundle = %s", rec.Body.String())
	}
	rec = call(admin, http.MethodGet, "/api/v1/diagnostics/bundles/"+started.ID+"/download", "")
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "application/gzip" ||
		rec.Header().Get("Content-Disposition") != `attachment; filename="gpuworks-diagnostics-`+started.ID+`.tar.gz"` || rec.Body.Len() == 0 {
		t.Fatalf("download = %d %v", rec.Code, rec.Header())
	}
	if rec := call(admin, http.MethodGet, "/api/v1/diagnostics/bundles/nope/download", ""); rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), `"code":"DIAGNOSTICS_BUNDLE_NOT_FOUND","error":"no such diagnostics collection ready to download","params":{"bundle":"nope"}`) {
		t.Fatalf("missing download = %d %s", rec.Code, rec.Body.String())
	}
	if rec := call(admin, http.MethodGet, "/api/v1/diagnostics/bundles", ""); !strings.Contains(rec.Body.String(), `"id":"`+started.ID+`"`) {
		t.Fatalf("list = %s", rec.Body.String())
	}

	// startup: the window begins where the deployment's startup did.
	dep := &store.Deployment{TenantID: store.DefaultTenantID, OwnerAccountID: 1, Name: "chat", ServedName: "chat"}
	if err := st.DB().Create(dep).Error; err != nil {
		t.Fatal(err)
	}
	manager.SetSources(apiBundleSources{logFile: logFile, startup: diagnostics.StartupRecords{CreatedAt: time.Now().Add(-5 * time.Hour)}})
	rec = call(admin, http.MethodPost, "/api/v1/diagnostics/bundles", fmt.Sprintf(`{"deployment_ids":[%d],"startup":true,"doctor":false}`, dep.ID))
	var startup struct{ From, To time.Time }
	if err := json.Unmarshal(rec.Body.Bytes(), &startup); err != nil || rec.Code != http.StatusAccepted || startup.To.Sub(startup.From) < 5*time.Hour {
		t.Fatalf("startup = %d %s", rec.Code, rec.Body.String())
	}
}

// A failed collection carries its code beside the English text; one from a
// manifest written before the code key has the text alone.
func TestDiagnosticsBundleFailureWire(t *testing.T) {
	for manifest, want := range map[string]string{
		`{"id":"b1","created_at":"2026-12-08T10:00:00Z","finished_at":"2026-12-08T10:00:09Z","from":"2026-12-08T09:00:00Z","to":"2026-12-08T10:00:00Z",` +
			`"state":"failed","code":"DIAGNOSTICS_COLLECTION_TERM_ENDED","error":"this server stopped leading before the diagnostics collection finished; start a new collection","items":[]}`: `{"id":"b1","requested_by":"","created_at":"2026-12-08T10:00:00Z","finished_at":"2026-12-08T10:00:09Z",` +
			`"from":"2026-12-08T09:00:00Z","to":"2026-12-08T10:00:00Z","deployment_ids":[],"instance_uuids":[],"node_uuids":[],"include_request_bodies":false,"doctor":false,"state":"failed",` +
			`"code":"DIAGNOSTICS_COLLECTION_TERM_ENDED","error":"this server stopped leading before the diagnostics collection finished; start a new collection","size_bytes":0,"items":[]}`,
		`{"id":"b2","created_at":"2026-11-02T10:00:00Z","from":"2026-11-02T09:00:00Z","to":"2026-11-02T10:00:00Z","state":"failed","error":"no space left on device","items":[]}`: `{"id":"b2","requested_by":"","created_at":"2026-11-02T10:00:00Z",` +
			`"from":"2026-11-02T09:00:00Z","to":"2026-11-02T10:00:00Z","deployment_ids":[],"instance_uuids":[],"node_uuids":[],"include_request_bodies":false,"doctor":false,"state":"failed",` +
			`"error":"no space left on device","size_bytes":0,"items":[]}`,
		`{"id":"b3","created_at":"2026-12-08T10:00:00Z","finished_at":"2026-12-08T10:00:01Z","from":"2026-12-08T09:00:00Z","to":"2026-12-08T10:00:00Z","node_uuids":["n1"],"doctor":true,` +
			`"state":"failed","code":"DIAGNOSTICS_COLLECTION_STORAGE_FULL","params":{"path":"/srv/data/diagnostics/bundles","available_bytes":0,"total_bytes":1048576},` +
			`"error":"the disk holding the diagnostics directory is full; free space on this member or run support-bundle on another member, then retry",` +
			`"items":[{"path":"nodes/n1/agent.log","status":"fail","code":"DIAGNOSTICS_ITEM_STAGE_FAILED","evidence":"no space left on device","bytes":0}]}`: `{"id":"b3","requested_by":"","created_at":"2026-12-08T10:00:00Z","finished_at":"2026-12-08T10:00:01Z",` +
			`"from":"2026-12-08T09:00:00Z","to":"2026-12-08T10:00:00Z","deployment_ids":[],"instance_uuids":[],"node_uuids":["n1"],"include_request_bodies":false,"doctor":true,"state":"failed",` +
			`"code":"DIAGNOSTICS_COLLECTION_STORAGE_FULL","params":{"path":"/srv/data/diagnostics/bundles","available_bytes":0,"total_bytes":1048576},` +
			`"error":"the disk holding the diagnostics directory is full; free space on this member or run support-bundle on another member, then retry","size_bytes":0,` +
			`"items":[{"id":"node_agent_log","path":"nodes/n1/agent.log","status":"fail","code":"DIAGNOSTICS_ITEM_STAGE_FAILED","params":{"path":"nodes/n1/agent.log","node":"n1"},"message":"nodes/n1/agent.log could not be staged on the server's disk","evidence":"no space left on device","bytes":0}]}`,
	} {
		var b diagnostics.Bundle
		if err := json.Unmarshal([]byte(manifest), &b); err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(bundleDTO(b))
		if err != nil {
			t.Fatal(err)
		}
		if string(raw) != want {
			t.Fatalf("bundle =\n%s\nwant\n%s", raw, want)
		}
		var back dto.DiagnosticsBundle
		if err := json.Unmarshal(raw, &back); err != nil || back.Code != b.Code || back.Error != b.Error {
			t.Fatalf("round trip = %+v, %v", back, err)
		}
	}
	avail, total := int64(0), int64(1024)
	kept := keptBundleDTO(diagnostics.KeptBundle{
		Member: "10.0.0.1:9001",
		Bundle: diagnostics.Bundle{
			ID:     "b-member",
			State:  "failed",
			Code:   messages.ErrorDiagnosticsCollectionStorageFull,
			Params: &diagnostics.BundleErrorParams{Path: "/srv/data/diagnostics/bundles", AvailableBytes: &avail, TotalBytes: &total},
		},
	})
	if kept.Params == nil || kept.Params.Member != "10.0.0.1:9001" {
		t.Fatalf("keptBundleDTO did not populate params.member: %+v", kept.Params)
	}
}

// The bundle API lists each item as a check: exact keys, a code and params
// for every status but pass, the failed read's text as evidence only.
func TestDiagnosticsBundleItemWire(t *testing.T) {
	var b diagnostics.Bundle
	manifest := `{"id":"b1","items":[{"path":"server/gpuworks-server.log","status":"pass","bytes":7},` +
		`{"path":"server/host-identity.json","status":"pass","bytes":3},` +
		`{"path":"nodes/n2","status":"skip","code":"DIAGNOSTICS_NODE_OFFLINE","bytes":0},` +
		`{"path":"db","status":"fail","code":"DIAGNOSTICS_ITEM_READ_FAILED","evidence":"database is locked","bytes":0},` +
		// A control-plane cluster: one member's records, the member index, a member that did not answer.
		`{"path":"members/10.0.0.2_9001/role-events.log","status":"pass","bytes":212},` +
		`{"path":"members/index.json","status":"pass","bytes":640},` +
		// A cluster member whose membership could not be read: its own role records are beside its log.
		`{"path":"server/role-events.log","status":"pass","bytes":212},` +
		`{"path":"server/leader-changes.log","status":"pass","bytes":180},` +
		`{"path":"server/member.json","status":"pass","bytes":310},` +
		`{"path":"server/cluster-status.txt","status":"pass","bytes":900},` +
		`{"path":"members","status":"fail","code":"DIAGNOSTICS_ITEM_READ_FAILED","evidence":"this member's cluster membership could not be read: database identity is not in the data directory (/opt/gpuworks/data/gpuworks.db.dqlite/info.yaml)","bytes":0},` +
		`{"path":"members/10.0.0.3_9001","status":"fail","code":"DIAGNOSTICS_MEMBER_UNAVAILABLE","evidence":"unreachable: dial tcp 10.0.0.3:9443: connect: connection refused","bytes":0},` +
		// An item from a manifest written before items were checks.
		`{"name":"nodes/n1/agent.log","state":"collected","bytes":9,"truncated":true}]}`
	if err := json.Unmarshal([]byte(manifest), &b); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(bundleDTO(b).Items)
	if err != nil {
		t.Fatal(err)
	}
	want := `[{"id":"server_log","path":"server/gpuworks-server.log","status":"pass","bytes":7},` +
		`{"id":"server_host_identity","path":"server/host-identity.json","status":"pass","bytes":3},` +
		`{"id":"node","path":"nodes/n2","status":"skip","code":"DIAGNOSTICS_NODE_OFFLINE","params":{"path":"nodes/n2","node":"n2"},` +
		`"message":"the node is offline; nodes/n2 was not collected","bytes":0},` +
		`{"id":"records","path":"db","status":"fail","code":"DIAGNOSTICS_ITEM_READ_FAILED","params":{"path":"db"},` +
		`"message":"db could not be read","evidence":"database is locked","bytes":0},` +
		`{"id":"member_file","path":"members/10.0.0.2_9001/role-events.log","status":"pass","bytes":212},` +
		`{"id":"member_index","path":"members/index.json","status":"pass","bytes":640},` +
		`{"id":"server_role_events","path":"server/role-events.log","status":"pass","bytes":212},` +
		`{"id":"server_leader_changes","path":"server/leader-changes.log","status":"pass","bytes":180},` +
		`{"id":"server_member","path":"server/member.json","status":"pass","bytes":310},` +
		`{"id":"server_cluster_status","path":"server/cluster-status.txt","status":"pass","bytes":900},` +
		`{"id":"members","path":"members","status":"fail","code":"DIAGNOSTICS_ITEM_READ_FAILED","params":{"path":"members"},` +
		`"message":"members could not be read","evidence":"this member's cluster membership could not be read: database identity is not in the data directory (/opt/gpuworks/data/gpuworks.db.dqlite/info.yaml)","bytes":0},` +
		`{"id":"member","path":"members/10.0.0.3_9001","status":"fail","code":"DIAGNOSTICS_MEMBER_UNAVAILABLE","params":{"path":"members/10.0.0.3_9001"},` +
		`"message":"the control-plane member did not give its part; members/10.0.0.3_9001 is missing, so the collection does not show what that member saw",` +
		`"evidence":"unreachable: dial tcp 10.0.0.3:9443: connect: connection refused","bytes":0},` +
		`{"id":"node_agent_log","path":"nodes/n1/agent.log","status":"warn","code":"DIAGNOSTICS_ITEM_TRUNCATED",` +
		`"params":{"path":"nodes/n1/agent.log","node":"n1"},"message":"nodes/n1/agent.log reached its size limit; only part was kept","bytes":9}]`
	if string(raw) != want {
		t.Fatalf("items =\n%s\nwant\n%s", raw, want)
	}
	var back []dto.DiagnosticsBundleItem
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	if again, _ := json.Marshal(back); string(again) != want {
		t.Fatalf("round trip = %s", again)
	}
}

func TestDebugSessionSummaryDoesNotAdvertiseAFileOnAnotherMember(t *testing.T) {
	a := &apiHandlers{}
	for _, source := range []struct {
		session    diagnostics.DebugSession
		recordOnly bool
		download   bool
	}{
		{diagnostics.DebugSession{ID: "remote", RecordOnly: true}, true, false},
		{diagnostics.DebugSession{ID: "local", DownloadAvailable: true}, false, true},
		{diagnostics.DebugSession{ID: "expired"}, false, false},
	} {
		d := a.debugSessionState(source.session, true).Session
		if d == nil || d.RecordOnly != source.recordOnly || d.DownloadAvailable != source.download {
			t.Fatalf("session %s: %+v", source.session.ID, d)
		}
	}
}
