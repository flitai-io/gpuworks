package store

import (
	"path/filepath"
	"slices"
	"strings"

	"gorm.io/gorm"
)

// AppStorageModelDirs are the model directories on storage storageID,
// relative to its root, as node nodeID sees them (apps.WorkspaceStore): a
// shared storage's rows (node 0, kept relative) and, for a node (nodeID not
// 0), the node's own rows of a local storage that lie below the storage's
// directory there (a node cache's rows lie elsewhere and are left out).
// A workspace's storage mount may neither bind one nor a directory that
// holds one: model files are mounted as models. One read of
// idx_mf_shared_path and, for a node, one of idx_model_files_node.
func (s *Store) AppStorageModelDirs(storageID, nodeID uint) ([]string, error) {
	var shared []string
	if err := s.reader().Model(&ModelFile{}).Where("node_id = 0 AND storage_id = ?", storageID).Pluck("path", &shared).Error; err != nil {
		return nil, err
	}
	out := make([]string, 0, len(shared))
	for _, p := range shared {
		if clean, err := storageRelPathClean(p); err == nil {
			out = append(out, clean)
		}
	}
	if nodeID != 0 {
		var local []string
		if err := s.reader().Model(&ModelFile{}).Where("node_id = ? AND storage_id = ?", nodeID, storageID).Pluck("path", &local).Error; err != nil {
			return nil, err
		}
		if len(local) > 0 {
			root, err := s.AppStorageRootOn(storageID, nodeID)
			if err != nil {
				return nil, err
			}
			for _, p := range local {
				if rel, ok := relBelow(root, p); ok {
					out = append(out, rel)
				}
			}
		}
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

// relBelow is host path p relative to root in slash form, false when p is
// not strictly below root (or either is empty).
func relBelow(root, p string) (string, bool) {
	if strings.TrimSpace(root) == "" || strings.TrimSpace(p) == "" {
		return "", false
	}
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(p))
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", false
	}
	return filepath.ToSlash(rel), true
}

// storageAppUsers adds to users what of the apps keeps storage storageID
// from being deleted: the app instances keeping their data on it, the
// workspaces binding it (a storage mount of it, or a data mount of an
// instance keeping its data there) and the apps granted storage mounts on
// it. An administrator removes the grants first: a grant of a storage
// that is gone would mean nothing, and one of a new storage that reuses
// nothing of the old must be given anew. Three reads; a deletion is rare.
func storageAppUsers(db *gorm.DB, storageID uint, users *StorageUserIDs) error {
	if err := db.Model(&AppInstance{}).Where("storage_id = ?", storageID).Order("id").Pluck("id", &users.AppInstanceIDs).Error; err != nil {
		return err
	}
	dataOf := db.Model(&AppInstance{}).Select("id").Where("storage_id = ?", storageID)
	withData := db.Model(&AppWorkspaceMount{}).Select("1").
		Where("app_workspace_mounts.workspace_id = app_workspaces.id AND (app_workspace_mounts.kind = ? AND app_workspace_mounts.storage_id = ? OR app_workspace_mounts.kind = ? AND app_workspaces.instance_id IN (?))",
			"storage", storageID, "data", dataOf)
	if err := db.Model(&AppWorkspace{}).Where("EXISTS (?)", withData).Order("id").Pluck("id", &users.AppWorkspaceIDs).Error; err != nil {
		return err
	}
	return db.Model(&AppStorageMountGrant{}).Where("storage_id = ?", storageID).Distinct("app").Order("app").Pluck("app", &users.GrantedApps).Error
}
