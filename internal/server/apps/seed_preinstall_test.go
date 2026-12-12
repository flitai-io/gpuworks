package apps

import (
	"sort"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/appindex"
	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
)

// seedOffering is seed with the embedded index carrying its copy of
// apps.lock, as make apps-snapshot writes it: the apps named in offered
// "preinstall": false, the others true.
func (r *rig) seedOffering(t *testing.T, composes map[string]string, offered ...string) error {
	t.Helper()
	return r.seedFrom(t, "gpuworks-app-references", composes, offered...)
}

// seedFrom is seedOffering with the index name the lock records.
func (r *rig) seedFrom(t *testing.T, index string, composes map[string]string, offered ...string) error {
	t.Helper()
	files := indexOf(t, composes)
	names := make([]string, 0, len(composes))
	for name := range composes {
		names = append(names, name)
	}
	sort.Strings(names)
	lock := &appindex.Lock{Index: index, Serial: 1}
	for _, name := range names {
		preinstall := true
		for _, o := range offered {
			if o == name {
				preinstall = false
			}
		}
		lock.Apps = append(lock.Apps, appindex.LockedApp{Name: name, Preinstall: &preinstall})
	}
	raw, err := appindex.MarshalLock(lock)
	if err != nil {
		t.Fatal(err)
	}
	files[appindex.LockFileName] = raw
	if err := r.svc.SetEmbedded(files); err != nil {
		t.Fatal(err)
	}
	return r.svc.SeedBuiltin(t.Context())
}

func availableItem(t *testing.T, r *rig, repository, name string) dto.AppAvailable {
	t.Helper()
	list, err := r.svc.Available(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range list.Items {
		if item.Repository == repository && item.Name == name {
			return item
		}
	}
	t.Fatalf("%s offers no %s: %+v", repository, name, list.Items)
	return dto.AppAvailable{}
}

// A fresh server preinstalls the embedded apps the lock marks preinstalled
// and only offers the others: listed in the repository builtin as
// installable, installed by an administrator as a built-in app, and raised
// with the platform from then on like any built-in app.
func TestAFreshServerOnlyOffersAnAppNotPreinstalled(t *testing.T) {
	r := newRig(t)
	shipped := map[string]string{"acceptance": webApp("acceptance", "1.0.0", "1"), "finetune": webApp("finetune", "0.1.0", "1")}
	if err := r.seedOffering(t, shipped, "finetune"); err != nil {
		t.Fatal(err)
	}
	if a, err := r.st.AppByName("acceptance"); err != nil || a.Source != approw.SourceBuiltin {
		t.Fatalf("acceptance = %+v %v", a, err)
	}
	if _, err := r.st.AppByName("finetune"); err == nil {
		t.Fatal("an app not preinstalled was installed")
	}
	if builtins, _ := r.st.AppBuiltins(); builtins["finetune"] != (approw.Builtin{}) {
		t.Fatalf("an app never installed was recorded: %+v", builtins["finetune"])
	}
	item := availableItem(t, r, approw.RepositoryEmbedded, "finetune")
	if item.Installed != nil || item.Action != "install" || item.Target != "0.1.0" || len(item.Versions) != 1 || !item.Versions[0].Installable {
		t.Fatalf("finetune offered as %+v", item)
	}
	// A second start changes nothing.
	if err := r.seedOffering(t, shipped, "finetune"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.st.AppByName("finetune"); err == nil {
		t.Fatal("a second start installed an app not preinstalled")
	}
	res, problems, err := r.svc.Install(t.Context(), dto.AppInstallRequest{Repository: approw.RepositoryEmbedded, App: "finetune", Grants: []string{}})
	if err != nil || len(problems) > 0 || res.App.Source != approw.SourceBuiltin || res.App.Version != "0.1.0" {
		t.Fatalf("install from the embedded index: %+v %v %v", res.App, problems, err)
	}
	if item := availableItem(t, r, approw.RepositoryEmbedded, "finetune"); item.Installed == nil || item.Action != "none" {
		t.Fatalf("installed finetune offered as %+v", item)
	}
	// A platform upgrade raises it, as any built-in app.
	if err := r.seedOffering(t, map[string]string{"acceptance": webApp("acceptance", "1.0.0", "1"), "finetune": webApp("finetune", "0.2.0", "2")}, "finetune"); err != nil {
		t.Fatal(err)
	}
	if f, _ := r.st.AppByName("finetune"); f.Version != "0.2.0" {
		t.Fatalf("an installed built-in app not preinstalled was not raised: %+v", f)
	}
	// Uninstalled, it does not come back on the next start or upgrade.
	if err := r.svc.DeleteApp(t.Context(), "finetune"); err != nil {
		t.Fatal(err)
	}
	if err := r.seedOffering(t, map[string]string{"acceptance": webApp("acceptance", "1.0.0", "1"), "finetune": webApp("finetune", "0.3.0", "3")}, "finetune"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.st.AppByName("finetune"); err == nil {
		t.Fatal("an uninstalled app came back")
	}
}

// On an upgrade, an app the new release first embeds as not preinstalled
// stays out; one preinstalled before and now marked not preinstalled is
// neither uninstalled nor left behind (with its instance), and one an
// administrator uninstalled stays uninstalled. An administrator's own app
// of the name of an app only offered is no conflict.
func TestAnUpgradeKeepsWhatWasPreinstalledAndInstallsNothingNew(t *testing.T) {
	r := newRig(t)
	r.connect(t, r.a, proto.CapApps)
	if err := r.seedOffering(t, map[string]string{"acceptance": webApp("acceptance", "1.0.0", "1"), "evalscope": webApp("evalscope", "1.0.0", "1"),
		"gone": webApp("gone", "1.0.0", "1")}); err != nil {
		t.Fatal(err)
	}
	inst := r.create(t, dto.AppInstanceCreateRequest{App: "evalscope"})
	if err := r.svc.DeleteApp(t.Context(), "gone"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.importFile(t, webApp("mine", "", "1")); err != nil {
		t.Fatal(err)
	}
	upgraded := map[string]string{"acceptance": webApp("acceptance", "1.0.0", "1"), "evalscope": webApp("evalscope", "2.0.0", "2"),
		"gone": webApp("gone", "1.0.0", "1"), "finetune": webApp("finetune", "0.1.0", "1"), "mine": webApp("mine", "1.0.0", "1")}
	if err := r.seedOffering(t, upgraded, "evalscope", "gone", "finetune", "mine"); err != nil {
		t.Fatalf("seed: %v", err)
	}
	for _, name := range []string{"finetune", "gone"} {
		if _, err := r.st.AppByName(name); err == nil {
			t.Fatalf("%s was installed by an upgrade", name)
		}
	}
	e, err := r.st.AppByName("evalscope")
	if got, _ := r.st.AppInstanceByID(inst.ID); err != nil || e.Source != approw.SourceBuiltin || e.Version != "2.0.0" || got.VersionID != e.VersionID {
		t.Fatalf("evalscope %+v (%v) instance %+v", e, err, got)
	}
	if mine, _ := r.st.AppByName("mine"); mine.Source != approw.SourceImported || !strings.Contains(mine.Compose, "mine:1") {
		t.Fatalf("the administrator's app was replaced: %+v", mine)
	}
	if a, _ := r.st.AppByName("acceptance"); a.Source != approw.SourceBuiltin {
		t.Fatalf("acceptance = %+v", a)
	}
}

// The index name apps.lock records (the apps repository's, gpuworks-apps
// until it was named gpuworks-app-references) names no repository: the
// embedded repository is builtin and the official one the row official,
// whatever the lock says. A server upgraded from a snapshot taken under the
// old name keeps one row per repository and its built-in apps' origins,
// and lists the same repositories.
func TestTheLocksIndexNameNamesNoRepository(t *testing.T) {
	r := newRig(t)
	shipped := map[string]string{"acceptance": webApp("acceptance", "1.0.0", "1"), "finetune": webApp("finetune", "0.1.0", "1")}
	if err := r.seedFrom(t, "gpuworks-apps", shipped, "finetune"); err != nil {
		t.Fatal(err)
	}
	before, err := r.svc.Repositories(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	acceptance, err := r.st.AppByName("acceptance")
	if err != nil {
		t.Fatal(err)
	}
	upgraded := map[string]string{"acceptance": webApp("acceptance", "1.1.0", "1"), "finetune": webApp("finetune", "0.1.0", "1")}
	if err := r.seedFrom(t, "gpuworks-app-references", upgraded, "finetune"); err != nil {
		t.Fatal(err)
	}
	after, err := r.svc.Repositories(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != 2 || len(before) != 2 || after[0].Name != approw.RepositoryEmbedded || after[1].Name != approw.RepositoryOfficial ||
		before[0].Name != after[0].Name || before[1].Name != after[1].Name {
		t.Fatalf("repositories %+v, then %+v", before, after)
	}
	rows, err := r.st.AppRepositories()
	if err != nil || len(rows) != 1 || rows[0].Name != approw.RepositoryOfficial {
		t.Fatalf("repository rows = %+v %v", rows, err)
	}
	raised, err := r.st.AppByName("acceptance")
	if err != nil || raised.Version != "1.1.0" || raised.Source != approw.SourceBuiltin ||
		raised.Origin != acceptance.Origin || raised.Repository != acceptance.Repository {
		t.Fatalf("acceptance %+v, then %+v %v", acceptance, raised, err)
	}
	if item := availableItem(t, r, approw.RepositoryEmbedded, "finetune"); item.Name != "finetune" {
		t.Fatalf("finetune = %+v", item)
	}
}
