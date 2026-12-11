package store

import (
	"errors"
	"time"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
)

// Workspaces (ADR 0150): what the server asks of a workspace besides a
// start - a stop, a recreate, a change of its description and labels, a
// snapshot, a delete, a state it decides - each one transaction, announced
// after the commit.

// workspaceRow reads one workspace's row inside tx.
func workspaceRow(tx *gorm.DB, id string) (AppWorkspace, error) {
	var row AppWorkspace
	if err := tx.Where("id = ?", id).First(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return AppWorkspace{}, errAppRowNotFound
		}
		return AppWorkspace{}, err
	}
	return row, nil
}

// changeWorkspace runs change on workspace id's row in one transaction and
// announces the change after the commit.
func (s *Store) changeWorkspace(id, reason string, change func(tx *gorm.DB, row AppWorkspace) error) (approw.Workspace, error) {
	err := s.db.Transaction(func(tx *gorm.DB) error {
		row, err := workspaceRow(tx, id)
		if err != nil {
			return err
		}
		return change(tx, row)
	})
	if err != nil {
		return approw.Workspace{}, err
	}
	s.publishApp(approw.WorkspaceKey(id), reason)
	return s.AppWorkspaceByID(id)
}

// StopAppWorkspace sets a workspace to stop and releases its cards and
// entry ports (apps.WorkspaceStore). A waiting one is stopped at once, a
// failed one keeps its failure; any other one is stopping until its node
// reports the container stopped. A deleted one is refused.
func (s *Store) StopAppWorkspace(id, code, message string) (approw.Workspace, error) {
	now := time.Now().UTC()
	return s.changeWorkspace(id, approw.ChangeWorkspace, func(tx *gorm.DB, row AppWorkspace) error {
		if row.Desired == proto.WorkspaceDesiredDeleted {
			return approw.ErrWorkspaceState
		}
		if err := releaseWorkspaceCards(tx, row.ID); err != nil {
			return err
		}
		updates := map[string]any{"desired": proto.WorkspaceDesiredStopped, "wait_deadline": nil, "wait_since": nil, "updated_at": now}
		switch row.State {
		case proto.WorkspaceFailed:
		case proto.WorkspaceStopped:
			if code != "" {
				updates["code"], updates["message"] = truncate(code, appCodeMax), truncate(message, appMessageMax)
			}
		case proto.WorkspaceWaiting:
			updates["state"], updates["stopped_at"] = proto.WorkspaceStopped, now
			updates["code"], updates["message"] = truncate(code, appCodeMax), truncate(message, appMessageMax)
		default:
			updates["state"], updates["stopped_at"] = proto.WorkspaceStopping, now
			updates["code"], updates["message"] = truncate(code, appCodeMax), truncate(message, appMessageMax)
		}
		return tx.Model(&AppWorkspace{}).Where("id = ?", row.ID).Updates(updates).Error
	})
}

// RecreateAppWorkspace replaces what needs a new container of a workspace
// asked to stop (its node may still be stopping it) or failed, and bumps its
// generation (apps.WorkspaceStore). A port that keeps its name keeps its
// host port; a new one is given one, a port that is gone frees its own. The
// workspace stays stopped (stopping until its node reports, when it was);
// its container is bound to no card until it starts. A workspace whose
// snapshot is being taken is refused.
func (s *Store) RecreateAppWorkspace(in approw.WorkspaceRecreate) (approw.Workspace, error) {
	now := time.Now().UTC()
	return s.changeWorkspace(in.ID, approw.ChangeWorkspace, func(tx *gorm.DB, row AppWorkspace) error {
		if !recreatable(row) {
			return approw.ErrWorkspaceState
		}
		var old []AppWorkspacePort
		if err := tx.Where("workspace_id = ?", row.ID).Find(&old).Error; err != nil {
			return err
		}
		kept := map[string]int{}
		for _, p := range old {
			kept[p.Name] = p.HostPort
		}
		// The ports that go free their host ports before the new ones are
		// given theirs.
		if err := tx.Where("workspace_id = ?", row.ID).Delete(&AppWorkspacePort{}).Error; err != nil {
			return err
		}
		ports := make([]approw.WorkspacePort, 0, len(in.Ports))
		for _, p := range in.Ports {
			p.HostPort, p.EntryPort = kept[p.Name], 0
			ports = append(ports, p)
		}
		ports, err := allocateHostPorts(tx, row.NodeID, ports, in.PortStart, in.PortEnd)
		if err != nil {
			return err
		}
		w := approw.Workspace{ID: row.ID, Command: in.Command, Args: in.Args, Env: in.Env, Mounts: in.Mounts, Ports: ports}
		if err := writeWorkspaceRows(tx, w, row.NodeID, false); err != nil {
			return err
		}
		if err := tx.Where("run_id = ? AND holder = ?", row.ID, approw.HolderWorkspace).Delete(&AppJobRunCard{}).Error; err != nil {
			return err
		}
		return tx.Model(&AppWorkspace{}).Where("id = ?", row.ID).Updates(map[string]any{
			"image": truncate(in.Image, 512), "shm_bytes": in.ShmBytes, "run_as_user": in.User, "working_dir": in.WorkingDir,
			"generation": row.Generation + 1, "created": false, "state": recreatedState(row), "desired": proto.WorkspaceDesiredStopped,
			"code": "", "message": "", "updated_at": now,
		}).Error
	})
}

// recreatable reports whether a workspace may be recreated: the last thing
// asked of it was a stop, or it failed; never while a snapshot is taken.
func recreatable(row AppWorkspace) bool {
	switch {
	case row.Desired == proto.WorkspaceDesiredDeleted, row.SnapshotState == approw.SnapshotRunning:
		return false
	}
	return row.State == proto.WorkspaceFailed || (row.Desired == proto.WorkspaceDesiredStopped && row.State != proto.WorkspaceWaiting)
}

// recreatedState is a recreated workspace's state: stopping while its node
// has not yet reported the old container stopped, stopped otherwise.
func recreatedState(row AppWorkspace) string {
	if row.State == proto.WorkspaceStopping {
		return proto.WorkspaceStopping
	}
	return proto.WorkspaceStopped
}

// UpdateAppWorkspaceMeta changes a workspace's description (when non-nil)
// and its labels (when non-nil, replaced whole).
func (s *Store) UpdateAppWorkspaceMeta(id string, description *string, labels []approw.WorkspaceLabel) (approw.Workspace, error) {
	return s.changeWorkspace(id, approw.ChangeWorkspaceStatus, func(tx *gorm.DB, row AppWorkspace) error {
		updates := map[string]any{"updated_at": time.Now().UTC()}
		if description != nil {
			updates["description"] = truncate(*description, 512)
		}
		if labels != nil {
			if err := writeWorkspaceLabels(tx, row.ID, labels); err != nil {
				return err
			}
		}
		return tx.Model(&AppWorkspace{}).Where("id = ?", row.ID).Updates(updates).Error
	})
}

// deleteWorkspaceRows deletes every row of workspace id.
func deleteWorkspaceRows(tx *gorm.DB, id string) error {
	for _, model := range []any{&AppWorkspaceArg{}, &AppWorkspaceEnv{}, &AppWorkspaceLabel{}, &AppWorkspaceMount{}, &AppWorkspacePort{}} {
		if err := tx.Where("workspace_id = ?", id).Delete(model).Error; err != nil {
			return err
		}
	}
	if err := tx.Where("run_id = ? AND holder = ?", id, approw.HolderWorkspace).Delete(&AppJobRunCard{}).Error; err != nil {
		return err
	}
	return tx.Where("id = ?", id).Delete(&AppWorkspace{}).Error
}

// DeleteAppWorkspace sets a workspace to be deleted and releases its cards
// and entry ports; immediately deletes its rows at once (apps.WorkspaceStore).
// The workspace returned is the one before the rows went.
func (s *Store) DeleteAppWorkspace(id string, immediately bool) (approw.Workspace, error) {
	if immediately {
		before, err := s.AppWorkspaceByID(id)
		if err != nil {
			return approw.Workspace{}, err
		}
		if err := s.db.Transaction(func(tx *gorm.DB) error { return deleteWorkspaceRows(tx, id) }); err != nil {
			return approw.Workspace{}, err
		}
		s.publishApp(approw.WorkspaceKey(id), approw.ChangeWorkspaceDeleted)
		return before, nil
	}
	now := time.Now().UTC()
	return s.changeWorkspace(id, approw.ChangeWorkspace, func(tx *gorm.DB, row AppWorkspace) error {
		if err := releaseWorkspaceCards(tx, row.ID); err != nil {
			return err
		}
		return tx.Model(&AppWorkspace{}).Where("id = ?", row.ID).Updates(map[string]any{
			"desired": proto.WorkspaceDesiredDeleted, "state": proto.WorkspaceDeleting,
			"wait_deadline": nil, "wait_since": nil, "updated_at": now,
		}).Error
	})
}

// RequestAppWorkspaceSnapshot records the next snapshot of a running or
// stopped workspace (Seq is the last one's plus one; snap.Seq is ignored)
// and sets it snapshotting until its node reports (apps.WorkspaceStore).
func (s *Store) RequestAppWorkspaceSnapshot(id string, snap approw.WorkspaceSnapshot) (approw.Workspace, error) {
	now := time.Now().UTC()
	return s.changeWorkspace(id, approw.ChangeWorkspace, func(tx *gorm.DB, row AppWorkspace) error {
		if row.Desired == proto.WorkspaceDesiredDeleted || row.SnapshotState == approw.SnapshotRunning ||
			(row.State != proto.WorkspaceRunning && row.State != proto.WorkspaceStopped) {
			return approw.ErrWorkspaceState
		}
		seq := row.SnapshotSeq + 1
		ref := snap.Ref
		if ref == "" {
			ref = proto.WorkspaceSnapshotRef(row.ID, seq)
		}
		if err := tx.Where("workspace_id = ? AND list = ?", row.ID, workspaceArgExclude).Delete(&AppWorkspaceArg{}).Error; err != nil {
			return err
		}
		for pos, path := range snap.Exclude {
			arg := AppWorkspaceArg{WorkspaceID: row.ID, List: workspaceArgExclude, Pos: pos, Value: truncate(path, 1024)}
			if err := tx.Create(&arg).Error; err != nil {
				return err
			}
		}
		return tx.Model(&AppWorkspace{}).Where("id = ?", row.ID).Updates(map[string]any{
			"snapshot_seq": seq, "snapshot_name": truncate(snap.Name, 128), "snapshot_description": truncate(snap.Description, 512),
			"snapshot_ref": truncate(ref, 512), "snapshot_max_bytes": snap.MaxBytes, "snapshot_state": approw.SnapshotRunning,
			"snapshot_code": "", "snapshot_message": "", "snapshot_size_bytes": 0, "snapshot_image_id": 0,
			"snapshot_started_at": now, "snapshot_finished_at": nil,
			"state": proto.WorkspaceSnapshotting, "updated_at": now,
		}).Error
	})
}

// SetAppWorkspaceState sets a state the server decides (apps.WorkspaceStore):
// stopped (a wait that timed out, a lifetime) stops it at once and failed
// (its node lost) fails it, each releasing its cards and entry ports and
// ending a wait; any other state is only set.
func (s *Store) SetAppWorkspaceState(id, state, code, message string) (approw.Workspace, error) {
	now := time.Now().UTC()
	return s.changeWorkspace(id, approw.ChangeWorkspaceStatus, func(tx *gorm.DB, row AppWorkspace) error {
		updates := map[string]any{"state": state, "code": truncate(code, appCodeMax), "message": truncate(message, appMessageMax), "updated_at": now}
		switch state {
		case proto.WorkspaceStopped, proto.WorkspaceFailed:
			if err := releaseWorkspaceCards(tx, row.ID); err != nil {
				return err
			}
			updates["wait_deadline"], updates["wait_since"] = nil, nil
			if state == proto.WorkspaceStopped {
				updates["desired"], updates["stopped_at"] = proto.WorkspaceDesiredStopped, now
			}
		}
		return tx.Model(&AppWorkspace{}).Where("id = ?", row.ID).Updates(updates).Error
	})
}
