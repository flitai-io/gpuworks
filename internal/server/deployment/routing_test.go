package deployment

import (
	"errors"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/routingrules"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/testenv/memdb"
)

// fakeRoutingGateway answers RoutingMeasures from a fixed table, as the
// serving gateway does from its route table: a deployment it does not route
// has none.
type fakeRoutingGateway map[uint][]ReplicaMeasure

func (g fakeRoutingGateway) RoutingMeasures(id uint) []ReplicaMeasure { return g[id] }

func openRoutingStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(memdb.DSN(t, ""), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func routingDeployment(t *testing.T, st *store.Store, name string, replicas int, running ...string) *store.Deployment {
	t.Helper()
	dep, err := st.InTenant(store.DefaultTenantID).CreateDeploymentWithRequirements(&store.Deployment{Name: name, Replicas: replicas, NNodes: 1, State: store.DeployActive, OwnerAccountID: 1}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, uuid := range running {
		if _, err := st.CreateInstance(&store.Instance{UUID: uuid, DeploymentID: dep.ID, NodeID: 1, State: proto.InstRunning}); err != nil {
			t.Fatal(err)
		}
	}
	return dep
}

func routingInstance(t *testing.T, st *store.Store, uuid string) *store.Instance {
	t.Helper()
	inst, err := st.InstanceByUUID(uuid)
	if err != nil {
		t.Fatal(err)
	}
	return inst
}

func TestPlatformRulesSaveValidatedAndReadBack(t *testing.T) {
	st := openRoutingStore(t)
	svc := NewRouting(st, nil)
	if got, err := svc.Platform(); err != nil || got != routingrules.Default() {
		t.Fatalf("nothing saved: %+v %v, want the defaults", got, err)
	}
	r := routingrules.Default()
	r.SlowReplica = routingrules.SlowReplica{Enabled: true, Preset: routingrules.PresetLoose}
	saved, err := svc.SetPlatform(t.Context(), r)
	if err != nil || saved.SlowReplica.Threshold != 3 {
		t.Fatalf("saved %+v %v", saved, err)
	}
	if got, _ := svc.Platform(); got != saved {
		t.Fatalf("read back %+v, want %+v", got, saved)
	}
	bad := r
	bad.SlowStart.WindowSeconds = 900
	var fe *routingrules.FieldError
	if _, err := svc.SetPlatform(t.Context(), bad); !errors.As(err, &fe) || fe.Field != "slow_start.window_seconds" {
		t.Fatalf("out of bounds: %v", err)
	}
	if got, _ := svc.Platform(); got != saved {
		t.Fatal("a refused save changed the rules")
	}
}

func TestDeploymentRulesApplyOnlyToMultiReplicaDeployments(t *testing.T) {
	st := openRoutingStore(t)
	svc := NewRouting(st, nil)
	single := routingDeployment(t, st, "single", 1)
	o := routingrules.Override{SlowStart: &routingrules.SlowStart{Enabled: true, WindowSeconds: 300, InitialConcurrency: 2}}
	if _, err := svc.SetDeployment(single, o); !errors.Is(err, ErrRoutingNotApplicable) {
		t.Fatalf("single replica: %v", err)
	}
	if got, _ := svc.Deployment(single); got.Applicable {
		t.Fatal("rules reported applicable to a single replica")
	}
	multi := routingDeployment(t, st, "multi", 3)
	got, err := svc.SetDeployment(multi, o)
	if err != nil || !got.Applicable || got.Effective.SlowStart.WindowSeconds != 300 || got.Effective.SlowStartSource != routingrules.SourceDeployment || got.Effective.SlowReplicaSource != routingrules.SourcePlatform {
		t.Fatalf("set %+v %v", got, err)
	}
	stored, _ := st.GetDeployment(multi.ID)
	if back, _ := svc.Deployment(stored); back.Override.SlowStart == nil || back.Override.SlowStart.WindowSeconds != 300 {
		t.Fatalf("read back %+v", back)
	}
	// Following the platform again stores nothing.
	if _, err := svc.SetDeployment(stored, routingrules.Override{}); err != nil {
		t.Fatal(err)
	}
	if after, _ := st.GetDeployment(multi.ID); !after.RoutingOverride().IsZero() {
		t.Fatalf("stored %+v after following the platform", after.Routing)
	}
	own, _ := st.InTenant(store.DefaultTenantID).DeploymentsWithRoutingRules()
	if overrides := Overrides(own); len(overrides) != 0 {
		t.Fatalf("overrides %+v", overrides)
	}
}

func TestControlRefusesToPauseTheLastReplicaUnlessForced(t *testing.T) {
	st := openRoutingStore(t)
	gw := fakeRoutingGateway{}
	svc := NewRouting(st, gw)
	dep := routingDeployment(t, st, "ctl", 2, "a", "b")
	gw[dep.ID] = []ReplicaMeasure{{InstanceUUID: "a", RunSlots: 24}, {InstanceUUID: "b", RunSlots: 24}}
	pause := routingrules.Control{Mode: routingrules.ModePause}
	if _, err := svc.SetControl(dep, routingInstance(t, st, "a"), pause, false, "admin"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SetControl(dep, routingInstance(t, st, "b"), pause, false, "admin"); !errors.Is(err, ErrRoutingLastReplica) {
		t.Fatalf("pausing the last replica: %v", err)
	}
	if got := routingInstance(t, st, "b"); got.RoutePaused {
		t.Fatal("a refused pause was written")
	}
	if _, err := svc.SetControl(dep, routingInstance(t, st, "b"), pause, true, "admin"); err != nil {
		t.Fatalf("forced: %v", err)
	}
	// A limit is bounded by the run slots the gateway knows.
	var fe *routingrules.FieldError
	if _, err := svc.SetControl(dep, routingInstance(t, st, "a"), routingrules.Control{Mode: routingrules.ModeLimit, Limit: 25}, false, "admin"); !errors.As(err, &fe) || fe.Max != 24 {
		t.Fatalf("limit over the run slots: %v", err)
	}
	inst, err := svc.SetControl(dep, routingInstance(t, st, "a"), routingrules.Control{Mode: routingrules.ModeLimit, Limit: 8}, false, "ops")
	if err != nil || inst.RoutePaused || inst.RouteMaxInflight != 8 {
		t.Fatalf("limit: %+v %v", inst, err)
	}
	events, _ := st.DeploymentEventsByCode(dep.ID, []string{routingrules.EventControlChanged}, 10)
	// Newest first: the limit on a, the forced pause of b, the pause of a.
	if len(events) != 3 || events[0].InstanceUUID != "a" || events[1].InstanceUUID != "b" {
		t.Fatalf("timeline %+v, want three control changes", events)
	}
	if want := `{"limit":8,"mode":"limit","user":"ops"}`; events[0].Data != want {
		t.Fatalf("newest event data %s, want %s", events[0].Data, want)
	}
	other := routingDeployment(t, st, "other", 2, "z")
	if _, err := svc.SetControl(other, routingInstance(t, st, "a"), pause, false, "admin"); !errors.Is(err, ErrRoutingNotApplicable) {
		t.Fatalf("instance of another deployment: %v", err)
	}
}

func TestPreviewsJudgeTheGatewaysMeasurements(t *testing.T) {
	st := openRoutingStore(t)
	gw := fakeRoutingGateway{}
	svc := NewRouting(st, gw)
	measured := routingDeployment(t, st, "measured", 4)
	gw[measured.ID] = []ReplicaMeasure{
		{InstanceUUID: "a", TTFTMs: 380, TTFTSamples: 30}, {InstanceUUID: "b", TTFTMs: 410, TTFTSamples: 30},
		{InstanceUUID: "c", TTFTMs: 450, TTFTSamples: 30}, {InstanceUUID: "slow", TTFTMs: 960, TTFTSamples: 30},
	}
	own := routingDeployment(t, st, "own-rule", 2)
	if _, err := svc.SetDeployment(own, routingrules.Override{SlowReplica: &routingrules.SlowReplica{Preset: routingrules.PresetStrict}}); err != nil {
		t.Fatal(err)
	}
	gw[own.ID] = []ReplicaMeasure{{InstanceUUID: "x", TTFTMs: 100, TTFTSamples: 30}, {InstanceUUID: "y", TTFTMs: 900, TTFTSamples: 30}}
	single := routingDeployment(t, st, "single", 1)

	rules := routingrules.Default()
	rules.SlowReplica = routingrules.SlowReplica{Enabled: true, Preset: routingrules.PresetStandard}
	mine, err := st.InTenant(store.DefaultTenantID).MultiReplicaDeployments()
	if err != nil {
		t.Fatal(err)
	}
	withRules, _ := st.InTenant(store.DefaultTenantID).DeploymentsWithRoutingRules()
	if rows := Overrides(withRules); len(rows) != 1 || rows[0].Name != "own-rule" || rows[0].Override.SlowReplica == nil {
		t.Fatalf("overrides %+v", rows)
	}
	impact, err := svc.PreviewPlatform(rules, mine)
	if err != nil {
		t.Fatal(err)
	}
	if impact.Deployments != 1 || len(impact.Slow) != 1 || impact.Slow[0].InstanceUUID != "slow" || impact.Slow[0].MedianMs != 410 || impact.Slow[0].Ratio != 2.3 || impact.Slow[0].KeepPercent != 25 {
		t.Fatalf("impact %+v", impact)
	}
	rules.SlowReplica.Preset = routingrules.PresetLoose
	if impact, _ := svc.PreviewPlatform(rules, mine); len(impact.Slow) != 0 {
		t.Fatalf("loose: %+v, want none slow at 2.3x", impact)
	}
	rules.SlowReplica.Enabled = false
	if impact, _ := svc.PreviewPlatform(rules, mine); len(impact.Slow) != 0 {
		t.Fatal("a rule that is off found slow replicas")
	}

	judged, err := svc.PreviewDeployment(measured, routingrules.Override{SlowReplica: &routingrules.SlowReplica{Enabled: true, Preset: routingrules.PresetStrict}})
	if err != nil || len(judged) != 4 || !judged[3].Slow || judged[0].Slow || judged[3].KeepPercent != 10 {
		t.Fatalf("deployment preview %+v %v", judged, err)
	}
	if _, err := svc.PreviewDeployment(single, routingrules.Override{}); !errors.Is(err, ErrRoutingNotApplicable) {
		t.Fatalf("single replica preview: %v", err)
	}
}

func TestRoutingBoundsAreTheRulesOwn(t *testing.T) {
	b := RoutingBounds()
	if b.WindowSeconds != (RoutingRange{10, 600, 60}) || b.InitialConcurrency.Max != 64 || b.Threshold.Min != 1.3 || b.KeepPercent.Max != 90 {
		t.Fatalf("bounds %+v", b)
	}
	if len(b.Presets) != 3 || b.Presets[1] != (RoutingPresetValues{routingrules.PresetStandard, 2, 25}) || b.RecoverySeconds != 60 || b.MinSamples != 20 || b.LimitMax != 4096 {
		t.Fatalf("presets %+v", b)
	}
}
