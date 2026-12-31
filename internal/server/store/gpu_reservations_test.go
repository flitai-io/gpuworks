package store

import (
	"errors"
	"testing"
	"time"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/testenv/memdb"
)

// PD GPU reservations enforce mutual exclusion across inference instances and
// compute containers (card_claims), atomically consume on the owning role's
// launch, arm freed_at once, and release on stop/expiry (ADR 0159).
func TestPDGPUReservationsLedgerAndLifecycle(t *testing.T) {
	st, err := Open(memdb.DSN(t, ""), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	node, err := st.RegisterNode("res-n1", "res-n1", "tok-res-n1")
	if err != nil {
		t.Fatal(err)
	}
	model, err := st.UpsertModel(&Model{Source: "huggingface", SourceID: "org/res", Revision: "main", Name: "org/res"})
	if err != nil {
		t.Fatal(err)
	}
	dep, err := st.CreateDeployment(&Deployment{TenantID: DefaultTenantID, OwnerAccountID: 1, Name: "pd-res", ServedName: "pd-res", ModelID: model.ID, Engine: "vllm", NodeID: node.ID, State: DeployActive, Placement: `{"pd":{"mode":"vllm-nixl-ucx"}}`})
	if err != nil {
		t.Fatal(err)
	}
	rival, err := st.CreateDeployment(&Deployment{TenantID: DefaultTenantID, OwnerAccountID: 1, Name: "rival", ServedName: "rival", ModelID: model.ID, Engine: "vllm", NodeID: node.ID, State: DeployActive})
	if err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC()
	exp := now.Add(30 * time.Minute)
	if err := st.ScalePDDeployment(testAudit(), PDScalePatch{
		DeploymentID:  dep.ID,
		From:          dep.Placement,
		Placement:     `{"pd":{"mode":"vllm-nixl-ucx","roles":{}}}`,
		NodeIDs:       "[1]",
		NodeID:        node.ID,
		DrainStarted:  now,
		DrainDeadline: now.Add(20 * time.Minute),
		Reservations: []PDGPUReservation{
			{DeploymentID: dep.ID, Role: "decode", NodeID: node.ID, GPUIndex: 0, ExpiresAt: exp},
			{DeploymentID: dep.ID, Role: "decode", NodeID: node.ID, GPUIndex: 1, ExpiresAt: exp},
		},
	}); err != nil {
		t.Fatalf("ScalePDDeployment: %v", err)
	}

	// Compute container takenCards must treat GPUs 0 and 1 as taken.
	taken, err := takenCards(st.db, func(q *gorm.DB) *gorm.DB { return q.Where("node_id = ?", node.ID) }, "")
	if err != nil {
		t.Fatal(err)
	}
	if !taken[cardAt{node.ID, 0}] || !taken[cardAt{node.ID, 1}] {
		t.Fatalf("takenCards missed reserved GPUs: %+v", taken)
	}

	// Rival deployment cannot create an instance on reserved GPU 0.
	if _, err := st.CreateInstance(&Instance{
		UUID: "rival-inst", DeploymentID: rival.ID, NodeID: node.ID, State: proto.InstPending, GPUIndexes: "[0]",
	}); !errors.Is(err, ErrCardReserved) {
		t.Fatalf("rival CreateInstance err = %v, want ErrCardReserved", err)
	}

	// Same deployment's OTHER role (prefill) cannot take decode's reserved GPU 0.
	if _, err := st.CreateInstance(&Instance{
		UUID: "wrong-role", DeploymentID: dep.ID, Role: "prefill", NodeID: node.ID, State: proto.InstPending, GPUIndexes: "[0]",
	}); !errors.Is(err, ErrCardReserved) {
		t.Fatalf("wrong-role CreateInstance err = %v, want ErrCardReserved", err)
	}

	// Owning (dep, decode) consumes GPU 0 atomically in CreateInstance, leaving GPU 1 reserved.
	if _, err := st.CreateInstance(&Instance{
		UUID: "new-decode", DeploymentID: dep.ID, Role: "decode", NodeID: node.ID, State: proto.InstPending, GPUIndexes: "[0]",
	}); err != nil {
		t.Fatalf("owning role CreateInstance: %v", err)
	}
	rem, err := st.PDGPUReservationsForDeployment(dep.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(rem) != 1 || rem[0].GPUIndex != 1 {
		t.Fatalf("remaining reservations = %+v, want only GPU 1", rem)
	}

	// ArmPDGPUReservationsFreed sets freed_at and tightens expiry once; second call affects 0 rows.
	armed, err := st.ArmPDGPUReservationsFreed(dep.ID, "decode", node.ID, now.Add(time.Minute), PDGPUReservationPostReleaseHold)
	if err != nil || armed != 1 {
		t.Fatalf("first arm = (%d, %v), want (1, nil)", armed, err)
	}
	armed2, err := st.ArmPDGPUReservationsFreed(dep.ID, "decode", node.ID, now.Add(5*time.Minute), PDGPUReservationPostReleaseHold)
	if err != nil || armed2 != 0 {
		t.Fatalf("second arm = (%d, %v), want (0, nil)", armed2, err)
	}

	// Stopping the deployment releases remaining reservations immediately.
	if err := st.SetDeploymentState(testAudit(), dep.ID, DeployStopped); err != nil {
		t.Fatal(err)
	}
	rem, err = st.PDGPUReservationsForDeployment(dep.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(rem) != 0 {
		t.Fatalf("reservations after stop = %+v, want empty", rem)
	}

	// ScalePDDeployment with reservations must refuse a stopped deployment so
	// cards are never locked on a stopped deployment.
	curDep, err := st.InTenant(DefaultTenantID).Deployment(dep.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.ScalePDDeployment(testAudit(), PDScalePatch{
		DeploymentID: dep.ID,
		From:         curDep.Placement,
		Placement:    curDep.Placement,
		NodeIDs:      "[1]",
		NodeID:       node.ID,
		Reservations: []PDGPUReservation{
			{DeploymentID: dep.ID, Role: "decode", NodeID: node.ID, GPUIndex: 1, ExpiresAt: exp},
		},
	}); !errors.Is(err, ErrStateChanged) {
		t.Fatalf("ScalePDDeployment on stopped deployment err = %v, want ErrStateChanged", err)
	}
	if rem, _ := st.PDGPUReservationsForDeployment(dep.ID); len(rem) != 0 {
		t.Fatalf("stopped deployment unexpectedly stored reservations: %+v", rem)
	}
}

func TestRetireDrainedInstanceRequiresDrainingState(t *testing.T) {
	st, err := Open(memdb.DSN(t, ""), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	node, err := st.RegisterNode("ret-n1", "ret-n1", "tok-ret-n1")
	if err != nil {
		t.Fatal(err)
	}
	model, err := st.UpsertModel(&Model{Source: "huggingface", SourceID: "org/ret", Revision: "main", Name: "org/ret"})
	if err != nil {
		t.Fatal(err)
	}
	dep, err := st.CreateDeployment(&Deployment{TenantID: DefaultTenantID, OwnerAccountID: 1, Name: "ret-dep", ServedName: "ret-dep", ModelID: model.ID, Engine: "vllm", NodeID: node.ID, State: DeployActive})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateInstance(&Instance{
		UUID: "draining-1", DeploymentID: dep.ID, NodeID: node.ID, State: proto.InstDraining, GPUIndexes: "[0]",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateInstance(&Instance{
		UUID: "stopped-1", DeploymentID: dep.ID, NodeID: node.ID, State: proto.InstStopped, GPUIndexes: "[1]",
	}); err != nil {
		t.Fatal(err)
	}

	// Stopped instance must not regress to removing.
	retired, err := st.RetireDrainedInstance("stopped-1", "drained", EventInstanceDrainCompleted, map[string]any{"duration_ms": 5000})
	if err != nil || retired {
		t.Fatalf("stopped-1 RetireDrainedInstance = (%v, %v), want (false, nil)", retired, err)
	}
	stoppedInst, _ := st.InstanceByUUID("stopped-1")
	if stoppedInst.State != proto.InstStopped {
		t.Fatalf("stopped-1 state = %s, want stopped", stoppedInst.State)
	}

	// Draining instance transitions once; second call is a no-op.
	retired, err = st.RetireDrainedInstance("draining-1", "drained", EventInstanceDrainCompleted, map[string]any{"duration_ms": 5000})
	if err != nil || !retired {
		t.Fatalf("first RetireDrainedInstance = (%v, %v), want (true, nil)", retired, err)
	}
	retired2, err := st.RetireDrainedInstance("draining-1", "drained", EventInstanceDrainCompleted, map[string]any{"duration_ms": 5000})
	if err != nil || retired2 {
		t.Fatalf("second RetireDrainedInstance = (%v, %v), want (false, nil)", retired2, err)
	}
	inst, _ := st.InstanceByUUID("draining-1")
	if inst.State != proto.InstRemoving {
		t.Fatalf("draining-1 state = %s, want removing", inst.State)
	}
	events, err := st.InstanceEvents(inst.ID, 20)
	if err != nil {
		t.Fatal(err)
	}
	drainEvents := 0
	for _, e := range events {
		if e.Code == EventInstanceDrainCompleted {
			drainEvents++
		}
	}
	if drainEvents != 1 {
		t.Fatalf("INSTANCE_DRAIN_COMPLETED count = %d, want 1", drainEvents)
	}
}
