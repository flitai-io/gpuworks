package apps

import (
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	firstparty "gpuworks.ai/gpuworks/apps"
	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
	"gpuworks.ai/gpuworks/internal/server/messages"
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

// The apps this binary ships are the first-party acceptance and
// evalscope: seeded as builtin and trusted, listed as not removable, refused
// to an import or a delete, and seeded again without a change at the next
// start.
func TestTheServerShipsTheFirstPartyApps(t *testing.T) {
	r := newRig(t)
	if err := r.svc.SeedBuiltin(t.Context(), firstparty.Builtin()); err != nil {
		t.Fatal(err)
	}
	entries, err := r.svc.Catalog(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name)
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{"acceptance", "evalscope"}) {
		t.Fatalf("built-in apps = %v", names)
	}
	for name, jobs := range map[string]bool{"acceptance": true, "evalscope": false} {
		entry := catalogEntryOf(t, r, name)
		if entry.Source != approw.SourceBuiltin || !entry.Trusted || entry.Removable || (len(entry.Jobs) > 0) != jobs {
			t.Fatalf("%s = %+v", name, entry)
		}
		if err := r.svc.DeleteApp(t.Context(), name); productCode(err) != messages.ErrorAppBuiltin {
			t.Fatalf("delete %s: %v", name, err)
		}
		app, _ := r.st.AppByName(name)
		_, _, err := r.svc.Import(t.Context(), dto.AppImportRequest{Compose: app.Compose, Grants: grantsFor(t, app.Compose, true)})
		if productCode(err) != messages.ErrorAppBuiltin {
			t.Fatalf("import over %s: %v", name, err)
		}
	}
	acc := catalogEntryOf(t, r, "acceptance")
	// One app, one resident service, one job per acceptance test.
	if acc.EntryMode != EntryPath || !acc.Resident || len(acc.Jobs) != 8 ||
		acc.Jobs[1].Name != "burn" || acc.Jobs[1].GPUs != 1 || acc.Jobs[4].Name != "nccl-multi" || acc.Jobs[7].Name != "cpu-mem" || acc.Jobs[7].GPUs != 0 {
		t.Fatalf("acceptance = %+v", acc)
	}
	// EvalScope is trusted and serves below a base path, so it opens in the
	// console's origin at /app/<instance>/.
	eval := catalogEntryOf(t, r, "evalscope")
	if eval.EntryMode != EntryPath || !eval.Resident || len(eval.Jobs) != 0 {
		t.Fatalf("evalscope = %+v", eval)
	}
	before, _ := r.st.AppByName("acceptance")
	if err := r.svc.SeedBuiltin(t.Context(), firstparty.Builtin()); err != nil {
		t.Fatal(err)
	}
	if after, _ := r.st.AppByName("acceptance"); !after.UpdatedAt.Equal(before.UpdatedAt) {
		t.Fatalf("an unchanged file was written again: %v -> %v", before.UpdatedAt, after.UpdatedAt)
	}
}

// A builtin a newer binary no longer ships is kept while it has instances,
// listed as removable, refused while the instances exist (APP_IN_USE) and
// deleted once they are gone. A server that does not seed learns what it
// ships all the same.
func TestABuiltinNoLongerShippedCanBeDeletedOnceItsInstancesAreGone(t *testing.T) {
	r := newRig(t)
	r.connect(t, r.a, proto.CapApps)
	web := "name: %s\nx-gpuworks:\n  schema: 2\n  title: {en: A, zh: 甲}\n  description: {en: A, zh: 甲}\nservices:\n  web:\n    image: example/%s:1\n    x-gpuworks:\n      web: {}\n"
	app := func(name string) *fstest.MapFile {
		return &fstest.MapFile{Data: []byte(strings.ReplaceAll(web, "%s", name))}
	}
	if err := r.svc.SeedBuiltin(t.Context(), fstest.MapFS{"old/compose.yaml": app("old"), "kept/compose.yaml": app("kept")}); err != nil {
		t.Fatal(err)
	}
	inst, err := r.svc.Create(t.Context(), dto.AppInstanceCreateRequest{App: "old"}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if catalogEntryOf(t, r, "old").Removable {
		t.Fatal("a shipped builtin is removable")
	}
	if err := r.svc.SeedBuiltin(t.Context(), fstest.MapFS{"kept/compose.yaml": app("kept")}); err != nil {
		t.Fatal(err)
	}
	if entry := catalogEntryOf(t, r, "old"); !entry.Removable || entry.Source != approw.SourceBuiltin {
		t.Fatalf("unshipped builtin kept for its instance = %+v", entry)
	}
	if catalogEntryOf(t, r, "kept").Removable {
		t.Fatal("a builtin still shipped became removable")
	}
	if err := r.svc.DeleteApp(t.Context(), "old"); productCode(err) != messages.ErrorAppInUse {
		t.Fatalf("delete with an instance: %v", err)
	}
	if err := r.svc.Delete(t.Context(), inst.ID); err != nil {
		t.Fatal(err)
	}
	if err := r.svc.DeleteApp(t.Context(), "old"); err != nil {
		t.Fatalf("delete once its instances are gone: %v", err)
	}
	if _, err := r.st.AppByName("old"); err == nil {
		t.Fatal("the app is still installed")
	}

	// Another server on the same store, which does not seed, knows what it
	// ships from its own files; before it is told, every builtin is shipped.
	follower := New(Options{Store: r.st, Nodes: r.nodes, Bus: r.bus, Log: r.svc.log})
	if err := r.svc.SeedBuiltin(t.Context(), fstest.MapFS{"old/compose.yaml": app("old"), "kept/compose.yaml": app("kept")}); err != nil {
		t.Fatal(err)
	}
	gone, _ := r.st.AppByName("old")
	if follower.removable(gone) {
		t.Fatal("a server not told what it ships treats a builtin as removable")
	}
	if err := follower.ShipBuiltin(fstest.MapFS{"kept/compose.yaml": app("kept")}); err != nil {
		t.Fatal(err)
	}
	if !follower.removable(gone) {
		t.Fatal("a builtin the follower does not ship is not removable there")
	}
	if installed, _ := r.st.AppByName("old"); installed.Source != approw.SourceBuiltin {
		t.Fatalf("ShipBuiltin wrote to the store: %+v", installed)
	}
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
