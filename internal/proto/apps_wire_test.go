package proto

import (
	"encoding/json"
	"reflect"
	"testing"
)

// The app desired state as the server writes it: every key spelled as the
// wire spells it, optional ones left out when empty.
func TestAppDesiredStateWireRoundTrip(t *testing.T) {
	raw := `{"id":"app-0123456789ab","app":"evalscope","running":true,"generation":3,"image":"example/eval:1",` +
		`"image_pull_candidates":[{"ref":"mirror.example/eval:1"}],"entrypoint":["/bin/sh","-c"],"command":["serve"],` +
		`"env":{"A":"1"},"mounts":[{"storage_id":7,"rel":"apps/eval/data","target":"/data","read_only":true}],` +
		`"web_port":30001,"health_path":"/healthz","gateway_port":30002,"sandbox":true,` +
		`"sandbox_limits":{"memory_bytes":1073741824,"nano_cpus":2000000000,"pids_limit":512,"max_containers":4}}`
	var got AppDesiredState
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatal(err)
	}
	want := AppDesiredState{
		ID: "app-0123456789ab", App: "evalscope", Running: true, Generation: 3, Image: "example/eval:1",
		ImagePullCandidates: []ImagePullCandidate{{Ref: "mirror.example/eval:1"}},
		Entrypoint:          []string{"/bin/sh", "-c"}, Command: []string{"serve"}, Env: map[string]string{"A": "1"},
		Mounts:  []AppMount{{StorageID: 7, Rel: "apps/eval/data", Target: "/data", ReadOnly: true}},
		WebPort: 30001, HealthPath: "/healthz", GatewayPort: 30002, Sandbox: true,
		SandboxLimits: &SandboxLimits{MemoryBytes: 1 << 30, NanoCPUs: 2e9, PidsLimit: 512, MaxContainers: 4},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("decoded = %#v", got)
	}
	out, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	var back AppDesiredState
	if err := json.Unmarshal(out, &back); err != nil || !reflect.DeepEqual(back, want) {
		t.Fatalf("round trip = %#v, %v (%s)", back, err, out)
	}

	minimal, err := json.Marshal(AppDesiredState{ID: "app-0123456789ab", App: "x", Image: "i"})
	if err != nil {
		t.Fatal(err)
	}
	if string(minimal) != `{"id":"app-0123456789ab","app":"x","running":false,"generation":0,"image":"i"}` {
		t.Fatalf("minimal wire = %s", minimal)
	}
}

func TestAppStatusWire(t *testing.T) {
	failed, err := json.Marshal(AppStatus{ID: "app-0123456789ab", State: AppFailed, Generation: 2, Code: ErrorAppPortInUse, Message: "port 30001 is already in use on this node"})
	if err != nil {
		t.Fatal(err)
	}
	if string(failed) != `{"id":"app-0123456789ab","state":"failed","generation":2,"code":"APP_PORT_IN_USE","message":"port 30001 is already in use on this node"}` {
		t.Fatalf("failed wire = %s", failed)
	}
	waiting, err := json.Marshal(AppStatus{ID: "app-0123456789ab", State: AppStarting, Generation: 2, Step: AppStepAwaitingHealth,
		Probe: &AppProbe{Status: 401}, Message: "waiting for the app to answer /healthz on port 30001 (last: HTTP 401)"})
	if err != nil {
		t.Fatal(err)
	}
	if string(waiting) != `{"id":"app-0123456789ab","state":"starting","generation":2,"message":"waiting for the app to answer /healthz on port 30001 (last: HTTP 401)","step":"awaiting_health","probe":{"status":401}}` {
		t.Fatalf("waiting wire = %s", waiting)
	}
	unhealthy, err := json.Marshal(AppStatus{ID: "app-0123456789ab", State: AppFailed, Code: ErrorAppUnhealthy, Probe: &AppProbe{Error: AppProbeRefused}})
	if err != nil {
		t.Fatal(err)
	}
	if string(unhealthy) != `{"id":"app-0123456789ab","state":"failed","code":"APP_UNHEALTHY","probe":{"error":"connection_refused"}}` {
		t.Fatalf("unhealthy wire = %s", unhealthy)
	}
	pulling, err := json.Marshal(AppStatus{ID: "app-0123456789ab", State: AppPulling, Progress: 0.5, BytesDone: 5, BytesTotal: 10,
		Sandbox: &AppSandboxStatus{Available: false, Reason: "runtime nerdctl has no Docker API"}})
	if err != nil {
		t.Fatal(err)
	}
	if string(pulling) != `{"id":"app-0123456789ab","state":"pulling","progress":0.5,"bytes_done":5,"bytes_total":10,"sandbox":{"available":false,"reason":"runtime nerdctl has no Docker API","containers":0,"memory_bytes":0}}` {
		t.Fatalf("pulling wire = %s", pulling)
	}
}

func TestStateCarriesApps(t *testing.T) {
	var su StateUpdate
	if err := json.Unmarshal([]byte(`{"image_refs":[],"apps":[{"id":"app-0123456789ab","running":true}],"removed_apps":["app-ba9876543210"]}`), &su); err != nil {
		t.Fatal(err)
	}
	if len(su.Apps) != 1 || su.Apps[0].ID != "app-0123456789ab" || !su.Apps[0].Running || !reflect.DeepEqual(su.RemovedApps, []string{"app-ba9876543210"}) {
		t.Fatalf("update = %#v", su)
	}
	var ds DesiredState
	if err := json.Unmarshal([]byte(`{"instances":[],"model_files":[],"storages":[],"apps":[{"id":"app-0123456789ab"}]}`), &ds); err != nil {
		t.Fatal(err)
	}
	if len(ds.Apps) != 1 || ds.Apps[0].ID != "app-0123456789ab" {
		t.Fatalf("sync = %#v", ds)
	}
	empty, err := json.Marshal(StateUpdate{ImageRefs: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	if string(empty) != `{"image_refs":[]}` {
		t.Fatalf("an update without apps carries app keys: %s", empty)
	}
}
