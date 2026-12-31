package store

import (
	"errors"
	"reflect"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
)

// stoppedWithVolume is alice's compute container on the first node, stopped, with
// a data volume of storage.
func (f ccFixture) stoppedWithVolume(t *testing.T, storage uint) ccrow.ComputeContainer {
	t.Helper()
	w, err := f.tenant(DefaultTenantID).CreateComputeContainer(ccrow.ComputeContainer{UserID: f.alice, Name: "train", Image: "example.com/base:1", SSHUser: "dev", RunProgram: true, Privileged: true,
		Env: []ccrow.Env{{Name: "A", Value: "b"}}, Ports: []ccrow.Port{{Port: 8888, Protocol: ccrow.PortHTTP, Visibility: ccrow.VisibilityPublic}}},
		&ccrow.Volume{UserID: f.alice, Name: "data", StorageID: storage, Format: proto.ComputeContainerVolumeDisk, LimitBytes: 1 << 30}, f.claim(1, f.nodes[0]))
	if err != nil {
		t.Fatal(err)
	}
	f.apply(t, reportOf(w, proto.ComputeContainerRunning))
	if w, err = f.tenant(DefaultTenantID).StopComputeContainer(w.ID, "", ""); err != nil {
		t.Fatal(err)
	}
	f.apply(t, reportOf(w, proto.ComputeContainerStopped))
	return f.get(t, w.ID)
}

func (f ccFixture) moveTo(n *Node) ccrow.Move {
	return ccrow.Move{Want: ccrow.Want{Vendor: "nvidia", Model: "H100", Count: 1, NodeID: n.ID}}
}

// saved has the node report the snapshot w asks for as state.
func (f ccFixture) saved(t *testing.T, id, state string) {
	t.Helper()
	w := f.get(t, id)
	r := reportOf(w, w.State)
	r.Snapshot = &ccrow.SnapshotReport{Seq: w.Snapshot.Seq, State: state, ImageID: "sha256:a", SizeBytes: 5}
	f.apply(t, r)
}

func (f ccFixture) wantState(t *testing.T, what string, err error, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Errorf("%s = %v, want %v", what, err, want)
	}
}

func TestAMovedComputeContainerHasItsOwnFiles(t *testing.T) {
	f := newWSFixture(t, 1, 1)
	ten := f.tenant(DefaultTenantID)
	from := f.stoppedWithVolume(t, f.storage)
	for user, tenant := range map[uint]TenantID{f.alice: DefaultTenantID, f.carol: 2} {
		if _, err := ten.SetComputeContainerSSHKeys(from.ID, user, []uint{f.key(t, tenant, user, "key")}); err != nil {
			t.Fatal(err)
		}
	}
	reach := ccrow.Reach{Mode: ccrow.NetworkOpen, Allow: []string{"10.0.8.0/24", "10.0.9.0/24"}, Deny: []string{"10.0.0.0/8"}}
	if set, err := ten.SetComputeContainerReach(from.ID, reach); err != nil || !reflect.DeepEqual(set.Reach, reach) {
		t.Fatalf("it reaches %+v, %v", set.Reach, err)
	}
	to, err := ten.MoveComputeContainer(from.ID, f.moveTo(f.nodes[1]))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(to.Reach, reach) {
		t.Errorf("elsewhere it reaches %+v", to.Reach)
	}
	if len(to.Keys) != 2 {
		t.Errorf("it opens to %+v, not to the keys of its owner and the administrator", to.Keys)
	}
	if to.Name != "train-2" || to.State != proto.ComputeContainerMoving || to.MovesFrom != from.ID || to.NodeID != f.nodes[1].ID || to.Created ||
		to.Image != proto.ComputeContainerSnapshotRef(from.ID, 1) || to.SSHUser != "dev" || !to.RunProgram || !to.Privileged || len(to.Env) != 1 || to.Env[0].Value != "b" || len(to.Ports) != 1 || to.Ports[0].Port != 8888 {
		t.Errorf("the new one is %+v", to)
	}
	volume, err := f.s.GetComputeContainerVolumeAcrossTenants(to.VolumeID)
	if err != nil || to.VolumeID == from.VolumeID || volume.NodeID != f.nodes[1].ID || volume.Name != "data-2" ||
		volume.Format != proto.ComputeContainerVolumeDisk || volume.LimitBytes != 1<<30 {
		t.Errorf("its volume is %+v, %v", volume, err)
	}
	if set, err := f.s.NodeComputeContainersAcrossTenants(f.nodes[1].ID); err != nil || len(set.ComputeContainers) != 1 || set.ComputeContainers[0].MovesFrom == "" {
		t.Errorf("its node has %+v, %v", set, err)
	}

	if now := f.get(t, from.ID); now.MovingTo != to.ID || now.Snapshot.State != proto.ComputeContainerSnapshotRunning || now.State != proto.ComputeContainerStopped {
		t.Errorf("the first one is %+v", now)
	}
	f.saved(t, from.ID, proto.ComputeContainerSnapshotSucceeded)
	_, err = ten.StartComputeContainer(from.ID, f.claim(1, f.nodes[0]))
	f.wantState(t, "start the first one", err, ccrow.ErrState)
	_, err = ten.DeleteComputeContainer(from.ID)
	f.wantState(t, "delete the first one", err, ccrow.ErrState)
	_, err = ten.MoveComputeContainer(from.ID, f.moveTo(f.nodes[1]))
	f.wantState(t, "move it twice", err, ccrow.ErrState)
	_, err = ten.RequestComputeContainerSnapshot(from.ID, "x")
	f.wantState(t, "save it", err, ccrow.ErrState)
	_, err = ten.StopComputeContainer(to.ID, "", "")
	f.wantState(t, "stop the new one", err, ccrow.ErrState)
	_, err = ten.StartComputeContainer(to.ID, f.claim(1, f.nodes[1]))
	f.wantState(t, "start the new one", err, ccrow.ErrState)

	claim := f.waiting(f.claim(1, f.nodes[1]))
	if err := ten.ArriveComputeContainer(to.ID, &claim); err != nil {
		t.Fatal(err)
	}
	if now := f.get(t, to.ID); now.State != proto.ComputeContainerPending || now.MovesFrom != "" || len(now.Held) != 1 || now.VolumeID != to.VolumeID {
		t.Errorf("it arrived as %+v", now)
	}
	if now := f.get(t, from.ID); now.MovingTo != "" || now.VolumeID != from.VolumeID || now.Binding != from.Binding {
		t.Errorf("the first one is left as %+v", now)
	}
	if _, err := ten.StartComputeContainer(from.ID, f.claim(1, f.nodes[0])); err != nil {
		t.Errorf("start the first one again: %v", err)
	}
	f.wantState(t, "arrive twice", ten.ArriveComputeContainer(to.ID, nil), ccrow.ErrState)
}

func TestASharedVolumeGoesOverOnceTheRestIsThere(t *testing.T) {
	f := newWSFixture(t, 1, 1)
	ten := f.tenant(DefaultTenantID)
	nas := Storage{Name: "nas", Type: proto.StorageNFS, Enabled: true, Path: "/nas"}
	seedRows(t, f.s, &nas)
	from := f.stoppedWithVolume(t, nas.ID)
	to, err := ten.MoveComputeContainer(from.ID, f.moveTo(f.nodes[1]))
	if err != nil || to.VolumeID != "" {
		t.Fatalf("%+v, %v", to, err)
	}
	if now := f.get(t, from.ID); now.VolumeID != from.VolumeID {
		t.Error("the volume left before the files arrived")
	}
	f.saved(t, from.ID, proto.ComputeContainerSnapshotSucceeded)
	if err := ten.ArriveComputeContainer(to.ID, nil); err != nil {
		t.Fatal(err)
	}
	if now := f.get(t, to.ID); now.VolumeID != from.VolumeID || now.State != proto.ComputeContainerStopped || now.MovesFrom != "" {
		t.Errorf("without a claim it is %+v", now)
	}
	if now := f.get(t, from.ID); now.VolumeID != "" || now.Binding != from.Binding+1 {
		t.Errorf("the first one keeps %q, binding %d", now.VolumeID, now.Binding)
	}
}

func TestAMoveThatFailedIsTriedAgainOrGivenUp(t *testing.T) {
	f := newWSFixture(t, 1, 1)
	ten := f.tenant(DefaultTenantID)
	from := f.stoppedWithVolume(t, f.storage)
	to, err := ten.MoveComputeContainer(from.ID, f.moveTo(f.nodes[1]))
	if err != nil {
		t.Fatal(err)
	}
	fail := func() {
		t.Helper()
		if err := ten.FailComputeContainerMove(to.ID, "the disk is full"); err != nil {
			t.Fatal(err)
		}
		if now := f.get(t, to.ID); now.State != proto.ComputeContainerFailed || now.Code != proto.ErrorComputeContainerMove || now.Message != "the disk is full" || now.MovesFrom != from.ID {
			t.Fatalf("it failed as %+v", now)
		}
		if now := f.get(t, from.ID); now.MovingTo != "" {
			t.Fatal("the first one is still held")
		}
	}
	retry := func(image string) {
		t.Helper()
		now, err := ten.RetryComputeContainerMove(to.ID)
		if err != nil || now.State != proto.ComputeContainerMoving || now.Image != image || now.Code != "" {
			t.Fatalf("tried again: %+v, %v", now, err)
		}
	}
	first, second := proto.ComputeContainerSnapshotRef(from.ID, 1), proto.ComputeContainerSnapshotRef(from.ID, 2)
	fail()
	_, err = ten.RetryComputeContainerMove(to.ID)
	f.wantState(t, "try again while the first one is being saved", err, ccrow.ErrState)
	f.saved(t, from.ID, proto.ComputeContainerSnapshotFailed)
	retry(second) // the system disk was not saved
	f.saved(t, from.ID, proto.ComputeContainerSnapshotSucceeded)
	fail()
	retry(second) // it was, and has not changed since
	if first == second || f.get(t, from.ID).Snapshot.Seq != 2 {
		t.Error("it was saved again for nothing")
	}
	fail()

	// It ran again: what was saved is old.
	started, err := ten.StartComputeContainer(from.ID, f.claim(1, f.nodes[0]))
	if err != nil {
		t.Fatal(err)
	}
	f.apply(t, reportOf(started, proto.ComputeContainerRunning))
	_, err = ten.RetryComputeContainerMove(to.ID)
	f.wantState(t, "try again while the first one runs", err, ccrow.ErrState)
	stopped, err := ten.StopComputeContainer(from.ID, "", "")
	if err != nil {
		t.Fatal(err)
	}
	f.apply(t, reportOf(stopped, proto.ComputeContainerStopped))
	retry(proto.ComputeContainerSnapshotRef(from.ID, 3))

	f.saved(t, from.ID, proto.ComputeContainerSnapshotSucceeded)
	var last Image
	if err := f.s.DB().Where("image_ref = ?", proto.ComputeContainerSnapshotRef(from.ID, 3)).First(&last).Error; err != nil {
		t.Fatal(err)
	}
	seedRows(t, f.s, &ImageNode{ImageVersionID: last.ID, NodeID: f.nodes[1].ID, State: ImageStateSyncing})
	if removed, err := ten.DeleteComputeContainer(to.ID); err != nil || !removed {
		t.Fatalf("give it up: %t, %v", removed, err)
	}
	volume, err := f.s.GetComputeContainerVolumeAcrossTenants(to.VolumeID)
	if err != nil || volume.State != ccrow.VolumeDeleting {
		t.Errorf("its volume is %+v, %v", volume, err)
	}
	images := func(state string) []ccrow.SavedImage {
		t.Helper()
		if err := f.s.DB().Model(&ImageNode{}).Where("node_id = ?", f.nodes[1].ID).Update("state", state).Error; err != nil {
			t.Fatal(err)
		}
		list, err := f.s.DeletingSavedImagesAcrossTenants()
		if err != nil {
			t.Fatal(err)
		}
		return list
	}
	if list := images(ImageStateSyncing); len(list) != 0 {
		t.Errorf("images are removed while they are copied: %+v", list)
	}
	if list := images(ImageStatePresent); len(list) != 1 || len(list[0].NodeIDs) != 2 || list[0].Ref != proto.ComputeContainerSnapshotRef(from.ID, 3) {
		t.Errorf("of the images %+v are to be removed", list)
	}
	if now := f.get(t, from.ID); now.MovingTo != "" || now.VolumeID != from.VolumeID {
		t.Errorf("the first one is left as %+v", now)
	}
	if err := ten.FailComputeContainerMove(to.ID, "late"); err != nil {
		t.Errorf("a late failure: %v", err)
	}
}

func TestAMoveKeepsWithinTheQuota(t *testing.T) {
	f := newWSFixture(t, 1, 1)
	ten := f.tenant(DefaultTenantID)
	from := f.stoppedWithVolume(t, f.storage)
	for kind, quota := range map[string]ccrow.Quota{
		ccrow.QuotaComputeContainers: {MaxComputeContainers: 1},
		ccrow.QuotaVolumes:           {MaxVolumes: 1},
	} {
		m := f.moveTo(f.nodes[1])
		m.Quota = quota
		var refused *ccrow.QuotaError
		if _, err := ten.MoveComputeContainer(from.ID, m); !errors.As(err, &refused) || refused.Kind != kind {
			t.Errorf("%s: %v", kind, err)
		}
	}
	m := f.moveTo(f.nodes[1])
	m.Name = "train"
	_, err := ten.MoveComputeContainer(from.ID, m)
	f.wantState(t, "the same name", err, ccrow.ErrNameTaken)
	if now := f.get(t, from.ID); now.Snapshot.State != "" || now.MovingTo != "" {
		t.Errorf("a refused move left %+v", now)
	}
}
