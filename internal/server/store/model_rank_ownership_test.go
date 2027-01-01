package store

import (
	"errors"
	"fmt"
	"testing"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/proto"
)

// The first schema 358 stored the source's model ID twice. Simulate an
// installation which has already applied that version and has live links.
func TestLocalRankSourceMigrationPreservesBindings(t *testing.T) {
	f, root, source := rankSourceFixture(t)
	st := f.st
	dep, err := createRankDeployment(st, "bound", rankTemplateSpec(root, *source))
	if err != nil {
		t.Fatal(err)
	}
	db := st.DB()
	col := func(want bool) {
		t.Helper()
		has, err := tableHasColumn(db, "local_rank_links", "root_model_id")
		if err != nil || has != want {
			t.Fatalf("stored root column=%t, want %t: %v", has, want, err)
		}
	}
	col(false)
	v := migrationByName(t, "local_rank_link_source_ownership")
	if err := db.Exec("DELETE FROM schema_migrations WHERE version = ?", v.Version).Error; err != nil {
		t.Fatal(err)
	}
	for _, sql := range []string{
		"ALTER TABLE local_rank_links ADD COLUMN root_model_id integer NOT NULL DEFAULT 0",
		"UPDATE local_rank_links SET root_model_id = (SELECT model_id FROM model_files WHERE id = source_file_id)",
		"CREATE INDEX idx_local_rank_links_root_model_id ON local_rank_links(root_model_id)",
	} {
		if err := db.Exec(sql).Error; err != nil {
			t.Fatal(err)
		}
	}
	marker := func(want int64) {
		t.Helper()
		var n int64
		if err := db.Model(&SchemaMigration{}).Where("version = ? AND name = ?", v.Version, v.Name).Count(&n).Error; err != nil || n != want {
			t.Fatalf("migration markers=%d, want %d: %v", n, want, err)
		}
	}
	failure := errors.New("stop after dropping the column")
	err = applyMigration(db, migration{Version: v.Version, Name: v.Name, Apply: func(tx *gorm.DB) error {
		if err := v.Apply(tx); err != nil {
			return err
		}
		return failure
	}})
	if !errors.Is(err, failure) || !db.Migrator().HasIndex(&LocalRankLink{}, "idx_local_rank_links_root_model_id") {
		t.Fatalf("rollback: %v", err)
	}
	col(true)
	marker(0)
	for range 2 {
		if err := migrateDB(db, []migration{v}); err != nil {
			t.Fatal(err)
		}
		col(false)
		marker(1)
	}
	if !db.Migrator().HasIndex(&LocalRankLink{}, "idx_local_rank_source") || !db.Migrator().HasIndex(&LocalRankLink{}, "RankModelID") {
		t.Fatal("lost file or model lookup index")
	}
	if id, err := st.LocalRankRootID(dep.ModelID); err != nil || id != root.ID {
		t.Fatalf("migrated owner=%d: %v", id, err)
	}
	requireLocalRankCount(t, st, root, 2)
	if err := st.DeleteModelFileRow(source.ID); !errors.Is(err, ErrStateChanged) {
		t.Fatalf("removed active source: %v", err)
	}
	if err := st.DeleteDeployment(dep.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteModelFileRow(source.ID); err != nil {
		t.Fatal(err)
	}
	requireLocalRankCount(t, st, root, 0)
}

func TestLocalRegistrationPathsKeepTheSameShardProtections(t *testing.T) {
	for _, audited := range []bool{false, true} {
		t.Run(fmt.Sprintf("audited=%t", audited), func(t *testing.T) {
			f, root, source := rankSourceFixture(t)
			st := f.st
			f.report(t, f.n1, proto.StorageStatus{ID: f.local.ID, State: proto.StorageStateReady, Path: "/models"})
			ref := modelFileRef(source)
			register := func(path string, refresh, createOnly bool) (*Model, error) {
				m := *root
				m.Name = "changed"
				var got *Model
				var err error
				if audited {
					got, _, err = st.RegisterLocalModelAudited(t.Context(), testAudit(), &m, ref, path, source.SizeBytes, refresh, createOnly)
				} else if refresh {
					got, _, err = st.RegisterLocalModel(&m, ref, path, source.SizeBytes, createOnly)
				} else {
					got, _, err = st.RegisterLocalModelKeepingMetadata(&m, ref, path, source.SizeBytes, createOnly)
				}
				return got, err
			}
			dep, err := createRankDeployment(st, "active", rankTemplateSpec(root, *source))
			if err != nil {
				t.Fatal(err)
			}
			generation, files := st.Bus.Generation("model"), st.Bus.Generation("modelfile")
			if got, err := register(source.Path, false, false); err != nil || got.Name != root.Name {
				t.Fatalf("unchanged directory: %+v %v", got, err)
			}
			var existing *ModelRegisteredError
			if _, err := register(source.Path, true, true); !errors.As(err, &existing) || existing.Model == nil || existing.Model.ID != root.ID {
				t.Fatalf("create-only conflict: %v", err)
			}
			release, err := st.ReserveModelFileDeletion(ref)
			if err != nil {
				t.Fatal(err)
			}
			_, err = register(source.Path, true, false)
			release()
			if !errors.Is(err, ErrCacheDeletionPending) {
				t.Fatalf("registration during deletion: %v", err)
			}
			if _, err := register(source.Path+"/rank0", true, false); !errors.Is(err, ErrStateChanged) {
				t.Fatalf("borrowed directory: %v", err)
			}
			if _, err := register("/models/replaced", true, false); !errors.Is(err, ErrStateChanged) {
				t.Fatalf("active replacement: %v", err)
			}
			if st.Bus.Generation("model") != generation+1 || st.Bus.Generation("modelfile") != files+1 {
				t.Fatal("wrong number of registration notifications")
			}
			if got, err := st.GetModel(root.ID); err != nil || got.Name != root.Name {
				t.Fatalf("rejected update leaked: %+v %v", got, err)
			}
			requireLocalRankCount(t, st, root, 2)
			if err := st.DeleteDeployment(dep.ID); err != nil {
				t.Fatal(err)
			}
			if got, err := register("/models/replaced", true, false); err != nil || got.Name != "changed" {
				t.Fatalf("replacement: %+v %v", got, err)
			}
			if row, err := st.ModelFileAt(ref); err != nil || row.Path != "/models/replaced" || row.ID != source.ID {
				t.Fatalf("new source: %+v %v", row, err)
			}
			requireLocalRankCount(t, st, root, 0)
		})
	}
}

func TestLocalRegistrationRollsBackWithAudit(t *testing.T) {
	st := newAuditStore(t)
	node, err := st.RegisterNode("source", HashToken("t"), "source")
	if err != nil {
		t.Fatal(err)
	}
	ref := FileRef{StorageID: st.DefaultLocalStorageID(), NodeID: node.ID}
	model := Model{Source: "local", SourceID: "org/weights", Name: "weights", Revision: "local"}
	root, file, err := st.RegisterLocalModel(&model, ref, "/models/source", 30, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(storedAudit(t, st)) != 0 {
		t.Fatal("ordinary registration recorded an audit event")
	}
	ref.ModelID = root.ID
	generation, files := st.Bus.Generation("model"), st.Bus.Generation("modelfile")
	// The audit insert is the final write, after the file and metadata changed.
	if err := st.DB().Exec("CREATE TRIGGER reject_registration BEFORE INSERT ON audit_events BEGIN SELECT RAISE(ABORT, 'rejected'); END").Error; err != nil {
		t.Fatal(err)
	}
	register := func() error {
		m := *root
		m.Name = "new"
		_, _, err := st.RegisterLocalModelAudited(t.Context(), testAudit(), &m, ref, "/models/new", 40, true, false)
		return err
	}
	if err := register(); err == nil {
		t.Fatal("registration succeeded without audit")
	}
	if row, err := st.ModelFileAt(ref); err != nil || row.Path != file.Path || row.SizeBytes != 30 || row.State != proto.MFRegistered {
		t.Fatalf("file changed: %+v %v", row, err)
	}
	if got, err := st.GetModel(root.ID); err != nil || got.Name != root.Name {
		t.Fatalf("metadata changed: %+v %v", got, err)
	}
	if st.Bus.Generation("model") != generation || st.Bus.Generation("modelfile") != files {
		t.Fatal("rollback published a change")
	}
	release, err := st.ReserveModelFileDeletion(ref)
	if err != nil {
		t.Fatalf("rollback leaked reservation: %v", err)
	}
	release()
	if err := st.DB().Exec("DROP TRIGGER reject_registration").Error; err != nil {
		t.Fatal(err)
	}
	if err := register(); err != nil {
		t.Fatal(err)
	}
	if len(storedAudit(t, st)) != 1 || st.Bus.Generation("model") != generation+1 || st.Bus.Generation("modelfile") != files+1 {
		t.Fatal("expected one audit event and one notification per topic")
	}
}

// A legacy copy's path is inside the new storage. Correcting its registration
// must not strand links or leave a reservation behind on either storage.
func TestLocalRankReassignmentPaths(t *testing.T) {
	for _, audited := range []bool{false, true} {
		t.Run(fmt.Sprintf("audited=%t", audited), func(t *testing.T) {
			f, root, source := rankSourceFixture(t)
			st := f.st
			dep, err := createRankDeployment(st, "bound", rankTemplateSpec(root, *source))
			if err != nil {
				t.Fatal(err)
			}
			dest, err := st.CreateStorage(&Storage{Name: "actual", Type: proto.StorageLocal, Enabled: true, Path: "/models", AllNodes: true}, nil)
			if err != nil {
				t.Fatal(err)
			}
			f.report(t, f.n1, proto.StorageStatus{ID: f.local.ID, State: proto.StorageStateReady, Path: "/old"}, proto.StorageStatus{ID: dest.ID, State: proto.StorageStateReady, Path: dest.Path})
			ref := modelFileRef(source)
			ref.StorageID = dest.ID
			move := func() error {
				if audited {
					return st.RegisterModelPathAudited(t.Context(), testAudit(), root, ref, source.StorageID, source.Path, source.SizeBytes, ModelPathCompletion{})
				}
				return st.ReassignRegisteredModelFile(ref, source.StorageID, source.Path)
			}
			generation := st.Bus.Generation("modelfile")
			release, err := st.ReserveModelFileDeletion(ref)
			if err != nil {
				t.Fatal(err)
			}
			err = move()
			release()
			if !errors.Is(err, ErrCacheDeletionPending) {
				t.Fatalf("reserved destination: %v", err)
			}
			release, err = st.ReserveModelFileDeletion(modelFileRef(source))
			if err != nil {
				t.Fatalf("source reservation leaked: %v", err)
			}
			release()
			if err := move(); !errors.Is(err, ErrReferenced) {
				t.Fatalf("active deployment: %v", err)
			}
			requireLocalRankCount(t, st, root, 2)
			if err := st.DeleteDeployment(dep.ID); err != nil {
				t.Fatal(err)
			}
			if err := move(); err != nil {
				t.Fatal(err)
			}
			if row, err := st.ModelFileAt(ref); err != nil || row.ID != source.ID || row.Path != source.Path {
				t.Fatalf("moved row: %+v %v", row, err)
			}
			requireLocalRankCount(t, st, root, 0)
			if st.Bus.Generation("modelfile") != generation+1 {
				t.Fatal("expected one file change")
			}
		})
	}
}
