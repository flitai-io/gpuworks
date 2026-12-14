package store

import (
	"time"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
)

// Workspaces whose node an administrator deleted with force (ADR 0154):
// their container and files went with the node, so each one stays as a
// record of that outcome - failed with proto.ErrorWorkspaceNodeLost, on no
// node (node_id 0), holding no card and no port - until its app deletes it
// or the retention runs out.

// LoseNodeAppWorkspaces records that node nodeID was deleted under its
// workspaces, in one transaction (apps.WorkspaceStore): each one fails with
// proto.ErrorWorkspaceNodeLost and message, releases its cards and ports,
// ends a wait or a snapshot, and moves to no node, so a node created later
// with the same row ID never sees them. It returns their IDs.
func (s *Store) LoseNodeAppWorkspaces(nodeID uint, message string) ([]string, error) {
	if nodeID == 0 {
		return nil, nil
	}
	var ids []string
	now := time.Now().UTC()
	err := s.db.Transaction(func(tx *gorm.DB) error {
		ids = ids[:0]
		if err := tx.Model(&AppWorkspace{}).Where("node_id = ?", nodeID).Order("id").Pluck("id", &ids).Error; err != nil {
			return err
		}
		if len(ids) == 0 {
			return nil
		}
		if err := tx.Where("run_id IN ? AND holder = ?", ids, approw.HolderWorkspace).Delete(&AppJobRunCard{}).Error; err != nil {
			return err
		}
		if err := tx.Where("workspace_id IN ?", ids).Delete(&AppWorkspacePort{}).Error; err != nil {
			return err
		}
		if err := tx.Model(&AppWorkspace{}).Where("id IN ? AND snapshot_state = ?", ids, approw.SnapshotRunning).Updates(map[string]any{
			"snapshot_state": approw.SnapshotFailed, "snapshot_code": proto.ErrorWorkspaceNodeLost,
			"snapshot_message": truncate(message, appMessageMax), "snapshot_finished_at": now,
		}).Error; err != nil {
			return err
		}
		return tx.Model(&AppWorkspace{}).Where("id IN ?", ids).Updates(map[string]any{
			"node_id": 0, "state": proto.WorkspaceFailed, "desired": proto.WorkspaceDesiredStopped,
			"code": proto.ErrorWorkspaceNodeLost, "message": truncate(message, appMessageMax),
			"wait_deadline": nil, "wait_since": nil, "stopped_at": now, "updated_at": now,
		}).Error
	})
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		s.publishApp(approw.WorkspaceKey(id), approw.ChangeWorkspaceStatus)
	}
	return ids, nil
}

// DeleteLostAppWorkspaces deletes at most limit records of workspaces whose
// node was deleted (LoseNodeAppWorkspaces) that last changed before before
// (apps.WorkspaceStore), and returns their IDs. It reads the node index
// (node_id 0) and deletes them through deleteAppWorkspacesTx, at most
// appWorkspaceReapChunk to a transaction.
func (s *Store) DeleteLostAppWorkspaces(before time.Time, limit int) ([]string, error) {
	var ids []string
	if err := s.db.Model(&AppWorkspace{}).Where("node_id = ? AND updated_at < ?", 0, before.UTC()).Order("id").Limit(limit).
		Pluck("id", &ids).Error; err != nil {
		return nil, err
	}
	var deleted []string
	for start := 0; start < len(ids); start += appWorkspaceReapChunk {
		chunk := ids[start:min(start+appWorkspaceReapChunk, len(ids))]
		var gone []AppWorkspace
		if err := s.db.Transaction(func(tx *gorm.DB) error {
			var err error
			gone, err = deleteAppWorkspacesTx(tx, chunk)
			return err
		}); err != nil {
			return nil, err
		}
		s.publishDeletedAppWorkspaces(gone)
		for _, w := range gone {
			deleted = append(deleted, w.ID)
		}
	}
	return deleted, nil
}
