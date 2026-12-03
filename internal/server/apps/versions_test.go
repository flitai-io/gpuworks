package apps

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/appspec"
	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// dataApp is an app at version keeping data, with data options (the inside
// of x-gpuworks.data besides prefer) and, when gateway, gateway access.
func dataApp(version, options string, gateway bool) string {
	out := "name: notes\nx-gpuworks:\n  schema: 2\n  version: \"" + version + "\"\n  title: {en: Notes, zh: 笔记}\n  description: {en: Notes, zh: 笔记}\n" +
		"  data: {prefer: shared" + options + "}\n" +
		"services:\n  web:\n    image: example/notes:" + version + "\n    volumes:\n      - ${GPUWORKS_APP_DATA:-./data}:/data\n    x-gpuworks:\n      web: {}\n"
	if gateway {
		out += "      gateway: true\n"
	}
	return out
}

func (r *rig) importOK(t *testing.T, req dto.AppImportRequest) dto.AppImportResult {
	t.Helper()
	res, problems, err := r.svc.Import(t.Context(), req)
	if err != nil || len(problems) > 0 {
		t.Fatalf("import: %v %v", problems, err)
	}
	return res
}

// Importing a higher version upgrades the app and every instance; the
// preview says from which version to which and which permissions it adds;
// the versions list keeps both, and a rollback by version goes back,
// keeping the grants the version declares.
func TestUpgradeAndRollbackTheWholeApp(t *testing.T) {
	r := newRig(t)
	r.connect(t, r.a, proto.CapApps)
	storage := r.sharedStorage(t, "team", r.a, true)
	r.importOK(t, dto.AppImportRequest{Compose: dataApp("1.0.0", "", false), Grants: []string{}})
	one := r.create(t, dto.AppInstanceCreateRequest{App: "notes", StorageID: storage})
	two := r.create(t, dto.AppInstanceCreateRequest{App: "notes", StorageID: storage})
	preview, err := r.svc.Preview(t.Context(), dto.AppImportPreviewRequest{Compose: dataApp("1.1.0", "", true)})
	if err != nil {
		t.Fatal(err)
	}
	if v := preview.Changes.Version; v == nil || v.From != "1.0.0" || v.To != "1.1.0" || v.Kind != versionUpgrade || v.Refused ||
		strings.Join(preview.Changes.CapabilitiesAdded, ",") != appspec.CapGateway || preview.App.Version != "1.1.0" || len(preview.Changes.Instances) != 2 {
		t.Fatalf("preview = %+v %+v", preview.Changes, preview.Changes.Version)
	}
	if _, _, err := r.svc.Import(t.Context(), dto.AppImportRequest{Compose: dataApp("1.1.0", "", true), Grants: []string{}}); productCode(err) != messages.ErrorAppGrantsMissing {
		t.Fatalf("a permission-adding upgrade without the grant: %v", err)
	}
	up := r.importOK(t, dto.AppImportRequest{Compose: dataApp("1.1.0", "", true), Grants: []string{appspec.CapGateway}})
	if up.Recreated != 2 || up.App.Version != "1.1.0" || up.App.VersionsKept != 2 || up.App.Origin != approw.OriginImport {
		t.Fatalf("upgrade = %+v", up)
	}
	for _, id := range []string{one.ID, two.ID} {
		if got, _ := r.st.AppInstanceByID(id); got.Generation != 2 {
			t.Fatalf("instance %s = %+v", id, got)
		}
	}
	versions, err := r.svc.Versions(t.Context(), "notes")
	if err != nil || len(versions) != 2 || !versions[0].Current || versions[0].Instances != 2 || versions[1].Version != "1.0.0" ||
		versions[1].Kind != versionDowngrade || versions[1].DowngradeRefused {
		t.Fatalf("versions = %+v %v", versions, err)
	}
	back, problems, err := r.svc.Rollback(t.Context(), "notes", dto.AppRollbackRequest{Version: "1.0.0"})
	if err != nil || len(problems) > 0 || back.App.Version != "1.0.0" || back.Recreated != 2 || back.App.VersionsKept != 2 {
		t.Fatalf("rollback = %+v %v %v", back, problems, err)
	}
	if app, _ := r.st.AppByName("notes"); len(app.Grants) != 0 {
		t.Fatalf("a rollback to a version without gateway kept the grant: %v", app.Grants)
	}
	// Forward again by ID: 1.1.0 declares gateway, which the app no longer
	// holds, so the grant must be given.
	if _, _, err := r.svc.Rollback(t.Context(), "notes", dto.AppRollbackRequest{ID: versions[0].ID}); productCode(err) != messages.ErrorAppGrantsMissing {
		t.Fatalf("by ID without the grant: %v", err)
	}
	if res, _, err := r.svc.Rollback(t.Context(), "notes", dto.AppRollbackRequest{ID: versions[0].ID, Grants: []string{appspec.CapGateway}}); err != nil || res.App.Version != "1.1.0" {
		t.Fatalf("by ID: %+v %v", res, err)
	}
	if _, _, err := r.svc.Rollback(t.Context(), "notes", dto.AppRollbackRequest{Version: "0.1.0"}); productCode(err) != messages.ErrorAppVersionNotKept {
		t.Fatalf("not kept: %v", err)
	}
	if _, _, err := r.svc.Rollback(t.Context(), "nothing", dto.AppRollbackRequest{Version: "1.0.0"}); productCode(err) != messages.ErrorAppNotInstalled {
		t.Fatalf("not installed: %v", err)
	}
}

// A version whose data refuses a downgrade refuses a lower version,
// by import or rollback, unless forced; an unversioned file is neither.
func TestDowngradeBelowARefusingVersionNeedsForce(t *testing.T) {
	r := newRig(t)
	r.importOK(t, dto.AppImportRequest{Compose: dataApp("1.0.0", "", false), Grants: []string{}})
	r.importOK(t, dto.AppImportRequest{Compose: dataApp("2.0.0", ", downgrade: refused", false), Grants: []string{}})
	preview, err := r.svc.Preview(t.Context(), dto.AppImportPreviewRequest{Compose: dataApp("1.5.0", "", false)})
	if err != nil || preview.Changes.Version.Kind != versionDowngrade || !preview.Changes.Version.Refused {
		t.Fatalf("preview = %+v %v", preview.Changes.Version, err)
	}
	if _, _, err := r.svc.Import(t.Context(), dto.AppImportRequest{Compose: dataApp("1.5.0", "", false), Grants: []string{}}); productCode(err) != messages.ErrorAppDowngradeRefused {
		t.Fatalf("import below: %v", err)
	}
	versions, _ := r.svc.Versions(t.Context(), "notes")
	if len(versions) != 2 || !versions[1].DowngradeRefused {
		t.Fatalf("versions = %+v", versions)
	}
	if _, _, err := r.svc.Rollback(t.Context(), "notes", dto.AppRollbackRequest{Version: "1.0.0"}); productCode(err) != messages.ErrorAppDowngradeRefused {
		t.Fatalf("rollback below: %v", err)
	}
	if res, _, err := r.svc.Rollback(t.Context(), "notes", dto.AppRollbackRequest{Version: "1.0.0", Force: true, Actor: "alice"}); err != nil || res.App.Version != "1.0.0" {
		t.Fatalf("forced rollback: %+v %v", res, err)
	}
	// 1.0.0 does not refuse; going up and down between allowed versions
	// needs nothing.
	r.importOK(t, dto.AppImportRequest{Compose: dataApp("1.2.0", "", false), Grants: []string{}})
	r.importOK(t, dto.AppImportRequest{Compose: dataApp("1.1.0", "", false), Grants: []string{}})
}

// One instance moves to another version alone only when the app's data is
// shared across versions (or it keeps none), and only within the grants
// the app holds; the app's current version and its other instances stay.
func TestMovingOneInstanceAlone(t *testing.T) {
	r := newRig(t)
	r.connect(t, r.a, proto.CapApps)
	storage := r.sharedStorage(t, "team", r.a, true)
	r.importOK(t, dto.AppImportRequest{Compose: dataApp("1.0.0", "", false), Grants: []string{}})
	one := r.create(t, dto.AppInstanceCreateRequest{App: "notes", StorageID: storage})
	two := r.create(t, dto.AppInstanceCreateRequest{App: "notes", StorageID: storage})
	if _, _, err := r.svc.Import(t.Context(), dto.AppImportRequest{Compose: dataApp("1.1.0", ", shared_across_versions: true", false), Grants: []string{}, Instance: one.ID}); productCode(err) != messages.ErrorAppVersionPinRefused {
		t.Fatalf("pin while the current version shares nothing: %v", err)
	}
	r.importOK(t, dto.AppImportRequest{Compose: dataApp("1.1.0", ", shared_across_versions: true", false), Grants: []string{}})
	preview, err := r.svc.Preview(t.Context(), dto.AppImportPreviewRequest{Compose: dataApp("1.2.0", ", shared_across_versions: true", false), Instance: one.ID})
	if err != nil || len(preview.Changes.Instances) != 1 || preview.Changes.Instances[0].ID != one.ID || preview.Changes.Instances[0].Effect != effectRestart {
		t.Fatalf("preview of one instance = %+v %v", preview.Changes, err)
	}
	moved := r.importOK(t, dto.AppImportRequest{Compose: dataApp("1.2.0", ", shared_across_versions: true", false), Grants: []string{}, Instance: one.ID})
	if moved.Recreated != 1 || moved.App.Version != "1.1.0" {
		t.Fatalf("moved = %+v", moved)
	}
	first, _ := r.st.AppInstanceByID(one.ID)
	second, _ := r.st.AppInstanceByID(two.ID)
	if first.VersionID == second.VersionID {
		t.Fatal("both instances run one version")
	}
	if spec := r.renders(t, one.ID); spec.Image != "example/notes:1.2.0" {
		t.Fatalf("the moved instance runs %s", spec.Image)
	}
	if spec := r.renders(t, two.ID); spec.Image != "example/notes:1.1.0" {
		t.Fatalf("the other instance runs %s", spec.Image)
	}
	versions, _ := r.svc.Versions(t.Context(), "notes")
	if len(versions) != 3 || versions[0].Version != "1.2.0" || versions[0].Instances != 1 || versions[0].Current {
		t.Fatalf("versions = %+v", versions)
	}
	// A version that does not share its data, or that needs a permission
	// the app does not hold, cannot run beside the others.
	if _, _, err := r.svc.Import(t.Context(), dto.AppImportRequest{Compose: dataApp("1.3.0", "", false), Grants: []string{}, Instance: one.ID}); productCode(err) != messages.ErrorAppVersionPinRefused {
		t.Fatalf("pin to a version that shares nothing: %v", err)
	}
	if _, _, err := r.svc.Import(t.Context(), dto.AppImportRequest{Compose: dataApp("1.3.0", ", shared_across_versions: true", true), Grants: []string{appspec.CapGateway}, Instance: one.ID}); productCode(err) != messages.ErrorAppGrantsMissing {
		t.Fatalf("pin to a version that needs a new permission: %v", err)
	}
	if _, _, err := r.svc.Rollback(t.Context(), "notes", dto.AppRollbackRequest{Version: "1.1.0", Instance: one.ID}); err != nil {
		t.Fatalf("roll one instance back: %v", err)
	}
	if got, _ := r.st.AppInstanceByID(one.ID); got.VersionID != second.VersionID {
		t.Fatalf("the instance did not go back: %+v", got)
	}
	if _, _, err := r.svc.Import(t.Context(), dto.AppImportRequest{Compose: webApp("other", "1.0.0", "1"), Grants: []string{}, Instance: one.ID}); productCode(err) != messages.ErrorAppVersionPinRefused {
		t.Fatalf("an app not installed: %v", err)
	}
}

// A file whose platform requirement this platform does not meet is refused
// before anything is installed, by import and preview alike; a development
// build (no release number, or built after its tag) meets every
// requirement, and says so in the log.
func TestPlatformRequirementIsChecked(t *testing.T) {
	r := newRig(t)
	needs := strings.Replace(webApp("hello", "1.0.0", "1"), "  version: \"1.0.0\"\n", "  version: \"1.0.0\"\n  requires: {platform: \">=26.12\"}\n", 1)
	r.svc.platform = "v26.11.4"
	if _, _, err := r.svc.Import(t.Context(), dto.AppImportRequest{Compose: needs, Grants: []string{}}); productCode(err) != messages.ErrorAppNeedsNewerPlatform {
		t.Fatalf("import on 26.11: %v", err)
	}
	if _, err := r.svc.Preview(t.Context(), dto.AppImportPreviewRequest{Compose: needs}); productCode(err) != messages.ErrorAppNeedsNewerPlatform {
		t.Fatalf("preview on 26.11: %v", err)
	}
	if _, err := r.st.AppByName("hello"); err == nil {
		t.Fatal("installed on a platform too old")
	}
	var logged bytes.Buffer
	log := r.svc.log
	r.svc.log = slog.New(slog.NewTextHandler(&logged, nil))
	r.svc.platform = "v26.11.0-3304-g6c159980d"
	if _, err := r.svc.Preview(t.Context(), dto.AppImportPreviewRequest{Compose: needs}); err != nil {
		t.Fatalf("preview on a build after 26.11: %v", err)
	}
	r.svc.log = log
	if !strings.Contains(logged.String(), "a development build satisfies every platform requirement") ||
		!strings.Contains(logged.String(), "platform=v26.11.0-3304-g6c159980d") {
		t.Fatalf("log = %q", logged.String())
	}
	r.svc.platform = "dev"
	r.importOK(t, dto.AppImportRequest{Compose: needs, Grants: []string{}})
	r.svc.platform = "v26.12.1"
	if res := r.importOK(t, dto.AppImportRequest{Compose: needs, Grants: []string{}}); res.Notice == nil {
		t.Fatalf("same file again = %+v", res)
	}
}
