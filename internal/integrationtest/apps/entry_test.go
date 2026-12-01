package apps_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/appentry"
	"gpuworks.ai/gpuworks/internal/testenv"
)

// pathApp serves its page below the base path the platform gives it and
// reads the identity secret.
const pathApp = `name: notes
x-gpuworks:
  schema: 2
  title: {en: Notes, zh: 笔记}
  description: {en: Notes below the console, zh: 控制台下的笔记}
services:
  web:
    image: example/notes:1
    command: ["notes", "--port", "${GPUWORKS_WEB_PORT:-8080}", "--base", "${GPUWORKS_BASE_PATH:-/}"]
    environment:
      IDENTITY_SECRET: ${GPUWORKS_IDENTITY_SECRET:-}
    x-gpuworks:
      web: {base_path: true}
`

// seenRequest is what the app saw of one request.
type seenRequest struct {
	path, cookie, authorization, identity string
}

// A trusted app that works below a base path is opened at /app/<name>/ on
// the console's own origin: a real server and an in-process agent run it,
// the request reaches its web port through the agent's tunnel with the path
// kept, without the console's session cookie, and with an identity the app
// verifies with the secret it was started with.
//
//	go test ./internal/integrationtest/apps/ -run TestPathEntryReachesTheApp -v
func TestPathEntryReachesTheApp(t *testing.T) {
	env := testenv.New(t)
	env.UseAppPorts()
	node := env.AddNode("apps-1")
	env.WaitNodeOnline(t, "apps-1")

	var mu sync.Mutex
	var started runtime.WorkloadSpec
	var seen []seenRequest
	node.Driver.AfterRun(func(s runtime.WorkloadSpec) {
		mu.Lock()
		started = s
		mu.Unlock()
	})
	node.Driver.SetEngineHandler(func(testenv.EngineInstance) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			seen = append(seen, seenRequest{r.URL.Path, r.Header.Get("Cookie"), r.Header.Get("Authorization"), r.Header.Get(appentry.IdentityHeader)})
			mu.Unlock()
			_, _ = io.WriteString(w, "<h1>notes at "+r.URL.Path+"</h1>")
		})
	})
	env.Eventually(t, 10*time.Second, func() bool {
		return slices.Contains(env.Hub().NodeCaps(node.UUID), proto.CapApps)
	})

	api := env.API(t)
	body, _ := json.Marshal(dto.AppImportRequest{Compose: pathApp, Trusted: true})
	resp, err := api.PostJSON("/api/v1/app-catalog", body)
	if err != nil {
		t.Fatal(err)
	}
	if imported := decode[dto.AppImportResult](t, resp, http.StatusCreated); imported.App.EntryMode != "path" {
		t.Fatalf("imported = %+v", imported.App)
	}
	resp, err = api.PostJSON("/api/v1/app-instances", []byte(`{"app":"notes","node_uuid":"`+node.UUID+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	created := decode[dto.AppInstance](t, resp, http.StatusCreated)
	if created.EntryPath != "/app/notes/" || created.EntryPort != 0 {
		t.Fatalf("created = %+v", created)
	}
	env.Eventually(t, 30*time.Second, func() bool {
		resp, err := api.Get("/api/v1/app-instances/" + created.ID)
		if err != nil {
			return false
		}
		return decode[dto.AppInstanceDetail](t, resp, http.StatusOK).State == proto.AppRunning
	})
	mu.Lock()
	secret, base := started.Env["IDENTITY_SECRET"], started.Cmd
	mu.Unlock()
	if len(secret) != 64 || !slices.Contains(base, "/app/notes") {
		t.Fatalf("started with secret %q, command %v", secret, base)
	}

	// The console's login sets the session cookie a browser sends to /app/.
	login, err := http.Post(env.URL()+"/api/v1/auth/login", "application/json",
		bytes.NewBufferString(`{"username":"admin","password":"`+testenv.AdminPassword+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	login.Body.Close()
	var session *http.Cookie
	for _, c := range login.Cookies() {
		if c.Name == "gpuworks_session" {
			session = c
		}
	}
	if session == nil {
		t.Fatalf("login set no session cookie: %v", login.Cookies())
	}

	get := func(path string, cookies ...*http.Cookie) *http.Response {
		t.Helper()
		req, _ := http.NewRequest(http.MethodGet, env.URL()+path, nil)
		req.Header.Set("Accept", "text/html")
		for _, c := range cookies {
			req.AddCookie(c)
		}
		client := &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	resp = get("/app/notes/")
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound || !strings.HasPrefix(resp.Header.Get("Location"), "/login?next=") {
		t.Fatalf("without a session: %d %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	resp = get("/app/notes/board", session, &http.Cookie{Name: "notes_view", Value: "grid"})
	page, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(page) != "<h1>notes at /app/notes/board</h1>" {
		t.Fatalf("app page: %d %s", resp.StatusCode, page)
	}

	mu.Lock()
	var got seenRequest
	for _, r := range seen {
		if r.path == "/app/notes/board" {
			got = r
		}
	}
	mu.Unlock()
	if got.cookie != "notes_view=grid" || got.authorization != "" {
		t.Fatalf("the app saw cookie %q authorization %q", got.cookie, got.authorization)
	}
	identity, err := appentry.VerifyIdentity(got.identity, secret, time.Now())
	if err != nil || identity.Username != "admin" || identity.Role != "admin" || identity.Instance != "notes" || identity.UserID == 0 {
		t.Fatalf("identity %+v, %v", identity, err)
	}
}
