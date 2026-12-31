package store

import (
	"errors"
	"strconv"
	"time"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
)

// Moving a compute container to another node (ADR 0173) makes another one there,
// which takes a copy of the files: the system disk as a saved image, a data
// volume of a local storage as a volume of its own. The first one and its files
// stay, and it does not start until the copy has ended. A volume of a shared
// storage goes over to the new one, once that has everything else.

// movesFrom is which compute container takes the files of each of ids now.
func movesFrom(db *gorm.DB, ids []string) (map[string]string, error) {
	var rows []ComputeContainer
	if err := acrossTenants(db).db.Select("id", "moves_from").Where("moves_from <> '' AND moves_from IN ? AND state = ?", ids, proto.ComputeContainerMoving).
		Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make(map[string]string, len(rows))
	for _, r := range rows {
		out[r.MovesFrom] = r.ID
	}
	return out, nil
}

// settled refuses (ccrow.ErrState) a change of compute container id while
// another takes its files.
func settled(tx *gorm.DB, id string) error {
	moves, err := movesFrom(tx, []string{id})
	if err == nil && moves[id] != "" {
		err = ccrow.ErrState
	}
	return err
}

// MovingComputeContainersAcrossTenants are those that take the files of another.
func (s *Store) MovingComputeContainersAcrossTenants() ([]ccrow.ComputeContainer, error) {
	return s.indexedComputeContainers("moves_from <> '' AND state = '"+proto.ComputeContainerMoving+"'", "id")
}

// moveComputeContainer is the write of the method of that name.
func (t *TenantStore) moveComputeContainer(by *Audit, id string, m ccrow.Move) (ccrow.ComputeContainer, error) {
	newID, err := newRandomID("cc-")
	if err != nil {
		return ccrow.ComputeContainer{}, err
	}
	err = t.s.computeContainerWrite(by, t.db(), func(tx *gorm.DB, done *written) error {
		from, err := t.computeContainerRow(t.mark(tx), id)
		if err != nil {
			return err
		}
		if from.MovesFrom != "" || from.State != proto.ComputeContainerStopped {
			return ccrow.ErrState
		}
		w, err := oneComputeContainer(tx, from)
		if err != nil {
			return err
		}
		w.ID = newID
		if w.Name = m.Name; w.Name == "" {
			if w.Name, err = nextName(t.computeContainers(t.mark(tx)), from.UserID, from.Name); err != nil {
				return err
			}
		}
		for i := range w.Ports {
			w.Ports[i].EntryPort = 0
		}
		if err := t.admitComputeContainer(tx, w, m.Quota); err != nil {
			return err
		}
		if err := t.saveSystemDisk(tx, &from, w.Name, m.Quota.MaxSavedImages); err != nil {
			return err
		}
		volume, err := t.volumeOnNode(tx, from.VolumeID, m)
		if err != nil {
			return err
		}
		now := time.Now().UTC()
		row := ComputeContainer{
			ID: newID, TenantID: t.id, UserID: from.UserID, Name: w.Name, Template: from.Template, NodeID: m.Want.NodeID,
			Desired: proto.ComputeContainerDesiredRunning, State: proto.ComputeContainerMoving, MovesFrom: from.ID, NetworkMode: from.NetworkMode,
			Generation: 1, Binding: 1, StartSeq: 1,
			Image: proto.ComputeContainerSnapshotRef(from.ID, from.SnapshotSeq), RunProgram: from.RunProgram, Privileged: from.Privileged, VolumeID: volume, SSHUser: from.SSHUser, WebPasswordHash: from.WebPasswordHash,
			WantVendor: m.Want.Vendor, WantModel: m.Want.Model, WantCount: m.Want.Count, WantNodeID: m.Want.NodeID,
			WantCPUMillis: m.Want.Size.CPUMillis, WantMemoryBytes: m.Want.Size.MemoryBytes,
			CreatedAt: now, UpdatedAt: now,
		}
		if err := t.mark(tx).Create(&row).Error; err != nil {
			return t.computeContainerCreateError(tx, row, err)
		}
		if err := t.createComputeContainerRows(tx, w); err != nil {
			return err
		}
		done.changed(t.computeContainerObject(&from)) // one request, one event: of the one it was made for
		t.moveChanged(done, &row)
		return nil
	})
	if err != nil {
		return ccrow.ComputeContainer{}, err
	}
	return t.ComputeContainer(newID)
}

// moveChanged announces that row begins to take the files of another, which its
// node is to save, or that it ended.
func (t *TenantStore) moveChanged(w *written, row *ComputeContainer) {
	id, from := row.ID, row.MovesFrom
	w.then(func() {
		t.s.computeContainerChanged(t.id, from, true)
		t.s.computeContainerChanged(t.id, id, false)
		t.s.publishOwned(t.id, ccrow.TopicFiles, id, ccrow.ChangeUpdated)
	})
}

// nextName is name with the least number that makes it unused among those of
// account userID in rows.
func nextName(rows *gorm.DB, userID uint, name string) (string, error) {
	var names []string
	if err := rows.Where("user_id = ?", userID).Pluck("name", &names).Error; err != nil {
		return "", err
	}
	used := make(map[string]bool, len(names))
	for _, n := range names {
		used[n] = true
	}
	for n := 2; ; n++ {
		suffix := "-" + strconv.Itoa(n)
		if next := name[:min(len(name), ccrow.MaxName-len(suffix))] + suffix; !used[next] {
			return next, nil
		}
	}
}

// volumeOnNode makes the volume of the node m names that takes the files of
// volume id; "" when there is none, or its storage is shared.
func (t *TenantStore) volumeOnNode(tx *gorm.DB, id string, m ccrow.Move) (string, error) {
	volume, local, err := t.claimVolume(tx, id)
	if err != nil || !local {
		return "", err
	}
	name, err := nextName(t.computeContainerVolumes(t.mark(tx)), volume.UserID, volume.Name)
	if err != nil {
		return "", err
	}
	made, err := t.createVolume(tx, ccrow.Volume{UserID: volume.UserID, Name: name, StorageID: volume.StorageID, Format: volume.Format, LimitBytes: volume.LimitBytes}, m.Quota.MaxVolumes)
	if err != nil {
		return "", err
	}
	return made, t.computeContainerVolumes(t.mark(tx)).Where("id = ?", made).Update("node_id", m.Want.NodeID).Error
}

// retryComputeContainerMove is the write of the method of that name.
func (t *TenantStore) retryComputeContainerMove(by *Audit, id string, most int) (ccrow.ComputeContainer, error) {
	err := t.s.computeContainerWrite(by, t.db(), func(tx *gorm.DB, w *written) error {
		row, err := t.computeContainerRow(t.mark(tx), id)
		if err != nil {
			return err
		}
		if row.MovesFrom == "" || row.State != proto.ComputeContainerFailed || row.Code == proto.ErrorComputeContainerNodeLost {
			return ccrow.ErrState
		}
		from, err := t.computeContainerRow(t.mark(tx), row.MovesFrom)
		if errors.Is(err, ccrow.ErrNotFound) || (err == nil && from.State != proto.ComputeContainerStopped) {
			return ccrow.ErrState
		}
		if err != nil {
			return err
		}
		kept, err := t.savedSince(tx, row.Image, from.StoppedAt)
		if err != nil {
			return err
		}
		if !kept {
			if err := t.saveSystemDisk(tx, &from, row.Name, most); err != nil {
				return err
			}
			row.Image = proto.ComputeContainerSnapshotRef(from.ID, from.SnapshotSeq)
		} else if err := settled(tx, from.ID); err != nil {
			return err
		}
		row.Desired, row.State, row.Code, row.Message, row.StoppedAt = proto.ComputeContainerDesiredRunning, proto.ComputeContainerMoving, "", "", nil
		row.UpdatedAt = time.Now().UTC()
		w.changed(t.computeContainerObject(&row))
		t.moveChanged(w, &row)
		return t.saveComputeContainer(tx, &row)
	})
	if err != nil {
		return ccrow.ComputeContainer{}, err
	}
	return t.ComputeContainer(id)
}

// savedSince reports whether the saved image ref is there and newer than then,
// when the container it was saved from stopped.
func (t *TenantStore) savedSince(tx *gorm.DB, ref string, then *time.Time) (bool, error) {
	if err := t.requireSavedImage(tx, ref); err != nil {
		if errors.Is(err, ccrow.ErrImageMissing) {
			return false, nil
		}
		return false, err
	}
	var image Image
	err := tx.Select("created_at").Where("image_ref = ?", ref).First(&image).Error
	return err == nil && (then == nil || image.CreatedAt.After(*then)), err
}

// ArriveComputeContainer ends the move of compute container id, which has the
// files: a volume of a shared storage goes over to it, and claim, which may
// wait, starts it; without a claim it stays stopped. Errors: ccrow.ErrState when
// it does not move, and those of a start.
func (t *TenantStore) ArriveComputeContainer(id string, claim *ccrow.Claim) error {
	return t.s.computeContainerWrite(nil, t.db(), func(tx *gorm.DB, w *written) error {
		row, err := t.computeContainerRow(t.mark(tx), id)
		if err != nil {
			return err
		}
		if row.State != proto.ComputeContainerMoving {
			return ccrow.ErrState
		}
		t.moveChanged(w, &row)
		if row.VolumeID == "" {
			if row.VolumeID, err = t.handOverVolume(tx, row.MovesFrom); err != nil {
				return err
			}
		}
		row.MovesFrom = ""
		if claim != nil {
			w.then(func() { t.s.computeContainerChanged(t.id, id, true) })
			return t.claimCards(tx, &row, *claim, false)
		}
		now := time.Now().UTC()
		row.Desired, row.State, row.StoppedAt, row.UpdatedAt = proto.ComputeContainerDesiredStopped, proto.ComputeContainerStopped, &now, now
		return t.saveComputeContainer(tx, &row)
	})
}

// handOverVolume takes the volume from compute container id, whose container is
// made again without it at its next start.
func (t *TenantStore) handOverVolume(tx *gorm.DB, id string) (string, error) {
	from, err := t.computeContainerRow(t.mark(tx), id)
	if err != nil || from.VolumeID == "" {
		return "", err
	}
	volume := from.VolumeID
	from.VolumeID, from.UpdatedAt = "", time.Now().UTC()
	from.Binding++
	return volume, t.saveComputeContainer(tx, &from)
}

// FailComputeContainerMove ends the move of compute container id, which can be
// tried again; message says why. One that no longer moves is left alone.
func (t *TenantStore) FailComputeContainerMove(id, message string) error {
	return t.s.computeContainerWrite(nil, t.db(), func(tx *gorm.DB, w *written) error {
		row, err := t.computeContainerRow(t.mark(tx), id)
		if errors.Is(err, ccrow.ErrNotFound) || (err == nil && row.State != proto.ComputeContainerMoving) {
			return nil
		}
		if err != nil {
			return err
		}
		now := time.Now().UTC()
		row.Desired, row.State, row.StoppedAt, row.UpdatedAt = proto.ComputeContainerDesiredStopped, proto.ComputeContainerFailed, &now, now
		row.Code, row.Message = proto.ErrorComputeContainerMove, message
		t.moveChanged(w, &row)
		return t.saveComputeContainer(tx, &row)
	})
}

// abandonMove deletes row, which never got the files of another, with what its
// node and the source hold for the move: the volume and the image, unless
// something else came from that.
func (t *TenantStore) abandonMove(tx *gorm.DB, w *written, row *ComputeContainer) error {
	t.moveChanged(w, row)
	if err := deleteComputeContainersTx(tx, []string{row.ID}); err != nil {
		return err
	}
	if row.VolumeID != "" {
		if err := t.computeContainerVolumes(t.mark(tx)).Where("id = ?", row.VolumeID).Update("state", ccrow.VolumeDeleting).Error; err != nil {
			return err
		}
	}
	if err := t.requireSavedImage(tx, row.Image); err != nil {
		if errors.Is(err, ccrow.ErrImageMissing) {
			return nil // it was not saved yet, or deleted since
		}
		return err
	}
	var image Image
	if err := tx.Where("image_ref = ?", row.Image).First(&image).Error; err != nil {
		return err
	}
	var used *InUseError
	if err := t.discardSavedImage(tx, w, image); err != nil && !errors.As(err, &used) {
		return err
	}
	return nil
}
