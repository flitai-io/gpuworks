package apps_test

import (
	"encoding/json"
	"io"
	"net/http"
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

// benchRig is the bench app's instance on a real server with an in-process
// agent, and the platform API as the instance's resident service calls it.
type benchRig struct {
	env  *testenv.Env
	node *testenv.Node
	url  string
	tok  string
	sec  string
	inst dto.AppInstance
}

func newBenchRig(t *testing.T) *benchRig {
	t.Helper()
	env := testenv.New(t)
	env.UseAppPorts()
	node := env.AddNode("bench-1", testenv.WithGPUs(1, testenv.GPUSpec{}))
	env.WaitNodeOnline(t, "bench-1")
	env.WaitNodeGPUs(t, "bench-1", 1)
	var mu sync.Mutex
	resident := map[string]string{}
	node.Driver.AfterRun(func(s runtime.WorkloadSpec) {
		if strings.HasPrefix(s.Name, proto.AppContainerPrefix) {
			mu.Lock()
			resident = s.Env
			mu.Unlock()
		}
	})
	api := env.API(t)
	body, _ := json.Marshal(importRequest(t, benchApp, false))
	resp, err := api.PostJSON("/api/v1/app-catalog", body)
	if err != nil {
		t.Fatal(err)
	}
	decode[dto.AppImportResult](t, resp, http.StatusCreated)
	resp, err = api.PostJSON("/api/v1/app-instances", []byte(`{"app":"bench","node_uuid":"`+node.UUID+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	inst := decode[dto.AppInstance](t, resp, http.StatusCreated)
	env.Eventually(t, 30*time.Second, func() bool {
		resp, err := api.Get("/api/v1/app-instances/" + inst.ID)
		return err == nil && decode[dto.AppInstanceDetail](t, resp, http.StatusOK).State == proto.AppRunning
	})
	mu.Lock()
	defer mu.Unlock()
	return &benchRig{env: env, node: node, url: resident["PLATFORM_URL"], tok: resident["PLATFORM_TOKEN"],
		sec: resident["IDENTITY_SECRET"], inst: inst}
}

// call sends one platform API request as the resident service does.
func (r *benchRig) call(t *testing.T, method, path, payload string) (int, []byte) {
	t.Helper()
	var status int
	var raw []byte
	r.env.Eventually(t, 10*time.Second, func() bool {
		req, _ := http.NewRequest(method, r.url+path, strings.NewReader(payload))
		req.Header.Set("Authorization", "Bearer "+r.tok)
		now := time.Now()
		req.Header.Set(appentry.OnBehalfOfHeader, appentry.SignIdentity(appentry.Identity{UserID: 1, Username: "admin", Role: "admin",
			Instance: r.inst.Name, IssuedAt: now.Unix(), Expires: now.Add(appentry.IdentityTTL).Unix()}, r.sec))
		resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
		if err != nil {
			return false
		}
		defer resp.Body.Close()
		raw, _ = io.ReadAll(resp.Body)
		status = resp.StatusCode
		// The platform API's rate limit answers a fast poll with 429: wait
		// for the next second.
		return status != http.StatusTooManyRequests
	})
	return status, raw
}

func (r *benchRig) must(t *testing.T, method, path, payload string, want int) dto.AppWorkspace {
	t.Helper()
	status, raw := r.call(t, method, path, payload)
	if status != want {
		t.Fatalf("%s %s: %d %s", method, path, status, raw)
	}
	var ws dto.AppWorkspace
	_ = json.Unmarshal(raw, &ws)
	return ws
}

func (r *benchRig) get(t *testing.T, id string) dto.AppWorkspace {
	t.Helper()
	return r.must(t, http.MethodGet, "/v1/workspaces/"+id, "", http.StatusOK)
}

func (r *benchRig) waitState(t *testing.T, id, state string) dto.AppWorkspace {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		got := r.get(t, id)
		if got.State == state {
			return got
		}
		if time.Now().After(deadline) {
			t.Fatalf("workspace %s is not %s: %+v", id, state, got)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// Every start reaches the node and a recreate or a delete asked while the
// node is still stopping is queued, not refused: a start after the
// container failed (the node's body differs only by its start count) runs
// it again; a restart, whose stop and start the bus may merge into one
// body, stops and starts the container; a start right after a stop ends
// running; a recreate right after a stop is accepted and the node creates
// the new generation's container at the next start; a delete right after a
// stop removes it.
//
//	go test ./internal/integrationtest/apps/ -run TestWorkspaceTransitionsReachTheNode -v
func TestWorkspaceTransitionsReachTheNode(t *testing.T) {
	r := newBenchRig(t)
	container := func(id string) string { return proto.AppWorkspaceContainerPrefix + id }
	var mu sync.Mutex
	stops := map[string]int{}
	r.node.Driver.AfterStop(func(name string) {
		mu.Lock()
		stops[name]++
		mu.Unlock()
	})
	stopsOf := func(id string) int {
		mu.Lock()
		defer mu.Unlock()
		return stops[container(id)]
	}

	ws := r.must(t, http.MethodPost, "/v1/workspaces", `{"name":"lab","image":"busybox:1.36","ports":[{"name":"ssh","port":22,"protocol":"tcp"}]}`,
		http.StatusCreated)
	r.waitState(t, ws.ID, proto.WorkspaceRunning)

	// The container exits by itself: failed, and held failed by the node.
	r.node.Driver.Exit(container(ws.ID), 3)
	failed := r.waitState(t, ws.ID, proto.WorkspaceFailed)
	if failed.Failure == nil || failed.Failure.Code != proto.ErrorWorkspaceExited || failed.Desired != proto.WorkspaceDesiredRunning ||
		!hasAction(failed, "start") {
		t.Fatalf("failed workspace = %+v", failed)
	}
	// A start: its body differs only by the start count, and it runs again.
	r.must(t, http.MethodPost, "/v1/workspaces/"+ws.ID+"/start", "", http.StatusOK)
	r.waitState(t, ws.ID, proto.WorkspaceRunning)
	r.env.Eventually(t, 10*time.Second, func() bool {
		st, err := r.node.Driver.Status(t.Context(), container(ws.ID))
		return err == nil && st.Running
	})

	// A restart stops and starts the container.
	before := stopsOf(ws.ID)
	r.must(t, http.MethodPost, "/v1/workspaces/"+ws.ID+"/restart", "", http.StatusOK)
	r.env.Eventually(t, 30*time.Second, func() bool { return stopsOf(ws.ID) > before })
	r.waitState(t, ws.ID, proto.WorkspaceRunning)

	// A start right after a stop is taken and ends running.
	stopping := r.must(t, http.MethodPost, "/v1/workspaces/"+ws.ID+"/stop", "", http.StatusOK)
	if stopping.Desired != proto.WorkspaceDesiredStopped || !hasAction(stopping, "start") || !hasAction(stopping, "recreate") {
		t.Fatalf("stopping workspace = %+v", stopping)
	}
	started := r.must(t, http.MethodPost, "/v1/workspaces/"+ws.ID+"/start", "", http.StatusOK)
	if started.Desired != proto.WorkspaceDesiredRunning {
		t.Fatalf("start while stopping = %+v", started)
	}
	r.waitState(t, ws.ID, proto.WorkspaceRunning)

	// A recreate right after a stop is queued: accepted now, and the node
	// discards the old container once it stopped it.
	r.must(t, http.MethodPost, "/v1/workspaces/"+ws.ID+"/stop", "", http.StatusOK)
	recreated := r.must(t, http.MethodPost, "/v1/workspaces/"+ws.ID+"/recreate", `{"discard_changes":true}`, http.StatusOK)
	if recreated.Desired != proto.WorkspaceDesiredStopped {
		t.Fatalf("recreate while stopping = %+v", recreated)
	}
	r.waitState(t, ws.ID, proto.WorkspaceStopped)
	r.must(t, http.MethodPost, "/v1/workspaces/"+ws.ID+"/start", "", http.StatusOK)
	r.waitState(t, ws.ID, proto.WorkspaceRunning)
	row, err := r.env.Store().AppWorkspaceByID(ws.ID)
	if err != nil || row.Generation != 2 || !row.Created {
		t.Fatalf("recreated workspace row = %+v %v", row, err)
	}

	// A delete right after a stop removes it.
	r.must(t, http.MethodPost, "/v1/workspaces/"+ws.ID+"/stop", "", http.StatusOK)
	if status, raw := r.call(t, http.MethodDelete, "/v1/workspaces/"+ws.ID, ""); status != http.StatusNoContent {
		t.Fatalf("delete while stopping: %d %s", status, raw)
	}
	r.env.Eventually(t, 30*time.Second, func() bool {
		status, _ := r.call(t, http.MethodGet, "/v1/workspaces/"+ws.ID, "")
		return status == http.StatusNotFound
	})
	r.env.Eventually(t, 10*time.Second, func() bool {
		st, err := r.node.Driver.Status(t.Context(), container(ws.ID))
		return err == nil && !st.Exists
	})
}

func hasAction(ws dto.AppWorkspace, action string) bool {
	for _, a := range ws.Actions {
		if a == action {
			return true
		}
	}
	return false
}
