package apps

import (
	"strings"
	"testing"
	"testing/fstest"

	"gpuworks.ai/gpuworks/internal/appspec"
	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

func TestImportInstallsAndListsTheApp(t *testing.T) {
	r := newRig(t)
	res := r.install(t, "notes", true)
	if !res.Created || res.Recreated != 0 {
		t.Fatalf("import = %+v", res)
	}
	r.install(t, "tools", false)
	list, err := r.svc.Catalog(t.Context())
	if err != nil || len(list) != 2 {
		t.Fatalf("catalog = %+v, %v", list, err)
	}
	notes, tools := list[0], list[1]
	if notes.Name != "notes" || notes.Source != approw.SourceImported || !notes.Trusted || !notes.Resident ||
		notes.EntryMode != EntryPath || !notes.Gateway || notes.Sandbox != appspec.SandboxDocker ||
		notes.Data == nil || notes.Data.Prefer != "shared" || notes.Data.AllowLocal || notes.Title.ZH != "笔记" ||
		len(notes.Jobs) != 0 || notes.Views == nil {
		t.Fatalf("notes = %+v", notes)
	}
	if tools.Resident || tools.EntryMode != EntryNone || len(tools.Jobs) != 1 {
		t.Fatalf("tools = %+v", tools)
	}
	job := tools.Jobs[0]
	if job.Name != "convert" || job.GPUs != 0 || len(job.Params) != 1 {
		t.Fatalf("job = %+v", job)
	}
	p := job.Params[0]
	if p.Name != "FORMAT" || p.Type != "enum" || p.Default == nil || *p.Default != "jsonl" ||
		strings.Join(p.Options, ",") != "jsonl,csv" || p.Title.EN != "Format" {
		t.Fatalf("param = %+v", p)
	}
}

// A file with problems installs nothing and every problem comes back with its
// path and stable code.
func TestImportReturnsEveryProblem(t *testing.T) {
	r := newRig(t)
	bad := strings.Replace(fixture(t, "notes"), "schema: 2", "schema: 9", 1)
	bad = strings.Replace(bad, "MODE: plain", "MODE: plain\n      OPENAI_API_KEY: x", 1)
	_, problems, err := r.svc.Import(t.Context(), dto.AppImportRequest{Compose: bad, Grants: grantsFor(t, bad, true)})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, p := range problems {
		got[p.Code] = p.Path
		if p.Message == "" || p.Params == nil {
			t.Fatalf("problem without a message or params: %+v", p)
		}
	}
	if got[appspec.CodeSchemaUnsupported] != "x-gpuworks.schema" || got[appspec.CodeEnvReserved] != "services.web.environment.OPENAI_API_KEY" {
		t.Fatalf("problems = %+v", problems)
	}
	if list, _ := r.svc.Catalog(t.Context()); len(list) != 0 {
		t.Fatalf("a file with problems was installed: %+v", list)
	}
}

// Re-importing with new content recreates the app's instances (a new
// generation) and only its; the same file recreates nothing.
func TestReimportBumpsTheAppsInstances(t *testing.T) {
	r := newRig(t)
	r.connect(t, r.a, proto.CapApps)
	r.install(t, "notes", false)
	storage := r.sharedStorage(t, "team", r.a, true)
	inst, err := r.svc.Create(t.Context(), dto.AppInstanceCreateRequest{App: "notes", StorageID: storage}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if res := r.install(t, "notes", false); res.Created || res.Recreated != 0 {
		t.Fatalf("same file = %+v", res)
	}
	changed := strings.Replace(fixture(t, "notes"), "MODE: plain", "MODE: fancy", 1)
	res, _, err := r.svc.Import(t.Context(), dto.AppImportRequest{Compose: changed, Grants: grantsFor(t, changed, true)})
	if err != nil || res.Created || res.Recreated != 1 {
		t.Fatalf("new file = %+v, %v", res, err)
	}
	got, _ := r.st.AppInstanceByID(inst.ID)
	if got.Generation != 2 {
		t.Fatalf("generation = %d, want 2", got.Generation)
	}
	spec, err := r.svc.desired(got)
	if err != nil || spec.spec.Env["MODE"] != "fancy" {
		t.Fatalf("rendered from the new file: %+v %v", spec.spec.Env, err)
	}
}

func TestBuiltinAppCannotBeReplacedOrDeleted(t *testing.T) {
	r := newRig(t)
	fsys := fstest.MapFS{"notes/compose.yaml": {Data: []byte(fixture(t, "notes"))}}
	if err := r.svc.SeedBuiltin(t.Context(), fsys); err != nil {
		t.Fatal(err)
	}
	_, _, err := r.svc.Import(t.Context(), dto.AppImportRequest{Compose: fixture(t, "notes"), Grants: grantsFor(t, fixture(t, "notes"), true)})
	if productCode(err) != messages.ErrorAppBuiltin {
		t.Fatalf("import over a builtin: %v", err)
	}
	if err := r.svc.DeleteApp(t.Context(), "notes"); productCode(err) != messages.ErrorAppBuiltin {
		t.Fatalf("delete a builtin: %v", err)
	}
	if err := r.svc.DeleteApp(t.Context(), "nothing"); productCode(err) != messages.ErrorAppNotInstalled {
		t.Fatalf("delete an unknown app: %v", err)
	}
}

func TestDeleteAppRefusedWithInstances(t *testing.T) {
	r := newRig(t)
	r.connect(t, r.a, proto.CapApps)
	r.install(t, "notes", false)
	inst, err := r.svc.Create(t.Context(), dto.AppInstanceCreateRequest{App: "notes", StorageID: r.sharedStorage(t, "team", r.a, true)}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.svc.DeleteApp(t.Context(), "notes"); productCode(err) != messages.ErrorAppInUse {
		t.Fatalf("delete with an instance: %v", err)
	}
	if err := r.svc.Delete(t.Context(), inst.ID); err != nil {
		t.Fatal(err)
	}
	if err := r.svc.DeleteApp(t.Context(), "notes"); err != nil {
		t.Fatal(err)
	}
}

// The seed installs every shipped app as builtin and trusted, replaces one
// whose file changed (recreating its instances), uninstalls one no longer
// shipped unless it has instances, skips a broken file, and leaves an
// administrator's app of the same name alone.
func TestSeedBuiltin(t *testing.T) {
	r := newRig(t)
	r.connect(t, r.a, proto.CapApps)
	web := "name: %s\nx-gpuworks:\n  schema: 2\n  title: {en: A, zh: 甲}\n  description: {en: A, zh: 甲}\nservices:\n  web:\n    image: example/%s:%s\n    x-gpuworks:\n      web: {}\n"
	app := func(name, tag string) *fstest.MapFile {
		return &fstest.MapFile{Data: []byte(strings.ReplaceAll(strings.Replace(strings.Replace(web, "%s", name, 1), "%s", name, 1), "%s", tag))}
	}
	first := fstest.MapFS{"keep/compose.yaml": app("keep", "1"), "drop/compose.yaml": app("drop", "1"), "used/compose.yaml": app("used", "1")}
	if err := r.svc.SeedBuiltin(t.Context(), first); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"keep", "drop", "used"} {
		got, err := r.st.AppByName(name)
		if err != nil || got.Source != approw.SourceBuiltin || len(got.Grants) != 0 {
			t.Fatalf("%s = %+v, %v", name, got, err)
		}
	}
	keep, err := r.svc.Create(t.Context(), dto.AppInstanceCreateRequest{App: "keep"}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.svc.Create(t.Context(), dto.AppInstanceCreateRequest{App: "used"}, 1); err != nil {
		t.Fatal(err)
	}
	// An administrator imported an app under a name a later release ships.
	if _, _, err := r.svc.Import(t.Context(), dto.AppImportRequest{Compose: string(app("mine", "1").Data), Grants: grantsFor(t, string(app("mine", "1").Data), true)}); err != nil {
		t.Fatal(err)
	}
	second := fstest.MapFS{
		"keep/compose.yaml":   app("keep", "2"),
		"mine/compose.yaml":   app("mine", "9"),
		"broken/compose.yaml": {Data: []byte("name: broken\n")},
	}
	err = r.svc.SeedBuiltin(t.Context(), second)
	if err == nil || !strings.Contains(err.Error(), "broken") || !strings.Contains(err.Error(), "mine") {
		t.Fatalf("seed error = %v, want the broken file and the imported name", err)
	}
	if got, _ := r.st.AppInstanceByID(keep.ID); got.Generation != 2 {
		t.Fatalf("changed builtin did not recreate its instance: %+v", got)
	}
	if got, _ := r.st.AppByName("keep"); !strings.Contains(got.Compose, "example/keep:2") {
		t.Fatalf("keep = %q", got.Compose)
	}
	if _, err := r.st.AppByName("drop"); err == nil {
		t.Fatal("an unshipped builtin without instances was kept")
	}
	if got, err := r.st.AppByName("used"); err != nil || got.Source != approw.SourceBuiltin {
		t.Fatalf("an unshipped builtin with instances was dropped: %v", err)
	}
	if got, _ := r.st.AppByName("mine"); got.Source != approw.SourceImported || !strings.Contains(got.Compose, "mine:1") {
		t.Fatalf("the administrator's app was replaced: %+v", got)
	}
	if _, err := r.st.AppByName("broken"); err == nil {
		t.Fatal("a broken file was installed")
	}
}

func TestEntryMode(t *testing.T) {
	notes, problems := appspec.Parse([]byte(fixture(t, "notes")))
	if len(problems) > 0 {
		t.Fatal(problems)
	}
	tools, _ := appspec.Parse([]byte(fixture(t, "tools")))
	portOnly, _ := appspec.Parse([]byte(strings.Replace(strings.Replace(fixture(t, "notes"), "base_path: true", "base_path: false", 1),
		`, "--base", "${GPUWORKS_BASE_PATH:-/}"`, "", 1)))
	for _, tc := range []struct {
		name    string
		trusted bool
		spec    *appspec.Spec
		want    string
	}{
		{"trusted with base_path", true, notes, EntryPath},
		{"untrusted with base_path", false, notes, EntryPort},
		{"trusted without base_path", true, portOnly, EntryPort},
		{"no web", true, tools, EntryNone},
	} {
		app := approw.App{}
		if tc.trusted {
			app.Grants = []string{appspec.CapConsoleOrigin}
		}
		if got := EntryMode(app, tc.spec); got != tc.want {
			t.Errorf("%s: %s, want %s", tc.name, got, tc.want)
		}
	}
}
