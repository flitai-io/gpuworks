package store

import (
	"fmt"
	"testing"
	"time"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
)

// appInstanceV261 is app_instances as migration 320 made it, before the
// step and probe columns.
type appInstanceV261 struct {
	ID         string `gorm:"primaryKey;size:16"`
	Name       string `gorm:"size:40;not null;uniqueIndex"`
	App        string `gorm:"size:40;not null;index"`
	NodeID     uint   `gorm:"not null"`
	StorageID  uint   `gorm:"not null;default:0"`
	Desired    string `gorm:"size:16;not null"`
	Generation int64  `gorm:"not null;default:1"`
	State      string `gorm:"size:16;not null"`
	Code       string `gorm:"size:64;not null;default:''"`
	Message    string `gorm:"size:512;not null;default:''"`
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

func (appInstanceV261) TableName() string { return "app_instances" }

func oldAppInstancesDB(t *testing.T) *gorm.DB {
	t.Helper()
	db := appsDB(t)
	if err := db.AutoMigrate(&appInstanceV261{}); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	row := appInstanceV261{ID: "app-000000000001", Name: "hello", App: "hello", NodeID: 4, Desired: approw.DesiredRunning,
		Generation: 3, State: proto.AppFailed, Code: proto.ErrorAppUnhealthy, Message: "the app did not answer", CreatedAt: now, UpdatedAt: now}
	if err := db.Create(&row).Error; err != nil {
		t.Fatal(err)
	}
	return db
}

// Migration 323 adds the step and probe columns with their defaults on
// every existing instance, keeps what the row held, and runs again without
// a change.
func TestAppInstanceProbeMigration(t *testing.T) {
	db := oldAppInstancesDB(t)
	m := migrationByName(t, "app_instance_probe")
	if m.Version != 323 || LatestMigration() < m.Version {
		t.Fatalf("app_instance_probe is migration %d, want 323 at or before the head (%d)", m.Version, LatestMigration())
	}
	for range 2 {
		if err := migrateDB(db, []migration{m}); err != nil {
			t.Fatal(err)
		}
	}
	for _, column := range []string{"step", "probe_status", "probe_error"} {
		if !db.Migrator().HasColumn("app_instances", column) {
			t.Fatalf("column %s missing", column)
		}
	}
	var row AppInstance
	if err := db.Where("id = ?", "app-000000000001").First(&row).Error; err != nil {
		t.Fatal(err)
	}
	if row.Step != "" || row.ProbeStatus != 0 || row.ProbeError != "" || row.Code != proto.ErrorAppUnhealthy || row.Generation != 3 {
		t.Fatalf("migrated row = %+v", row)
	}
	var markers int64
	db.Model(&SchemaMigration{}).Where("version = ?", m.Version).Count(&markers)
	if markers != 1 {
		t.Fatalf("markers = %d", markers)
	}
}

// A failure after the change rolls back the columns and the marker; the
// migration then succeeds.
func TestAppInstanceProbeMigrationRollsBack(t *testing.T) {
	db := oldAppInstancesDB(t)
	m := migrationByName(t, "app_instance_probe")
	failing := m
	failing.Apply = func(tx *gorm.DB) error {
		if err := m.Apply(tx); err != nil {
			return err
		}
		return fmt.Errorf("injected failure after the schema change")
	}
	if err := migrateDB(db, []migration{failing}); err == nil {
		t.Fatal("the injected failure did not fail the migration")
	}
	var markers int64
	db.Model(&SchemaMigration{}).Where("version = ?", m.Version).Count(&markers)
	if markers != 0 || db.Migrator().HasColumn("app_instances", "step") || db.Migrator().HasColumn("app_instances", "probe_status") {
		t.Fatalf("markers=%d; the change survived the rollback", markers)
	}
	if err := migrateDB(db, []migration{m}); err != nil {
		t.Fatalf("the retried migration failed: %v", err)
	}
	if !db.Migrator().HasColumn("app_instances", "probe_error") {
		t.Fatal("the retried migration added nothing")
	}
}

// A node's report lands its step and probe beside its state, only when one
// of them changed, and a server-set state clears them.
func TestAppStatusesCarryTheStepAndProbe(t *testing.T) {
	st, _, _, inst := jobsStore(t)
	apply := func(status proto.AppStatus) {
		t.Helper()
		status.ID, status.Generation = inst.ID, inst.Generation
		if err := st.ApplyAppStatuses([]approw.StatusReport{{NodeID: inst.NodeID, Status: status}}); err != nil {
			t.Fatal(err)
		}
	}
	read := func() approw.Instance {
		t.Helper()
		got, err := st.AppInstanceByID(inst.ID)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	apply(proto.AppStatus{State: proto.AppStarting, Step: proto.AppStepAwaitingHealth, Probe: &proto.AppProbe{Status: 401}})
	if got := read(); got.Step != proto.AppStepAwaitingHealth || got.Probe != (proto.AppProbe{Status: 401}) {
		t.Fatalf("after the report: %+v", got)
	}
	before := read().UpdatedAt
	apply(proto.AppStatus{State: proto.AppStarting, Step: proto.AppStepAwaitingHealth, Probe: &proto.AppProbe{Status: 401}})
	if read().UpdatedAt != before {
		t.Fatal("the same report wrote again")
	}
	apply(proto.AppStatus{State: proto.AppStarting, Step: proto.AppStepAwaitingHealth, Probe: &proto.AppProbe{Error: proto.AppProbeRefused}})
	if got := read(); got.Probe != (proto.AppProbe{Error: proto.AppProbeRefused}) {
		t.Fatalf("a changed probe did not land: %+v", got)
	}
	if _, err := st.SetAppServerState(inst.ID, proto.AppFailed, "APP_SPEC_UNRESOLVED", "x"); err != nil {
		t.Fatal(err)
	}
	if got := read(); got.Step != "" || got.Probe != (proto.AppProbe{}) {
		t.Fatalf("a server-set state kept the node's step: %+v", got)
	}
}
