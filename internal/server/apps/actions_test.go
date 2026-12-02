package apps

import (
	"reflect"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
)

func catalogEntryOf(t *testing.T, r *rig, name string) dto.AppCatalogEntry {
	t.Helper()
	entries, err := r.svc.Catalog(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name == name {
			return e
		}
	}
	t.Fatalf("%s is not in the catalog: %+v", name, entries)
	return dto.AppCatalogEntry{}
}

// What an administrator may do with an instance comes from the server: an
// instance with a web entry can be opened, a running one stopped and a
// stopped one started, and an instance of an app with only jobs offers
// nothing but delete and running its jobs.
func TestInstanceActions(t *testing.T) {
	r := newRig(t)
	r.connect(t, r.a, proto.CapApps, proto.CapAppJobs)
	r.install(t, "notes", true)
	r.install(t, "tools", false)
	notes, err := r.svc.Create(t.Context(), dto.AppInstanceCreateRequest{App: "notes", StorageID: r.sharedStorage(t, "team", r.a, true)}, 1)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{ActionOpen, ActionStop, ActionRestart, ActionDelete}
	if !reflect.DeepEqual(notes.Actions, want) {
		t.Fatalf("created = %v, want %v", notes.Actions, want)
	}
	if err := r.svc.Stop(t.Context(), notes.ID); err != nil {
		t.Fatal(err)
	}
	got, _ := r.svc.Get(t.Context(), notes.ID)
	if want := []string{ActionOpen, ActionStart, ActionRestart, ActionDelete}; !reflect.DeepEqual(got.Actions, want) {
		t.Fatalf("stopped = %v, want %v", got.Actions, want)
	}
	tools := r.create(t, dto.AppInstanceCreateRequest{App: "tools"})
	if want := []string{ActionDelete, ActionRunJobs}; !reflect.DeepEqual(tools.Actions, want) {
		t.Fatalf("jobs only = %v, want %v", tools.Actions, want)
	}
	listed, err := r.svc.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range listed {
		if item.ID == tools.ID && !reflect.DeepEqual(item.Actions, []string{ActionDelete, ActionRunJobs}) {
			t.Fatalf("listed jobs only = %v", item.Actions)
		}
	}
}
