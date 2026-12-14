package store

import (
	"errors"
	"slices"
	"testing"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/proto"
)

func TestSharedModelRemovalTargetMigration(t *testing.T) {
	s := newTestStore(t)
	file := ModelFile{ModelID: 1, StorageID: 1, Path: "weights", State: "present"}
	if err := s.db.Create(&file).Error; err != nil {
		t.Fatal(err)
	}
	m := migrationByName(t, "shared_model_removal_target")
	if m.Version != 320 {
		t.Fatalf("removal migration version = %d, want 320", m.Version)
	}
	if err := dropColumns(s.db, "model_files", "removal_node_id", "removal_mount"); err != nil {
		t.Fatal(err)
	}
	if err := s.db.Exec("DELETE FROM schema_migrations WHERE version = ?", m.Version).Error; err != nil {
		t.Fatal(err)
	}
	injected := errors.New("after adding columns")
	failing := m
	failing.Apply = func(tx *gorm.DB) error {
		if err := m.Apply(tx); err != nil {
			return err
		}
		return injected
	}
	if err := applyMigration(s.db, failing); !errors.Is(err, injected) {
		t.Fatalf("failing migration: %v", err)
	}
	for _, column := range []string{"RemovalNodeID", "RemovalMount"} {
		if s.db.Migrator().HasColumn(&ModelFile{}, column) {
			t.Fatalf("rollback kept %s", column)
		}
	}
	for range 2 {
		if err := migrateDB(s.db, []migration{m}); err != nil {
			t.Fatal(err)
		}
	}
	var marker SchemaMigration
	if err := s.db.First(&marker, m.Version).Error; err != nil || marker.Name != m.Name {
		t.Fatalf("migration marker: %+v %v", marker, err)
	}
	got, err := s.ModelFileByID(file.ID)
	if err != nil || got.Path != file.Path || got.State != file.State || got.RemovalNodeID != 0 || got.RemovalMount != "" {
		t.Fatalf("legacy row: %+v %v", got, err)
	}
}

func TestSharedModelRemovalAfterStandaloneP800Preview(t *testing.T) {
	db := tenantDatabaseAt317(t)
	if err := dropColumns(db, "model_files", "removal_node_id", "removal_mount"); err != nil {
		t.Fatal(err)
	}
	if err := dropColumns(db, "gpus", "physical_function_bdf"); err != nil {
		t.Fatal(err)
	}
	const parentBDF = "0000:3b:00.0"
	preview := migration{Version: 318, Name: "gpu_physical_function_bdf", Apply: func(tx *gorm.DB) error {
		if err := tx.Exec("ALTER TABLE gpus ADD COLUMN physical_function_bdf text").Error; err != nil {
			return err
		}
		return tx.Exec("INSERT INTO gpus (id, node_id, ident, physical_function_bdf) VALUES (1, 1, 'index:2', ?)", parentBDF).Error
	}}
	if err := applyMigration(db, preview); err != nil {
		t.Fatal(err)
	}
	if _, err := pendingMigrationsOf(db, migrations); !errors.Is(err, ErrSchemaIncompatible) {
		t.Fatalf("cluster compatibility accepted a displaced preview marker: %v", err)
	}

	removal := migrationByName(t, "shared_model_removal_target")
	injected := errors.New("after adding removal columns")
	attempt := slices.Clone(migrations)
	for i, step := range attempt {
		if step.Version == removal.Version {
			attempt[i].Apply = func(tx *gorm.DB) error {
				if err := removal.Apply(tx); err != nil {
					return err
				}
				return injected
			}
		}
	}
	if err := migrateDB(db, attempt); !errors.Is(err, injected) {
		t.Fatalf("expected removal migration to roll back: %v", err)
	}
	if pending, err := pendingMigrationsOf(db, migrations); err != nil || pending != 1 {
		t.Fatalf("expected only removal migration pending after rollback: pending=%d err=%v", pending, err)
	}
	if db.Migrator().HasColumn(&ModelFile{}, "RemovalMount") {
		t.Fatal("rollback kept the removal column")
	}
	for range 2 {
		if err := migrateDB(db, migrations); err != nil {
			t.Fatal(err)
		}
	}
	if pending, err := pendingMigrationsOf(db, migrations); err != nil || pending != 0 {
		t.Fatalf("cluster compatibility after standalone repair: pending=%d err=%v", pending, err)
	}
	for _, column := range []string{"RemovalNodeID", "RemovalMount"} {
		if !db.Migrator().HasColumn(&ModelFile{}, column) {
			t.Fatalf("removal migration did not add %s", column)
		}
	}
	var gotBDF string
	if err := db.Raw("SELECT physical_function_bdf FROM gpus WHERE id = 1").Scan(&gotBDF).Error; err != nil || gotBDF != parentBDF {
		t.Fatalf("preview parent BDF = %q, want %q: %v", gotBDF, parentBDF, err)
	}
}

func TestSharedModelRemovalPreviewMigrationPreservesImageQuota(t *testing.T) {
	s := newTestStore(t)
	image := migrationByName(t, "image_dgpu_memory_quota")
	if err := dropColumns(s.db, "images", "dgpu_supported"); err != nil {
		t.Fatal(err)
	}
	if err := s.db.Exec("DELETE FROM schema_migrations WHERE version = ?", image.Version).Error; err != nil {
		t.Fatal(err)
	}
	preview := migration{Version: 302, Name: "shared_model_removal_target", Apply: addSharedModelRemovalTarget}
	if err := applyMigration(s.db, preview); err != nil {
		t.Fatal(err)
	}
	removal := migrationByName(t, "shared_model_removal_target")
	for range 2 {
		if err := migrateDB(s.db, []migration{image, removal}); err != nil {
			t.Fatal(err)
		}
	}
	for _, want := range []migration{image, removal} {
		var marker SchemaMigration
		if err := s.db.First(&marker, want.Version).Error; err != nil || marker.Name != want.Name {
			t.Fatalf("migration %d: %+v %v", want.Version, marker, err)
		}
	}
	if !s.db.Migrator().HasColumn(&Image{}, "DGPUSupported") || !s.db.Migrator().HasColumn(&ModelFile{}, "RemovalMount") {
		t.Fatal("either migration schema is missing")
	}
}

func TestSharedModelRemovalPreviewMigrationPreservesAccountLock(t *testing.T) {
	db := accountLockDB(t)
	preview := migration{Version: 261, Name: "shared_model_removal_target", Apply: addSharedModelRemovalTarget}
	if err := applyMigration(db, preview); err != nil {
		t.Fatal(err)
	}
	lock := migrationByName(t, "account_lock")
	validation := []migration{lock, migrationByName(t, "retired_cache_dispositions"), migrationByName(t, "shared_model_removal_target")}
	for range 2 {
		if err := migrateDB(db, validation); err != nil {
			t.Fatal(err)
		}
	}
	var marker SchemaMigration
	if err := db.First(&marker, lock.Version).Error; err != nil || marker.Name != lock.Name {
		t.Fatal(marker, err)
	}
	if !db.Migrator().HasColumn("users", "locked_at") ||
		!db.Migrator().HasColumn(&ModelFile{}, "RemovalMount") ||
		!db.Migrator().HasTable(&RetiredCacheDisposition{}) {
		t.Fatal("the upgrade lost either account locking or removal records")
	}
}

func TestSharedModelRemovalPreviewMigrationPreservesNodeIndex(t *testing.T) {
	s := newTestStore(t)
	index := migrationByName(t, "model_files_node_index")
	removal := migrationByName(t, "shared_model_removal_target")
	if err := s.db.Exec("DROP INDEX idx_model_files_node").Error; err != nil {
		t.Fatal(err)
	}
	if err := s.db.Exec("DELETE FROM schema_migrations WHERE version IN ?", []int{index.Version, removal.Version}).Error; err != nil {
		t.Fatal(err)
	}
	preview := removal
	preview.Version = 314
	if err := applyMigration(s.db, preview); err != nil {
		t.Fatal(err)
	}
	file := ModelFile{ModelID: 1, StorageID: 1, State: proto.MFDeleting, Path: "weights",
		RemovalNodeID: 4, RemovalMount: "original-mount", TransferID: "preview-removal"}
	if err := s.db.Create(&file).Error; err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := migrateDB(s.db, migrations); err != nil {
			t.Fatal(err)
		}
	}
	for _, want := range []migration{index, removal} {
		var marker SchemaMigration
		if err := s.db.First(&marker, want.Version).Error; err != nil || marker.Name != want.Name {
			t.Fatalf("migration %d: %+v %v", want.Version, marker, err)
		}
	}
	if !s.db.Migrator().HasIndex(&ModelFile{}, "idx_model_files_node") {
		t.Fatal("the upstream partial index is missing")
	}
	got, err := s.ModelFileByID(file.ID)
	if err != nil || got.State != file.State || got.Path != file.Path || got.RemovalNodeID != file.RemovalNodeID ||
		got.RemovalMount != file.RemovalMount || got.TransferID != file.TransferID {
		t.Fatalf("pending preview operation was changed: %+v %v", got, err)
	}
}

func TestSharedModelRemovalKeepsWriterInNodeDeleteSet(t *testing.T) {
	s := newTestStore(t)
	writer, err := s.RegisterNode("pending-writer", HashToken("writer"), "pending-writer")
	if err != nil {
		t.Fatal(err)
	}
	other, err := s.RegisterNode("other-node", HashToken("other"), "other-node")
	if err != nil {
		t.Fatal(err)
	}
	file := ModelFile{ModelID: 1, StorageID: 1, State: proto.MFDeleting, Path: "weights",
		RemovalNodeID: writer.ID, RemovalMount: "writer-mount", TransferID: "pending-removal"}
	if err := s.db.Create(&file).Error; err != nil {
		t.Fatal(err)
	}
	results, err := s.DeleteNodes([]string{writer.UUID, other.UUID})
	if err != nil || len(results) != 2 {
		t.Fatalf("delete nodes: %+v %v", results, err)
	}
	if results[0].UUID != writer.UUID || !errors.Is(results[0].Err, ErrCacheDeletionPending) ||
		results[1].UUID != other.UUID || results[1].Err != nil {
		t.Fatalf("delete results: %+v", results)
	}
	if _, err := s.NodeByID(writer.ID); err != nil {
		t.Fatalf("writer was removed: %v", err)
	}
	if _, err := s.NodeByID(other.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unrelated node was kept: %v", err)
	}
	row, err := s.ModelFileByID(file.ID)
	if err != nil || row.RemovalNodeID != writer.ID || row.TransferID != file.TransferID || row.State != proto.MFDeleting {
		t.Fatalf("pending operation was changed: %+v %v", row, err)
	}
}
