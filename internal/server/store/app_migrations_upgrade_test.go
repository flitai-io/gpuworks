package store

import (
	"fmt"
	"path/filepath"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"gpuworks.ai/gpuworks/internal/server/bus"
)

// appMigrations are the app platform's migrations, in their order.
var appMigrations = []struct {
	version int
	name    string
}{{321, "apps"}, {322, "app_job_runs"}, {323, "app_job_run_ranks"}, {324, "app_instance_probe"}, {329, "app_versions"}, {332, "app_workspaces"}}

// The app migrations follow every migration master shipped before them
// (the highest is pushed_state_tenant_capacity, 317), in their own order,
// so a database master left is a prefix of this list (the readers compare
// the markers as a set, ADR 0134, but a prefix keeps older readers right
// too).
func TestAppMigrationsFollowTheShippedOnes(t *testing.T) {
	last := 0
	for _, m := range migrations {
		if m.Version <= last {
			t.Fatalf("migration %d (%s) does not follow %d", m.Version, m.Name, last)
		}
		last = m.Version
	}
	for _, want := range appMigrations {
		if m := migrationByName(t, want.name); m.Version != want.version {
			t.Fatalf("%s is migration %d, want %d", want.name, m.Version, want.version)
		}
	}
	if m := migrationByName(t, "pushed_state_tenant_capacity"); m.Version >= appMigrations[0].version {
		t.Fatalf("pushed_state_tenant_capacity is migration %d, after the app migrations", m.Version)
	}
}

// appSchema is the DDL of the app tables and their indexes.
func appSchema(t *testing.T, db *gorm.DB) map[string]string {
	t.Helper()
	var rows []struct {
		Name string
		SQL  string
	}
	if err := db.Raw(`SELECT name, sql FROM sqlite_schema WHERE tbl_name IN ('apps', 'app_instances', 'app_versions', 'app_builtins', 'app_repositories', 'app_job_runs', 'app_job_run_params', 'app_job_run_ranks', 'app_job_run_cards', 'app_workspaces', 'app_workspace_ports', 'app_storage_mount_grants') AND sql IS NOT NULL ORDER BY name`).Scan(&rows).Error; err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, r := range rows {
		out[r.Name] = r.SQL
	}
	return out
}

// databaseFileThrough is a file database migrated through every migration up to
// and including last: the database a release at that schema leaves.
func databaseFileThrough(t *testing.T, last int) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "gpuworks.db")
	db, err := gorm.Open(sqlite.Open(path), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	var through []migration
	for _, m := range migrations {
		if m.Version <= last {
			through = append(through, m)
		}
	}
	if err := migrateDB(db, through); err != nil {
		t.Fatalf("migrating to %d: %v", last, err)
	}
	closeGorm(t, db)
	return path
}

// A database master left before the apps (at 253, before the tenants; at
// 258, before the tenant tables were rebuilt; and at 317, its head) and a
// new database end with the same app tables, and every one of them records
// each app migration under its name.
func TestEveryUpgradePathEndsWithTheSameAppSchema(t *testing.T) {
	fresh, err := Open("file:"+t.Name()+"?mode=memory&cache=shared", bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fresh.Close() })
	want := appSchema(t, fresh.DB())
	if len(want) == 0 {
		t.Fatal("a new database has no app tables")
	}
	for _, last := range []int{253, 258, 317} {
		t.Run(fmt.Sprintf("at %d", last), func(t *testing.T) {
			st, err := Open(databaseFileThrough(t, last), bus.New())
			if err != nil {
				t.Fatalf("upgrading: %v", err)
			}
			t.Cleanup(func() { _ = st.Close() })
			if got := appSchema(t, st.DB()); fmt.Sprint(got) != fmt.Sprint(want) {
				t.Fatalf("upgraded app schema\n  %v\nnew app schema\n  %v", got, want)
			}
			for _, m := range appMigrations {
				var row SchemaMigration
				if err := st.DB().Where("version = ?", m.version).First(&row).Error; err != nil || row.Name != m.name {
					t.Fatalf("marker %d = %+v %v, want %s", m.version, row, err, m.name)
				}
			}
		})
	}
}
