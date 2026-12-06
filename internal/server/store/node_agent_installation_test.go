package store

import (
	"fmt"
	"testing"
)

func TestNodeAgentInstallationMigration(t *testing.T) {
	db := nodesOnlyDB(t, "")
	if err := db.Exec("INSERT INTO nodes (id, uuid) VALUES (1, 'existing')").Error; err != nil {
		t.Fatal(err)
	}
	m := migrationByName(t, "node_agent_installation_id")
	if err := db.Exec(fmt.Sprintf("CREATE TRIGGER reject_marker BEFORE INSERT ON schema_migrations WHEN NEW.version=%d BEGIN SELECT RAISE(ABORT, 'injected failure'); END", m.Version)).Error; err != nil {
		t.Fatal(err)
	}
	if err := migrateDB(db, []migration{m}); err == nil || db.Migrator().HasColumn(&Node{}, "AgentInstallationID") {
		t.Fatal("failed migration must roll back the new column")
	}
	if err := db.Exec("DROP TRIGGER reject_marker").Error; err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := migrateDB(db, []migration{m}); err != nil {
			t.Fatal(err)
		}
	}
	var row struct{ AgentInstallationID *string }
	if err := db.Raw("SELECT agent_installation_id FROM nodes WHERE id = 1").Scan(&row).Error; err != nil || row.AgentInstallationID == nil || *row.AgentInstallationID != "" {
		t.Fatalf("existing node must start with an empty installation ID: %v", err)
	}
	if !db.Migrator().HasIndex(&Node{}, "AgentInstallationID") {
		t.Fatal("missing installation ID index")
	}
	var markers int64
	if err := db.Model(&SchemaMigration{}).Where("version = ? AND name = ?", m.Version, m.Name).Count(&markers).Error; err != nil || markers != 1 {
		t.Fatalf("migration markers = %d, err = %v", markers, err)
	}
}

func TestUpgradeFromAgentInstallationAt265(t *testing.T) {
	_, db := databaseThrough(t, 264)
	defer closeGorm(t, db)
	seedResourceRows(t, db)
	old := migrationByName(t, "node_agent_installation_id")
	old.Version = 265
	if err := migrateDB(db, []migration{old}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := migrateDB(db, migrations); err != nil {
			t.Fatal(err)
		}
	}
	var tenant TenantID
	if err := db.Raw("SELECT tenant_id FROM deployments WHERE id = 7").Row().Scan(&tenant); err != nil || tenant != DefaultTenantID {
		t.Fatalf("legacy deployment tenant = %d, err = %v", tenant, err)
	}
	var names []string
	if err := db.Model(&SchemaMigration{}).Where("version BETWEEN 265 AND 267").Order("version").Pluck("name", &names).Error; err != nil || fmt.Sprint(names) != "[deployment_tenants deployment_launch_config_changed_at node_agent_installation_id]" {
		t.Fatalf("migration names = %v, err = %v", names, err)
	}
}
