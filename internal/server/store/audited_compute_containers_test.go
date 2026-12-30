package store

import (
	"fmt"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
	"gpuworks.ai/gpuworks/internal/server/sshkeys"
)

// Every write of a request records one event naming its object, in the
// object's tenant and in its own transaction: when the append fails nothing is
// written and nothing announced. The platform's own writes record nothing.
func TestAuditedComputeContainerWrites(t *testing.T) {
	f := newWSFixtureWith(t, OpenOptions{Audit: true}, 2)
	node := f.nodes[0]
	ten, other := f.tenant(DefaultTenantID), f.tenant(2)
	events := f.s.Bus.Subscribe(256, ccrow.Topic, ccrow.TopicDesired, sshkeys.Topic, ComputeContainerVolumeTopic,
		ComputeContainerQuotaTopic, ComputeContainerSharedDirTopic, "setting")
	defer events.Close()
	rename := func(from, to string) {
		t.Helper()
		if err := f.s.DB().Exec("ALTER TABLE " + from + " RENAME TO " + to).Error; err != nil {
			t.Fatal(err)
		}
	}
	audited := func(name string, run func() error, object func() AuditObject) {
		t.Helper()
		before := len(storedAudit(t, f.s))
		for len(events.C()) > 0 {
			<-events.C()
		}
		rename("audit_events", "audit_away")
		err := run()
		rename("audit_away", "audit_events")
		if err == nil || len(events.C()) != 0 {
			t.Fatalf("%s with a failing append = %v, %d announced", name, err, len(events.C()))
		}
		// The same write now succeeds, so the failed one left nothing behind.
		if err := run(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		rows := storedAudit(t, f.s)
		if len(rows) != before+1 {
			t.Fatalf("%s: %d events, want 1", name, len(rows)-before)
		}
		row, want := rows[len(rows)-1], object()
		tenant := want.tenant
		if tenant == 0 {
			tenant = DefaultTenantID
		}
		if row.ObjectKind == nil || *row.ObjectKind != fmt.Sprint(want.kind) || *row.ObjectID != want.id ||
			row.ObjectName == nil || *row.ObjectName != want.name || row.TenantID != tenant {
			t.Fatalf("%s: event %+v, want %+v", name, row, want)
		}
	}
	silent := func(name string, run func() error) {
		t.Helper()
		before := len(storedAudit(t, f.s))
		if err := run(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if n := len(storedAudit(t, f.s)) - before; n != 0 {
			t.Fatalf("%s appended %d events", name, n)
		}
	}
	errOf := func(_ ccrow.ComputeContainer, err error) error { return err }

	audited("policy", func() error { return f.site().SetComputeContainerPolicy(ccrow.DefaultPolicy()) },
		func() AuditObject { return SettingAuditObject(SettingComputeContainers) })
	var dir ccrow.SharedDir
	dirObject := func() AuditObject { return ComputeContainerSharedDirAuditObject(dir.ID, "sets") }
	audited("save directory", func() error {
		saved, err := f.site().SaveComputeContainerSharedDir(ccrow.SharedDir{Name: "sets", StorageID: f.storage, Rel: "sets"})
		if err == nil {
			dir = saved
		}
		return err
	}, dirObject)
	var volume ccrow.Volume
	volumeObject := func() AuditObject { return ComputeContainerVolumeAuditObject(volume) }
	audited("create volume", func() error {
		v, err := ten.CreateComputeContainerVolume(ccrow.Volume{UserID: f.alice, Name: "data", StorageID: f.storage})
		if err == nil {
			volume = v
		}
		return err
	}, volumeObject)
	w := ccrow.ComputeContainer{ID: "cc-aaaaaaaaaaaa", TenantID: uint(DefaultTenantID), Name: "dev"}
	ccObject := func() AuditObject { return ComputeContainerAuditObject(w) }
	audited("create", func() error {
		return errOf(ten.CreateComputeContainer(ccrow.ComputeContainer{ID: w.ID, UserID: f.alice, Name: w.Name, Image: "x", VolumeID: volume.ID},
			nil, f.claim(1, node)))
	}, ccObject)
	audited("add port", func() error { return errOf(ten.AddComputeContainerPort(w.ID, ccrow.Port{Port: 80, Name: "web"})) }, ccObject)
	audited("port visibility", func() error {
		return errOf(ten.SetComputeContainerPortVisibility(w.ID, 80, ccrow.VisibilityPublic, ""))
	}, ccObject)
	audited("network", func() error {
		return errOf(ten.SetComputeContainerReach(w.ID, ccrow.Reach{Mode: ccrow.NetworkInternet}))
	}, ccObject)
	audited("SSH keys", func() error { return errOf(ten.SetComputeContainerSSHKeys(w.ID, f.alice, nil)) }, ccObject)
	audited("remove port", func() error { return errOf(ten.RemoveComputeContainerPort(w.ID, 80)) }, ccObject)
	until := time.Now().Add(time.Hour)
	audited("keep", func() error { return errOf(ten.KeepComputeContainerUntil(w.ID, &until)) }, ccObject)
	audited("resize volume", func() error { return ten.ResizeComputeContainerVolume(volume.ID, 1<<30) }, volumeObject)
	audited("restart", func() error { return errOf(ten.RestartComputeContainer(w.ID)) }, ccObject)
	silent("a report", func() error {
		return f.s.ApplyComputeContainerReportAcrossTenants(reportOf(f.get(t, w.ID), proto.ComputeContainerRunning))
	})
	silent("idle", func() error { return f.s.SetComputeContainersIdleAcrossTenants(map[string]*time.Time{w.ID: &until}) })
	silent("volume usage", func() error { return ten.RecordComputeContainerVolumeUsage(volume.ID, 1, true, time.Now()) })
	audited("snapshot", func() error { return errOf(ten.RequestComputeContainerSnapshot(w.ID, "mine")) }, ccObject)
	silent("snapshot outcome", func() error {
		r := reportOf(f.get(t, w.ID), proto.ComputeContainerRunning)
		r.Snapshot = &ccrow.SnapshotReport{Seq: 1, State: proto.ComputeContainerSnapshotFailed}
		return f.s.ApplyComputeContainerReportAcrossTenants(r)
	})
	saved := func() ccrow.SavedImage {
		t.Helper()
		if err := errOf(ten.RequestComputeContainerSnapshot(w.ID, "kept")); err != nil {
			t.Fatal(err)
		}
		r := reportOf(f.get(t, w.ID), proto.ComputeContainerRunning)
		r.Snapshot = &ccrow.SnapshotReport{Seq: 2, State: proto.ComputeContainerSnapshotSucceeded}
		f.apply(t, r)
		images, err := ten.SavedImages(0)
		if err != nil || len(images) != 1 {
			t.Fatalf("%+v %v", images, err)
		}
		return images[0]
	}
	image := saved()
	audited("push of an image", func() error { return ten.writes().PushSavedImage(image.ID, "r.example.com/a") }, func() AuditObject { return SavedImageAuditObject(image) })
	silent("the end of a push", func() error {
		return ten.EndSavedImagePush(image.ID, "r.example.com/a:"+w.ID+"-2", ccrow.ImagePushed, "")
	})
	audited("stop", func() error { return errOf(ten.writes().StopComputeContainer(w.ID, "", "")) }, ccObject)
	silent("stopping what is stopping", func() error { return errOf(ten.writes().StopComputeContainer(w.ID, "", "")) })
	silent("a stopped report", func() error {
		return f.s.ApplyComputeContainerReportAcrossTenants(reportOf(f.get(t, w.ID), proto.ComputeContainerStopped))
	})
	audited("start", func() error { return errOf(ten.StartComputeContainer(w.ID, f.claim(1, node))) }, ccObject)
	silent("the platform's stop", func() error { return errOf(ten.StopComputeContainer(w.ID, proto.ErrorComputeContainerIdle, "idle")) })
	waiting := f.create(t, f.alice, "later", f.waiting(f.claim(2, node)))
	silent("the report of that stop", func() error {
		return f.s.ApplyComputeContainerReportAcrossTenants(reportOf(f.get(t, w.ID), proto.ComputeContainerStopped))
	})
	silent("the queue's claim", func() error { return errOf(ten.ClaimWaitingComputeContainer(waiting.ID, f.claim(2, node))) })

	carol := func() AuditObject { return UserAuditObject(&User{ID: f.carol, Username: "carol", TenantID: 2}) }
	audited("quota", func() error { return other.SetComputeContainerQuota(f.carol, &ccrow.Quota{MaxCards: 1}) }, carol)
	var key sshkeys.Key
	keyObject := func() AuditObject { return SSHKeyAuditObject(2, key.ID, "laptop") }
	audited("add key", func() error {
		added, err := other.AddSSHKey(sshkeys.Key{UserID: f.carol, Name: "laptop", PublicKey: "ssh-ed25519 A", Fingerprint: "f"})
		if err == nil {
			key = added
		}
		return err
	}, keyObject)
	audited("remove key", func() error { return other.RemoveSSHKey(f.carol, key.ID) }, keyObject)

	audited("delete", func() error {
		_, err := ten.DeleteComputeContainer(w.ID)
		return err
	}, ccObject)
	silent("a removed report", func() error {
		r := reportOf(f.get(t, w.ID), proto.ComputeContainerStopped)
		r.Removed = true
		return f.s.ApplyComputeContainerReportAcrossTenants(r)
	})
	audited("trash volume", func() error { return ten.TrashComputeContainerVolume(volume.ID, time.Now().Add(time.Hour)) }, volumeObject)
	silent("settle volume", func() error { return ten.SettleComputeContainerVolume(volume.ID, ccrow.VolumeTrashing) })
	audited("restore volume", func() error { return ten.RestoreComputeContainerVolume(volume.ID, "") }, volumeObject)
	audited("purge volume", func() error { return ten.PurgeComputeContainerVolume(volume.ID) }, volumeObject)
	silent("remove volume", func() error { return ten.RemoveComputeContainerVolume(volume.ID) })
	audited("delete directory", func() error { return f.site().DeleteComputeContainerSharedDir(dir.ID) }, dirObject)
}
