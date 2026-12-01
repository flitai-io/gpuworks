package store

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	sqlite "github.com/glebarez/go-sqlite"
	"gorm.io/gorm"
	sqlite3 "modernc.org/sqlite/lib"

	"gpuworks.ai/gpuworks/internal/proto"
)

// EnsureModelAcquisition creates the initial automatic acquisition only when
// absent. A concurrent API request may already own a transfer by the time a
// deployment's earlier source snapshot reaches this transaction.
func (s *Store) EnsureModelAcquisition(ref FileRef, path string, deploymentID uint) (*ModelFile, error) {
	ref = s.resolveRef(ref)
	var row ModelFile
	created := false
	err := s.db.Transaction(func(tx *gorm.DB) error {
		err := refQuery(tx, ref).First(&row).Error
		if err == nil {
			if row.State == proto.MFDeleting {
				return ErrCacheDeletionPending
			}
			return nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		path, err = localModelTransferPath(tx, ref, path)
		if err != nil {
			return err
		}
		if err := checkNodeRowAllowed(tx, ref); err != nil {
			return err
		}
		if err := checkModelWritePath(tx, ref, path); err != nil {
			return err
		}
		row = ModelFile{ModelID: ref.ModelID, StorageID: ref.StorageID, NodeID: ref.NodeID,
			Path: path, State: proto.MFPending, Acquisition: proto.ModelAcquireAuto, DownloadDeploymentID: deploymentID}
		if err := tx.Create(&row).Error; err != nil {
			return modelFilePathWriteError(tx, ref, path, err)
		}
		created = true
		return nil
	})
	if err != nil {
		return nil, err
	}
	if created {
		s.publishModelFile(row.ID, "created")
	}
	return &row, nil
}

// localModelTransferPath keeps automatically written copies of different
// model identities apart without moving existing default directories. Agent
// reports turn relative paths into absolute ones, so compare their relative
// suffix too; another storage or node remains a different location.
func localModelTransferPath(db *gorm.DB, ref FileRef, requested string) (string, error) {
	if ref.NodeID == 0 || requested == "" {
		return requested, nil
	}
	var rows []ModelFile
	if err := db.Select("model_id", "path").Where("storage_id = ? AND node_id = ?", ref.StorageID, ref.NodeID).Find(&rows).Error; err != nil {
		return "", err
	}
	suffix := fmt.Sprintf("-model-%d", ref.ModelID)
	fallback := requested
	if !strings.HasSuffix(requested, suffix) {
		fallback += suffix
	}
	chosen := requested
	for _, row := range rows {
		if row.ModelID == ref.ModelID && sameLocalModelPath(row.Path, fallback) {
			chosen = fallback // Keep the allocated directory even after its old neighbour is deleted.
		}
	}
	owner := func(target string) *ModelFile {
		for i := range rows {
			if rows[i].ModelID != ref.ModelID && sameLocalModelPath(rows[i].Path, target) {
				return &rows[i]
			}
		}
		return nil
	}
	if chosen == requested && owner(requested) == nil {
		return requested, nil
	}
	if occupied := owner(fallback); occupied != nil {
		return "", &ModelFilePathOccupiedError{StorageID: ref.StorageID, Path: fallback, ModelID: occupied.ModelID,
			ConflictingStorageID: ref.StorageID, ConflictingPath: occupied.Path}
	}
	return fallback, nil
}

func sameLocalModelPath(a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	if a == b {
		return true
	}
	if filepath.IsAbs(a) && !filepath.IsAbs(b) {
		return strings.HasSuffix(a, string(filepath.Separator)+b)
	}
	if filepath.IsAbs(b) && !filepath.IsAbs(a) {
		return strings.HasSuffix(b, string(filepath.Separator)+a)
	}
	return false
}

type ModelFilePathOccupiedError struct {
	StorageID uint
	Path      string
	ModelID   uint

	ConflictingStorageID uint
	ConflictingPath      string
}

func (e *ModelFilePathOccupiedError) Error() string {
	return fmt.Sprintf("storage %d path %q is occupied by model %d", e.StorageID, e.Path, e.ModelID)
}

type ModelDirectoryReservedError struct{ Path string }

func (e *ModelDirectoryReservedError) Error() string {
	return fmt.Sprintf("directory %q is reserved for GPUWorks", e.Path)
}

// CheckModelDirectory checks ownership before an import creates its model.
// The file write repeats the check in its transaction. Recognition does not
// participate: adopting a directory also makes it a deletion target.
func (s *Store) CheckModelDirectory(ref FileRef, path string) error {
	return checkModelDirectory(s.db, s.resolveRef(ref), path)
}

func checkModelDirectory(db *gorm.DB, ref FileRef, requested string) error {
	if requested == "" {
		return nil // A pending row can have no directory yet.
	}
	for _, part := range strings.Split(filepath.ToSlash(filepath.Clean(requested)), "/") {
		if part == proto.StorageMetaDir {
			return &ModelDirectoryReservedError{Path: requested}
		}
	}
	q := db.Select("model_id", "storage_id", "node_id", "path").Where("node_id = ?", ref.NodeID)
	if ref.NodeID == 0 {
		q = q.Where("storage_id = ?", ref.StorageID)
	}
	var rows []ModelFile
	if err := q.Where("model_id <> ? OR storage_id <> ?", ref.ModelID, ref.StorageID).Order("id").Find(&rows).Error; err != nil {
		return err
	}
	// Absolute local paths share the node's filesystem even when registered
	// under different storage IDs. Older/pending rows may still be relative.
	roots := map[uint]string{}
	clean := func(storageID uint, path string) (string, error) {
		if ref.NodeID == 0 || filepath.IsAbs(path) {
			return filepath.Clean(path), nil
		}
		root, ok := roots[storageID]
		if !ok {
			var err error
			root, err = modelDirectoryRoot(db, storageID, ref.NodeID)
			if err != nil {
				return "", err
			}
			roots[storageID] = root
		}
		return filepath.Join(root, path), nil
	}
	target, err := clean(ref.StorageID, requested)
	if err != nil {
		return err
	}
	for _, row := range rows {
		if row.Path == "" {
			continue
		}
		other, err := clean(row.StorageID, row.Path)
		if err != nil {
			return err
		}
		if StoragePathWithin(other, target) || StoragePathWithin(target, other) {
			return &ModelFilePathOccupiedError{StorageID: ref.StorageID, Path: requested, ModelID: row.ModelID,
				ConflictingStorageID: row.StorageID, ConflictingPath: other}
		}
	}
	return nil
}

// modelDirectoryRoot resolves a node-local relative row using its reported
// root, falling back to the configured node override and storage default.
func modelDirectoryRoot(db *gorm.DB, storageID, nodeID uint) (string, error) {
	var storage Storage
	if err := db.First(&storage, storageID).Error; err != nil {
		return "", err
	}
	var target StorageNode
	if err := db.Where("storage_id = ? AND node_id = ?", storageID, nodeID).Find(&target).Error; err != nil {
		return "", err
	}
	var state StorageNodeState
	if err := db.Where("storage_id = ? AND node_id = ?", storageID, nodeID).Find(&state).Error; err != nil {
		return "", err
	}
	paths := []string{state.Path, target.Path, storage.Path}
	if storage.Type == proto.StorageNFSCache {
		paths = []string{state.CachePath, target.CachePath, storage.CachePath}
	}
	for _, path := range paths {
		if path != "" {
			return path, nil
		}
	}
	return "", ErrStoragePathRequired
}

func checkUpsertModelPath(db *gorm.DB, ref FileRef, path, acquisition string) error {
	if acquisition == proto.ModelAcquireImported {
		return checkModelWritePath(db, ref, path)
	}
	return sharedModelPathConflict(db, ref, path)
}

func checkModelWritePath(db *gorm.DB, ref FileRef, path string) error {
	if err := checkModelDirectory(db, ref, path); err != nil {
		return err
	}
	return sharedModelPathConflict(db, ref, path)
}

func sharedModelPathConflict(db *gorm.DB, ref FileRef, path string) error {
	if ref.NodeID != 0 {
		return nil
	}
	var owner ModelFile
	err := db.Select("model_id").Where("storage_id = ? AND node_id = 0 AND path = ? AND model_id <> ?", ref.StorageID, path, ref.ModelID).First(&owner).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	return &ModelFilePathOccupiedError{StorageID: ref.StorageID, Path: path, ModelID: owner.ModelID,
		ConflictingStorageID: ref.StorageID, ConflictingPath: path}
}

func modelFilePathWriteError(db *gorm.DB, ref FileRef, path string, err error) error {
	var constraint *sqlite.Error
	if errors.As(err, &constraint) && constraint.Code() == sqlite3.SQLITE_CONSTRAINT_UNIQUE {
		var occupied *ModelFilePathOccupiedError
		if conflict := sharedModelPathConflict(db, ref, path); errors.As(conflict, &occupied) {
			return occupied
		}
	}
	return err
}
