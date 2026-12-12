package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/store"
)

type routingRig struct {
	*tokenRig
	monitor        *fakeMonitorService
	single, multi  *store.Deployment
	multiInstances []string
}

func newRoutingRig(t *testing.T) *routingRig {
	t.Helper()
	monitor := &fakeMonitorService{routingApplicable: true}
	rig := newTokenRig(t, func(d *Deps) { d.Monitor = monitor })
	t.Cleanup(func() { _ = rig.st.Close() })
	create := func(name string, replicas int) *store.Deployment {
		dep, err := createDeployment(rig.st, &store.Deployment{Name: name, ServedName: name, Engine: "vllm", Replicas: replicas, NNodes: 1, State: store.DeployActive})
		if err != nil {
			t.Fatal(err)
		}
		return dep
	}
	out := &routingRig{tokenRig: rig, monitor: monitor, single: create("single", 1), multi: create("multi", 3)}
	for _, uuid := range []string{"m-a", "m-b", "m-c"} {
		if _, err := rig.st.CreateInstance(&store.Instance{UUID: uuid, DeploymentID: out.multi.ID, NodeID: 1, State: proto.InstRunning}); err != nil {
			t.Fatal(err)
		}
		out.multiInstances = append(out.multiInstances, uuid)
	}
	return out
}

func (r *routingRig) json(method, path, body string, want int) map[string]any {
	r.t.Helper()
	rec := r.do(r.session, method, path, body)
	if rec.Code != want {
		r.t.Fatalf("%s %s = %d %s, want %d", method, path, rec.Code, rec.Body, want)
	}
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return out
}

func wantCode(t *testing.T, body map[string]any, code string, params map[string]any) {
	t.Helper()
	if body["code"] != code {
		t.Fatalf("code %v, want %s (%v)", body["code"], code, body)
	}
	got, _ := body["params"].(map[string]any)
	for k, v := range params {
		if got[k] != v {
			t.Fatalf("params %v, want %s=%v", got, k, v)
		}
	}
}

// The settings read is the platform rules, the bounds and presets the
// console's inputs take, and the caller's deployments that set their own,
// exactly as on the wire.
func TestGatewayRoutingSettingsWire(t *testing.T) {
	rig := newRoutingRig(t)
	rec := rig.do(rig.session, http.MethodGet, "/api/v1/gateway-routing", "")
	const want = `{"rules":{"slow_start":{"enabled":true,"window_seconds":60,"initial_concurrency":1},"slow_replica":{"enabled":false,"preset":"standard","threshold":2,"keep_percent":25}},` +
		`"dictionary":{"window_seconds":{"min":10,"max":600,"default":60},"initial_concurrency":{"min":1,"max":64,"default":1},"threshold":{"min":1.3,"max":5,"default":2},"keep_percent":{"min":5,"max":90,"default":25},` +
		`"presets":[{"value":"loose","threshold":3,"keep_percent":50},{"value":"standard","threshold":2,"keep_percent":25},{"value":"strict","threshold":1.5,"keep_percent":10}],"recovery_seconds":60,"min_samples":20,"limit_max":4096},"overrides":[]}`
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != want {
		t.Fatalf("GET = %d\n%s\nwant\n%s", rec.Code, rec.Body, want)
	}
}

func TestGatewayRoutingSettingsSaveAndRefuse(t *testing.T) {
	rig := newRoutingRig(t)
	body := `{"slow_start":{"enabled":true,"window_seconds":120,"initial_concurrency":2},"slow_replica":{"enabled":true,"preset":"strict"}}`
	out := rig.json(http.MethodPut, "/api/v1/gateway-routing", body, http.StatusOK)
	rules := out["rules"].(map[string]any)
	if ss := rules["slow_start"].(map[string]any); ss["window_seconds"] != 120.0 {
		t.Fatalf("saved %v", rules)
	}
	if sr := rules["slow_replica"].(map[string]any); sr["threshold"] != 1.5 || sr["keep_percent"] != 10.0 {
		t.Fatalf("strict preset not written out: %v", sr)
	}
	if again := rig.json(http.MethodGet, "/api/v1/gateway-routing", "", http.StatusOK); again["rules"].(map[string]any)["slow_start"].(map[string]any)["window_seconds"] != 120.0 {
		t.Fatal("the save did not stick")
	}
	refused := rig.json(http.MethodPut, "/api/v1/gateway-routing", `{"slow_start":{"enabled":true,"window_seconds":601,"initial_concurrency":1},"slow_replica":{"preset":"standard"}}`, http.StatusBadRequest)
	wantCode(t, refused, ErrorRoutingValueOutOfRange, map[string]any{"field": "slow_start.window_seconds", "min": 10.0, "max": 600.0})
	refused = rig.json(http.MethodPut, "/api/v1/gateway-routing", `{"slow_start":{"window_seconds":60,"initial_concurrency":1},"slow_replica":{"preset":"fast"}}`, http.StatusBadRequest)
	wantCode(t, refused, ErrorRoutingValueInvalid, map[string]any{"field": "slow_replica.preset"})
	if again := rig.json(http.MethodGet, "/api/v1/gateway-routing", "", http.StatusOK); again["rules"].(map[string]any)["slow_start"].(map[string]any)["window_seconds"] != 120.0 {
		t.Fatal("a refused save changed the rules")
	}
	rig.json(http.MethodPut, "/api/v1/gateway-routing", `{"slow_start":{},"surprise":1}`, http.StatusBadRequest)
}

func TestDeploymentRoutingReadsRulesAndObservation(t *testing.T) {
	rig := newRoutingRig(t)
	share := 62.5
	rig.monitor.routing = &dto.RoutingObservation{Replicas: []dto.RoutingReplica{{InstanceUUID: "m-a", State: "serving", SharePct: &share, Control: dto.RoutingControl{Mode: "normal"}}}, Share: []dto.MonitorSeries{}, Events: []dto.RoutingEvent{}}
	single := rig.do(rig.session, http.MethodGet, schedPath(rig.single, "routing"), "")
	if single.Code != http.StatusOK || strings.TrimSpace(single.Body.String()) != `{"applicable":false,"policy":"least_request"}` {
		t.Fatalf("single replica = %d %s", single.Code, single.Body)
	}
	out := rig.json(http.MethodGet, schedPath(rig.multi, "routing"), "", http.StatusOK)
	if out["applicable"] != true || out["rules"].(map[string]any)["slow_start_source"] != "platform" || len(out["override"].(map[string]any)) != 0 {
		t.Fatalf("multi = %v", out)
	}
	replicas := out["observation"].(map[string]any)["replicas"].([]any)
	if len(replicas) != 1 || replicas[0].(map[string]any)["share_pct"] != 62.5 {
		t.Fatalf("observation = %v", out["observation"])
	}
	if rec := rig.do(rig.session, http.MethodGet, "/api/v1/deployments/999/routing", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("missing deployment = %d", rec.Code)
	}
}

func TestDeploymentRoutingRulesSaveOnlyWhereTheyApply(t *testing.T) {
	rig := newRoutingRig(t)
	body := `{"slow_replica":{"enabled":true,"preset":"custom","threshold":1.8,"keep_percent":30}}`
	wantCode(t, rig.json(http.MethodPut, schedPath(rig.single, "routing/rules"), body, http.StatusConflict), ErrorRoutingNotApplicable, map[string]any{"deployment": float64(rig.single.ID)})
	out := rig.json(http.MethodPut, schedPath(rig.multi, "routing/rules"), body, http.StatusOK)
	rules := out["rules"].(map[string]any)
	if rules["slow_replica_source"] != "deployment" || rules["slow_start_source"] != "platform" || rules["slow_replica"].(map[string]any)["threshold"] != 1.8 {
		t.Fatalf("saved %v", out)
	}
	if dep, _ := rig.st.GetDeployment(rig.multi.ID); dep.RoutingOverride().SlowReplica == nil {
		t.Fatal("not stored")
	}
	settings := rig.json(http.MethodGet, "/api/v1/gateway-routing", "", http.StatusOK)
	if rows := settings["overrides"].([]any); len(rows) != 1 || rows[0].(map[string]any)["name"] != "multi" {
		t.Fatalf("overrides %v", settings["overrides"])
	}
	wantCode(t, rig.json(http.MethodPut, schedPath(rig.multi, "routing/rules"), `{"slow_replica":{"preset":"custom","threshold":9,"keep_percent":30}}`, http.StatusBadRequest),
		ErrorRoutingValueOutOfRange, map[string]any{"field": "slow_replica.threshold"})
	rig.json(http.MethodPut, schedPath(rig.multi, "routing/rules"), `{}`, http.StatusOK)
	if dep, _ := rig.st.GetDeployment(rig.multi.ID); !dep.RoutingOverride().IsZero() {
		t.Fatal("an empty body did not follow the platform again")
	}
}

func TestInstanceRoutingControl(t *testing.T) {
	rig := newRoutingRig(t)
	rig.monitor.routingReplicas = []dto.RoutingReplica{{InstanceUUID: "m-a", RunSlots: 16}, {InstanceUUID: "m-b", RunSlots: 16}, {InstanceUUID: "m-c", RunSlots: 16}}
	path := func(uuid string) string { return "/api/v1/instances/" + uuid + "/routing" }
	if rec := rig.do(rig.session, http.MethodPut, path("m-a"), `{"mode":"limit","limit":8}`); rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"mode":"limit","limit":8}` {
		t.Fatalf("limit = %d %s", rec.Code, rec.Body)
	}
	wantCode(t, rig.json(http.MethodPut, path("m-a"), `{"mode":"limit","limit":17}`, http.StatusBadRequest), ErrorRoutingValueOutOfRange, map[string]any{"field": "limit", "max": 16.0})
	wantCode(t, rig.json(http.MethodPut, path("m-a"), `{"mode":"stop"}`, http.StatusBadRequest), ErrorRoutingValueInvalid, map[string]any{"field": "mode"})
	rig.json(http.MethodPut, path("m-b"), `{"mode":"pause"}`, http.StatusOK)
	rig.json(http.MethodPut, path("m-c"), `{"mode":"pause"}`, http.StatusOK)
	// m-a is the last replica taking requests.
	wantCode(t, rig.json(http.MethodPut, path("m-a"), `{"mode":"pause"}`, http.StatusConflict), ErrorRoutingLastReplica, map[string]any{"instance": "m-a"})
	if rec := rig.do(rig.session, http.MethodPut, path("m-a"), `{"mode":"pause","force":true}`); rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"mode":"pause"}` {
		t.Fatalf("forced pause = %d %s", rec.Code, rec.Body)
	}
	rig.json(http.MethodPut, path("m-b"), `{"mode":"normal"}`, http.StatusOK)
	if inst, _ := rig.st.InstanceByUUID("m-b"); inst.RoutePaused || inst.RouteMaxInflight != 0 {
		t.Fatalf("m-b after normal: %+v", inst)
	}
	if rec := rig.do(rig.session, http.MethodPut, path("nope"), `{"mode":"pause"}`); rec.Code != http.StatusNotFound {
		t.Fatalf("missing instance = %d", rec.Code)
	}
}

func TestRoutingPreviews(t *testing.T) {
	rig := newRoutingRig(t)
	ttft := func(v float64) *float64 { return &v }
	rig.monitor.routingReplicas = []dto.RoutingReplica{
		{InstanceUUID: "m-a", TTFTMs: ttft(400), TTFTSamples: 30}, {InstanceUUID: "m-b", TTFTMs: ttft(420), TTFTSamples: 30}, {InstanceUUID: "m-c", TTFTMs: ttft(1000), TTFTSamples: 30},
	}
	out := rig.json(http.MethodPost, "/api/v1/gateway-routing/preview", `{"slow_start":{"window_seconds":60,"initial_concurrency":1},"slow_replica":{"enabled":true,"preset":"standard"}}`, http.StatusOK)
	slow := out["slow"].([]any)
	if out["deployments"] != 1.0 || len(slow) != 1 || slow[0].(map[string]any)["instance_uuid"] != "m-c" || slow[0].(map[string]any)["deployment"] != "multi" {
		t.Fatalf("platform preview %v", out)
	}
	judged := rig.json(http.MethodPost, schedPath(rig.multi, "routing/rules/preview"), `{"slow_replica":{"enabled":true,"preset":"loose"}}`, http.StatusOK)["replicas"].([]any)
	if len(judged) != 3 || judged[2].(map[string]any)["slow"] != false || judged[2].(map[string]any)["compared"] != true {
		t.Fatalf("deployment preview %v", judged)
	}
	wantCode(t, rig.json(http.MethodPost, schedPath(rig.single, "routing/rules/preview"), `{}`, http.StatusConflict), ErrorRoutingNotApplicable, nil)
}
