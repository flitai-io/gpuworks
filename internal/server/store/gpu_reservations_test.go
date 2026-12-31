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
	dep, err := st.CreateDeployment(&Deployment{TenantID: DefaultTenantID, Name: "pd-res", ServedName: "pd-res", ModelID: model.ID, Engine: "vllm", NodeID: node.ID, State: DeployActive, Placement: `{"pd":{"mode":"vllm-nixl-ucx"}}`})
	if err != nil {
		t.Fatal(err)
	}
	rival, err := st.CreateDeployment(&Deployment{TenantID: DefaultTenantID, Name: "rival", ServedName: "rival", ModelID: model.ID, Engine: "vllm", NodeID: node.ID, State: DeployActive})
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
}
