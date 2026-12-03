package apps

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/appspec"
	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
	"gpuworks.ai/gpuworks/internal/server/appsnapshot"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// An import grants exactly the risky capabilities the request names and
// the file declares: one the file declares and the request leaves out
// (console_origin aside) refuses it with every missing one; a name that is
// no capability, or one the file does not declare, is refused; the catalog
// shows each capability with its grant.
func TestImportGrantsWhatTheRequestGrants(t *testing.T) {
	r := newRig(t)
	notes := fixture(t, "notes") // console_origin, gateway, sandbox; data
	_, _, err := r.svc.Import(t.Context(), dto.AppImportRequest{Compose: notes, Grants: []string{appspec.CapGateway}})
	var missing *grantsMissing
	if !errors.As(err, &missing) || productCode(err) != messages.ErrorAppGrantsMissing || !reflect.DeepEqual(missing.MissingGrants(), []string{appspec.CapSandbox}) {
		t.Fatalf("missing grant: %v", err)
	}
	if _, err := r.st.AppByName("notes"); !errors.Is(err, approw.ErrNotFound) {
		t.Fatalf("a refused import installed the app: %v", err)
	}
	for _, tc := range []struct {
		grant, reason string
	}{{"trusted", "unknown"}, {appspec.CapPrivileged, "undeclared"}} {
		_, _, err := r.svc.Import(t.Context(), dto.AppImportRequest{Compose: notes, Grants: []string{appspec.CapGateway, appspec.CapSandbox, tc.grant}})
		if productCode(err) != messages.ErrorAppGrantInvalid || productParams(err)["reason"] != tc.reason {
			t.Fatalf("grant %s: %v", tc.grant, err)
		}
	}
	// Informational capabilities may be named; only risky ones are kept.
	res, _, err := r.svc.Import(t.Context(), dto.AppImportRequest{Compose: notes,
		Grants: []string{appspec.CapSandbox, appspec.CapData, appspec.CapGateway, appspec.CapGateway}})
	if err != nil {
		t.Fatal(err)
	}
	app, _ := r.st.AppByName("notes")
	if !reflect.DeepEqual(app.Grants, []string{appspec.CapGateway, appspec.CapSandbox}) {
		t.Fatalf("grants = %v", app.Grants)
	}
	want := []dto.AppCapability{
		{Name: appspec.CapConsoleOrigin, Risky: true, Granted: false}, {Name: appspec.CapGateway, Risky: true, Granted: true},
		{Name: appspec.CapSandbox, Risky: true, Granted: true}, {Name: appspec.CapData, Risky: false, Granted: true},
	}
	if !reflect.DeepEqual(res.App.Capabilities, want) || res.App.Trusted || res.App.EntryMode != EntryPort {
		t.Fatalf("entry = %+v", res.App)
	}
}

// Granting or revoking console_origin for the file installed is a change:
// the entry mode moves and every instance gets a new generation; the same
// grants again change nothing.
func TestRevokingConsoleOriginMovesInstancesToPortEntry(t *testing.T) {
	r := newRig(t)
	r.connect(t, r.a, proto.CapApps)
	storage := r.sharedStorage(t, "team", r.a, true)
	r.install(t, "notes", true)
	inst := r.create(t, dto.AppInstanceCreateRequest{App: "notes", StorageID: storage, NodeUUID: r.a.UUID})
	if inst.EntryMode != EntryPath {
		t.Fatalf("entry mode = %s", inst.EntryMode)
	}
	before, _ := r.st.AppInstanceByID(inst.ID)
	notes := fixture(t, "notes")
	res, _, err := r.svc.Import(t.Context(), dto.AppImportRequest{Compose: notes, Grants: grantsFor(t, notes, false)})
	if err != nil || res.Recreated != 1 || res.Notice != nil || res.App.EntryMode != EntryPort || res.App.Trusted {
		t.Fatalf("revoke = %+v %v", res, err)
	}
	after, _ := r.st.AppInstanceByID(inst.ID)
	if after.Generation != before.Generation+1 {
		t.Fatalf("generation %d -> %d", before.Generation, after.Generation)
	}
	p, err := r.svc.desired(after, "")
	if err != nil || p.spec.Env == nil || strings.Contains(strings.Join(p.spec.Command, " "), "/app/") {
		t.Fatalf("desired after revoke = %+v %v", p.spec, err)
	}
	res, _, err = r.svc.Import(t.Context(), dto.AppImportRequest{Compose: notes, Grants: grantsFor(t, notes, false)})
	if err != nil || res.Recreated != 0 || res.Notice == nil {
		t.Fatalf("same grants again = %+v %v", res, err)
	}
}

// Every enforcement point asks the grant: an app whose file declares a
// risky capability it does not hold (an installation from before grants
// that the migration could not read, say) is not rendered, runs no job,
// its endpoint refuses the model gateway, and its calls and platform API
// are refused as not granted rather than not declared.
func TestUngrantedCapabilitiesAreRefusedEverywhere(t *testing.T) {
	r := newRig(t)
	r.connect(t, r.a, proto.CapApps, proto.CapAppJobs)
	storage := r.sharedStorage(t, "team", r.a, true)
	r.install(t, "notes", true)
	inst := r.create(t, dto.AppInstanceCreateRequest{App: "notes", StorageID: storage, NodeUUID: r.a.UUID})
	app, _ := r.st.AppByName("notes")
	app.Grants = []string{appspec.CapConsoleOrigin, appspec.CapSandbox} // gateway revoked
	if _, err := r.st.PutApp(app); err != nil {
		t.Fatal(err)
	}
	row, _ := r.st.AppInstanceByID(inst.ID)
	if _, err := r.svc.desired(row, ""); productCode(err) != messages.ErrorAppGrantMissing || productParams(err)["capability"] != appspec.CapGateway {
		t.Fatalf("desired = %v", err)
	}
	party, ok := r.svc.CallPartyByID(inst.ID)
	if !ok || party.Gateway || !reflect.DeepEqual(party.Ungranted, []string{appspec.CapGateway}) {
		t.Fatalf("party = %+v", party)
	}
	// The undeclared stays undeclared: calls and the platform API are not
	// asked for at all.
	if party.Calls || party.Platform {
		t.Fatalf("party = %+v", party)
	}
}

// The sandbox and privileged containers follow the grant: granted, the
// desired state and the job's body ask for them; revoked, the instance is
// not rendered and no job runs (APP_GRANT_MISSING); undeclared, neither is
// asked for.
func TestSandboxAndPrivilegedFollowTheGrant(t *testing.T) {
	r, inst, _ := burnRig(t)
	burn := fixture(t, "burn")
	privileged := replaceOnce(t, burn, "    profiles: [job]\n", "    profiles: [job]\n    privileged: true\n")
	if _, _, err := r.svc.Import(t.Context(), dto.AppImportRequest{Compose: privileged, Grants: []string{appspec.CapPrivileged}}); err != nil {
		t.Fatal(err)
	}
	run, err := r.svc.CreateJobRun(t.Context(), inst.ID, runRequest(nil, r.a.UUID, 0), 0)
	if err != nil {
		t.Fatal(err)
	}
	if body := r.body(t, r.a, run.ID); !body.Privileged {
		t.Fatalf("granted privileged body = %+v", body)
	}
	app, _ := r.st.AppByName("burn")
	app.Grants = nil
	if _, err := r.st.PutApp(app); err != nil {
		t.Fatal(err)
	}
	if _, err := r.svc.CreateJobRun(t.Context(), inst.ID, runRequest(nil, r.a.UUID, 1), 0); productCode(err) != messages.ErrorAppGrantMissing {
		t.Fatalf("revoked privileged: %v", err)
	}
	if _, _, err := r.svc.Import(t.Context(), dto.AppImportRequest{Compose: burn, Grants: []string{}}); err != nil {
		t.Fatal(err)
	}
	plain, err := r.svc.CreateJobRun(t.Context(), inst.ID, runRequest(nil, r.a.UUID, 1), 0)
	if err != nil || r.body(t, r.a, plain.ID).Privileged {
		t.Fatalf("undeclared privileged: %v", err)
	}

	t.Run("sandbox", func(t *testing.T) { sandboxFollowsTheGrant(t) })
}

func sandboxFollowsTheGrant(t *testing.T) {
	s := newRig(t)
	s.connect(t, s.a, proto.CapApps, proto.CapAppsSandbox)
	storage := s.sharedStorage(t, "team", s.a, true)
	s.install(t, "notes", true)
	notes := s.create(t, dto.AppInstanceCreateRequest{App: "notes", StorageID: storage, NodeUUID: s.a.UUID})
	row, _ := s.st.AppInstanceByID(notes.ID)
	if p, err := s.svc.desired(row, ""); err != nil || !p.spec.Sandbox {
		t.Fatalf("granted sandbox: %+v %v", p.spec, err)
	}
	app, _ := s.st.AppByName("notes")
	app.Grants = []string{appspec.CapConsoleOrigin, appspec.CapGateway}
	if _, err := s.st.PutApp(app); err != nil {
		t.Fatal(err)
	}
	row, _ = s.st.AppInstanceByID(notes.ID)
	if _, err := s.svc.desired(row, ""); productCode(err) != messages.ErrorAppGrantMissing || productParams(err)["capability"] != appspec.CapSandbox {
		t.Fatalf("revoked sandbox: %v", err)
	}
}

// The preview says what an import would do and changes nothing: the
// problems of a bad file; for a new app every risky capability to grant;
// for an installed one its grants, the capabilities added, and each
// instance's effect (restart for new content, none for the same file,
// blocked without the storage new content needs).
func TestPreviewChangesNothing(t *testing.T) {
	r := newRig(t)
	r.connect(t, r.a, proto.CapApps, proto.CapAppJobs)
	bad, err := r.svc.Preview(t.Context(), dto.AppImportPreviewRequest{Compose: "name: x\n"})
	if err != nil || bad.Valid || len(bad.Problems) == 0 || len(bad.Capabilities) != 0 {
		t.Fatalf("bad = %+v %v", bad, err)
	}
	notes := fixture(t, "notes")
	fresh, err := r.svc.Preview(t.Context(), dto.AppImportPreviewRequest{Compose: notes})
	if err != nil || !fresh.Valid || !fresh.Changes.New || fresh.App.Name != "notes" ||
		!reflect.DeepEqual(fresh.Changes.CapabilitiesAdded, []string{appspec.CapConsoleOrigin, appspec.CapGateway, appspec.CapSandbox}) {
		t.Fatalf("fresh = %+v %v", fresh, err)
	}
	for _, c := range fresh.Capabilities {
		if c.Risky && c.Granted {
			t.Fatalf("a new app's %s reads granted", c.Name)
		}
	}
	if _, err := r.st.AppByName("notes"); !errors.Is(err, approw.ErrNotFound) {
		t.Fatal("the preview installed the app")
	}

	r.install(t, "tools", false)
	tools := fixture(t, "tools")
	inst := r.create(t, dto.AppInstanceCreateRequest{App: "tools"})
	same, err := r.svc.Preview(t.Context(), dto.AppImportPreviewRequest{Compose: tools})
	if err != nil || same.Changes.New || !same.Changes.Unchanged || len(same.Changes.Instances) != 1 || same.Changes.Instances[0].Effect != "none" {
		t.Fatalf("same = %+v %v", same, err)
	}
	// New content that keeps data, for an instance created without a
	// storage: the import would be refused for it.
	withData := strings.Replace(tools, "services:", "  data: {prefer: shared}\nservices:", 1)
	withData = strings.Replace(withData, "profiles: [job]", "profiles: [job]\n    volumes: [\"${GPUWORKS_APP_DATA:-./d}:/d\"]", 1)
	blocked, err := r.svc.Preview(t.Context(), dto.AppImportPreviewRequest{Compose: withData})
	if err != nil || !blocked.Valid {
		t.Fatalf("blocked = %+v %v", blocked, err)
	}
	if got := blocked.Changes.Instances; len(got) != 1 || got[0].ID != inst.ID || got[0].Effect != "blocked" || !reflect.DeepEqual(got[0].Lacks, []string{"storage"}) {
		t.Fatalf("instances = %+v", got)
	}
}

// Built-in apps are granted every capability they declare, also when a new
// version declares more.
func TestBuiltinAppsAreGrantedWhatTheyDeclare(t *testing.T) {
	r := newRig(t)
	notes := fixture(t, "notes")
	if _, _, err := r.svc.putApp(approw.App{Name: "notes", Source: approw.SourceBuiltin, Grants: mustSpec(t, notes).RiskyCapabilities(), Compose: notes}, mustSpec(t, notes)); err != nil {
		t.Fatal(err)
	}
	app, _ := r.st.AppByName("notes")
	if !reflect.DeepEqual(app.Grants, []string{appspec.CapConsoleOrigin, appspec.CapGateway, appspec.CapSandbox}) {
		t.Fatalf("grants = %v", app.Grants)
	}
}

func mustSpec(t *testing.T, compose string) *appspec.Spec {
	t.Helper()
	spec, problems := appspec.Parse([]byte(compose))
	if len(problems) > 0 {
		t.Fatal(problems)
	}
	return spec
}

// SetGrants re-imports the stored file with other grants: revoking
// console_origin moves the instance to port entry with a new generation,
// the same grants again change nothing, a risky grant left out or not
// declared is refused as at import, and an app not installed or built in is
// refused.
func TestSetGrantsReimportsTheStoredFile(t *testing.T) {
	r := newRig(t)
	r.connect(t, r.a, proto.CapApps)
	storage := r.sharedStorage(t, "team", r.a, true)
	r.install(t, "notes", true)
	inst := r.create(t, dto.AppInstanceCreateRequest{App: "notes", StorageID: storage, NodeUUID: r.a.UUID})
	before, _ := r.st.AppInstanceByID(inst.ID)
	notes := fixture(t, "notes")
	grants := grantsFor(t, notes, false)
	res, problems, err := r.svc.SetGrants(t.Context(), "notes", grants)
	if err != nil || len(problems) > 0 || res.Recreated != 1 || res.App.EntryMode != EntryPort {
		t.Fatalf("revoke = %+v %v %v", res, problems, err)
	}
	after, _ := r.st.AppInstanceByID(inst.ID)
	if after.Generation != before.Generation+1 {
		t.Fatalf("generation %d -> %d", before.Generation, after.Generation)
	}
	if app, _ := r.st.AppByName("notes"); app.Compose != notes || app.Granted(appspec.CapConsoleOrigin) {
		t.Fatalf("stored app = %+v", app)
	}
	res, _, err = r.svc.SetGrants(t.Context(), "notes", grants)
	if err != nil || res.Recreated != 0 || res.Notice == nil || res.Notice.Code != messages.NoticeAppImportUnchanged {
		t.Fatalf("same grants = %+v %v", res, err)
	}
	if _, _, err := r.svc.SetGrants(t.Context(), "notes", []string{appspec.CapGateway}); productCode(err) != messages.ErrorAppGrantsMissing {
		t.Fatalf("missing: %v", err)
	}
	if _, _, err := r.svc.SetGrants(t.Context(), "notes", append(grants, appspec.CapPrivileged)); productCode(err) != messages.ErrorAppGrantInvalid {
		t.Fatalf("undeclared: %v", err)
	}
	if _, _, err := r.svc.SetGrants(t.Context(), "nothing", nil); productCode(err) != messages.ErrorAppNotInstalled {
		t.Fatalf("not installed: %v", err)
	}
	if err := r.svc.SetEmbedded(appsnapshot.FS()); err != nil {
		t.Fatal(err)
	}
	if err := r.svc.SeedBuiltin(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.svc.SetGrants(t.Context(), "acceptance", nil); productCode(err) != messages.ErrorAppBuiltin {
		t.Fatalf("builtin: %v", err)
	}
}
