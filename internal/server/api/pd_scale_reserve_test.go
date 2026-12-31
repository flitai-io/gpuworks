package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/deployment"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/pdmode"
	"gpuworks.ai/gpuworks/internal/server/planning"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func seedTwoGPUNode(t *testing.T, st *store.Store, uuid string, idx int) *store.Node {
	t.Helper()
	n, err := st.RegisterNode(uuid, store.HashToken("tok-"+uuid), uuid)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateNodeStatus(uuid, nodeStatusTwoGPUs(uuid, idx)); err != nil {
		t.Fatal(err)
	}
	return n
}

// Full-card P->D swap on a 100% occupied cluster reserves the draining P's
// cards for the new D in the same transaction; 2xTP1 P -> 1xTP2 D co-locates
// victims on one node even when naive priority would split across nodes (ADR 0159).
func TestPDScaleFullCardSwapAndColocationReservation(t *testing.T) {
	// Three 2-GPU nodes, 100% occupied:
	//   n1: p1a (GPU0, inFlight=1), p1b (GPU1, inFlight=5)
	//   n2: p2a (GPU0, inFlight=0), p2b (GPU1, inFlight=10)
	//   n3: d1  (GPU0,1)
	// Swap: P 4->2, D 1->2 (new D needs TP=2 on ONE node).
	// Naive priority would pick p2a (n2) + p1a (n1) -> fragmented -> 409.
	// Co-location fallback consolidates both victims onto n1 (rank sum 1+2=3) and reserves both cards for decode.
	inFlight := map[string]int{"p2a": 0, "p1a": 1, "p1b": 5, "p2b": 10}
	rig := newTokenRig(t, func(d *Deps) {
		d.Online = func(string) bool { return true }
		d.Gateway.InFlight = func(uuid string) int { return inFlight[uuid] }
	})
	nodes := map[string]*store.Node{}
	for idx, name := range []string{"n1", "n2", "n3"} {
		nodes[name] = seedTwoGPUNode(t, rig.st, name, idx)
	}
	model := seedAuditModel(t, rig.st, "org/pd-coloc")
	placementJSON := `{"pd":{"mode":"vllm-nixl-ucx","roles":{"prefill":{"tp":1,"units":[{"node_uuid":"n1"},{"node_uuid":"n1"},{"node_uuid":"n2"},{"node_uuid":"n2"}]},"decode":{"tp":2,"units":[{"node_uuid":"n3"}]}}}}`
	nodeIDsJSON, _ := json.Marshal([]uint{nodes["n1"].ID, nodes["n2"].ID, nodes["n3"].ID})
	dep := seedAuditDeployment(t, rig.st, store.DefaultTenantID, 0, nodes["n3"], model, func(d *store.Deployment) {
		d.Engine = "vllm"
		d.NodeIDs = string(nodeIDsJSON)
		d.Placement = placementJSON
		d.UnitsAuto = true
	})

	now := time.Now().UTC()
	for _, spec := range []struct {
		uuid, node, role, gpus string
	}{
		{"p1a", "n1", pdmode.RolePrefill, "[0]"},
		{"p1b", "n1", pdmode.RolePrefill, "[1]"},
		{"p2a", "n2", pdmode.RolePrefill, "[0]"},
		{"p2b", "n2", pdmode.RolePrefill, "[1]"},
		{"d1", "n3", pdmode.RoleDecode, "[0,1]"},
	} {
		if _, err := rig.st.CreateInstance(&store.Instance{
			TenantID:     store.DefaultTenantID,
			UUID:         spec.uuid,
			DeploymentID: dep.ID,
			NodeID:       nodes[spec.node].ID,
			State:        proto.InstRunning,
			Role:         spec.role,
			GPUIndexes:   spec.gpus,
			CreatedAt:    now,
		}); err != nil {
			t.Fatal(err)
		}
	}

	rec := rig.do(rig.session, http.MethodPut, fmt.Sprintf("/api/v1/deployments/%d/pd/scale", dep.ID),
		`{"roles":{"prefill":{"from":4,"to":2},"decode":{"from":1,"to":2}},"drain_timeout_seconds":600}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("full-card 2P->1D swap status = %d body=%s, want 200", rec.Code, rec.Body.String())
	}

	resRows, err := rig.st.PDGPUReservationsForDeployment(dep.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(resRows) != 2 {
		t.Fatalf("reservations count = %d (%+v), want 2 cards on one node", len(resRows), resRows)
	}
	if resRows[0].NodeID != resRows[1].NodeID || resRows[0].Role != pdmode.RoleDecode || resRows[1].Role != pdmode.RoleDecode {
		t.Fatalf("reservations not co-located for decode: %+v", resRows)
	}
	drainingOnNode := 0
	for _, uuid := range []string{"p1a", "p1b", "p2a", "p2b"} {
		inst, _ := rig.st.InstanceByUUID(uuid)
		if inst.State == proto.InstDraining {
			if inst.NodeID != resRows[0].NodeID {
				t.Fatalf("draining instance %s on node %d != reserved node %d", uuid, inst.NodeID, resRows[0].NodeID)
			}
			drainingOnNode++
		}
	}
	if drainingOnNode != 2 {
		t.Fatalf("draining prefill count = %d, want 2", drainingOnNode)
	}
}

// Externally leased GPU nodes (RequiresStopConfirmation == true) cannot hold
// local GPU reservations: full-card swap returns 409 PD_SCALE_RESERVE_EXTERNAL_LEASE
// and leaves prefill unshrunk (ADR 0159).
func TestPDScaleFullCardSwapRejectsExternallyLeasedNode(t *testing.T) {
	rig := newTokenRig(t, func(d *Deps) { d.Online = func(string) bool { return true } })
	n1 := seedTwoGPUNode(t, rig.st, "leased-1", 10)
	model := seedAuditModel(t, rig.st, "org/pd-leased")
	placementJSON := `{"pd":{"mode":"vllm-nixl-ucx","roles":{"prefill":{"tp":1,"units":[{"node_uuid":"leased-1"}]},"decode":{"tp":1,"units":[{"node_uuid":"leased-1"}]}}}}`
	dep := seedAuditDeployment(t, rig.st, store.DefaultTenantID, 0, n1, model, func(d *store.Deployment) {
		d.Engine = "vllm"
		d.NodeIDs = fmt.Sprintf("[%d]", n1.ID)
		d.Placement = placementJSON
		d.UnitsAuto = true
	})
	for _, spec := range []struct{ uuid, role, gpus string }{
		{"lp-1", pdmode.RolePrefill, "[0]"},
		{"ld-1", pdmode.RoleDecode, "[1]"},
	} {
		if _, err := rig.st.CreateInstance(&store.Instance{
			TenantID: store.DefaultTenantID, UUID: spec.uuid, DeploymentID: dep.ID,
			NodeID: n1.ID, State: proto.InstRunning, Role: spec.role, GPUIndexes: spec.gpus,
		}); err != nil {
			t.Fatal(err)
		}
	}

	h := &apiHandlers{d: rig.deps}
	change, err := deployment.NewPDScaleChanges(deployment.PDScaleDeps{
		Read:    rig.st.InTenant(store.DefaultTenantID),
		Store:   rig.st,
		Scaling: planning.Scaling{Store: rig.st, Resolve: h.networks().Resolve, Online: rig.deps.Online},
		Match:   h.deploymentUnitMatch,
		ExternalCardLease: func(_ context.Context, nodeUUID string) (bool, error) {
			return nodeUUID == "leased-1", nil
		},
	}).Of(dep.ID)
	if err != nil {
		t.Fatal(err)
	}
	_, err = change.Apply(context.Background(), store.SystemAudit(store.AuditSourceSeed, "test"), deployment.PDScaleRequest{
		Roles: map[string]planning.PDRoleScaleSpec{
			pdmode.RolePrefill: {From: 1, To: 0},
			pdmode.RoleDecode:  {From: 1, To: 2},
		},
	}, nil, "tester")
	if err == nil {
		t.Fatal("expected 409 error for externally leased node, got nil")
	}
	var pe *messages.ProductError
	if !errors.As(err, &pe) || pe.Code() != messages.ErrorPDScaleReserveExternalLease {
		t.Fatalf("err = %v, want %s", err, messages.ErrorPDScaleReserveExternalLease)
	}
	// Prefill must remain untouched.
	pInst, _ := rig.st.InstanceByUUID("lp-1")
	if pInst.State != proto.InstRunning {
		t.Fatalf("lp-1 state = %s, want running (nothing shrunk on 409)", pInst.State)
	}
}
