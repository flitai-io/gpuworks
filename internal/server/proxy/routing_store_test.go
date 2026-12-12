package proxy

import (
	"encoding/json"
	"net/http"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/monitorapi"
	"gpuworks.ai/gpuworks/internal/server/proxy/plane"
	"gpuworks.ai/gpuworks/internal/server/proxy/storeplane"
	"gpuworks.ai/gpuworks/internal/server/routingrules"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/testenv/memdb"
)

// routingFixture is a store-backed gateway over a deployment of replicas
// running instances (r0, r1, ...) on one online node.
func routingFixture(t *testing.T, name string, replicas int) (*store.Store, *Proxy, *store.Deployment, *store.Node) {
	t.Helper()
	st, err := store.Open(memdb.DSN(t, name), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	model, err := st.UpsertModel(&store.Model{Source: "huggingface", SourceID: "org/" + name, Revision: "main", Name: "model"})
	if err != nil {
		t.Fatal(err)
	}
	node, err := st.RegisterNode(name+"-node", store.HashToken("node"), name+"-node")
	if err != nil {
		t.Fatal(err)
	}
	dep, err := createDeployment(st, &store.Deployment{ModelID: model.ID, NodeID: node.ID, ServedName: name, Engine: "vllm", State: "active", Replicas: replicas})
	if err != nil {
		t.Fatal(err)
	}
	for i := range replicas {
		addRunningInstance(t, st, dep, node, i)
	}
	p := New(storeplane.New(st), storeNetworks(st), readinessTestHub{online: map[string]bool{node.UUID: true}}, quietLog(), 0)
	t.Cleanup(p.Close)
	return st, p, dep, node
}

func addRunningInstance(t *testing.T, st *store.Store, dep *store.Deployment, node *store.Node, i int) string {
	t.Helper()
	uuid := "r" + string(rune('0'+i))
	spec, _ := json.Marshal(proto.InstanceDesiredState{UUID: uuid, DesiredState: "running", APIPort: 31000 + i})
	if _, err := st.CreateInstance(&store.Instance{UUID: uuid, DeploymentID: dep.ID, NodeID: node.ID, State: proto.InstRunning, APIPort: 31000 + i, DesiredStateJSON: string(spec)}); err != nil {
		t.Fatal(err)
	}
	return uuid
}

func viewStates(views []routingrules.ReplicaView) map[string]routingrules.ReplicaState {
	out := map[string]routingrules.ReplicaState{}
	for _, v := range views {
		out[v.InstanceUUID] = v.State
	}
	return out
}

// A paused instance row takes no request, on the snapshot path and on the
// path that reads rows; with every replica paused the request is held as for
// a drain, and the gateway's view says which replica is paused.
func TestPausedInstanceRowStopsItsRequests(t *testing.T) {
	st, p, dep, _ := routingFixture(t, "routing-paused", 2)
	if _, err := st.SetInstanceRouteControl("r0", true, 0, routingrules.EventControlChanged, map[string]any{"mode": "pause"}); err != nil {
		t.Fatal(err)
	}
	p.routes.rebuild()
	for range 6 {
		_, tgt, status, msg, _ := p.selectStatus("routing-paused")
		if status != 0 || tgt.instanceUUID != "r1" {
			t.Fatalf("with r0 paused selection = %d %q -> %q, want r1", status, msg, tgt.instanceUUID)
		}
		p.releaseTarget(tgt)
	}
	views, ok := p.RoutingReplicas(dep.ID)
	if states := viewStates(views); !ok || states["r0"] != routingrules.StatePaused || states["r1"] != routingrules.StateServing {
		t.Fatalf("views %v ok=%v", states, ok)
	}
	if _, err := st.SetInstanceRouteControl("r1", true, 0, routingrules.EventControlChanged, map[string]any{"mode": "pause"}); err != nil {
		t.Fatal(err)
	}
	p.routes.rebuild()
	if _, _, status, _, _ := p.selectStatus("routing-paused"); status != http.StatusServiceUnavailable {
		t.Fatalf("every replica paused: status %d, want the request held (503 from the selection)", status)
	}
}

// A deployment scaled down to one replica routes to it whatever its
// control says: the controls apply only where the routing rules do.
func TestControlsDoNotApplyToASingleReplica(t *testing.T) {
	st, p, dep, _ := routingFixture(t, "routing-single", 1)
	if _, err := st.SetInstanceRouteControl("r0", true, 0, routingrules.EventControlChanged, nil); err != nil {
		t.Fatal(err)
	}
	p.routes.rebuild()
	_, tgt, status, msg, _ := p.selectStatus("routing-single")
	if status != 0 || tgt.instanceUUID != "r0" {
		t.Fatalf("single paused replica = %d %q -> %q, want r0", status, msg, tgt.instanceUUID)
	}
	p.releaseTarget(tgt)
	if views, _ := p.RoutingReplicas(dep.ID); len(views) != 1 || views[0].Paused {
		t.Fatalf("views %+v, want the control not in force", views)
	}
}

// The platform's rules saved in the settings reach the route table, and a
// replica that enters it later starts its slow start, recorded on the
// deployment's timeline.
func TestPlatformRulesReachTheRouteTableAndSlowStartIsRecorded(t *testing.T) {
	st, p, dep, node := routingFixture(t, "routing-rules", 2)
	rules := routingrules.Default()
	rules.SlowStart.WindowSeconds = 120
	raw, err := routingrules.EncodeRules(rules)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetGatewayRoutingRules(t.Context(), raw); err != nil {
		t.Fatal(err)
	}
	p.routes.rebuild()
	if got := p.routes.current.Load().platform.SlowStart.WindowSeconds; got != 120 {
		t.Fatalf("route table window %d, want 120", got)
	}
	if rd := p.routes.deployment(dep.ID); rd == nil || rd.rules == nil || rd.rules.SlowStart.WindowSeconds != 120 {
		t.Fatalf("deployment rules %+v", rd)
	}
	addRunningInstance(t, st, dep, node, 2)
	p.routes.rebuild()
	events, err := st.DeploymentEventsByCode(dep.ID, routingrules.EventCodes, 10)
	if err != nil || len(events) != 1 || events[0].InstanceUUID != "r2" || events[0].Code != routingrules.EventSlowStartBegan {
		t.Fatalf("timeline %+v err=%v, want r2's slow start", events, err)
	}
	views, _ := p.RoutingReplicas(dep.ID)
	if states := viewStates(views); states["r2"] != routingrules.StateSlowStart || states["r0"] != routingrules.StateServing {
		t.Fatalf("views %v", states)
	}
}

// Only the routing setting rebuilds the table among the settings.
func TestRebuildsOnTheRoutingSettingOnly(t *testing.T) {
	if !rebuildsOn(planeChange("setting", store.SettingGatewayRouting.String())) {
		t.Fatal("the routing rules setting does not rebuild the table")
	}
	if rebuildsOn(planeChange("setting", store.SettingDataRetention.String())) {
		t.Fatal("another setting rebuilds the table")
	}
}

func planeChange(topic, key string) plane.Change { return plane.Change{Topic: topic, Key: key} }

// The routing views read the gateway's routed counter by this name.
func TestRoutedCounterIsWhatTheRoutingViewsRead(t *testing.T) {
	if metricRoutedTotal != monitorapi.RoutedTotalMetric {
		t.Fatalf("gateway writes %q, the routing views read %q", metricRoutedTotal, monitorapi.RoutedTotalMetric)
	}
}
