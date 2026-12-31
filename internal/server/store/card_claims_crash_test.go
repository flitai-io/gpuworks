package store

import (
	"errors"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
)

// A replica that crashed gets its cards back before a compute container that
// waits, for a while and only while its deployment is still to run.
func TestTheCardsOfACrashedInstanceStayWithItsDeployment(t *testing.T) {
	f := newWSFixture(t, 1)
	dep := &Deployment{TenantID: DefaultTenantID, Name: "d", ServedName: "d", Engine: "vllm", State: DeployActive}
	in := &Instance{TenantID: DefaultTenantID, UUID: "crashed", NodeID: f.nodes[0].ID, State: proto.InstRunning, GPUIndexes: "[0]"}
	seedRows(t, f.s, dep)
	in.DeploymentID = dep.ID
	seedRows(t, f.s, in)
	waiting := f.create(t, f.alice, "waits", f.waiting(f.claim(1, f.nodes[0])))
	pass := map[string]ccrow.Claim{waiting.ID: f.claim(1, f.nodes[0])}

	set := func(row any, column string, value any) {
		t.Helper()
		if err := acrossTenants(f.s.DB()).db.Model(row).Update(column, value).Error; err != nil {
			t.Fatal(err)
		}
	}
	free := func(when string, want bool) {
		t.Helper()
		got, err := f.s.ClaimableComputeContainersAcrossTenants(pass)
		if err != nil || got[waiting.ID] != want {
			t.Fatalf("%s: free for the queue = %v, %v, want %v", when, got[waiting.ID], err, want)
		}
	}
	free("serving", false)
	if err := f.s.UpdateInstanceStatusFromNode(f.nodes[0].ID, proto.InstanceStatus{UUID: in.UUID, State: proto.InstFailed, Message: "out of memory"}); err != nil {
		t.Fatal(err)
	}
	free("just crashed", false)
	var busy *ccrow.BusyError
	if _, err := f.tenant(DefaultTenantID).ClaimWaitingComputeContainer(waiting.ID, pass[waiting.ID]); !errors.As(err, &busy) {
		t.Fatalf("the claim itself = %v, want busy", err)
	}
	set(dep, "desired_state", DeployStopped)
	free("the deployment is stopped", true)
	set(dep, "desired_state", DeployActive)
	free("the deployment is to run again", false)
	set(in, "failed_at", time.Now().UTC().Add(-crashHold-time.Second))
	free("the hold is over", true)
	if _, err := f.tenant(DefaultTenantID).ClaimWaitingComputeContainer(waiting.ID, pass[waiting.ID]); err != nil {
		t.Fatal(err)
	}
}
