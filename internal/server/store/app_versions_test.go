package store

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
)

// versionedApp is grantedApp at a version.
func versionedApp(version string) string {
	return strings.Replace(grantedApp, "  schema: 2\n", "  schema: 2\n  version: \""+version+"\"\n", 1)
}

// appsAt266 is a database at the shape migration 327 left, holding an
// imported app with an instance, a built-in app and an app whose file no
// longer parses.
func appsAt266(t *testing.T) *gorm.DB {
	t.Helper()
	db := oldAppsDB(t)
	var through []migration
	for _, m := range migrations {
		if m.Version > 323 && m.Version <= 327 {
			through = append(through, m)
		}
	}
	if err := migrateDB(db, through); err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`UPDATE apps SET compose = ? WHERE name = 'notes'`, versionedApp("1.2.0")).Error; err != nil {
		t.Fatal(err)
	}
	for _, inst := range []AppInstance{
		{ID: "app-000000000001", Name: "notes", App: "notes", Desired: "running", State: "running", Generation: 3},
		{ID: "app-000000000002", Name: "notes-2", App: "notes", Desired: "running", State: "running", Generation: 1},
		{ID: "app-000000000003", Name: "other", App: "other", Desired: "stopped", State: "stopped", Generation: 1},
	} {
		if err := db.Create(&inst).Error; err != nil {
			t.Fatal(err)
		}
	}
	return db
}

// Migration 328 moves every installed app's compose file into a kept
// version that becomes its current one and the one each of its instances
// runs, drops apps.compose, and adds the official repository. It runs again
// without a change.
func TestAppVersionsMigrationMovesTheComposeFiles(t *testing.T) {
	db := appsAt266(t)
	m := migrationByName(t, "app_versions")
	if m.Version != 328 || LatestMigration() < 328 {
		t.Fatalf("app_versions is migration %d", m.Version)
	}
	if err := migrateDB(db, []migration{m}); err != nil {
		t.Fatal(err)
	}
	check := func(when string) {
		t.Helper()
		if db.Migrator().HasColumn("apps", "compose") {
			t.Fatalf("%s: apps.compose survived", when)
		}
		var versions []AppVersion
		if err := db.Order("app").Find(&versions).Error; err != nil || len(versions) != 3 {
			t.Fatalf("%s: versions = %+v %v", when, versions, err)
		}
		want := map[string]struct{ version, origin, compose string }{
			"broken": {"", approw.OriginBuiltin, "name: broken\n"},
			"notes":  {"1.2.0", approw.OriginImport, versionedApp("1.2.0")},
			"other":  {"", approw.OriginImport, strings.Replace(grantedApp, "name: notes", "name: other", 1)},
		}
		for _, v := range versions {
			w := want[v.App]
			if v.Version != w.version || v.Origin != w.origin || v.Compose != w.compose || v.Digest != composeDigest(w.compose) || v.InstalledAt.IsZero() {
				t.Fatalf("%s: version of %s = %+v", when, v.App, v)
			}
			var current uint
			db.Model(&InstalledApp{}).Where("name = ?", v.App).Pluck("current_version_id", &current)
			if current != v.ID {
				t.Fatalf("%s: %s's current version is %d, want %d", when, v.App, current, v.ID)
			}
			var running []uint
			db.Model(&AppInstance{}).Where("app = ?", v.App).Pluck("version_id", &running)
			for _, id := range running {
				if id != v.ID {
					t.Fatalf("%s: an instance of %s runs version %d, want %d", when, v.App, id, v.ID)
				}
			}
		}
		var repos []AppRepository
		if err := db.Find(&repos).Error; err != nil || len(repos) != 1 || repos[0].Name != approw.RepositoryOfficial || repos[0].Kind != approw.RepositoryOfficial {
			t.Fatalf("%s: repositories = %+v %v", when, repos, err)
		}
		if !db.Migrator().HasTable(&AppBuiltin{}) {
			t.Fatalf("%s: no app_builtins", when)
		}
	}
	check("first apply")
	if err := m.Apply(db); err != nil {
		t.Fatalf("second apply: %v", err)
	}
	check("second apply")
}

// A failure after the change rolls back the moved files, the new tables,
// the dropped column and the marker; the retried migration succeeds.
func TestAppVersionsMigrationRollsBack(t *testing.T) {
	db := appsAt266(t)
	m := migrationByName(t, "app_versions")
	failing := m
	failing.Apply = func(tx *gorm.DB) error {
		if err := m.Apply(tx); err != nil {
			return err
		}
		return errors.New("injected failure after the schema change")
	}
	if err := migrateDB(db, []migration{failing}); err == nil {
		t.Fatal("the injected failure did not fail the migration")
	}
	var markers int64
	db.Model(&SchemaMigration{}).Where("version = ?", m.Version).Count(&markers)
	if markers != 0 || !db.Migrator().HasColumn("apps", "compose") || db.Migrator().HasTable(&AppVersion{}) ||
		db.Migrator().HasColumn("apps", "current_version_id") {
		t.Fatalf("markers=%d compose=%v versions table=%v after the rollback", markers, db.Migrator().HasColumn("apps", "compose"), db.Migrator().HasTable(&AppVersion{}))
	}
	var compose string
	db.Raw(`SELECT compose FROM apps WHERE name = 'notes'`).Scan(&compose)
	if compose != versionedApp("1.2.0") {
		t.Fatalf("compose after the rollback = %q", compose)
	}
	if err := migrateDB(db, []migration{m}); err != nil {
		t.Fatalf("retry: %v", err)
	}
	var n int64
	db.Model(&AppVersion{}).Count(&n)
	if n != 3 {
		t.Fatalf("versions after the retry: %d", n)
	}
}

func putVersion(t *testing.T, st *Store, name, version string) approw.PutResult {
	t.Helper()
	put, err := st.PutApp(approw.App{Name: name, Source: approw.SourceImported, Compose: versionedApp(version), Version: version,
		Origin: approw.OriginIndex, Repository: "lab"})
	if err != nil {
		t.Fatal(err)
	}
	return put
}

func keptVersions(t *testing.T, st *Store, app string) []string {
	t.Helper()
	versions, err := st.AppVersions(app)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, v := range versions {
		if v.Compose != "" {
			t.Fatalf("a listing carries the compose file: %+v", v)
		}
		out = append(out, v.Version)
	}
	return out
}

// An upgrade makes the new file the current version and moves every
// instance to it with a new generation; installing a kept file again (a
// rollback) reuses its row. The current version and the five most recently
// installed others are kept, besides any an instance runs or an unfinished
// job run was created from.
func TestAppVersionsUpgradeRollbackAndRetention(t *testing.T) {
	st, a, _ := appsStore(t)
	putVersion(t, st, "notes", "1.0.0")
	one := newInstance(t, st, "app-000000000001", "notes", "notes", a.ID)
	app, _ := st.AppByName("notes")
	if one.VersionID != app.VersionID || app.Version != "1.0.0" || app.Origin != approw.OriginIndex || app.Repository != "lab" ||
		app.Digest != composeDigest(versionedApp("1.0.0")) {
		t.Fatalf("app %+v instance %+v", app, one)
	}
	put := putVersion(t, st, "notes", "1.1.0")
	if !put.Replaced || len(put.Bumped) != 1 {
		t.Fatalf("upgrade = %+v", put)
	}
	up, _ := st.AppByName("notes")
	got, _ := st.AppInstanceByID(one.ID)
	if got.VersionID != up.VersionID || got.Generation != 2 || up.Version != "1.1.0" {
		t.Fatalf("after the upgrade: app %+v instance %+v", up, got)
	}
	// Rolling back reuses the kept row of 1.0.0.
	putVersion(t, st, "notes", "1.0.0")
	back, _ := st.AppByName("notes")
	if back.VersionID != app.VersionID {
		t.Fatalf("rollback made a new row: %d, want %d", back.VersionID, app.VersionID)
	}
	if v, err := st.AppVersionByDigest("notes", composeDigest(versionedApp("1.1.0"))); err != nil || v.Version != "1.1.0" || v.Compose != versionedApp("1.1.0") {
		t.Fatalf("by digest: %+v %v", v, err)
	}
	if _, err := st.AppVersionByID(99999); !errors.Is(err, approw.ErrNotFound) {
		t.Fatalf("missing version: %v", err)
	}

	// A second instance is moved alone to 1.1.0, then a run is created from
	// 1.2.0 while it is current; after eight more versions both are kept.
	two := newInstance(t, st, "app-000000000002", "notes-2", "notes", a.ID)
	v11, _ := st.AppVersionByDigest("notes", composeDigest(versionedApp("1.1.0")))
	moved, err := st.PutAppInstanceVersion("notes", two.ID, approw.Content{Compose: v11.Compose, Version: "1.1.0", Origin: approw.OriginIndex}, nil)
	if err != nil || !moved.Replaced || len(moved.Bumped) != 1 {
		t.Fatalf("move one instance: %+v %v", moved, err)
	}
	if again, err := st.PutAppInstanceVersion("notes", two.ID, approw.Content{Compose: v11.Compose, Version: "1.1.0", Origin: approw.OriginIndex}, nil); err != nil || again.Replaced || len(again.Bumped) != 0 {
		t.Fatalf("moving it again: %+v %v", again, err)
	}
	if _, err := st.PutAppInstanceVersion("other", two.ID, approw.Content{Compose: "x"}, nil); !errors.Is(err, approw.ErrNotFound) {
		t.Fatalf("instance of another app: %v", err)
	}
	if cur, _ := st.AppByName("notes"); cur.Version != "1.0.0" {
		t.Fatalf("moving one instance changed the app's version: %+v", cur)
	}
	putVersion(t, st, "notes", "1.2.0")
	if err := st.db.Create(&AppJobRun{ID: "jobrun-000000000001", InstanceID: one.ID, App: "notes", Job: "j", State: proto.AppJobPending,
		ContentDigest: composeDigest(versionedApp("1.2.0")), CreatedAt: time.Now()}).Error; err != nil {
		t.Fatal(err)
	}
	putVersion(t, st, "notes", "1.3.0")
	// A run waiting for its cards keeps its version as well.
	if err := st.db.Create(&AppJobRun{ID: "jobrun-000000000002", InstanceID: one.ID, App: "notes", Job: "j", State: proto.AppJobWaiting,
		ContentDigest: composeDigest(versionedApp("1.3.0")), CreatedAt: time.Now()}).Error; err != nil {
		t.Fatal(err)
	}
	for i := 4; i <= 10; i++ {
		putVersion(t, st, "notes", fmt.Sprintf("1.%d.0", i))
	}
	kept := keptVersions(t, st, "notes")
	want := []string{"1.10.0", "1.9.0", "1.8.0", "1.7.0", "1.6.0", "1.5.0", "1.3.0", "1.2.0"} // an upgrade of the whole app moved the second instance off 1.1.0
	if strings.Join(kept, ",") != strings.Join(want, ",") {
		t.Fatalf("kept %v, want %v", kept, want)
	}
	// Once the runs ended, their versions go.
	st.db.Model(&AppJobRun{}).Where("id IN ?", []string{"jobrun-000000000001", "jobrun-000000000002"}).Update("state", proto.AppJobSucceeded)
	putVersion(t, st, "notes", "2.0.0")
	if kept := keptVersions(t, st, "notes"); strings.Join(kept, ",") != "2.0.0,1.10.0,1.9.0,1.8.0,1.7.0,1.6.0" {
		t.Fatalf("kept after the run ended %v", kept)
	}
	// Moving one instance alone through eight versions keeps the app's
	// current one, however old, which the other instance runs.
	for i := 0; i < 8; i++ {
		v := fmt.Sprintf("3.%d.0", i)
		if _, err := st.PutAppInstanceVersion("notes", two.ID, approw.Content{Compose: versionedApp(v), Version: v, Origin: approw.OriginIndex}, nil); err != nil {
			t.Fatal(err)
		}
	}
	if kept := keptVersions(t, st, "notes"); strings.Join(kept, ",") != "3.7.0,3.6.0,3.5.0,3.4.0,3.3.0,3.2.0,2.0.0" {
		t.Fatalf("kept while one instance moved alone %v", kept)
	}
	if first, _ := st.AppInstanceByID(one.ID); first.VersionID != func() uint { a, _ := st.AppByName("notes"); return a.VersionID }() {
		t.Fatalf("the other instance moved: %+v", first)
	}
}

// Uninstalling an app drops its versions; a built-in one is remembered as
// uninstalled apart from it, and what the server seeded of it stays.
func TestDeleteAppDropsVersionsAndRemembersABuiltin(t *testing.T) {
	st, _, _ := appsStore(t)
	if _, err := st.PutApp(approw.App{Name: "notes", Source: approw.SourceBuiltin, Compose: versionedApp("1.0.0"), Version: "1.0.0"}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetAppBuiltinSeeded("notes", "1.0.0", composeDigest(versionedApp("1.0.0"))); err != nil {
		t.Fatal(err)
	}
	if app, _ := st.AppByName("notes"); app.Origin != approw.OriginBuiltin {
		t.Fatalf("origin of a builtin = %q", app.Origin)
	}
	if err := st.DeleteApp("notes", approw.SourceBuiltin); err != nil {
		t.Fatal(err)
	}
	if err := st.SetAppBuiltinRemoved("notes", true); err != nil {
		t.Fatal(err)
	}
	var n int64
	st.db.Model(&AppVersion{}).Where("app = ?", "notes").Count(&n)
	builtins, err := st.AppBuiltins()
	if err != nil || n != 0 || !builtins["notes"].Removed || builtins["notes"].SeededVersion != "1.0.0" {
		t.Fatalf("versions %d builtins %+v %v", n, builtins, err)
	}
	if err := st.SetAppBuiltinRemoved("notes", false); err != nil {
		t.Fatal(err)
	}
	if builtins, _ = st.AppBuiltins(); builtins["notes"].Removed {
		t.Fatal("still removed")
	}
}

// Repositories: the official one exists from the migration; added ones are
// unique by name and URL, record their index or their last failure, and the
// official one cannot be deleted.
func TestAppRepositories(t *testing.T) {
	st, _, _ := appsStore(t)
	repos, err := st.AppRepositories()
	if err != nil || len(repos) != 1 || repos[0].Name != approw.RepositoryOfficial {
		t.Fatalf("repositories %+v %v", repos, err)
	}
	lab, err := st.CreateAppRepository("lab", "https://apps.example/index.json")
	if err != nil || lab.Kind != approw.RepositoryKindExtra {
		t.Fatalf("create: %+v %v", lab, err)
	}
	for _, dup := range [][2]string{{"lab", "https://other.example/index.json"}, {"lab2", "https://apps.example/index.json"}} {
		if _, err := st.CreateAppRepository(dup[0], dup[1]); !errors.Is(err, approw.ErrRepositoryExists) {
			t.Fatalf("duplicate %v: %v", dup, err)
		}
	}
	if err := st.SetAppRepositoryError("lab", "APP_REPOSITORY_UNREACHABLE", strings.Repeat("x", 600)); err != nil {
		t.Fatal(err)
	}
	got, _ := st.AppRepository("lab")
	if got.ErrorCode != "APP_REPOSITORY_UNREACHABLE" || len(got.ErrorMessage) != 512 || got.RefreshedAt == nil {
		t.Fatalf("after a failure %+v", got)
	}
	digest := strings.Repeat("a", 64)
	if err := st.SetAppRepositoryIndex("lab", digest, 7); err != nil {
		t.Fatal(err)
	}
	if got, _ = st.AppRepository("lab"); got.IndexDigest != digest || got.Serial != 7 || got.ErrorCode != "" {
		t.Fatalf("after a refresh %+v", got)
	}
	if err := st.SetAppRepositoryIndex("missing", digest, 1); !errors.Is(err, approw.ErrNotFound) {
		t.Fatalf("missing repository: %v", err)
	}
	if err := st.DeleteAppRepository(approw.RepositoryOfficial); !errors.Is(err, approw.ErrNotFound) {
		t.Fatalf("deleting the official repository: %v", err)
	}
	if err := st.DeleteAppRepository("lab"); err != nil {
		t.Fatal(err)
	}
	if repos, _ = st.AppRepositories(); len(repos) != 1 {
		t.Fatalf("after delete %+v", repos)
	}
}

// The new reads use their indexes without a sort.
func TestAppVersionQueriesUseIndexes(t *testing.T) {
	st, _, _ := appsStore(t)
	for query, want := range map[string]string{
		"SELECT id, version FROM app_versions WHERE app = 'x' ORDER BY installed_at DESC, id DESC": "idx_app_versions_app",
		"SELECT * FROM app_versions WHERE app = 'x' AND digest = 'y'":                              "idx_app_versions_digest",
	} {
		rows, err := st.db.Raw("EXPLAIN QUERY PLAN " + query).Rows()
		if err != nil {
			t.Fatal(err)
		}
		var plan []string
		for rows.Next() {
			var id, parent, notused int
			var detail string
			if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
				t.Fatal(err)
			}
			plan = append(plan, detail)
		}
		rows.Close()
		got := strings.Join(plan, "; ")
		if !strings.Contains(got, want) || strings.Contains(got, "TEMP B-TREE") {
			t.Fatalf("%s: plan %q, want %s without a sort", query, got, want)
		}
	}
}
