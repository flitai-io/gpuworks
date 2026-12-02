package apps_test

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/internal/appspec"
	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/appentry"
	"gpuworks.ai/gpuworks/internal/server/appplatform"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
	"gpuworks.ai/gpuworks/internal/testenv"
)

// suiteApp drives its own job runs through the platform API: a resident
// service with a web interface (for the identity secret) and the platform
// API, and a one-card job.
const suiteApp = `name: suite
x-gpuworks:
  schema: 2
  title: {en: Suite, zh: 套件}
  description: {en: Runs its own jobs, zh: 自己发起任务}
services:
  web:
    image: example/suite:1
    command: ["suite", "--port", "${GPUWORKS_WEB_PORT:-8080}"]
    environment:
      IDENTITY_SECRET: ${GPUWORKS_IDENTITY_SECRET:-}
      PLATFORM_URL: ${GPUWORKS_PLATFORM_URL:-}
      PLATFORM_TOKEN: ${GPUWORKS_PLATFORM_TOKEN:-}
    x-gpuworks:
      web: {}
      platform: [jobs]
  check:
    image: example/check:1
    profiles: [job]
    x-gpuworks:
      job:
        title: {en: Check, zh: 检查}
        gpus: {min: 1}
`

// The resident container of an app granted the platform API fans out a
// group of runs over its node's idle cards through $GPUWORKS_PLATFORM_URL,
// on behalf of the administrator it serves; lists and summarizes the group;
// a run's result file reaches the run and the node's read model; the group
// is canceled at once; with the grant gone the API refuses it with its
// code.
//
//	go test ./internal/integrationtest/apps/ -run TestAppRunsItsOwnJobsThroughThePlatform -v
func TestAppRunsItsOwnJobsThroughThePlatform(t *testing.T) {
	env := testenv.New(t)
	env.UseAppPorts()
	node := env.AddNode("suite-1", testenv.WithGPUs(2, testenv.GPUSpec{}))
	env.WaitNodeOnline(t, "suite-1")
	env.WaitNodeGPUs(t, "suite-1", 2)
	var mu sync.Mutex
	started := map[string]runtime.WorkloadSpec{}
	node.Driver.AfterRun(func(s runtime.WorkloadSpec) {
		mu.Lock()
		started[s.Name] = s
		mu.Unlock()
	})
	node.Driver.SetEngineHandler(func(testenv.EngineInstance) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	})
	env.Eventually(t, 10*time.Second, func() bool {
		return slices.Contains(env.Hub().NodeCaps(node.UUID), proto.CapAppJobs)
	})
	api := env.API(t)

	// Without the grant the import is refused; with it the app installs.
	body, _ := json.Marshal(dto.AppImportRequest{Compose: suiteApp, Grants: []string{}})
	resp, err := api.PostJSON("/api/v1/app-catalog", body)
	if err != nil {
		t.Fatal(err)
	}
	if refused := decode[struct {
		Code    string   `json:"code"`
		Missing []string `json:"missing"`
	}](t, resp, http.StatusConflict); refused.Code != "APP_GRANTS_MISSING" || !slices.Equal(refused.Missing, []string{appspec.CapPlatformJobs}) {
		t.Fatalf("ungranted import = %+v", refused)
	}
	body, _ = json.Marshal(importRequest(t, suiteApp, false))
	resp, err = api.PostJSON("/api/v1/app-catalog", body)
	if err != nil {
		t.Fatal(err)
	}
	decode[dto.AppImportResult](t, resp, http.StatusCreated)
	resp, err = api.PostJSON("/api/v1/app-instances", []byte(`{"app":"suite","node_uuid":"`+node.UUID+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	inst := decode[dto.AppInstance](t, resp, http.StatusCreated)
	env.Eventually(t, 30*time.Second, func() bool {
		resp, err := api.Get("/api/v1/app-instances/" + inst.ID)
		return err == nil && decode[dto.AppInstanceDetail](t, resp, http.StatusOK).State == proto.AppRunning
	})
	mu.Lock()
	residentEnv := started[proto.AppContainerPrefix+inst.ID].Env
	mu.Unlock()
	url, token, secret := residentEnv["PLATFORM_URL"], residentEnv["PLATFORM_TOKEN"], residentEnv["IDENTITY_SECRET"]
	if !strings.HasPrefix(url, "http://127.0.0.1:") || !strings.HasSuffix(url, "/platform") || !strings.HasPrefix(token, appplatform.TokenPrefix) {
		t.Fatalf("resident env %v", residentEnv)
	}

	call := func(method, path, payload string, header map[string]string) (int, []byte) {
		t.Helper()
		var status int
		var raw []byte
		env.Eventually(t, 10*time.Second, func() bool {
			req, _ := http.NewRequest(method, url+path, strings.NewReader(payload))
			req.Header.Set("Authorization", "Bearer "+token)
			for k, v := range header {
				req.Header.Set(k, v)
			}
			resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
			if err != nil {
				return false
			}
			defer resp.Body.Close()
			raw, _ = io.ReadAll(resp.Body)
			status = resp.StatusCode
			return true
		})
		return status, raw
	}

	// The app serves the administrator: it forwards the identity the entry
	// signed for this instance.
	now := time.Now()
	onBehalf := appentry.SignIdentity(appentry.Identity{UserID: 1, Username: "admin", Role: "admin", Instance: inst.Name,
		IssuedAt: now.Unix(), Expires: now.Add(appentry.IdentityTTL).Unix()}, secret)
	status, raw := call(http.MethodGet, "/v1/nodes", "", nil)
	var nodes dto.List[dto.AppPlatformNode]
	if status != http.StatusOK || json.Unmarshal(raw, &nodes) != nil || len(nodes.Items) != 1 || len(nodes.Items[0].GPUs) != 2 {
		t.Fatalf("nodes: %d %s", status, raw)
	}
	var runs []dto.AppJobRun
	for i := 0; i < 2; i++ {
		status, raw = call(http.MethodPost, "/v1/job-runs", `{"job":"check","gpus":{"rule":"count","count":1},"group":"sweep-1"}`,
			map[string]string{appentry.OnBehalfOfHeader: onBehalf})
		var run dto.AppJobRun
		if status != http.StatusCreated || json.Unmarshal(raw, &run) != nil || run.CreatedVia != "app" || run.CreatedBy == nil ||
			run.CreatedBy.ID != 1 || run.Group != "sweep-1" || len(run.GPUIndexes) != 1 {
			t.Fatalf("run %d: %d %s", i, status, raw)
		}
		runs = append(runs, run)
	}
	if runs[0].GPUIndexes[0] == runs[1].GPUIndexes[0] {
		t.Fatalf("both runs took card %d", runs[0].GPUIndexes[0])
	}
	if status, raw = call(http.MethodPost, "/v1/job-runs", `{"job":"check","gpus":{"rule":"all_idle"},"group":"sweep-1"}`, nil); status != http.StatusConflict ||
		!strings.Contains(string(raw), `"code":"APP_JOB_CARDS_SHORT"`) {
		t.Fatalf("no card left: %d %s", status, raw)
	}
	status, raw = call(http.MethodGet, "/v1/job-runs?group=sweep-1", "", nil)
	var page dto.CursorPage[dto.AppJobRun]
	if status != http.StatusOK || json.Unmarshal(raw, &page) != nil || len(page.Items) != 2 {
		t.Fatalf("group list: %d %s", status, raw)
	}

	// The first run writes a result about its card and exits 0.
	first := proto.AppJobContainerPrefix + runs[0].ID
	env.Eventually(t, 30*time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		_, ok := started[first]
		return ok
	})
	mu.Lock()
	spec := started[first]
	mu.Unlock()
	if spec.Env["GPUWORKS_GPU_INDEXES"] == "" || spec.Env["GPUWORKS_NODE_NAME"] == "" || spec.Env["GPUWORKS_RESULT_FILE"] != proto.AppJobResultDir+"/result.json" {
		t.Fatalf("job env %v", spec.Env)
	}
	result := `{"schema":1,"verdict":"pass","headline":{"label":{"en":"Checked"},"value":1},` +
		`"checks":[{"id":"card","status":"pass","entity":{"kind":"gpu","gpu_index":` + spec.Env["GPUWORKS_GPU_INDEXES"] + `}}]}`
	for _, m := range spec.Mounts {
		if m.Target == proto.AppJobResultDir {
			if err := os.WriteFile(filepath.Join(m.Source, "result.json"), []byte(result), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	node.Driver.Exit(first, 0)
	var done dto.AppJobRun
	env.Eventually(t, 30*time.Second, func() bool {
		status, raw := call(http.MethodGet, "/v1/job-runs/"+runs[0].ID, "", nil)
		return status == http.StatusOK && json.Unmarshal(raw, &done) == nil && done.State == proto.AppJobSucceeded
	})
	if done.Result == nil || done.Result.Verdict != "pass" || len(done.Result.Checks) != 1 || done.Result.Checks[0].Entity == nil {
		t.Fatalf("result = %+v", done.Result)
	}
	resp, err = api.Get("/api/v1/nodes/" + node.UUID + "/job-results")
	if err != nil {
		t.Fatal(err)
	}
	if results := decode[dto.AppNodeJobResults](t, resp, http.StatusOK); len(results.GPUs) != 1 || results.GPUs[0].RunID != runs[0].ID ||
		results.GPUs[0].InstanceName != inst.Name {
		t.Fatalf("node results = %+v", results)
	}

	// Cancel the group: the run left is asked to end.
	status, raw = call(http.MethodPost, "/v1/job-run-groups/sweep-1/cancel", "", nil)
	if status != http.StatusOK || !strings.Contains(string(raw), runs[1].ID) {
		t.Fatalf("group cancel: %d %s", status, raw)
	}
	env.Eventually(t, 30*time.Second, func() bool {
		status, raw := call(http.MethodGet, "/v1/job-run-groups/sweep-1", "", nil)
		var g dto.AppJobRunGroup
		return status == http.StatusOK && json.Unmarshal(raw, &g) == nil && g.Active == 0 && g.Total == 2
	})

	// Another token, and the grant withdrawn: refused with their codes.
	saved := token
	token = "gwapps_" + strings.TrimPrefix(token, appplatform.TokenPrefix)
	if status, raw = call(http.MethodGet, "/v1/nodes", "", nil); status != http.StatusUnauthorized || !strings.Contains(string(raw), "APP_PLATFORM_TOKEN_INVALID") {
		t.Fatalf("a wrong token: %d %s", status, raw)
	}
	token = saved
	if err := env.Store().DB().Exec(`DELETE FROM app_grants WHERE app = ? AND capability = ?`, "suite", appspec.CapPlatformJobs).Error; err != nil {
		t.Fatal(err)
	}
	env.Store().Bus.PublishChange(approw.Topic, approw.CatalogKey("suite"), approw.ChangeInstalled)
	env.Eventually(t, 10*time.Second, func() bool {
		status, raw := call(http.MethodGet, "/v1/nodes", "", nil)
		return status == http.StatusForbidden && strings.Contains(string(raw), `"code":"APP_GRANT_MISSING"`)
	})
}
