package apps

import (
	"encoding/json"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/appspec"
	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// wireTrusted is the deprecated "trusted" an earlier client reads in a
// catalog entry's JSON.
func wireTrusted(t *testing.T, e dto.AppCatalogEntry) bool {
	t.Helper()
	data, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	var wire struct {
		Trusted *bool `json:"trusted"`
	}
	if err := json.Unmarshal(data, &wire); err != nil || wire.Trusted == nil {
		t.Fatalf("entry JSON %s has no trusted: %v", data, err)
	}
	return *wire.Trusted
}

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
	if notes.Name != "notes" || notes.Source != approw.SourceImported || !wireTrusted(t, notes) || !notes.Resident ||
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
	spec, err := r.svc.desired(got, "")
	if err != nil || spec.spec.Env["MODE"] != "fancy" {
		t.Fatalf("rendered from the new file: %+v %v", spec.spec.Env, err)
	}
}

func TestBuiltinAppCannotBeReplacedByAFile(t *testing.T) {
	r := newRig(t)
	if err := r.seed(t, map[string]string{"notes": versioned(fixture(t, "notes"), "1.0.0")}); err != nil {
		t.Fatal(err)
	}
	_, _, err := r.svc.Import(t.Context(), dto.AppImportRequest{Compose: fixture(t, "notes"), Grants: grantsFor(t, fixture(t, "notes"), true)})
	if productCode(err) != messages.ErrorAppBuiltin {
		t.Fatalf("import over a builtin: %v", err)
	}
	if _, err := r.svc.Preview(t.Context(), dto.AppImportPreviewRequest{Compose: fixture(t, "notes")}); productCode(err) != messages.ErrorAppBuiltin {
		t.Fatalf("preview over a builtin: %v", err)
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
