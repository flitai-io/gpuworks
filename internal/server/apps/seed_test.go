package apps

import (
	"slices"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
	"gpuworks.ai/gpuworks/internal/server/appsnapshot"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// webApp is an app with a resident web service at version, its image tag
// tag.
func webApp(name, version, tag string) string {
	return versioned("name: "+name+"\nx-gpuworks:\n  schema: 2\n  title: {en: A, zh: 甲}\n  description: {en: A, zh: 甲}\n"+
		"services:\n  web:\n    image: example/"+name+":"+tag+"\n    x-gpuworks:\n      web: {}\n", version)
}

// The apps this binary embeds are the first-party acceptance and
// evalscope: preinstalled as built-in apps and granted what they declare,
// at the version apps.lock pins; a file cannot replace one, and a second
// start with the same embedded index changes nothing.
func TestTheServerPreinstallsTheEmbeddedApps(t *testing.T) {
	r := newRig(t)
	if err := r.svc.SetEmbedded(appsnapshot.FS()); err != nil {
		t.Fatal(err)
	}
	if err := r.svc.SeedBuiltin(t.Context()); err != nil {
		t.Fatal(err)
	}
	entries, err := r.svc.Catalog(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name)
		if e.Source != approw.SourceBuiltin || e.Origin != approw.OriginBuiltin || e.Version == "" || e.VersionsKept != 1 ||
			!wireTrusted(t, e) || !e.Removable || e.UpdateAvailable != nil {
			t.Fatalf("%s = %+v", e.Name, e)
		}
		app, _ := r.st.AppByName(e.Name)
		if _, _, err := r.svc.Import(t.Context(), dto.AppImportRequest{Compose: app.Compose, Grants: grantsFor(t, app.Compose, true)}); productCode(err) != messages.ErrorAppBuiltin {
			t.Fatalf("import over %s: %v", e.Name, err)
		}
	}
	if !slices.Equal(names, []string{"acceptance", "evalscope"}) {
		t.Fatalf("built-in apps = %v", names)
	}
	acc := catalogEntryOf(t, r, "acceptance")
	// One resident service and one job per acceptance test; none runs
	// privileged, and nccl-nic alone takes the node's RDMA devices.
	var jobs, privileged, rdma []string
	for _, j := range acc.Jobs {
		jobs = append(jobs, j.Name)
		if j.Privileged {
			privileged = append(privileged, j.Name)
		}
		if j.RDMA {
			rdma = append(rdma, j.Name)
		}
	}
	if acc.EntryMode != EntryPath || !acc.Resident || acc.Version != "0.6.3" ||
		!slices.Equal(jobs, []string{"dcgm-diag", "burn", "nvbandwidth", "nccl-single", "nccl-multi", "nccl-nic", "storage-fio", "cpu-mem"}) ||
		len(privileged) != 0 || !slices.Equal(rdma, []string{"nccl-nic"}) || acc.Jobs[1].GPUs != 1 || acc.Jobs[7].GPUs != 0 {
		t.Fatalf("acceptance = %+v", acc)
	}
	// Built-ins are granted every risky capability they declare: the suite
	// starts job runs through the platform API, and nccl-nic takes RDMA.
	before, _ := r.st.AppByName("acceptance")
	for _, want := range []string{"platform.jobs", "rdma"} {
		if !slices.Contains(before.Grants, want) {
			t.Fatalf("acceptance grants = %v, want %s", before.Grants, want)
		}
	}
	if err := r.svc.SeedBuiltin(t.Context()); err != nil {
		t.Fatal(err)
	}
	if after, _ := r.st.AppByName("acceptance"); !after.UpdatedAt.Equal(before.UpdatedAt) {
		t.Fatalf("an unchanged index was installed again: %v -> %v", before.UpdatedAt, after.UpdatedAt)
	}
	repos, err := r.svc.Repositories(t.Context())
	if err != nil || len(repos) != 2 || repos[0].Name != approw.RepositoryEmbedded || repos[0].Apps != 5 || !repos[0].Cached ||
		repos[1].Name != approw.RepositoryOfficial || repos[1].Cached {
		t.Fatalf("repositories = %+v %v", repos, err)
	}
}

// A platform upgrade raises a built-in app to the newly embedded version,
// recreating its instances; an administrator who moved it to a higher
// version keeps it, and a start with the same embedded index leaves a
// rollback alone. An administrator's own app of a name the index starts
// to ship is left alone.
func TestSeedRaisesBuiltinAppsOnAPlatformUpgradeOnly(t *testing.T) {
	r := newRig(t)
	r.connect(t, r.a, proto.CapApps)
	if err := r.seed(t, map[string]string{"keep": webApp("keep", "1.0.0", "1"), "ahead": webApp("ahead", "1.0.0", "1")}); err != nil {
		t.Fatal(err)
	}
	inst := r.create(t, dto.AppInstanceCreateRequest{App: "keep"})
	// The administrator moves "ahead" to 3.0.0 from a repository.
	if _, problems, err := r.svc.install(t.Context(), installRequest{compose: webApp("ahead", "3.0.0", "3"), grants: []string{},
		origin: approw.OriginIndex, repository: "lab", byIndex: true}); err != nil || len(problems) > 0 {
		t.Fatalf("move ahead: %v %v", problems, err)
	}
	// And imports an app named as one a later release embeds.
	if _, err := r.importFile(t, webApp("mine", "", "1")); err != nil {
		t.Fatal(err)
	}
	err := r.seed(t, map[string]string{"keep": webApp("keep", "2.0.0", "2"), "ahead": webApp("ahead", "2.0.0", "2"), "mine": webApp("mine", "9.0.0", "9")})
	if err == nil || !strings.Contains(err.Error(), "mine") {
		t.Fatalf("seed error = %v, want the imported name", err)
	}
	keep, _ := r.st.AppByName("keep")
	if got, _ := r.st.AppInstanceByID(inst.ID); keep.Version != "2.0.0" || got.Generation != 2 || got.VersionID != keep.VersionID {
		t.Fatalf("keep %+v instance %+v", keep, got)
	}
	if ahead, _ := r.st.AppByName("ahead"); ahead.Version != "3.0.0" || ahead.Origin != approw.OriginIndex {
		t.Fatalf("the administrator's 3.0.0 was replaced: %+v", ahead)
	}
	if mine, _ := r.st.AppByName("mine"); mine.Source != approw.SourceImported || !strings.Contains(mine.Compose, "mine:1") {
		t.Fatalf("the administrator's app was replaced: %+v", mine)
	}
	// Rolled back to 1.0.0, it stays there until the embedded version
	// changes again.
	if _, problems, err := r.svc.Rollback(t.Context(), "keep", dto.AppRollbackRequest{Version: "1.0.0"}); err != nil || len(problems) > 0 {
		t.Fatalf("rollback: %v %v", problems, err)
	}
	if err := r.seed(t, map[string]string{"keep": webApp("keep", "2.0.0", "2"), "ahead": webApp("ahead", "2.0.0", "2")}); err != nil {
		t.Fatal(err)
	}
	if keep, _ := r.st.AppByName("keep"); keep.Version != "1.0.0" {
		t.Fatalf("a start with the same index undid the rollback: %+v", keep)
	}
	if err := r.seed(t, map[string]string{"keep": webApp("keep", "2.1.0", "21"), "ahead": webApp("ahead", "2.0.0", "2")}); err != nil {
		t.Fatal(err)
	}
	if keep, _ := r.st.AppByName("keep"); keep.Version != "2.1.0" {
		t.Fatalf("the next platform upgrade did not raise it: %+v", keep)
	}
}

// An administrator may uninstall a built-in app once it has no instances;
// the next start does not install it again, and installing it from the
// embedded index brings it back as a built-in app. One the index no longer
// lists is kept while it has instances and uninstalled at the next start
// after they are gone.
func TestUninstalledAndUnshippedBuiltinApps(t *testing.T) {
	r := newRig(t)
	r.connect(t, r.a, proto.CapApps)
	both := map[string]string{"old": webApp("old", "1.0.0", "1"), "kept": webApp("kept", "1.0.0", "1")}
	if err := r.seed(t, both); err != nil {
		t.Fatal(err)
	}
	inst := r.create(t, dto.AppInstanceCreateRequest{App: "kept"})
	if err := r.svc.DeleteApp(t.Context(), "kept"); productCode(err) != messages.ErrorAppInUse {
		t.Fatalf("delete with an instance: %v", err)
	}
	if err := r.svc.Delete(t.Context(), inst.ID); err != nil {
		t.Fatal(err)
	}
	if err := r.svc.DeleteApp(t.Context(), "kept"); err != nil {
		t.Fatal(err)
	}
	if err := r.seed(t, both); err != nil {
		t.Fatal(err)
	}
	if _, err := r.st.AppByName("kept"); err == nil {
		t.Fatal("an uninstalled built-in app was installed again")
	}
	res, problems, err := r.svc.Install(t.Context(), dto.AppInstallRequest{Repository: approw.RepositoryEmbedded, App: "kept", Grants: []string{}})
	if err != nil || len(problems) > 0 || res.App.Source != approw.SourceBuiltin || res.App.Version != "1.0.0" {
		t.Fatalf("install from the embedded index: %+v %v %v", res.App, problems, err)
	}
	if builtins, _ := r.st.AppBuiltins(); builtins["kept"].Removed {
		t.Fatal("still remembered as uninstalled")
	}
	used := r.create(t, dto.AppInstanceCreateRequest{App: "old"})
	if err := r.seed(t, map[string]string{"kept": webApp("kept", "1.0.0", "1")}); err != nil {
		t.Fatal(err)
	}
	if old, err := r.st.AppByName("old"); err != nil || old.Source != approw.SourceBuiltin {
		t.Fatalf("an unshipped built-in app with an instance was dropped: %v", err)
	}
	if err := r.svc.Delete(t.Context(), used.ID); err != nil {
		t.Fatal(err)
	}
	if err := r.seed(t, map[string]string{"kept": webApp("kept", "1.0.0", "1")}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.st.AppByName("old"); err == nil {
		t.Fatal("an unshipped built-in app without instances was kept")
	}
	if builtins, _ := r.st.AppBuiltins(); builtins["old"].Removed {
		t.Fatal("an unshipped app was remembered as uninstalled by an administrator")
	}
}

// A built-in app's new version goes through the install's check: its
// instances get the endpoint port it now needs, and a version they cannot
// run (data, without a storage) is skipped.
func TestSeedBuiltinGivesInstancesTheirPorts(t *testing.T) {
	r := newRig(t)
	r.connect(t, r.a, proto.CapApps)
	if err := r.seed(t, map[string]string{"plain": versioned(plainApp("", false), "1.0.0")}); err != nil {
		t.Fatal(err)
	}
	inst := r.create(t, dto.AppInstanceCreateRequest{App: "plain"})
	if err := r.seed(t, map[string]string{"plain": versioned(plainApp("      gateway: true\n", false), "1.1.0")}); err != nil {
		t.Fatal(err)
	}
	if spec := r.renders(t, inst.ID); spec.GatewayPort == 0 {
		t.Fatalf("no endpoint port: %+v", spec)
	}
	err := r.seed(t, map[string]string{"plain": versioned(plainApp("", true), "1.2.0")})
	if err == nil || !strings.Contains(err.Error(), "plain") {
		t.Fatalf("seed error = %v", err)
	}
	if got, _ := r.st.AppByName("plain"); strings.Contains(got.Compose, "data:") {
		t.Fatal("the version the instances cannot run was installed")
	}
}
