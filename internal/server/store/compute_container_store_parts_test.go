package store

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
)

func TestComputeContainerPortsIdleAndKeep(t *testing.T) {
	f := newWSFixture(t, 1)
	ten := f.tenant(DefaultTenantID)
	w := f.create(t, f.alice, "dev", f.claim(1, f.nodes[0]))
	for _, p := range []ccrow.Port{{Port: 80, Name: "web", Protocol: ccrow.PortHTTP, Visibility: ccrow.VisibilityPrivate}, {Port: 22, Name: "raw", Protocol: ccrow.PortTCP, Visibility: ccrow.VisibilityPublic}} {
		if _, err := ten.AddComputeContainerPort(w.ID, p); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := ten.AddComputeContainerPort(w.ID, ccrow.Port{Port: 80, Name: "again"}); !errors.Is(err, ccrow.ErrNameTaken) {
		t.Fatalf("same port twice = %v", err)
	}
	got, err := ten.SetComputeContainerPortVisibility(w.ID, 80, ccrow.VisibilityPublic)
	if err != nil || got.Ports[0].Visibility != ccrow.VisibilityPublic {
		t.Fatalf("visibility = %+v, %v", got.Ports, err)
	}
	pool := []int{20000}
	if p, err := ten.AssignComputeContainerEntryPort(w.ID, 22, pool); err != nil || p != 20000 {
		t.Fatalf("assign = %d, %v", p, err)
	}
	if p, err := ten.AssignComputeContainerEntryPort(w.ID, 80, pool); err != nil || p != 0 {
		t.Fatalf("assign from an empty pool = %d, %v", p, err)
	}
	if p, err := ten.AssignComputeContainerEntryPort(w.ID, 22, pool); err != nil || p != 20000 {
		t.Fatalf("assign again = %d, %v", p, err)
	}
	if _, err := ten.RemoveComputeContainerPort(w.ID, 81); !errors.Is(err, ccrow.ErrNotFound) {
		t.Fatalf("remove an undeclared port = %v", err)
	}
	if _, err := ten.RemoveComputeContainerPort(w.ID, 80); err != nil {
		t.Fatal(err)
	}

	since := time.Now()
	idle := func(at *time.Time) {
		t.Helper()
		if err := f.s.SetComputeContainersIdleAcrossTenants(map[string]*time.Time{w.ID: at}); err != nil {
			t.Fatal(err)
		}
	}
	if idle(&since); f.get(t, w.ID).IdleSince != nil {
		t.Fatal("one that does not run was noted idle")
	}
	f.apply(t, reportOf(w, proto.ComputeContainerRunning))
	events := f.s.Bus.Subscribe(16, ccrow.Topic, ccrow.TopicDesired)
	defer events.Close()
	idle(&since)
	if ev := <-events.C(); ev.Topic != ccrow.Topic || len(events.C()) != 0 || !f.get(t, w.ID).IdleSince.Equal(since.UTC()) {
		t.Fatalf("idle: %+v", ev)
	}
	// A report saying nothing new writes and announces nothing.
	f.apply(t, reportOf(w, proto.ComputeContainerRunning))
	if len(events.C()) != 0 {
		t.Fatal("an unchanged report was announced")
	}
	if idle(nil); f.get(t, w.ID).IdleSince != nil {
		t.Fatal("still noted idle")
	}
	until := since.Add(time.Hour)
	if kept, err := ten.KeepComputeContainerUntil(w.ID, &until); err != nil || kept.KeepUntil == nil {
		t.Fatalf("keep = %v, %v", kept.KeepUntil, err)
	}
	if _, err := ten.StopComputeContainer(w.ID, "", ""); err != nil {
		t.Fatal(err)
	}
	f.apply(t, reportOf(w, proto.ComputeContainerStopped))
	if got := f.get(t, w.ID); got.Ports[0].EntryPort != 0 {
		t.Fatalf("entry port kept after stop: %+v", got.Ports)
	}
}

func TestComputeContainerVolumesDirsAndQuotas(t *testing.T) {
	f := newWSFixture(t, 1)
	ten := f.tenant(DefaultTenantID)
	v, err := ten.CreateComputeContainerVolume(ccrow.Volume{UserID: f.alice, Name: "data", StorageID: f.storage, LimitBytes: 1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ten.CreateComputeContainerVolume(ccrow.Volume{UserID: f.alice, Name: "data", StorageID: f.storage}); !errors.Is(err, ccrow.ErrNameTaken) {
		t.Fatalf("same name = %v", err)
	}
	dir, err := f.site().SaveComputeContainerSharedDir(ccrow.SharedDir{Name: "sets", StorageID: f.storage, Rel: "sets"})
	if err != nil {
		t.Fatal(err)
	}
	dir.ReadOnly = true
	if _, err := f.site().SaveComputeContainerSharedDir(dir); err != nil {
		t.Fatal(err)
	}
	if dirs, err := f.s.ComputeContainerSharedDirs(); err != nil || len(dirs) != 1 || !dirs[0].ReadOnly {
		t.Fatalf("dirs = %+v, %v", dirs, err)
	}
	w, err := ten.CreateComputeContainer(ccrow.ComputeContainer{UserID: f.alice, Name: "dev", Image: "x", VolumeID: v.ID,
		Mounts: []ccrow.Mount{{Kind: ccrow.MountShared, RefID: dir.ID, Target: "/shared/sets"}}}, nil, f.claim(1, f.nodes[0]))
	if err != nil {
		t.Fatal(err)
	}
	if err := ten.ResizeComputeContainerVolume(v.ID, 10); err != nil {
		t.Fatal(err)
	}
	if err := ten.RecordComputeContainerVolumeUsage(v.ID, 7, true, time.Now()); err != nil {
		t.Fatal(err)
	}
	if list, err := ten.ComputeContainerVolumesByID([]string{v.ID, "vol-000000000000"}); err != nil || len(list) != 1 || list[0].ID != v.ID {
		t.Fatalf("by id = %+v, %v", list, err)
	}
	if list, err := f.tenant(2).ComputeContainerVolumesByID([]string{v.ID}); err != nil || len(list) != 0 {
		t.Fatalf("another tenant by id = %+v, %v", list, err)
	}
	if list, err := ten.ComputeContainerVolumes(f.alice); err != nil || len(list) != 1 || list[0].LimitBytes != 10 || *list[0].UsedBytes != 7 || list[0].ComputeContainerID != w.ID {
		t.Fatalf("volumes = %+v, %v", list, err)
	}
	if err := ten.TrashComputeContainerVolume(v.ID, time.Now()); !errors.Is(err, ccrow.ErrVolumeInUse) {
		t.Fatalf("delete mounted = %v", err)
	}
	if err := f.site().DeleteComputeContainerSharedDir(dir.ID); !errors.Is(err, ccrow.ErrState) {
		t.Fatalf("delete a mounted dir = %v", err)
	}
	var inUse *InUseError
	if err := f.s.DeleteStorage(f.storage); !errors.As(err, &inUse) {
		t.Fatalf("delete a storage with volumes = %v", err)
	}
	set, err := f.s.NodeComputeContainersAcrossTenants(f.nodes[0].ID)
	if err != nil || len(set.ComputeContainers) != 1 || set.Volumes[v.ID].ComputeContainerID != w.ID {
		t.Fatalf("node set = %+v, %v", set, err)
	}
	// Deleting one whose node never had a container still waits for the node.
	if removed, err := ten.DeleteComputeContainer(w.ID); err != nil || removed {
		t.Fatalf("delete = %v, %v", removed, err)
	}
	gone := reportOf(w, proto.ComputeContainerStopped)
	gone.Removed = true
	f.apply(t, gone)
	if err := ten.PurgeComputeContainerVolume(v.ID); err != nil {
		t.Fatal(err)
	}
	if list, err := f.s.UnsettledComputeContainerVolumesAcrossTenants(); err != nil || len(list) != 1 {
		t.Fatalf("deleting = %+v, %v", list, err)
	}
	if err := ten.RemoveComputeContainerVolume(v.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.site().DeleteComputeContainerSharedDir(dir.ID); err != nil {
		t.Fatal(err)
	}

	if _, ok, err := ten.ComputeContainerQuota(f.alice); err != nil || ok {
		t.Fatalf("no override = %v, %v", ok, err)
	}
	for _, max := range []int{1, 2} {
		if err := ten.SetComputeContainerQuota(f.alice, &ccrow.Quota{MaxCards: max}); err != nil {
			t.Fatal(err)
		}
	}
	if q, ok, err := ten.ComputeContainerQuota(f.alice); err != nil || !ok || q.MaxCards != 2 {
		t.Fatalf("override = %+v, %v, %v", q, ok, err)
	}
	if err := ten.SetComputeContainerQuota(f.alice, nil); err != nil {
		t.Fatal(err)
	}
	if err := f.tenant(2).SetComputeContainerQuota(f.alice, nil); !errors.Is(err, ccrow.ErrNotFound) {
		t.Fatalf("another tenant's account = %v", err)
	}
}

func TestWaitingComputeContainerOverQuotaStopsReserving(t *testing.T) {
	f := newWSFixture(t, 1, 1)
	ten := f.tenant(DefaultTenantID)
	holder := f.create(t, f.bob, "holder", f.claim(1, f.nodes[0]))
	waiter := f.create(t, f.alice, "waiter", f.waiting(f.claim(1, f.nodes[0])))
	if _, err := ten.StopComputeContainer(holder.ID, "", ""); err != nil {
		t.Fatal(err)
	}
	f.apply(t, reportOf(holder, proto.ComputeContainerStopped))
	// Alice took a card elsewhere and has as many as her quota allows.
	f.create(t, f.alice, "other", f.claim(1, f.nodes[1]))
	over := f.claim(1, f.nodes[0])
	over.Quota = ccrow.Quota{MaxCards: 1}
	var quota *ccrow.QuotaError
	if _, err := ten.ClaimWaitingComputeContainer(waiter.ID, over); !errors.As(err, &quota) {
		t.Fatalf("claim over quota = %v", err)
	}
	if got := f.create(t, f.bob, "next", f.claim(1, f.nodes[0])); len(got.Held) != 1 {
		t.Fatalf("the refused waiter still keeps the card: %+v", got)
	}
}

func TestAdministratorKeys(t *testing.T) {
	f := newWSFixture(t)
	for _, admin := range []struct {
		user   uint
		tenant TenantID
	}{{f.alice, DefaultTenantID}, {f.carol, 2}, {f.bob, DefaultTenantID}} {
		if admin.user != f.bob {
			seedRows(t, f.s, &UserSSHKey{TenantID: admin.tenant, UserID: admin.user, Name: "k", PublicKey: "ssh-ed25519 A", Fingerprint: "f"})
			if err := f.s.DB().Model(&User{}).Where("id = ?", admin.user).Update("role", "admin").Error; err != nil {
				t.Fatal(err)
			}
		}
	}
	keys, err := f.s.AdministratorSSHKeysAcrossTenants()
	if err != nil || len(keys) != 2 || len(keys[0]) != 1 || keys[0][0].UserID != f.alice || len(keys[2]) != 1 {
		t.Fatalf("keys = %+v, %v", keys, err)
	}
	if err := f.s.DB().Model(&User{}).Where("id = ?", f.alice).Update("disabled_at", time.Now()).Error; err != nil {
		t.Fatal(err)
	}
	if keys, err := f.s.AdministratorSSHKeysAcrossTenants(); err != nil || len(keys[0]) != 0 {
		t.Fatalf("a disabled administrator's key = %+v, %v", keys, err)
	}
}

func TestSnapshotFailureAndPolicy(t *testing.T) {
	f := newWSFixture(t, 1)
	ten := f.tenant(DefaultTenantID)
	w := f.create(t, f.alice, "dev", f.claim(1, f.nodes[0]))
	if _, err := ten.RequestComputeContainerSnapshot(w.ID, "early"); !errors.Is(err, ccrow.ErrState) {
		t.Fatalf("snapshot with no container = %v", err)
	}
	f.apply(t, reportOf(w, proto.ComputeContainerRunning))
	asked, err := ten.RequestComputeContainerSnapshot(w.ID, "mine")
	if err != nil {
		t.Fatal(err)
	}
	failed := reportOf(asked, proto.ComputeContainerRunning)
	failed.Snapshot = &ccrow.SnapshotReport{Seq: asked.Snapshot.Seq, State: proto.ComputeContainerSnapshotFailed, Code: proto.ErrorComputeContainerSnapshotFailed}
	f.apply(t, failed)
	if got := f.get(t, w.ID).Snapshot; got.State != proto.ComputeContainerSnapshotFailed || got.Code != proto.ErrorComputeContainerSnapshotFailed {
		t.Fatalf("snapshot = %+v", got)
	}

	if !reflect.DeepEqual(f.s.ComputeContainerPolicy(), ccrow.DefaultPolicy()) {
		t.Fatal("unset policy is not the default")
	}
	if err := CheckSettingValue(SettingComputeContainers, "null"); !IsInvalidSetting(err) {
		t.Fatalf("a null policy = %v", err)
	}
	if err := f.site().SetComputeContainerPolicy(ccrow.DefaultPolicy()); err != nil {
		t.Fatal(err)
	}
}
