package apps

import (
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func placementNode(t *testing.T, got dto.AppPlacement, node *store.Node) dto.AppPlacementNode {
	t.Helper()
	for _, n := range got.Nodes {
		if n.NodeUUID == node.UUID {
			return n
		}
	}
	t.Fatalf("node %s is not listed: %+v", node.Name, got.Nodes)
	return dto.AppPlacementNode{}
}

// The dialog's dictionary says what Create would: a node the hub does not
// hold is offline, one whose agent runs no apps is refused as such, one
// without the storage as storage; and the create refuses the same nodes
// with the same reasons.
func TestPlacementAgreesWithCreate(t *testing.T) {
	r := newRig(t)
	r.connect(t, r.a, proto.CapApps)
	r.install(t, "notes", true)
	team := r.sharedStorage(t, "team", r.a, true)
	off := r.sharedStorage(t, "off", r.a, false)
	// b is online in the store and ready for team, but its agent runs no apps.
	r.connect(t, r.b)
	r.ready[r.b.ID] = r.ready[r.a.ID]
	if err := r.st.ApplyStorageStatus(r.b.ID, proto.StorageStatusReport{Storages: r.ready[r.b.ID]}); err != nil {
		t.Fatal(err)
	}

	got, err := r.svc.Placement(t.Context(), "notes", team)
	if err != nil {
		t.Fatal(err)
	}
	reasons := map[uint]string{}
	for _, s := range got.Storages {
		reasons[s.ID] = s.Reason
		if s.Eligible != (s.Reason == "") {
			t.Fatalf("storage %+v", s)
		}
	}
	if reasons[team] != "" || reasons[off] != storageDisabled {
		t.Fatalf("storages = %+v", got.Storages)
	}
	if a := placementNode(t, got, r.a); !a.Eligible || a.Reason != "" {
		t.Fatalf("a = %+v", a)
	}
	if b := placementNode(t, got, r.b); b.Eligible || b.Reason != nodeNoApps {
		t.Fatalf("b = %+v", b)
	}
	_, err = r.svc.Create(t.Context(), dto.AppInstanceCreateRequest{App: "notes", StorageID: team, NodeUUID: r.b.UUID}, 1)
	if productCode(err) != messages.ErrorAppNodeUnsupported || productParams(err)["reason"] != nodeNoApps {
		t.Fatalf("create on b: %v", err)
	}
	_, err = r.svc.Create(t.Context(), dto.AppInstanceCreateRequest{App: "notes", StorageID: off}, 1)
	if productCode(err) != messages.ErrorAppStorageUnavailable || productParams(err)["reason"] != storageDisabled {
		t.Fatalf("create on a disabled storage: %v", err)
	}

	// a drops off the hub: offline, here and at create.
	r.nodes.mu.Lock()
	delete(r.nodes.online, r.a.UUID)
	r.nodes.mu.Unlock()
	got, err = r.svc.Placement(t.Context(), "notes", team)
	if err != nil {
		t.Fatal(err)
	}
	if a := placementNode(t, got, r.a); a.Eligible || a.Reason != nodeOffline {
		t.Fatalf("a offline = %+v", a)
	}
	_, err = r.svc.Create(t.Context(), dto.AppInstanceCreateRequest{App: "notes", StorageID: team, NodeUUID: r.a.UUID}, 1)
	if productParams(err)["reason"] != nodeOffline {
		t.Fatalf("create on a offline: %v", err)
	}

	// No storage chosen yet: no nodes.
	if got, err := r.svc.Placement(t.Context(), "notes", 0); err != nil || len(got.Nodes) != 0 || len(got.Storages) == 0 {
		t.Fatalf("without a storage = %+v %v", got, err)
	}
	if _, err := r.svc.Placement(t.Context(), "nothing", 0); productCode(err) != messages.ErrorAppNotInstalled {
		t.Fatalf("unknown app: %v", err)
	}
}
