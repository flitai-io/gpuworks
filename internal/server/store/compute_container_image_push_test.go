package store

import (
	"slices"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
)

func TestASavedImageIsPushedOnceToARepository(t *testing.T) {
	f := newWSFixture(t, 1)
	ten := f.tenant(DefaultTenantID)
	w := f.create(t, f.alice, "dev", f.claim(1, f.nodes[0]))
	f.apply(t, reportOf(w, proto.ComputeContainerRunning))
	asked, err := ten.writes().RequestComputeContainerSnapshot(w.ID, "mine", 0)
	if err != nil {
		t.Fatal(err)
	}
	done := reportOf(asked, proto.ComputeContainerRunning)
	done.Snapshot = &ccrow.SnapshotReport{Seq: asked.Snapshot.Seq, State: proto.ComputeContainerSnapshotSucceeded, SizeBytes: 5}
	f.apply(t, done)

	// One from before the columns was never pushed.
	db := acrossTenants(f.s.DB()).db
	for _, column := range []string{"registry_ref", "push_state", "push_message"} {
		if err := db.Exec("ALTER TABLE `compute_container_images` DROP COLUMN `" + column + "`").Error; err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if err := addComputeContainerImagePush(db); err != nil {
			t.Fatal(err)
		}
	}
	image := func() ccrow.SavedImage {
		t.Helper()
		images, err := ten.SavedImages(f.alice)
		if err != nil || len(images) != 1 {
			t.Fatalf("%+v %v", images, err)
		}
		return images[0]
	}
	is := func(what string, state ccrow.ImagePushState, ref, message, pulled string, waiting int) {
		t.Helper()
		i := image()
		if i.PushState != state || i.RegistryRef != ref || i.PushMessage != message {
			t.Errorf("%s: %q %q %q", what, i.PushState, i.RegistryRef, i.PushMessage)
		}
		if at, err := ten.SavedImageInRegistry(i.Ref); err != nil || at != pulled {
			t.Errorf("%s: pulled from %q, %v", what, at, err)
		}
		if at, err := f.tenant(2).SavedImageInRegistry(i.Ref); err != nil || at != "" {
			t.Errorf("%s: another tenant pulls from %q, %v", what, at, err)
		}
		if all, err := f.s.PushingSavedImagesAcrossTenants(); err != nil || len(all) != waiting {
			t.Errorf("%s: to be pushed %+v, %v", what, all, err)
		}
	}
	id, tag := image().ID, ":"+w.ID+"-1"
	is("at first", "", "", "", "", 0)
	f.wantState(t, "another tenant's", f.tenant(2).writes().PushSavedImage(id, "r.example.com/a"), ccrow.ErrNotFound)
	push := func(repository string) error { return ten.writes().PushSavedImage(id, repository) }
	end := func(repository string, state ccrow.ImagePushState, message string) {
		t.Helper()
		if err := ten.EndSavedImagePush(id, repository+tag, state, message); err != nil {
			t.Fatal(err)
		}
	}
	f.wantState(t, "push", push("r.example.com/a"), nil)
	is("asked for", ccrow.ImagePushing, "r.example.com/a"+tag, "", "", 1)
	f.wantState(t, "push it twice", push("r.example.com/a"), ccrow.ErrState)
	end("r.example.com/b", ccrow.ImagePushed, "")
	is("the end of another push", ccrow.ImagePushing, "r.example.com/a"+tag, "", "", 1)
	end("r.example.com/a", ccrow.ImagePushFailed, "denied")
	is("denied", ccrow.ImagePushFailed, "r.example.com/a"+tag, "denied", "", 0)
	f.wantState(t, "push it again", push("r.example.com/a"), nil)
	end("r.example.com/a", ccrow.ImagePushed, "")
	is("there", ccrow.ImagePushed, "r.example.com/a"+tag, "", "r.example.com/a"+tag, 0)
	f.wantState(t, "push what is there", push("r.example.com/a"), ccrow.ErrState)
	f.wantState(t, "push it to the site's new repository", push("r.example.com/c"), nil)
	f.wantState(t, "delete it", ten.writes().DeleteSavedImage(id), nil)
	if all, err := f.s.PushingSavedImagesAcrossTenants(); err != nil || len(all) != 0 {
		t.Errorf("one that is deleted is still pushed: %+v, %v", all, err)
	}
}

// A node that pulled the image is known to hold it as soon as its container is
// there: a deletion right after must reach it.
func TestTheNodeOfAContainerHoldsTheSavedImageItIsMadeFrom(t *testing.T) {
	f := newWSFixture(t, 1, 1)
	ten := f.tenant(DefaultTenantID)
	w := f.create(t, f.alice, "dev", f.claim(1, f.nodes[0]))
	f.apply(t, reportOf(w, proto.ComputeContainerRunning))
	if _, err := ten.writes().RequestComputeContainerSnapshot(w.ID, "mine", 0); err != nil {
		t.Fatal(err)
	}
	f.saved(t, w.ID, proto.ComputeContainerSnapshotSucceeded)
	held := func() ccrow.SavedImage {
		t.Helper()
		images, err := ten.SavedImages(f.alice)
		if err != nil || len(images) != 1 {
			t.Fatalf("%+v %v", images, err)
		}
		return images[0]
	}
	other, err := ten.CreateComputeContainer(ccrow.ComputeContainer{UserID: f.alice, Name: "there", Image: held().Ref}, nil, f.claim(1, f.nodes[1]))
	if err != nil {
		t.Fatal(err)
	}
	pulling := reportOf(other, proto.ComputeContainerPulling)
	pulling.Container = false
	f.apply(t, pulling)
	if got := held().NodeIDs; !slices.Equal(got, []uint{f.nodes[0].ID}) {
		t.Fatalf("held by %v while it is pulled", got)
	}
	f.apply(t, reportOf(other, proto.ComputeContainerStarting))
	if got := held().NodeIDs; !slices.Equal(got, []uint{f.nodes[0].ID, f.nodes[1].ID}) {
		t.Fatalf("held by %v once its container is there", got)
	}
}
