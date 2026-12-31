package store

import (
	"errors"
	"time"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
)

// What a user or the platform asks of a compute container (ADR 0173): each method is
// one transaction that moves the desired state and the cards together, then
// announces it.

// computeContainerChange is who is to hear of what a change did.
type computeContainerChange int

const (
	unchanged computeContainerChange = iota
	// rowChanged: the node is told nothing new.
	rowChanged
	// bodyChanged: the node is to be told.
	bodyChanged
)

// changeComputeContainer reads compute container id and runs change on it in
// one transaction, recording it for by, and announces what it did once it
// commits.
func (t *TenantStore) changeComputeContainer(by *Audit, id string, change func(tx *gorm.DB, row *ComputeContainer) (computeContainerChange, error)) (ccrow.ComputeContainer, error) {
	err := t.s.computeContainerWrite(by, t.db(), func(tx *gorm.DB, w *written) error {
		row, err := t.computeContainerRow(t.mark(tx), id)
		if err != nil {
			return err
		}
		done, err := change(tx, &row)
		if err != nil || done == unchanged {
			return err
		}
		w.changed(t.computeContainerObject(&row))
		w.then(func() { t.s.computeContainerChanged(t.id, id, done == bodyChanged) })
		return nil
	})
	if err != nil {
		return ccrow.ComputeContainer{}, err
	}
	return t.ComputeContainer(id)
}

// computeContainerObject is row as the audit names it.
func (t *TenantStore) computeContainerObject(row *ComputeContainer) AuditObject {
	return ComputeContainerAuditObject(ccrow.ComputeContainer{ID: row.ID, Name: row.Name, TenantID: uint(t.id)})
}

// startable reports whether a start may claim cards for row: it is stopped or
// it failed for a reason a start can mend. One still stopping holds its cards
// until its node says it stopped.
func startable(row *ComputeContainer) bool {
	if row.Desired == proto.ComputeContainerDesiredDeleted || row.SnapshotState == proto.ComputeContainerSnapshotRunning || row.MovesFrom != "" {
		return false
	}
	switch row.State {
	case proto.ComputeContainerStopped:
		return true
	case proto.ComputeContainerFailed:
		return row.Code != proto.ErrorComputeContainerLost && row.Code != proto.ErrorComputeContainerNodeLost
	}
	return false
}

// startComputeContainer is the write of
// AuditedTenantComputeContainers.StartComputeContainer.
func (t *TenantStore) startComputeContainer(by *Audit, id string, claim ccrow.Claim) (ccrow.ComputeContainer, error) {
	if claim.Wait == nil {
		db := t.reader()
		row, err := t.computeContainerRow(db, id)
		if err == nil && startable(&row) && t.s.TenantRefusal(t.id) == nil {
			if err := t.noCards(db, &row, claim); err != nil {
				return ccrow.ComputeContainer{}, err
			}
		}
	}
	return t.changeComputeContainer(by, id, func(tx *gorm.DB, row *ComputeContainer) (computeContainerChange, error) {
		if !startable(row) {
			return unchanged, ccrow.ErrState
		}
		if err := settled(tx, id); err != nil {
			return unchanged, err
		}
		if err := tenantRefusalTx(tx, t.id); err != nil {
			return unchanged, err
		}
		started(row)
		return bodyChanged, t.claimCards(tx, row, claim, false)
	})
}

// started has row run again, for the claim that follows to give it cards.
func started(row *ComputeContainer) {
	row.Desired, row.Code, row.Message = proto.ComputeContainerDesiredRunning, "", ""
	row.StartSeq++
	row.IdleSince, row.KeepUntil = nil, nil
}

// ClaimWaitingComputeContainer claims for a waiting compute container in its
// place in the queue; claim.Wait is not needed. Errors: ccrow.ErrState when it
// no longer waits, *BusyError when its turn has not come, *QuotaError,
// ErrTenantDisabled and ErrUserDisabled, which also stop it keeping cards from
// others.
func (t *TenantStore) ClaimWaitingComputeContainer(id string, claim ccrow.Claim) (ccrow.ComputeContainer, error) {
	claim.Wait = nil
	if ahead, idle, err := t.stillBusy(id, claim); err != nil {
		return ccrow.ComputeContainer{}, err
	} else if idle {
		out, err := t.ComputeContainer(id)
		if err != nil {
			return out, err
		}
		return out, &ccrow.BusyError{Ahead: ahead}
	}
	var busy *ccrow.BusyError
	out, err := t.changeComputeContainer(nil, id, func(tx *gorm.DB, row *ComputeContainer) (computeContainerChange, error) {
		if row.State != proto.ComputeContainerWaiting {
			return unchanged, ccrow.ErrState
		}
		if err := tenantRefusalTx(tx, t.id); err != nil {
			return unchanged, err
		}
		if err := t.claimCards(tx, row, claim, true); err != nil {
			return unchanged, err
		}
		if row.State == proto.ComputeContainerWaiting {
			// Still waiting: the wait node may have moved, which commits.
			busy = &ccrow.BusyError{}
			return rowChanged, nil
		}
		return bodyChanged, nil
	})
	switch {
	case err == nil && busy != nil:
		return out, busy
	case refusedForOwner(err):
		if stop := t.releaseWaitNode(id); stop != nil {
			return out, stop
		}
	}
	return out, err
}

// stillBusy reports, by reads alone, that a claim for a waiting compute container
// would change nothing: no candidate has its cards and it keeps its wait node.
// A queue gone through on a full site must not hold the writer for each. A
// card freed meanwhile is found by the next pass, and a refusal for the owner
// is left to the claim itself.
func (t *TenantStore) stillBusy(id string, claim ccrow.Claim) (ahead int, busy bool, err error) {
	db := t.reader()
	row, err := t.computeContainerRow(db, id)
	if err != nil || row.State != proto.ComputeContainerWaiting || t.s.TenantRefusal(t.id) != nil {
		return 0, false, err
	}
	p, err := planClaim(txClaimFacts{t, db}, &row, claim, true)
	if refusedForOwner(err) {
		return 0, false, nil
	}
	return p.ahead, err == nil && !p.moves(&row), err
}

// refusedForOwner reports a refusal that waiting longer for cards cannot
// lift.
func refusedForOwner(err error) bool {
	var quota *ccrow.QuotaError
	return errors.As(err, &quota) || errors.Is(err, ErrTenantDisabled) || errors.Is(err, ErrUserDisabled)
}

func (t *TenantStore) releaseWaitNode(id string) error {
	return t.computeContainers(t.db()).Where("id = ? AND state = ?", id, proto.ComputeContainerWaiting).Update("wait_node_id", 0).Error
}

// restartComputeContainer is the write of
// AuditedTenantComputeContainers.RestartComputeContainer.
func (t *TenantStore) restartComputeContainer(by *Audit, id string) (ccrow.ComputeContainer, error) {
	return t.changeComputeContainer(by, id, t.restartRow)
}

func (t *TenantStore) restartRow(tx *gorm.DB, row *ComputeContainer) (computeContainerChange, error) {
	switch {
	case row.Desired != proto.ComputeContainerDesiredRunning, row.State == proto.ComputeContainerWaiting,
		row.SnapshotState == proto.ComputeContainerSnapshotRunning:
		return unchanged, ccrow.ErrState
	}
	row.StartSeq++
	row.IdleSince = nil // who restarts it uses it
	row.State, row.Code, row.Message = proto.ComputeContainerPending, "", ""
	row.UpdatedAt = time.Now().UTC()
	return bodyChanged, t.saveComputeContainer(tx, row)
}

// StopComputeContainer sets a compute container to be stopped, saying why in code and message
// (empty for a user's own stop). A compute container with a node stops there and gives
// its cards back when the node says so; a waiting one or a failed one is
// stopped at once. Stopping a stopped one changes nothing.
func (t *TenantStore) StopComputeContainer(id, code, message string) (ccrow.ComputeContainer, error) {
	return t.stopComputeContainer(nil, id, code, message)
}

func (t *TenantStore) stopComputeContainer(by *Audit, id, code, message string) (ccrow.ComputeContainer, error) {
	return t.changeComputeContainer(by, id, func(tx *gorm.DB, row *ComputeContainer) (computeContainerChange, error) {
		return t.stopRow(tx, row, code, message)
	})
}

func (t *TenantStore) stopRow(tx *gorm.DB, row *ComputeContainer, code, message string) (computeContainerChange, error) {
	switch {
	case row.Desired == proto.ComputeContainerDesiredDeleted, row.MovesFrom != "":
		return unchanged, ccrow.ErrState
	case row.Desired == proto.ComputeContainerDesiredStopped && row.State != proto.ComputeContainerFailed:
		return unchanged, nil
	}
	now := time.Now().UTC()
	atOnce := row.NodeID == 0 || row.State == proto.ComputeContainerWaiting || row.State == proto.ComputeContainerFailed
	row.Desired, row.State, row.Code, row.Message, row.UpdatedAt = proto.ComputeContainerDesiredStopped, proto.ComputeContainerStopping, code, message, now
	row.IdleSince, row.KeepUntil = nil, nil
	if atOnce {
		row.State, row.StoppedAt = proto.ComputeContainerStopped, &now
		row.WaitSince, row.WaitDeadline, row.WaitNodeID = nil, nil, 0
		if err := t.releaseComputeContainer(tx, row.ID); err != nil {
			return unchanged, err
		}
	}
	return bodyChanged, t.saveComputeContainer(tx, row)
}

// releaseComputeContainer gives up what a compute container holds while it
// runs: its cards and its entry ports.
func (t *TenantStore) releaseComputeContainer(tx *gorm.DB, id string) error {
	if err := t.releaseCards(tx, id); err != nil {
		return err
	}
	return computeContainerChildren(t.mark(tx), []string{id}).Model(&ComputeContainerPort{}).Where("entry_port > 0").Update("entry_port", 0).Error
}

// deleteComputeContainer is the write of
// AuditedTenantComputeContainers.DeleteComputeContainer.
func (t *TenantStore) deleteComputeContainer(by *Audit, id string) (bool, error) {
	removed := false
	err := t.s.computeContainerWrite(by, t.db(), func(tx *gorm.DB, w *written) error {
		row, err := t.computeContainerRow(t.mark(tx), id)
		if err != nil {
			return err
		}
		if err := settled(tx, id); err != nil {
			return err
		}
		w.changed(t.computeContainerObject(&row))
		if row.MovesFrom != "" {
			removed, err = true, t.abandonMove(tx, w, &row)
		} else {
			removed, err = t.markDeleted(tx, &row)
		}
		w.then(func() {
			if removed {
				t.s.computeContainerDeleted(t.id, id)
			} else {
				t.s.computeContainerChanged(t.id, id, true)
			}
		})
		return err
	})
	if err != nil {
		return false, err
	}
	return removed, nil
}

func (t *TenantStore) markDeleted(tx *gorm.DB, row *ComputeContainer) (bool, error) {
	var nodes int64
	if row.NodeID != 0 {
		if err := tx.Model(&Node{}).Where("id = ?", row.NodeID).Count(&nodes).Error; err != nil {
			return false, err
		}
	}
	if nodes == 0 {
		return true, deleteComputeContainersTx(tx, []string{row.ID})
	}
	row.Desired, row.State, row.Code, row.Message = proto.ComputeContainerDesiredDeleted, proto.ComputeContainerDeleting, "", ""
	row.WaitSince, row.WaitDeadline, row.WaitNodeID, row.UpdatedAt = nil, nil, 0, time.Now().UTC()
	return false, t.saveComputeContainer(tx, row)
}
