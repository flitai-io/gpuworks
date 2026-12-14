package store

import (
	"errors"
	"strings"
	"testing"

	"gorm.io/gorm"
)

// Migration 333 records the user a workspace's ssh command logs in as:
// every existing workspace logs in as root; a failure rolls back the column
// and the marker; it runs again unchanged; a database without workspaces
// is left alone.
func TestAppWorkspaceSSHUserMigration(t *testing.T) {
	db := appsDB(t)
	for _, stmt := range []string{
		`CREATE TABLE app_workspaces (id text PRIMARY KEY, instance_id text NOT NULL, app text NOT NULL, name text NOT NULL,
			node_id integer NOT NULL, desired text NOT NULL, state text NOT NULL, image text NOT NULL,
			run_as_user text NOT NULL DEFAULT '', working_dir text NOT NULL DEFAULT '')`,
		`INSERT INTO app_workspaces (id, instance_id, app, name, node_id, desired, state, image)
			VALUES ('ws-0123456789ab', 'app-0123456789ab', 'lab', 'one', 1, 'running', 'running', 'busybox:1.36')`,
	} {
		if err := db.Exec(stmt).Error; err != nil {
			t.Fatal(err)
		}
	}
	m := migrationByName(t, "app_workspace_ssh_user")
	if m.Version != 333 || LatestMigration() < m.Version {
		t.Fatalf("app_workspace_ssh_user is migration %d (head %d)", m.Version, LatestMigration())
	}
	failing := m
	failing.Apply = func(tx *gorm.DB) error {
		if err := m.Apply(tx); err != nil {
			return err
		}
		return errors.New("injected")
	}
	if err := migrateDB(db, []migration{failing}); err == nil || db.Migrator().HasColumn("app_workspaces", "ssh_user") {
		t.Fatalf("rollback: %v", err)
	}
	var markers int64
	db.Model(&SchemaMigration{}).Where("version = ?", m.Version).Count(&markers)
	if markers != 0 {
		t.Fatal("the failed migration left its marker")
	}
	if err := migrateDB(db, []migration{m}); err != nil {
		t.Fatal(err)
	}
	var user string
	if err := db.Raw(`SELECT ssh_user FROM app_workspaces WHERE id = 'ws-0123456789ab'`).Scan(&user).Error; err != nil || user != "root" {
		t.Fatalf("old workspace ssh_user = %q %v", user, err)
	}
	var columns []struct {
		Name    string
		Type    string
		NotNull int    `gorm:"column:notnull"`
		Default string `gorm:"column:dflt_value"`
	}
	if err := db.Raw(`SELECT name, type, "notnull", dflt_value FROM pragma_table_info('app_workspaces') WHERE name = 'ssh_user'`).Scan(&columns).Error; err != nil ||
		len(columns) != 1 || columns[0].NotNull != 1 || strings.Trim(columns[0].Default, `'"`) != "root" {
		t.Fatalf("ssh_user column = %+v %v", columns, err)
	}
	db.Model(&SchemaMigration{}).Where("version = ?", m.Version).Count(&markers)
	if markers != 1 {
		t.Fatal("the marker is missing")
	}
	if err := m.Apply(db); err != nil {
		t.Fatalf("second apply: %v", err)
	}
	if err := migrateDB(db, []migration{m}); err != nil {
		t.Fatalf("migrating again: %v", err)
	}
	t.Run("without workspaces", func(t *testing.T) {
		db := appsDB(t)
		if err := m.Apply(db); err != nil || db.Migrator().HasTable("app_workspaces") {
			t.Fatalf("apply without workspaces: %v", err)
		}
	})
}
