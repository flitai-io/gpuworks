package controller

import (
	"encoding/json"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/planning"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/testenv/memdb"
)

func TestReconcilePDReservationsArmAndConfigurableRetryExhausted(t *testing.T) {
	st, err := store.Open(memdb.DSN(t, ""), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	node, err := st.RegisterNode("c-res-n1", "c-res-n1", "tok-c-res")
	if err != nil {
		t.Fatal(err)
	}
	model, err := st.UpsertModel(&store.Model{Source: "huggingface", SourceID: "org/c-res", Revision: "main", Name: "org/c-res"})
	if err != nil {
		t.Fatal(err)
	}
	dep, err := st.InTenant(store.DefaultTenantID).CreateDeploymentWithRequirements(
		store.SystemAudit(store.AuditSourceSeed, "tests.prepare"),
		&store.Deployment{TenantID: store.DefaultTenantID, OwnerAccountID: 1, Name: "c-pd-res", ServedName: "c-pd-res", ModelID: model.ID, Engine: "vllm", NodeID: node.ID, State: store.DeployActive, Placement: `{"pd":{"mode":"vllm-nixl-ucx"}}`},
		nil,
	)
	if err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	c := New(st, nil, nil)
	c.now = func() time.Time { return now }

	// Seed reservation with FreedAt=nil and 40m initial expiry.
	if err := st.ScalePDDeployment(store.SystemAudit(store.AuditSourceSeed, "test"), store.PDScalePatch{
		DeploymentID:  dep.ID,
		From:          dep.Placement,
		Placement:     `{"pd":{"mode":"vllm-nixl-ucx","roles":{"decode":{"tp":1,"units":[{"node_uuid":"c-res-n1"}]}}}}`,
		NodeIDs:       "[1]",
		NodeID:        node.ID,
		DrainStarted:  now,
		DrainDeadline: now.Add(30 * time.Minute),
		Reservations: []store.PDGPUReservation{
			{DeploymentID: dep.ID, Role: "decode", NodeID: node.ID, GPUIndex: 0, ExpiresAt: now.Add(40 * time.Minute)},
		},
	}); err != nil {
		t.Fatal(err)
	}

	deployment := &unitDeployment{dep: dep, nodes: map[string]*store.Node{node.UUID: node}}
	unfilledMatch := planning.UnitMatch{
		Slots: []planning.UnitSlot{
			{Key: "decode/0", Unit: planning.Unit{Role: "decode", Index: 0, Ranks: []planning.UnitRank{{Nodes: []string{node.UUID}}}}},
		},
	}

	// While old prefill is still draining on GPU 0, FreedAt stays nil.
	oldPrefill := []store.Instance{{UUID: "old-p", NodeID: node.ID, State: proto.InstDraining, GPUIndexes: "[0]"}}
	if err := c.reconcilePDReservations(dep, deployment, unfilledMatch, oldPrefill); err != nil {
		t.Fatal(err)
	}
	rows, _ := st.PDGPUReservationsForDeployment(dep.ID)
	if len(rows) != 1 || rows[0].FreedAt != nil {
		t.Fatalf("while old prefill draining: rows = %+v, want FreedAt=nil", rows)
	}

	// Once old prefill is gone, FreedAt is armed and ExpiresAt tightens to now + 10m.
	now = now.Add(2 * time.Minute)
	if err := c.reconcilePDReservations(dep, deployment, unfilledMatch, nil); err != nil {
		t.Fatal(err)
	}
	rows, _ = st.PDGPUReservationsForDeployment(dep.ID)
	if len(rows) != 1 || rows[0].FreedAt == nil || !rows[0].ExpiresAt.Equal(now.Add(store.PDGPUReservationPostReleaseHold)) {
		t.Fatalf("after old prefill stopped: rows = %+v, want FreedAt!=nil and ExpiresAt=%v", rows, now.Add(store.PDGPUReservationPostReleaseHold))
	}

	// Configure PDReservationReleaseOnRetryExhausted=false -> retry_exhausted keeps hold until expiry.
	falseVal := false
	pol := store.DefaultDeploymentPolicy()
	pol.PDReservationReleaseOnRetryExhausted = &falseVal
	rawPol, _ := json.Marshal(pol)
	if err := st.SetSetting(store.SettingDeploymentPolicy, string(rawPol)); err != nil {
		t.Fatal(err)
	}
	exhaustedMatch := unfilledMatch
	exhaustedMatch.Failed = map[string][]store.Instance{
		"decode/0": {
			{UUID: "f1", State: proto.InstFailed, RuntimeFailure: `{"code":"ENGINE_START_FAILED"}`},
			{UUID: "f2", State: proto.InstFailed, RuntimeFailure: `{"code":"ENGINE_START_FAILED"}`},
			{UUID: "f3", State: proto.InstFailed, RuntimeFailure: `{"code":"ENGINE_START_FAILED"}`},
		},
	}
	if err := c.reconcilePDReservations(dep, deployment, exhaustedMatch, nil); err != nil {
		t.Fatal(err)
	}
	rows, _ = st.PDGPUReservationsForDeployment(dep.ID)
	if len(rows) != 1 {
		t.Fatalf("with release_on_retry_exhausted=false: rows = %+v, want 1 kept", rows)
	}

	// Default (true) -> retry_exhausted releases hold immediately.
	trueVal := true
	pol.PDReservationReleaseOnRetryExhausted = &trueVal
	rawPol, _ = json.Marshal(pol)
	if err := st.SetSetting(store.SettingDeploymentPolicy, string(rawPol)); err != nil {
		t.Fatal(err)
	}
	if err := c.reconcilePDReservations(dep, deployment, exhaustedMatch, nil); err != nil {
		t.Fatal(err)
	}
	rows, _ = st.PDGPUReservationsForDeployment(dep.ID)
	if len(rows) != 0 {
		t.Fatalf("with release_on_retry_exhausted=true: rows = %+v, want 0 released", rows)
	}
}
