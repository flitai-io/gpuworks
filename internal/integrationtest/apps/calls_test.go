package apps_test

import (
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

// targetApp offers its runs as an API and reads the identity secret;
// callerApp calls other apps and has no web interface of its own.
const (
	targetApp = `name: runs
x-gpuworks:
  schema: 2
  title: {en: Runs, zh: 运行}
  description: {en: Offers its runs, zh: 提供运行记录}
services:
  web:
    image: example/runs:1
    command: ["runs", "--port", "${GPUWORKS_WEB_PORT:-8080}"]
    environment:
      IDENTITY_SECRET: ${GPUWORKS_IDENTITY_SECRET:-}
    x-gpuworks:
      web:
        pages:
          - {key: run, path: /run, title: {en: Run, zh: 运行}, params: [{name: id, type: string, required: true}]}
      api:
        - {name: runs, path: /api/runs, methods: [GET], title: {en: Runs, zh: 运行}}
`
	callerApp = `name: flows
x-gpuworks:
  schema: 2
  title: {en: Flows, zh: 流程}
  description: {en: Calls other apps, zh: 调用其他应用}
services:
  worker:
    image: example/flows:1
    environment:
      APPS_URL: ${GPUWORKS_APPS_URL:-}
      APPS_TOKEN: ${GPUWORKS_APPS_TOKEN:-}
    x-gpuworks:
      calls: true
`
)

// Two apps on one node: the caller's request to $GPUWORKS_APPS_URL/<target>
// reaches the target's web server through the platform (the caller's node
// endpoint, the hub, the target's tunnel) with an identity the target
// verifies; the directory lists the target; a stopped target answers its
// code; the caller's token does not open the model gateway.
//
//	go test ./internal/integrationtest/apps/ -run TestAppCallsAnotherApp -v
func TestAppCallsAnotherApp(t *testing.T) {
	env := testenv.New(t)
	env.UseAppPorts()
	node := env.AddNode("apps-1")
	env.WaitNodeOnline(t, "apps-1")

	var mu sync.Mutex
	started := map[string]runtime.WorkloadSpec{}
	var reached []*http.Request
	node.Driver.AfterRun(func(s runtime.WorkloadSpec) {
		mu.Lock()
		started[s.Name] = s
		mu.Unlock()
	})
	node.Driver.SetEngineHandler(func(testenv.EngineInstance) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			reached = append(reached, r.Clone(r.Context()))
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"runs":["r1"]}`)
		})
	})
	env.Eventually(t, 10*time.Second, func() bool {
		return slices.Contains(env.Hub().NodeCaps(node.UUID), proto.CapApps)
	})

	api := env.API(t)
	running := func(id string) bool {
		resp, err := api.Get("/api/v1/app-instances/" + id)
		return err == nil && decode[dto.AppInstanceDetail](t, resp, http.StatusOK).State == proto.AppRunning
	}
	var created []dto.AppInstance
	for _, compose := range []string{targetApp, callerApp} {
		body, _ := json.Marshal(dto.AppImportRequest{Compose: compose})
		resp, err := api.PostJSON("/api/v1/app-catalog", body)
		if err != nil {
			t.Fatal(err)
		}
		app := decode[dto.AppImportResult](t, resp, http.StatusCreated).App
		resp, err = api.PostJSON("/api/v1/app-instances", []byte(`{"app":"`+app.Name+`","node_uuid":"`+node.UUID+`"}`))
		if err != nil {
			t.Fatal(err)
		}
		created = append(created, decode[dto.AppInstance](t, resp, http.StatusCreated))
	}
	target, caller := created[0], created[1]
	if caller.GatewayPort == 0 || caller.WebPort != 0 {
		t.Fatalf("caller = %+v", caller)
	}
	env.Eventually(t, 30*time.Second, func() bool { return running(target.ID) && running(caller.ID) })

	mu.Lock()
	callerEnv := started[proto.AppContainerPrefix+caller.ID].Env
	secret := started[proto.AppContainerPrefix+target.ID].Env["IDENTITY_SECRET"]
	mu.Unlock()
	appsURL, token := callerEnv["APPS_URL"], callerEnv["APPS_TOKEN"]
	if !strings.HasPrefix(appsURL, "http://127.0.0.1:") || !strings.HasSuffix(appsURL, "/apps") || !strings.HasPrefix(token, appentry.CallTokenPrefix) || len(secret) != 64 {
		t.Fatalf("caller env %v, target secret %q", callerEnv, secret)
	}

	call := func(path, bearer string) (int, string) {
		t.Helper()
		var status int
		var body string
		env.Eventually(t, 10*time.Second, func() bool {
			req, _ := http.NewRequest(http.MethodGet, appsURL+path, nil)
			req.Header.Set("Authorization", "Bearer "+bearer)
			req.Header.Set("Cookie", "gpuworks_session=stolen")
			resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
			if err != nil {
				return false
			}
			defer resp.Body.Close()
			raw, _ := io.ReadAll(resp.Body)
			status, body = resp.StatusCode, string(raw)
			return true
		})
		return status, body
	}

	status, body := call("/runs/api/runs?limit=5", token)
	if status != http.StatusOK || body != `{"runs":["r1"]}` {
		t.Fatalf("call: %d %s", status, body)
	}
	mu.Lock()
	var got *http.Request
	for _, r := range reached {
		if r.URL.Path == "/api/runs" {
			got = r
		}
	}
	mu.Unlock()
	if got == nil || got.URL.RawQuery != "limit=5" || got.Header.Get("Authorization") != "" || got.Header.Get("Cookie") != "" {
		t.Fatalf("the target saw %+v", got)
	}
	identity, err := appentry.VerifyIdentity(got.Header.Get(appentry.IdentityHeader), secret, time.Now())
	if err != nil || identity.Subject != appentry.SubjectApp || identity.App != "flows" || identity.From != "flows" || identity.Instance != "runs" || identity.UserID != 0 {
		t.Fatalf("identity %+v %v", identity, err)
	}

	status, body = call("/", token)
	var dir dto.List[dto.AppDirectoryEntry]
	if status != http.StatusOK || json.Unmarshal([]byte(body), &dir) != nil || len(dir.Items) != 1 || dir.Items[0].Name != "runs" ||
		!dir.Items[0].Running || dir.Items[0].Pages[0].OpenURL != "/apps/open/runs/run" {
		t.Fatalf("directory: %d %s", status, body)
	}
	if status, body := call("/runs/api/runs", "wrong"); status != http.StatusUnauthorized || !strings.Contains(body, "APP_CALL_TOKEN_INVALID") {
		t.Fatalf("a wrong token: %d %s", status, body)
	}
	// The apps token is no gateway key, and the caller asked for no models.
	gateway := strings.TrimSuffix(appsURL, "/apps") + "/v1/models"
	req, _ := http.NewRequest(http.MethodGet, gateway, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	if resp, err := http.DefaultClient.Do(req); err != nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("the apps token on /v1: %v %v", resp, err)
	} else {
		resp.Body.Close()
	}

	// A stopped target answers its code; the caller copes with it.
	resp, err := api.PostJSON("/api/v1/app-instances/"+target.ID+"/stop", nil)
	if err != nil {
		t.Fatal(err)
	}
	decode[struct{}](t, resp, http.StatusNoContent)
	env.Eventually(t, 20*time.Second, func() bool {
		status, body := call("/runs/api/runs", token)
		return status == http.StatusServiceUnavailable && strings.Contains(body, `"code":"APP_CALL_NOT_RUNNING"`)
	})
	if status, body := call("/gone/api/runs", token); status != http.StatusNotFound || !strings.Contains(body, "APP_INSTANCE_NAME_UNKNOWN") {
		t.Fatalf("an unknown target: %d %s", status, body)
	}
}
