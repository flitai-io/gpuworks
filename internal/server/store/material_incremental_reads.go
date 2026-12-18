package store

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"gorm.io/gorm"
)

// materialReadPageSize bounds one keyset-paginated read of material rows so a
// large cluster reads in bounded chunks over indexed keyset cursors instead of
// scanning whole tables in one query (ADR 0148 decision 4).
const materialReadPageSize = 500

// MaterialTableWatermark records the highest primary key and stored update
// timestamp observed for one replicated table's material rows. Both fields are
// kept in memory only: MaxID catches newly inserted rows even when a writer's
// clock trails, and (MaxUpdatedAt, MaxUpdatedID) catches updates to existing
// rows without timestamp formatting drift across SQLite and dqlite drivers.
type MaterialTableWatermark struct {
	MaxID        uint
	MaxUpdatedAt string
	MaxUpdatedID uint
}

// zero reports whether no row has been observed for this table yet.
func (w MaterialTableWatermark) zero() bool {
	return w.MaxID == 0 && w.MaxUpdatedAt == "" && w.MaxUpdatedID == 0
}

func (w *MaterialTableWatermark) observe(id uint, updatedAt string) {
	if id > w.MaxID {
		w.MaxID = id
	}
	if updatedAt > w.MaxUpdatedAt || (updatedAt == w.MaxUpdatedAt && id > w.MaxUpdatedID) {
		w.MaxUpdatedAt = updatedAt
		w.MaxUpdatedID = id
	}
}

// MaterialBatchWatermark records the highest SQLite rowid observed for
// batch_files, whose primary key is a random string and which carries no
// updated_at column.
type MaterialBatchWatermark struct {
	MaxRowID int64
}

// CatalogPackageSource identifies one of the four replicated tables that hold
// catalog package references.
type CatalogPackageSource int

const (
	CatalogSourceInferenceModel CatalogPackageSource = iota
	CatalogSourceInferenceSpec
	CatalogSourceDeployment
	CatalogSourceInstance
	CatalogSourceCount
)

// Kind returns the stable human-facing table kind used in row faults.
func (s CatalogPackageSource) Kind() string {
	switch s {
	case CatalogSourceInferenceModel:
		return "inference model"
	case CatalogSourceInferenceSpec:
		return "inference spec"
	case CatalogSourceDeployment:
		return "deployment"
	case CatalogSourceInstance:
		return "instance"
	default:
		return ""
	}
}

type catalogPackageSourceSpec struct {
	kind         string
	table        string
	column       string
	crossTenants bool
}

var catalogPackageSourceSpecs = [CatalogSourceCount]catalogPackageSourceSpec{
	CatalogSourceInferenceModel: {kind: "inference model", table: "inference_models", column: "package_digest"},
	CatalogSourceInferenceSpec:  {kind: "inference spec", table: "inference_specs", column: "package_digest"},
	CatalogSourceDeployment:     {kind: "deployment", table: "deployments", column: "template_snapshot", crossTenants: true},
	CatalogSourceInstance:       {kind: "instance", table: "instances", column: "spec", crossTenants: true},
}

// MaterialTableCounts holds the live row counts of each material table's
// non-empty reference rows, read through the tables' partial indexes without
// scanning table pages. Comparing live counts against the incremental cache
// detects deletions, cleared references, and un-timestamped backfills per
// table so only the affected table is refreshed.
type MaterialTableCounts struct {
	Images              int64
	CatalogPackages     [CatalogSourceCount]int64
	Details             int64
	Logos               int64
	Tokenizers          int64
	BatchFiles          int64
	BatchResultSegments int64
}

// MaterialImageRow is one image row read for material derivation.
type MaterialImageRow struct {
	ID                uint
	OfflineBlobPath   string
	OfflineBlobSHA256 string
	OfflineBlobBytes  int64
	UpdatedText       string
}

// MaterialCatalogPackageRow is one parsed catalog package reference row.
type MaterialCatalogPackageRow struct {
	ID          uint
	Kind        string
	Digests     []string
	Unreadable  bool
	UpdatedText string
}

// MaterialBenchmarkPointRow is one benchmark detail row read for material
// derivation.
type MaterialBenchmarkPointRow struct {
	ID          uint
	RunID       uint
	Seq         int
	DetailPath  string
	UpdatedText string
}

// MaterialModelLogoRow is one model logo row read for material derivation.
type MaterialModelLogoRow struct {
	ID          uint
	LogoPath    string
	UpdatedText string
}

// MaterialBenchmarkRunRow is one benchmark tokenizer row read for material
// derivation.
type MaterialBenchmarkRunRow struct {
	ID           uint
	LoadOrigin   string
	TokenizerRef string
	UpdatedText  string
}

// MaterialBatchFileRow is one batch file digest row read for material
// derivation.
type MaterialBatchFileRow struct {
	RowID  int64
	ID     string
	SHA256 string
	Bytes  int64
}

// MaterialBatchResultSegmentRow is one replicated partial-result segment row
// read for material derivation (ADR 0120 decision 1.4).
type MaterialBatchResultSegmentRow struct {
	RowID   int64
	BatchID string
	Seq     int
	SHA256  string
	Bytes   int64
}

// MaterialTableCounts counts the non-empty material reference rows in each
// replicated table using the partial material indexes.
func (s *Store) MaterialTableCounts(ctx context.Context) (MaterialTableCounts, error) {
	var counts MaterialTableCounts
	count := func(table, column string, crossTenant bool) (int64, error) {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		db := s.reader().WithContext(ctx)
		if crossTenant {
			db = acrossTenants(db).db
		}
		var n int64
		q := "SELECT COUNT(*) FROM " + table + " WHERE " + column + " <> ''"
		if err := db.Raw(q).Scan(&n).Error; err != nil {
			return 0, err
		}
		return n, nil
	}
	var err error
	if counts.Images, err = count("image_versions", "offline_blob_path", false); err != nil {
		return MaterialTableCounts{}, err
	}
	for src, spec := range catalogPackageSourceSpecs {
		if counts.CatalogPackages[src], err = count(spec.table, spec.column, spec.crossTenants); err != nil {
			return MaterialTableCounts{}, err
		}
	}
	if counts.Details, err = count("benchmark_points", "detail_path", true); err != nil {
		return MaterialTableCounts{}, err
	}
	if counts.Logos, err = count("models", "logo_path", false); err != nil {
		return MaterialTableCounts{}, err
	}
	if counts.Tokenizers, err = count("benchmark_runs", "tokenizer_ref", true); err != nil {
		return MaterialTableCounts{}, err
	}
	if counts.BatchFiles, err = count("batch_files", "sha256", true); err != nil {
		return MaterialTableCounts{}, err
	}
	if err := ctx.Err(); err != nil {
		return MaterialTableCounts{}, err
	}
	if err := acrossTenants(s.reader().WithContext(ctx)).db.Raw("SELECT COUNT(*) FROM batch_result_segments").Scan(&counts.BatchResultSegments).Error; err != nil {
		return MaterialTableCounts{}, err
	}
	return counts, nil
}

// pageMaterialByIDAndUpdated reads either all non-empty rows of table (when
// wm.zero() is true) or only rows inserted (id > wm.MaxID) or updated
// ((updated_at, id) > (wm.MaxUpdatedAt, wm.MaxUpdatedID)) since wm, using
// indexed keyset pagination of materialReadPageSize rows per query.
func pageMaterialByIDAndUpdated[T any](
	ctx context.Context,
	db *gorm.DB,
	selectCols, table, filterCol string,
	wm MaterialTableWatermark,
	keyOf func(T) (uint, string),
) ([]T, MaterialTableWatermark, error) {
	nextWM := wm
	if wm.zero() {
		var out []T
		var afterID uint
		q := "SELECT " + selectCols + ", COALESCE(CAST(updated_at AS TEXT), '') AS updated_text FROM " + table +
			" WHERE " + filterCol + " <> '' AND id > ? ORDER BY id LIMIT ?"
		for {
			if err := ctx.Err(); err != nil {
				return nil, MaterialTableWatermark{}, err
			}
			var page []T
			if err := db.Raw(q, afterID, materialReadPageSize).Scan(&page).Error; err != nil {
				return nil, MaterialTableWatermark{}, err
			}
			for _, row := range page {
				id, updated := keyOf(row)
				nextWM.observe(id, updated)
				afterID = id
			}
			out = append(out, page...)
			if len(page) < materialReadPageSize {
				break
			}
		}
		return out, nextWM, nil
	}

	// Incremental read: merge newly inserted rows (id > wm.MaxID) and rows
	// updated since (wm.MaxUpdatedAt, wm.MaxUpdatedID), deduplicating by id.
	byID := map[uint]T{}
	var order []uint
	record := func(row T) (uint, string) {
		id, updated := keyOf(row)
		nextWM.observe(id, updated)
		if _, exists := byID[id]; !exists {
			order = append(order, id)
		}
		byID[id] = row
		return id, updated
	}

	// 1. Newly inserted rows by primary key (catches inserts even with skewed clocks).
	afterID := wm.MaxID
	qByID := "SELECT " + selectCols + ", COALESCE(CAST(updated_at AS TEXT), '') AS updated_text FROM " + table +
		" WHERE " + filterCol + " <> '' AND id > ? ORDER BY id LIMIT ?"
	for {
		if err := ctx.Err(); err != nil {
			return nil, MaterialTableWatermark{}, err
		}
		var page []T
		if err := db.Raw(qByID, afterID, materialReadPageSize).Scan(&page).Error; err != nil {
			return nil, MaterialTableWatermark{}, err
		}
		for _, row := range page {
			id, _ := record(row)
			afterID = id
		}
		if len(page) < materialReadPageSize {
			break
		}
	}

	// 2. Updated rows by (updated_at, id) keyset cursor.
	afterUpdated, afterUpdatedID := wm.MaxUpdatedAt, wm.MaxUpdatedID
	qByUpdated := "SELECT " + selectCols + ", COALESCE(CAST(updated_at AS TEXT), '') AS updated_text FROM " + table +
		" WHERE " + filterCol + " <> '' AND (updated_at, id) > (?, ?) ORDER BY updated_at, id LIMIT ?"
	for {
		if err := ctx.Err(); err != nil {
			return nil, MaterialTableWatermark{}, err
		}
		var page []T
		if err := db.Raw(qByUpdated, afterUpdated, afterUpdatedID, materialReadPageSize).Scan(&page).Error; err != nil {
			return nil, MaterialTableWatermark{}, err
		}
		for _, row := range page {
			id, updated := record(row)
			afterUpdated, afterUpdatedID = updated, id
		}
		if len(page) < materialReadPageSize {
			break
		}
	}

	out := make([]T, 0, len(order))
	for _, id := range order {
		out = append(out, byID[id])
	}
	return out, nextWM, nil
}

// OfflineImageBlobRowsSince returns offline-blob image rows added or updated
// since wm, or all of them when wm is zero, using indexed keyset pagination.
func (s *Store) OfflineImageBlobRowsSince(ctx context.Context, wm MaterialTableWatermark) ([]MaterialImageRow, MaterialTableWatermark, error) {
	return pageMaterialByIDAndUpdated(
		ctx, s.reader().WithContext(ctx),
		"id, offline_blob_path, offline_blob_sha256, offline_blob_bytes",
		"image_versions", "offline_blob_path", wm,
		func(r MaterialImageRow) (uint, string) { return r.ID, r.UpdatedText },
	)
}

// CatalogPackageRowsSince returns parsed catalog package reference rows for
// source added or updated since wm, or all of them when wm is zero, using
// indexed keyset pagination.
func (s *Store) CatalogPackageRowsSince(ctx context.Context, source CatalogPackageSource, wm MaterialTableWatermark) ([]MaterialCatalogPackageRow, MaterialTableWatermark, error) {
	if source < 0 || source >= CatalogSourceCount {
		return nil, MaterialTableWatermark{}, fmt.Errorf("unknown catalog package source %d", source)
	}
	spec := catalogPackageSourceSpecs[source]
	db := s.reader().WithContext(ctx)
	if spec.crossTenants {
		db = acrossTenants(db).db
	}
	type rawRow struct {
		ID          uint
		Value       string
		UpdatedText string
	}
	rawRows, nextWM, err := pageMaterialByIDAndUpdated(
		ctx, db,
		"id, "+spec.column+" AS value",
		spec.table, spec.column, wm,
		func(r rawRow) (uint, string) { return r.ID, r.UpdatedText },
	)
	if err != nil {
		return nil, MaterialTableWatermark{}, fmt.Errorf("read %s package reference inventory: %w", spec.kind, err)
	}
	out := make([]MaterialCatalogPackageRow, 0, len(rawRows))
	for _, r := range rawRows {
		own := map[string]struct{}{}
		if err := addCompleteCatalogPackageReference(own, spec.kind, r.ID, r.Value); err != nil {
			out = append(out, MaterialCatalogPackageRow{ID: r.ID, Kind: spec.kind, Unreadable: true, UpdatedText: r.UpdatedText})
			continue
		}
		digests := slices.Sorted(maps.Keys(own))
		out = append(out, MaterialCatalogPackageRow{ID: r.ID, Kind: spec.kind, Digests: digests, UpdatedText: r.UpdatedText})
	}
	return out, nextWM, nil
}

// BenchmarkDetailRowsSince returns benchmark detail rows of every tenant added
// or updated since wm, or all of them when wm is zero, using indexed keyset
// pagination.
func (s *Store) BenchmarkDetailRowsSince(ctx context.Context, wm MaterialTableWatermark) ([]MaterialBenchmarkPointRow, MaterialTableWatermark, error) {
	return pageMaterialByIDAndUpdated(
		ctx, acrossTenants(s.reader().WithContext(ctx)).db,
		"id, run_id, seq, detail_path",
		"benchmark_points", "detail_path", wm,
		func(r MaterialBenchmarkPointRow) (uint, string) { return r.ID, r.UpdatedText },
	)
}

// ModelLogoRowsSince returns model logo rows added or updated since wm, or all
// of them when wm is zero, using indexed keyset pagination.
func (s *Store) ModelLogoRowsSince(ctx context.Context, wm MaterialTableWatermark) ([]MaterialModelLogoRow, MaterialTableWatermark, error) {
	return pageMaterialByIDAndUpdated(
		ctx, s.reader().WithContext(ctx),
		"id, logo_path",
		"models", "logo_path", wm,
		func(r MaterialModelLogoRow) (uint, string) { return r.ID, r.UpdatedText },
	)
}

// BenchmarkTokenizerRowsSince returns benchmark tokenizer rows of every tenant
// added or updated since wm, or all of them when wm is zero, using indexed
// keyset pagination.
func (s *Store) BenchmarkTokenizerRowsSince(ctx context.Context, wm MaterialTableWatermark) ([]MaterialBenchmarkRunRow, MaterialTableWatermark, error) {
	return pageMaterialByIDAndUpdated(
		ctx, acrossTenants(s.reader().WithContext(ctx)).db,
		"id, load_origin, tokenizer_ref",
		"benchmark_runs", "tokenizer_ref", wm,
		func(r MaterialBenchmarkRunRow) (uint, string) { return r.ID, r.UpdatedText },
	)
}

// BatchFileRowsSince returns batch file digest rows of every tenant inserted
// after wm.MaxRowID, or all of them (keyset-paginated by id) when wm.MaxRowID
// is zero.
func (s *Store) BatchFileRowsSince(ctx context.Context, wm MaterialBatchWatermark) ([]MaterialBatchFileRow, MaterialBatchWatermark, error) {
	db := acrossTenants(s.reader().WithContext(ctx)).db
	nextWM := wm
	var out []MaterialBatchFileRow
	if wm.MaxRowID == 0 {
		hasCursor := false
		var afterID string
		for {
			if err := ctx.Err(); err != nil {
				return nil, MaterialBatchWatermark{}, err
			}
			var page []MaterialBatchFileRow
			var err error
			if !hasCursor {
				err = db.Raw("SELECT rowid AS row_id, id, sha256, bytes FROM batch_files WHERE sha256 <> '' ORDER BY id LIMIT ?", materialReadPageSize).Scan(&page).Error
			} else {
				err = db.Raw("SELECT rowid AS row_id, id, sha256, bytes FROM batch_files WHERE sha256 <> '' AND id > ? ORDER BY id LIMIT ?", afterID, materialReadPageSize).Scan(&page).Error
			}
			if err != nil {
				return nil, MaterialBatchWatermark{}, err
			}
			for _, row := range page {
				if row.RowID > nextWM.MaxRowID {
					nextWM.MaxRowID = row.RowID
				}
				afterID = row.ID
				hasCursor = true
			}
			out = append(out, page...)
			if len(page) < materialReadPageSize {
				break
			}
		}
		return out, nextWM, nil
	}

	afterRowID := wm.MaxRowID
	for {
		if err := ctx.Err(); err != nil {
			return nil, MaterialBatchWatermark{}, err
		}
		var page []MaterialBatchFileRow
		if err := db.Raw("SELECT rowid AS row_id, id, sha256, bytes FROM batch_files WHERE rowid > ? AND sha256 <> '' ORDER BY rowid LIMIT ?", afterRowID, materialReadPageSize).Scan(&page).Error; err != nil {
			return nil, MaterialBatchWatermark{}, err
		}
		for _, row := range page {
			if row.RowID > nextWM.MaxRowID {
				nextWM.MaxRowID = row.RowID
			}
			afterRowID = row.RowID
		}
		out = append(out, page...)
		if len(page) < materialReadPageSize {
			break
		}
	}
	return out, nextWM, nil
}

// BatchResultSegmentRowsSince returns replicated partial-result segments of
// running batches across every tenant inserted after wm.MaxRowID, or all of
// them keyset-paginated by composite primary key (batch_id, seq) when
// wm.MaxRowID is zero (ADR 0120 decision 1.4, ADR 0148 decision 4).
func (s *Store) BatchResultSegmentRowsSince(ctx context.Context, wm MaterialBatchWatermark) ([]MaterialBatchResultSegmentRow, MaterialBatchWatermark, error) {
	db := acrossTenants(s.reader().WithContext(ctx)).db
	nextWM := wm
	var out []MaterialBatchResultSegmentRow
	if wm.MaxRowID == 0 {
		hasCursor := false
		var afterBatch string
		var afterSeq int
		for {
			if err := ctx.Err(); err != nil {
				return nil, MaterialBatchWatermark{}, err
			}
			var page []MaterialBatchResultSegmentRow
			var err error
			if !hasCursor {
				err = db.Raw("SELECT rowid AS row_id, batch_id, seq, sha256, bytes FROM batch_result_segments ORDER BY batch_id, seq LIMIT ?", materialReadPageSize).Scan(&page).Error
			} else {
				err = db.Raw("SELECT rowid AS row_id, batch_id, seq, sha256, bytes FROM batch_result_segments WHERE (batch_id, seq) > (?, ?) ORDER BY batch_id, seq LIMIT ?", afterBatch, afterSeq, materialReadPageSize).Scan(&page).Error
			}
			if err != nil {
				return nil, MaterialBatchWatermark{}, err
			}
			for _, row := range page {
				if row.RowID > nextWM.MaxRowID {
					nextWM.MaxRowID = row.RowID
				}
				afterBatch, afterSeq = row.BatchID, row.Seq
				hasCursor = true
			}
			out = append(out, page...)
			if len(page) < materialReadPageSize {
				break
			}
		}
		return out, nextWM, nil
	}

	afterRowID := wm.MaxRowID
	for {
		if err := ctx.Err(); err != nil {
			return nil, MaterialBatchWatermark{}, err
		}
		var page []MaterialBatchResultSegmentRow
		if err := db.Raw("SELECT rowid AS row_id, batch_id, seq, sha256, bytes FROM batch_result_segments WHERE rowid > ? ORDER BY rowid LIMIT ?", afterRowID, materialReadPageSize).Scan(&page).Error; err != nil {
			return nil, MaterialBatchWatermark{}, err
		}
		for _, row := range page {
			if row.RowID > nextWM.MaxRowID {
				nextWM.MaxRowID = row.RowID
			}
			afterRowID = row.RowID
		}
		out = append(out, page...)
		if len(page) < materialReadPageSize {
			break
		}
	}
	return out, nextWM, nil
}
