package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/testenv/memdb"
)

func explainMaterialPlan(t *testing.T, db *gorm.DB, sql string, vars ...any) string {
	t.Helper()
	var plan []struct {
		ID, Parent, Notused int
		Detail              string
	}
	if err := db.Raw("EXPLAIN QUERY PLAN "+sql, vars...).Scan(&plan).Error; err != nil {
		t.Fatalf("EXPLAIN QUERY PLAN %s: %v", sql, err)
	}
	var details []string
	for _, step := range plan {
		details = append(details, step.Detail)
	}
	return strings.Join(details, "; ")
}

// Migration 327 creates all partial material indexes idempotently (including
// upgrading a schema-326 database), rolls back cleanly on failure, leaves
// missing tables alone, and does not hijack queries that do not state the
// non-empty material predicate.
func TestMaterialWantedIndexesMigration(t *testing.T) {
	m := migrationByName(t, "material_wanted_indexes")
	if m.Version != 327 || LatestMigration() < m.Version {
		t.Fatalf("material_wanted_indexes is migration %d, want 327 at or before head (%d)", m.Version, LatestMigration())
	}

	open := func(suffix string) *gorm.DB {
		db, err := gorm.Open(sqlite.Open(memdb.DSN(t, "material-idx-"+suffix)), &gorm.Config{})
		if err != nil {
			t.Fatal(err)
		}
		if err := db.AutoMigrate(
			&SchemaMigration{},
			&Image{}, &InferenceModel{}, &InferenceSpecRow{},
			&Deployment{}, &Instance{}, &BenchmarkPoint{},
			&Model{}, &BenchmarkRun{}, &BatchFile{},
		); err != nil {
			t.Fatal(err)
		}
		return db
	}
	hasIndex := func(db *gorm.DB, spec materialIndexSpec) bool {
		t.Helper()
		var n int64
		if err := db.Raw("SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name = ? AND tbl_name = ?", spec.name, spec.table).Scan(&n).Error; err != nil {
			t.Fatal(err)
		}
		return n == 1
	}

	db := open("main")
	if err := migrateDB(db, []migration{m}); err != nil {
		t.Fatal(err)
	}
	for _, spec := range materialWantedIndexes {
		if !hasIndex(db, spec) {
			t.Fatalf("index %s on %s was not created", spec.name, spec.table)
		}
	}
	// Re-running with or without marker is idempotent.
	if err := migrateDB(db, []migration{m}); err != nil {
		t.Fatalf("second run: %v", err)
	}
	if err := db.Exec("DELETE FROM schema_migrations WHERE version = ?", m.Version).Error; err != nil {
		t.Fatal(err)
	}
	if err := migrateDB(db, []migration{m}); err != nil {
		t.Fatalf("rerun without marker: %v", err)
	}

	// Failure after creating indexes rolls back both indexes and marker.
	rollback := open("rollback")
	wantErr := errors.New("injected failure after material indexes")
	failing := migration{Version: m.Version, Name: m.Name, Apply: func(tx *gorm.DB) error {
		if err := m.Apply(tx); err != nil {
			return err
		}
		return wantErr
	}}
	if err := applyMigration(rollback, failing); !errors.Is(err, wantErr) {
		t.Fatalf("applyMigration err = %v, want %v", err, wantErr)
	}
	for _, spec := range materialWantedIndexes {
		if hasIndex(rollback, spec) {
			t.Fatalf("index %s survived failed migration", spec.name)
		}
	}

	// Upgrade from a real schema-326 database applies migration 327 cleanly.
	_, upDB := databaseThrough(t, 326)
	if err := migrateDB(upDB, []migration{m}); err != nil {
		t.Fatalf("upgrade 326 -> 327: %v", err)
	}
	for _, spec := range materialWantedIndexes {
		if !hasIndex(upDB, spec) {
			t.Fatalf("upgrade 326 -> 327: index %s on %s missing", spec.name, spec.table)
		}
	}

	// Bare database without those tables succeeds without creating them.
	bare, err := gorm.Open(sqlite.Open(memdb.DSN(t, "material-idx-bare")), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := migrateDB(bare, []migration{m}); err != nil {
		t.Fatalf("bare db migration: %v", err)
	}
	if bare.Migrator().HasTable("batch_files") {
		t.Fatal("bare db unexpectedly created batch_files")
	}
}

// Every query executed by material wanted-set derivation (counts, keyset full
// pages, incremental new-row pages, and incremental updated_at pages) uses an
// index with no full-table scan and no temporary B-tree sort (ADR 0148
// decision 4).
func TestMaterialIncrementalReadQueryPlans(t *testing.T) {
	st := newTestStore(t)
	db := uncheckedDB(st.db)

	type tableCase struct {
		table     string
		col       string
		idIdx     string
		updIdx    string
		hasUpdate bool
	}
	tables := []tableCase{
		{"image_versions", "offline_blob_path", "idx_image_versions_material_id", "idx_image_versions_material_updated", true},
		{"inference_models", "package_digest", "idx_inference_models_material_id", "idx_inference_models_material_updated", true},
		{"inference_specs", "package_digest", "idx_inference_specs_material_id", "idx_inference_specs_material_updated", true},
		{"deployments", "template_snapshot", "idx_deployments_material_id", "idx_deployments_material_updated", true},
		{"instances", "spec", "idx_instances_material_id", "idx_instances_material_updated", true},
		{"benchmark_points", "detail_path", "idx_benchmark_points_material_id", "idx_benchmark_points_material_updated", true},
		{"models", "logo_path", "idx_models_material_id", "idx_models_material_updated", true},
		{"benchmark_runs", "tokenizer_ref", "idx_benchmark_runs_material_id", "idx_benchmark_runs_material_updated", true},
		{"batch_files", "sha256", "idx_batch_files_material_id", "", false},
	}

	for _, tc := range tables {
		// 1. Count query uses an index (never a bare table scan or temp B-tree).
		countPlan := explainMaterialPlan(t, db, "SELECT COUNT(*) FROM "+tc.table+" WHERE "+tc.col+" <> ''")
		if (!strings.Contains(countPlan, "USING INDEX ") && !strings.Contains(countPlan, "USING COVERING INDEX ")) || strings.Contains(countPlan, "TEMP B-TREE") {
			t.Errorf("%s count plan = %q, want indexed scan without TEMP B-TREE", tc.table, countPlan)
		}

		// 2. Full / new-row keyset pagination uses the partial id index without temp B-tree.
		var idCursor any = uint(0)
		if !tc.hasUpdate {
			idCursor = "file-0000"
		}
		idPlan := explainMaterialPlan(t, db, "SELECT id FROM "+tc.table+" WHERE "+tc.col+" <> '' AND id > ? ORDER BY id LIMIT ?", idCursor, materialReadPageSize)
		if !strings.Contains(idPlan, tc.idIdx) || strings.Contains(idPlan, "TEMP B-TREE") {
			t.Errorf("%s id-keyset plan = %q, want %s without TEMP B-TREE", tc.table, idPlan, tc.idIdx)
		}

		// 3. Incremental updated_at keyset query uses the partial updated_at index without temp B-tree.
		if tc.hasUpdate {
			updPlan := explainMaterialPlan(t, db,
				"SELECT id, COALESCE(CAST(updated_at AS TEXT), '') AS updated_text FROM "+tc.table+
					" WHERE "+tc.col+" <> '' AND (updated_at, id) > (?, ?) ORDER BY updated_at, id LIMIT ?",
				"2026-12-18 12:00:00+00:00", uint(10), materialReadPageSize,
			)
			if !strings.Contains(updPlan, tc.updIdx) || strings.Contains(updPlan, "TEMP B-TREE") {
				t.Errorf("%s updated-keyset plan = %q, want %s without TEMP B-TREE", tc.table, updPlan, tc.updIdx)
			}
		} else {
			// batch_files incremental insert scan uses INTEGER PRIMARY KEY (rowid>?).
			rowidPlan := explainMaterialPlan(t, db,
				"SELECT rowid AS row_id, id, sha256, bytes FROM batch_files WHERE rowid > ? AND sha256 <> '' ORDER BY rowid LIMIT ?",
				int64(10), materialReadPageSize,
			)
			if !strings.Contains(rowidPlan, "INTEGER PRIMARY KEY") || strings.Contains(rowidPlan, "TEMP B-TREE") {
				t.Errorf("batch_files rowid-keyset plan = %q, want INTEGER PRIMARY KEY without TEMP B-TREE", rowidPlan)
			}
		}

		// 4. Queries without the partial predicate do NOT pick the partial indexes.
		plainPlan := explainMaterialPlan(t, db, "SELECT id FROM "+tc.table+" ORDER BY id LIMIT 10")
		if strings.Contains(plainPlan, tc.idIdx) || (tc.updIdx != "" && strings.Contains(plainPlan, tc.updIdx)) {
			t.Errorf("%s plain query hijacked by partial index: %q", tc.table, plainPlan)
		}
	}

	// batch_result_segments: composite PK (batch_id, seq) covers count and full
	// keyset pagination, and rowid covers incremental append scans.
	segCountPlan := explainMaterialPlan(t, db, "SELECT COUNT(*) FROM batch_result_segments")
	if !strings.Contains(segCountPlan, "COVERING INDEX") || strings.Contains(segCountPlan, "TEMP B-TREE") {
		t.Errorf("batch_result_segments count plan = %q, want COVERING INDEX without TEMP B-TREE", segCountPlan)
	}
	segPKPlan := explainMaterialPlan(t, db,
		"SELECT rowid AS row_id, batch_id, seq, sha256, bytes FROM batch_result_segments WHERE (batch_id, seq) > (?, ?) ORDER BY batch_id, seq LIMIT ?",
		"batch_0001", 1, materialReadPageSize,
	)
	if !strings.Contains(segPKPlan, "USING INDEX") || strings.Contains(segPKPlan, "TEMP B-TREE") {
		t.Errorf("batch_result_segments pk-keyset plan = %q, want USING INDEX without TEMP B-TREE", segPKPlan)
	}
	segRowidPlan := explainMaterialPlan(t, db,
		"SELECT rowid AS row_id, batch_id, seq, sha256, bytes FROM batch_result_segments WHERE rowid > ? ORDER BY rowid LIMIT ?",
		int64(10), materialReadPageSize,
	)
	if !strings.Contains(segRowidPlan, "INTEGER PRIMARY KEY") || strings.Contains(segRowidPlan, "TEMP B-TREE") {
		t.Errorf("batch_result_segments rowid-keyset plan = %q, want INTEGER PRIMARY KEY without TEMP B-TREE", segRowidPlan)
	}
}

// Keyset pagination spans multiple pages (> materialReadPageSize) cleanly across
// tenants, and incremental reads return 0 rows when idle, catch inserts even
// with backdated updated_at, catch updates to existing rows, and report live
// partial-index counts that detect deletions and legacy takeovers.
func TestMaterialIncrementalReadsPaginationAndWatermarks(t *testing.T) {
	st := newTestStore(t)
	ctx := t.Context()

	tenant2, err := st.CreateTenant(ctx, NewTenant{Slug: "t2-inc", Name: "Tenant 2"}, func() *TenantLimit { return nil })
	if err != nil {
		t.Fatal(err)
	}
	t2ID := tenant2.Tenant.ID

	const totalBatch = materialReadPageSize + 75
	digestA := strings.Repeat("a", 64)
	digestB := strings.Repeat("b", 64)
	batchRows := make([]BatchFile, 0, totalBatch)
	for i := range totalBatch {
		tid := DefaultTenantID
		if i%2 == 1 {
			tid = t2ID
		}
		batchRows = append(batchRows, BatchFile{
			ID:        fmt.Sprintf("file-%024d", i),
			TenantID:  tid,
			Purpose:   BatchFilePurposeInput,
			Filename:  "in.jsonl",
			Bytes:     int64(i + 1),
			SHA256:    digestA,
			CreatedAt: time.Now().UTC(),
		})
	}
	if err := uncheckedDB(st.db).CreateInBatches(&batchRows, 200).Error; err != nil {
		t.Fatal(err)
	}

	// Full paginated read sees every batch file across both tenants.
	gotBatch, batchWM, err := st.BatchFileRowsSince(ctx, MaterialBatchWatermark{})
	if err != nil {
		t.Fatal(err)
	}
	if len(gotBatch) != totalBatch || batchWM.MaxRowID == 0 {
		t.Fatalf("full batch read = %d rows (wm=%+v), want %d", len(gotBatch), batchWM, totalBatch)
	}

	// Idle incremental read returns 0 rows.
	idleBatch, batchWM2, err := st.BatchFileRowsSince(ctx, batchWM)
	if err != nil {
		t.Fatal(err)
	}
	if len(idleBatch) != 0 || batchWM2 != batchWM {
		t.Fatalf("idle incremental batch read = %d rows (wm=%+v), want 0", len(idleBatch), batchWM2)
	}

	// New batch file inserted after watermark is returned alone.
	extra := BatchFile{ID: "file-999999999999999999999999", TenantID: t2ID, Purpose: BatchFilePurposeInput, Filename: "new.jsonl", Bytes: 42, SHA256: digestB}
	if err := st.InTenant(t2ID).CreateBatchFile(&extra); err != nil {
		t.Fatal(err)
	}
	deltaBatch, batchWM3, err := st.BatchFileRowsSince(ctx, batchWM2)
	if err != nil {
		t.Fatal(err)
	}
	if len(deltaBatch) != 1 || deltaBatch[0].ID != extra.ID || batchWM3.MaxRowID <= batchWM2.MaxRowID {
		t.Fatalf("delta batch read = %+v (wm=%+v), want only %s", deltaBatch, batchWM3, extra.ID)
	}

	// Images: test full read, idle incremental (0 rows), update to existing row,
	// and insert with backdated updated_at (skewed writer clock).
	img1 := Image{ImageRef: "inc:1", OfflineBlobPath: "one.tar", OfflineBlobSHA256: digestA, OfflineBlobBytes: 10}
	if err := st.db.Create(&img1).Error; err != nil {
		t.Fatal(err)
	}
	imgs, imgWM, err := st.OfflineImageBlobRowsSince(ctx, MaterialTableWatermark{})
	if err != nil || len(imgs) != 1 {
		t.Fatalf("full images = %+v err=%v", imgs, err)
	}
	idleImgs, _, err := st.OfflineImageBlobRowsSince(ctx, imgWM)
	if err != nil || len(idleImgs) != 0 {
		t.Fatalf("idle incremental images = %+v err=%v, want 0", idleImgs, err)
	}

	// Update existing row with a newer timestamp.
	later := time.Now().UTC().Add(time.Second)
	if err := st.db.Model(&Image{}).Where("id = ?", img1.ID).Updates(map[string]any{
		"offline_blob_path": "one-updated.tar", "offline_blob_sha256": digestB, "updated_at": later,
	}).Error; err != nil {
		t.Fatal(err)
	}
	// Insert a second row with a backdated updated_at (simulating a lagging peer clock).
	img2 := Image{
		ImageRef: "inc:2", OfflineBlobPath: "two.tar", OfflineBlobSHA256: digestB, OfflineBlobBytes: 20,
		UpdatedAt: time.Now().UTC().Add(-time.Hour),
	}
	if err := st.db.Create(&img2).Error; err != nil {
		t.Fatal(err)
	}
	deltaImgs, imgWM2, err := st.OfflineImageBlobRowsSince(ctx, imgWM)
	if err != nil {
		t.Fatal(err)
	}
	if len(deltaImgs) != 2 {
		t.Fatalf("delta images = %+v, want both updated img1 and backdated new img2", deltaImgs)
	}
	if imgWM2.MaxID != img2.ID {
		t.Fatalf("imgWM2.MaxID = %d, want %d", imgWM2.MaxID, img2.ID)
	}

	// Counts reflect live non-empty rows and drop immediately on delete.
	counts, err := st.MaterialTableCounts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if counts.Images != 2 || counts.BatchFiles != totalBatch+1 {
		t.Fatalf("counts = %+v, want Images=2 BatchFiles=%d", counts, totalBatch+1)
	}
	if err := st.db.Delete(&Image{}, img1.ID).Error; err != nil {
		t.Fatal(err)
	}
	countsAfterDelete, err := st.MaterialTableCounts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if countsAfterDelete.Images != 1 {
		t.Fatalf("counts after delete = %+v, want Images=1", countsAfterDelete)
	}

	// batch_result_segments: multi-page PK pagination, idle incremental (0),
	// new segment append, and deletion count detection.
	const totalSegs = materialReadPageSize + 25
	segBatch := &Batch{
		ID: "batch_000000000000000000000099", Endpoint: "/v1/chat/completions",
		InputFileID: "file-000000000000000000000000", CompletionWindow: "24h",
		Status: BatchInProgress, Total: totalSegs + 1,
		CreatedAt: time.Now().UTC(), ExpiresAt: time.Now().UTC().Add(24 * time.Hour),
	}
	if err := st.InTenant(t2ID).CreateBatch(segBatch, nil); err != nil {
		t.Fatal(err)
	}
	segRows := make([]BatchResultSegment, 0, totalSegs)
	for i := range totalSegs {
		segRows = append(segRows, BatchResultSegment{BatchID: segBatch.ID, Seq: i, SHA256: digestA, Bytes: int64(i + 1)})
	}
	if err := uncheckedDB(st.db).CreateInBatches(&segRows, 200).Error; err != nil {
		t.Fatal(err)
	}
	gotSegs, segWM, err := st.BatchResultSegmentRowsSince(ctx, MaterialBatchWatermark{})
	if err != nil || len(gotSegs) != totalSegs || segWM.MaxRowID == 0 {
		t.Fatalf("full segments = %d (wm=%+v) err=%v, want %d", len(gotSegs), segWM, err, totalSegs)
	}
	idleSegs, segWM2, err := st.BatchResultSegmentRowsSince(ctx, segWM)
	if err != nil || len(idleSegs) != 0 || segWM2 != segWM {
		t.Fatalf("idle incremental segments = %d (wm=%+v) err=%v, want 0", len(idleSegs), segWM2, err)
	}
	if err := st.AppendBatchResultSegment(ctx, segBatch.ID, BatchResultSegment{SHA256: digestB, Bytes: 999}, totalSegs); err != nil {
		t.Fatal(err)
	}
	deltaSegs, segWM3, err := st.BatchResultSegmentRowsSince(ctx, segWM2)
	if err != nil || len(deltaSegs) != 1 || deltaSegs[0].Seq != totalSegs || segWM3.MaxRowID <= segWM2.MaxRowID {
		t.Fatalf("delta segments = %+v (wm=%+v) err=%v, want seq %d", deltaSegs, segWM3, err, totalSegs)
	}
	segCounts, err := st.MaterialTableCounts(ctx)
	if err != nil || segCounts.BatchResultSegments != totalSegs+1 {
		t.Fatalf("segment counts = %+v err=%v, want %d", segCounts, err, totalSegs+1)
	}
	if err := uncheckedDB(st.db).Where("batch_id = ?", segBatch.ID).Delete(&BatchResultSegment{}).Error; err != nil {
		t.Fatal(err)
	}
	segCountsAfter, err := st.MaterialTableCounts(ctx)
	if err != nil || segCountsAfter.BatchResultSegments != 0 {
		t.Fatalf("segment counts after delete = %+v err=%v, want 0", segCountsAfter, err)
	}

	// Canceled context fails cleanly.
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := st.MaterialTableCounts(canceled); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled counts err = %v, want context.Canceled", err)
	}
	if _, _, err := st.BatchFileRowsSince(canceled, MaterialBatchWatermark{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled batch read err = %v, want context.Canceled", err)
	}
}
