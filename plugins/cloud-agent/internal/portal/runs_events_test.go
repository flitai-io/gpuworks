package portal

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gpuworks.ai/cloud-agent/internal/auth"
	"gpuworks.ai/cloud-agent/internal/store"
)

type runNotifier struct {
	calls   atomic.Int32
	entered chan struct{}
	release chan struct{}
}

func (n *runNotifier) Notify() {
	n.calls.Add(1)
	if n.entered != nil {
		select {
		case n.entered <- struct{}{}:
		default:
		}
	}
	if n.release != nil {
		<-n.release
	}
}

func eventFixture(t *testing.T) (*Server, *runNotifier) {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.DB.Close() })
	ctx := context.Background()
	for _, id := range []string{"owner", "other"} {
		if err = db.CreateUser(ctx, store.User{ID: id, Email: id + "@test", PasswordHash: []byte("hash")}); err != nil {
			t.Fatal(err)
		}
		if err = db.NewSession(ctx, auth.Hash(id+"-cookie"), id, time.Now().Add(time.Hour).Unix()); err != nil {
			t.Fatal(err)
		}
	}
	for _, workspace := range []store.Workspace{{ID: "workspace", UserID: "owner"}, {ID: "second", UserID: "owner"}, {ID: "foreign", UserID: "other"}} {
		if err = db.CreateWorkspace(ctx, workspace); err != nil {
			t.Fatal(err)
		}
	}
	if err = db.SaveLease(ctx, store.Lease{WorkspaceID: "workspace", SandboxID: "sandbox", State: "stopped"}); err != nil {
		t.Fatal(err)
	}
	notifier := &runNotifier{}
	return &Server{Store: db, Auth: &auth.Service{Store: db}, Runner: notifier, EventKey: []byte("test-cursor-key-persisted-and-private")}, notifier
}
func eventRequest(method, path, body, owner string) *http.Request {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if owner != "" {
		r.AddCookie(&http.Cookie{Name: auth.CookieName, Value: owner + "-cookie"})
	}
	return r
}
func submitFixture(t *testing.T, s *Server, key, message string) store.Task {
	t.Helper()
	r := eventRequest("POST", "/api/v1/workspaces/workspace/runs", `{"message":`+strconvQuote(message)+`}`, "owner")
	r.Header.Set("Idempotency-Key", key)
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	if w.Code != 202 {
		t.Fatalf("submit %d %s", w.Code, w.Body.String())
	}
	var accepted struct {
		Task store.Task `json:"task"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &accepted); err != nil {
		t.Fatal(err)
	}
	return accepted.Task
}
func strconvQuote(value string) string { encoded, _ := json.Marshal(value); return string(encoded) }

func TestRunAdmissionIsDurableIdempotentAndScoped(t *testing.T) {
	s, n := eventFixture(t)
	first := submitFixture(t, s, "retry-key", "original")
	retry := submitFixture(t, s, "retry-key", "original")
	if retry.ID != first.ID || first.State != "queued" {
		t.Fatal("retry duplicated task")
	}
	for _, tc := range []struct {
		path, key, body, owner string
		status                 int
	}{
		{"workspace", "retry-key", `{"message":"changed"}`, "owner", 409},
		{"workspace", "", `{"message":"x"}`, "owner", 400},
		{"workspace", "contains space", `{"message":"x"}`, "owner", 400},
		{"workspace", strings.Repeat("k", 129), `{"message":"x"}`, "owner", 400},
		{"workspace", "next", `{"message":"x"} {}`, "owner", 400},
		{"foreign", "next", `{"message":"x"}`, "owner", 404},
		{"workspace", "next", `{"message":"x"}`, "", 401},
	} {
		r := eventRequest("POST", "/api/v1/workspaces/"+tc.path+"/runs", tc.body, tc.owner)
		r.Header.Set("Idempotency-Key", tc.key)
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		if w.Code != tc.status {
			t.Fatalf("expected %d got %d", tc.status, w.Code)
		}
	}
	if n.calls.Load() != 2 {
		t.Fatal("invalid request notified runner")
	}
	messages, err := s.Store.Messages(context.Background(), "workspace")
	if err != nil || len(messages) != 1 {
		t.Fatal("admission projection was duplicated")
	}
}

func TestRunAcceptedResponsePrecedesBlockedExecutorNotification(t *testing.T) {
	s, n := eventFixture(t)
	n.entered = make(chan struct{}, 1)
	n.release = make(chan struct{})
	public := httptest.NewServer(s.Handler())
	defer public.Close()
	defer close(n.release)
	r, _ := http.NewRequest("POST", public.URL+"/api/v1/workspaces/workspace/runs", strings.NewReader(`{"message":"persist before any execution"}`))
	r.Header.Set("Idempotency-Key", "early-response")
	r.AddCookie(&http.Cookie{Name: auth.CookieName, Value: "owner-cookie"})
	client := &http.Client{Timeout: 3 * time.Second}
	response, err := client.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != 202 {
		t.Fatal(response.StatusCode)
	}
	var result struct {
		Task store.Task `json:"task"`
	}
	if err = json.NewDecoder(response.Body).Decode(&result); err != nil {
		t.Fatal(err)
	}
	task, err := s.Store.TaskByID(context.Background(), result.Task.ID)
	if err != nil || task.State != "queued" {
		t.Fatal("202 preceded durable enqueue")
	}
	select {
	case <-n.entered:
	case <-time.After(time.Second):
		t.Fatal("runner was not notified")
	}
}

func TestEventPagesReplayOpaqueCursorsAndRejectWrongScope(t *testing.T) {
	s, _ := eventFixture(t)
	task := submitFixture(t, s, "events", "input")
	if ok, err := s.Store.ClaimRun(context.Background(), task.ID); err != nil || !ok {
		t.Fatal(err)
	}
	call := func(path, owner string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, eventRequest("GET", path, "", owner))
		return w
	}
	first := call("/api/v1/workspaces/workspace/events?limit=1", "owner")
	var page eventPage
	if err := json.Unmarshal(first.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if first.Code != 200 || len(page.Events) != 1 || !page.HasMore || page.Events[0].Type != "run.accepted" {
		t.Fatal("page contract mismatch")
	}
	after := call("/api/v1/workspaces/workspace/events?after="+page.Cursor, "owner")
	replay := call("/api/v1/workspaces/workspace/events?after="+page.Cursor, "owner")
	if after.Body.String() != replay.Body.String() {
		t.Fatal("cursor replay changed persisted event identities")
	}
	var second eventPage
	json.Unmarshal(after.Body.Bytes(), &second)
	if len(second.Events) != 1 || second.Events[0].Type != "run.started" || second.Events[0].ID == page.Events[0].ID {
		t.Fatal("cursor skipped or repeated event")
	}
	for _, tc := range []struct {
		path, owner string
		status      int
	}{{"/api/v1/workspaces/second/events?after=" + page.Cursor, "owner", 400}, {"/api/v1/workspaces/workspace/events?after=broken", "owner", 400}, {"/api/v1/workspaces/workspace/events?limit=201", "owner", 400}, {"/api/v1/workspaces/workspace/events?after=" + s.encodeCursor("owner", "workspace", 999), "owner", 400}, {"/api/v1/workspaces/foreign/events", "owner", 404}, {"/api/v1/workspaces/workspace/events", "", 401}} {
		if got := call(tc.path, tc.owner).Code; got != tc.status {
			t.Fatalf("cursor/access expected %d got %d", tc.status, got)
		}
	}
	lease, _ := s.Store.Lease(context.Background(), "workspace")
	if lease.State != "stopped" {
		t.Fatal("reading events woke lease")
	}
}

func TestPersistedEventStreamStopsAfterLogoutAndResumesAtLastID(t *testing.T) {
	s, _ := eventFixture(t)
	task := submitFixture(t, s, "stream", "input")
	firstEvents, _ := s.Store.Events(context.Background(), "workspace", 0, 10)
	cursor := s.encodeCursor("owner", "workspace", firstEvents[0].Seq)
	if _, err := s.Store.ClaimRun(context.Background(), task.ID); err != nil {
		t.Fatal(err)
	}
	public := httptest.NewServer(s.Handler())
	defer public.Close()
	r, _ := http.NewRequest("GET", public.URL+"/api/v1/workspaces/workspace/events/stream", nil)
	r.Header.Set("Last-Event-ID", cursor)
	r.AddCookie(&http.Cookie{Name: auth.CookieName, Value: "owner-cookie"})
	client := &http.Client{Timeout: 15 * time.Second}
	response, err := client.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	scanner := bufio.NewScanner(response.Body)
	scanner.Buffer(make([]byte, 4096), 128<<10)
	gotStarted := false
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "data: ") {
			var event eventDTO
			if err = json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &event); err != nil {
				t.Fatal(err)
			}
			if event.Type != "run.started" {
				t.Fatal("Last-Event-ID replayed older event")
			}
			gotStarted = true
			break
		}
	}
	if !gotStarted {
		t.Fatal("missing durable started event")
	}
	gotHeartbeat := false
	for scanner.Scan() {
		if scanner.Text() == ": heartbeat" {
			gotHeartbeat = true
			break
		}
		if strings.HasPrefix(scanner.Text(), "data: ") {
			t.Fatal("event replayed while waiting for heartbeat")
		}
	}
	if !gotHeartbeat {
		t.Fatal("stream did not emit a bounded heartbeat")
	}
	if err = s.Store.Logout(context.Background(), auth.Hash("owner-cookie")); err != nil {
		t.Fatal(err)
	}
	revoked := false
	for scanner.Scan() {
		if strings.HasPrefix(scanner.Text(), "data: ") && strings.Contains(scanner.Text(), `"run.started"`) {
			t.Fatal("heartbeat replayed the previous event batch")
		}
		if scanner.Text() == "event: auth_required" {
			revoked = true
		}
	}
	if !revoked {
		t.Fatal("logout did not end subscription")
	}
	lease, _ := s.Store.Lease(context.Background(), "workspace")
	if lease.State != "stopped" {
		t.Fatal("SSE read woke lease")
	}
}

func TestSlowRunBodyRechecksRevokedSessionBeforeAdmission(t *testing.T) {
	s, n := eventFixture(t)
	started := make(chan struct{})
	public := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Body = &observedBody{ReadCloser: r.Body, started: started}
		s.Handler().ServeHTTP(w, r)
	}))
	defer public.Close()
	reader, writer := io.Pipe()
	defer reader.Close()
	defer writer.Close()
	r, _ := http.NewRequest("POST", public.URL+"/api/v1/workspaces/workspace/runs", reader)
	r.Header.Set("Idempotency-Key", "slow")
	r.AddCookie(&http.Cookie{Name: auth.CookieName, Value: "owner-cookie"})
	result := make(chan int, 1)
	go func() {
		response, err := public.Client().Do(r)
		if err != nil {
			result <- 0
			return
		}
		defer response.Body.Close()
		io.Copy(io.Discard, response.Body)
		result <- response.StatusCode
	}()
	writer.Write([]byte(`{"message":"`))
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("body not read")
	}
	if err := s.Store.Logout(context.Background(), auth.Hash("owner-cookie")); err != nil {
		t.Fatal(err)
	}
	writer.Write([]byte(`late"}`))
	writer.Close()
	select {
	case code := <-result:
		if code != 401 {
			t.Fatal(code)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("revoked body request did not finish")
	}
	if n.calls.Load() != 0 {
		t.Fatal("revoked session enqueued work")
	}
	events, _ := s.Store.Events(context.Background(), "workspace", 0, 10)
	if len(events) != 0 {
		t.Fatal("revoked session persisted acceptance")
	}
}
