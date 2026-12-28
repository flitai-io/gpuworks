package store

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/proto"
)

// CreateStorageAudited inserts a storage and its node targets and records its
// audit event in the same transaction.
func (s *Store) CreateStorageAudited(ctx context.Context, by Audit, row *Storage, targets []StorageNode) (*Storage, error) {
	row.Name = strings.TrimSpace(row.Name)
	row.Export = strings.TrimSpace(row.Export)
	if err := settleStorageDirs(row); err != nil {
		return nil, err
	}
	err := s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		if err := checkStorageNameFree(tx, row.Name, 0); err != nil {
			return err
		}
		if err := checkStorageExportFree(tx, row.Export, 0); err != nil {
			return err
		}
		if row.IsDefault {
			if err := tx.Model(&Storage{}).Where("is_default = ?", true).Update("is_default", false).Error; err != nil {
				return err
			}
		}
		if err := tx.Create(row).Error; err != nil {
			return storageWriteError(row.Name, err)
		}
		if err := replaceStorageNodes(tx, row.ID, targets); err != nil {
			return err
		}
		id := row.ID
		rec.afterCommit(func() { s.publishStorage(id, "created") })
		return rec.ok(StorageAuditObject(row))
	})
	if err != nil {
		return nil, err
	}
	return row, nil
}

// UpdateStorageAudited applies a storage patch and records its audit event in
// the same transaction.
func (s *Store) UpdateStorageAudited(ctx context.Context, by Audit, id uint, patch StoragePatch) (*Storage, error) {
	var out Storage
	err := s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		if err := tx.First(&out, id).Error; errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrNotFound
		} else if err != nil {
			return err
		}
		if patch.ExpectedUpdatedAt != nil && !patch.ExpectedUpdatedAt.Equal(out.UpdatedAt) {
			return ErrStorageConfigChanged
		}
		moves := (patch.Path != nil && strings.TrimSpace(*patch.Path) != out.Path) ||
			(patch.Type != nil && *patch.Type != out.Type) ||
			(patch.CachePath != nil && strings.TrimSpace(*patch.CachePath) != out.CachePath)
		if moves {
			if err := checkStorageIdle(tx, id, false); err != nil {
				return err
			}
		}
		if patch.Type != nil && *patch.Type == proto.StorageNFS && out.Type == proto.StorageNFSCache {
			if err := settleNodeCachesForSwitch(tx, &out); err != nil {
				return err
			}
		}
		if patch.Enabled != nil && !*patch.Enabled || patch.MountOptions != nil && strings.TrimSpace(*patch.MountOptions) != out.MountOptions {
			if err := checkNoCacheDeletion(tx.Where("storage_id = ?", id)); err != nil {
				return err
			}
		}
		var previousTargets []StorageNode
		checkScope := patch.Targets != nil || (patch.AllNodes != nil && *patch.AllNodes != out.AllNodes)
		if checkScope {
			if err := tx.Where("storage_id = ?", id).Order("id asc").Find(&previousTargets).Error; err != nil {
				return err
			}
		}
		updates := map[string]any{"updated_at": nextStorageRevision(out.UpdatedAt)}
		if patch.Name != nil {
			if err := checkStorageNameFree(tx, *patch.Name, id); err != nil {
				return err
			}
			updates["name"] = strings.TrimSpace(*patch.Name)
		}
		if patch.Type != nil {
			updates["type"] = *patch.Type
		}
		if patch.Enabled != nil {
			updates["enabled"] = *patch.Enabled
		}
		if patch.AllNodes != nil {
			updates["all_nodes"] = *patch.AllNodes
		}
		if patch.Path != nil {
			updates["path"] = strings.TrimSpace(*patch.Path)
		}
		if patch.MountOptions != nil {
			updates["mount_options"] = strings.TrimSpace(*patch.MountOptions)
		}
		if patch.CachePath != nil {
			updates["cache_path"] = strings.TrimSpace(*patch.CachePath)
		}
		if patch.CacheMaxBytes != nil {
			updates["cache_max_bytes"] = *patch.CacheMaxBytes
		}
		final := out
		for key, value := range updates {
			switch key {
			case "name":
				final.Name = value.(string)
			case "type":
				final.Type = value.(string)
			case "path":
				final.Path = value.(string)
			case "cache_path":
				final.CachePath = value.(string)
			}
		}
		if err := settleStorageDirs(&final); err != nil {
			return err
		}
		if final.CachePath != out.CachePath {
			updates["cache_path"] = final.CachePath
		}
		if patch.IsDefault != nil {
			if *patch.IsDefault {
				if err := tx.Model(&Storage{}).Where("is_default = ? AND id <> ?", true, id).Update("is_default", false).Error; err != nil {
					return err
				}
			}
			updates["is_default"] = *patch.IsDefault
		}
		if len(updates) > 0 {
			if err := tx.Model(&Storage{}).Where("id = ?", id).Updates(updates).Error; err != nil {
				return storageWriteError(final.Name, err)
			}
		}
		if patch.Targets != nil {
			if err := replaceStorageNodes(tx, id, *patch.Targets); err != nil {
				return err
			}
		}
		if checkScope {
			next := out
			if patch.AllNodes != nil {
				next.AllNodes = *patch.AllNodes
			}
			if err := checkStorageReaderTargets(tx, out, next, previousTargets); err != nil {
				return err
			}
		}
		if err := tx.First(&out, id).Error; err != nil {
			return err
		}
		rec.afterCommit(func() { s.publishStorage(id, "updated") })
		return rec.ok(StorageAuditObject(&out))
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// PatchStorageNodeOverridesAudited merges per-node cache overrides and records
// the audit event in the same transaction.
func (s *Store) PatchStorageNodeOverridesAudited(ctx context.Context, by Audit, storageID uint, nodeIDs []uint, patch StorageNodeOverridePatch) (*Storage, error) {
	if len(nodeIDs) == 0 || (patch.CachePath == nil && !patch.SetCacheMaxBytes) {
		return nil, fmt.Errorf("node selection and cache changes are required")
	}
	if patch.CacheMaxBytes != nil && *patch.CacheMaxBytes < 0 {
		return nil, fmt.Errorf("cache_max_bytes must be non-negative")
	}
	if patch.CachePath != nil {
		cleaned := strings.TrimSpace(*patch.CachePath)
		patch.CachePath = &cleaned
		if cleaned != "" && !path.IsAbs(cleaned) {
			return nil, ErrStoragePathRequired
		}
	}
	var storage Storage
	err := s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		if err := tx.First(&storage, storageID).Error; errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrNotFound
		} else if err != nil {
			return err
		}
		if storage.Type != proto.StorageNFSCache {
			return fmt.Errorf("only an nfs_cache storage has cache overrides")
		}
		var previous []StorageNode
		if err := tx.Where("storage_id = ?", storageID).Order("id asc").Find(&previous).Error; err != nil {
			return err
		}
		canonical := map[uint]StorageNode{}
		for _, row := range canonicalStorageNodes(previous) {
			if row.NodeID != 0 {
				canonical[row.NodeID] = row
			}
		}
		seen := map[uint]bool{}
		for _, nodeID := range nodeIDs {
			if nodeID == 0 || seen[nodeID] {
				return fmt.Errorf("node IDs must be unique and nonzero")
			}
			seen[nodeID] = true
			var count int64
			if err := tx.Model(&Node{}).Where("id = ?", nodeID).Count(&count).Error; err != nil {
				return err
			}
			if count == 0 {
				return ErrNotFound
			}
			target, exists := canonical[nodeID]
			if !exists {
				target = StorageNode{StorageID: storageID, NodeID: nodeID, OverrideOnly: true}
			}
			if target.ID != 0 {
				if err := tx.Where("storage_id = ? AND node_id = ? AND id <> ?", storageID, nodeID, target.ID).Delete(&StorageNode{}).Error; err != nil {
					return err
				}
			}
			if patch.CachePath != nil {
				target.CachePath = *patch.CachePath
			}
			if patch.SetCacheMaxBytes {
				target.CacheMaxBytes = patch.CacheMaxBytes
			}
			if target.OverrideOnly && target.Path == "" && target.CachePath == "" && target.CacheMaxBytes == nil && !target.Existing {
				if target.ID != 0 {
					if err := tx.Delete(&target).Error; err != nil {
						return err
					}
				}
				continue
			}
			if err := tx.Save(&target).Error; err != nil {
				return err
			}
		}
		if err := checkStorageReaderTargets(tx, storage, storage, previous); err != nil {
			return err
		}
		storage.UpdatedAt = nextStorageRevision(storage.UpdatedAt)
		if err := tx.Model(&Storage{}).Where("id = ?", storageID).Update("updated_at", storage.UpdatedAt).Error; err != nil {
			return err
		}
		if err := requestCacheOperationsTx(tx, storageID, nodeIDs, "trim", false, true); err != nil {
			return err
		}
		rec.afterCommit(func() {
			s.publishStorage(storageID, "node_overrides")
			if s.Bus != nil {
				s.Bus.PublishChange(StorageCacheTopic, uintKey(storageID), "requested")
			}
		})
		return rec.ok(StorageAuditObject(&storage))
	})
	if err != nil {
		return nil, err
	}
	return &storage, nil
}

func storageWriteError(name string, err error) error {
	if isUniqueConstraint(err) {
		return fmt.Errorf("%w: %s", ErrStorageNameTaken, name)
	}
	return err
}
