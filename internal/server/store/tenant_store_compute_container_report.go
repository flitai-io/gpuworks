package store

import (
	"errors"
	"slices"
	"time"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
)

// reported is what a node's report makes of a compute container's row, worked out
// without writing, so that a report saying nothing new costs no transaction.
type reported struct {
	row ComputeContainer
	// gone: the node removed a compute container that was being deleted.
	gone bool
	// release: the node no longer needs what the compute container holds.
	release bool
	// saved is the successful snapshot to register, nil for none.
	saved *ccrow.SnapshotReport
}

func applyReport(row ComputeContainer, r ccrow.Report, now time.Time) reported {
	out := reported{row: row}
	if row.NodeID != r.NodeID {
		return out
	}
	if row.Desired == proto.ComputeContainerDesiredDeleted {
		out.gone = r.Removed
		return out
	}
	out.saved = applySnapshotOutcome(&out.row, r.Snapshot)
	out.release = applyReportedState(&out.row, r, now)
	return out
}

func (o reported) changes(row ComputeContainer) bool { return o.gone || o.row != row }

// bodyChanged says whether what the node is told of row changed with o.
func (o reported) bodyChanged(row ComputeContainer) bool {
	return o.row.Desired != row.Desired || o.row.Created != row.Created || o.row.SnapshotState != row.SnapshotState
}

// applyComputeContainerReport writes what report r makes of a compute container
// of the tenant, read again in the writing transaction.
func (t *TenantStore) applyComputeContainerReport(r ccrow.Report) error {
	var out reported
	var before ComputeContainer
	var savedImage string
	var ready []string // the members of its set, once all may start
	err := t.db().Transaction(func(tx *gorm.DB) error {
		row, err := t.computeContainerRow(t.mark(tx), r.ID)
		if errors.Is(err, ccrow.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		before, out = row, applyReport(row, r, time.Now().UTC())
		switch {
		case !out.changes(row):
			return nil
		case out.gone:
			return deleteComputeContainersTx(tx, []string{row.ID})
		}
		if out.saved != nil {
			if savedImage, err = t.registerSavedImage(tx, &out.row, out.saved); err != nil {
				return err
			}
		}
		if out.row.Created && !row.Created && proto.IsComputeContainerImage(row.Image) {
			// Deleting the image asks the nodes known to hold it. The node's own
			// list of images comes later, and the image may be deleted by then.
			if err := reconcileImagePresence(tx, row.NodeID, []proto.ImagePresence{{ImageRef: row.Image, Present: true}}); err != nil {
				return err
			}
		}
		if out.release {
			if err := t.releaseComputeContainer(tx, row.ID); err != nil {
				return err
			}
		}
		out.row.UpdatedAt = time.Now().UTC()
		if err := t.saveComputeContainer(tx, &out.row); err != nil {
			return err
		}
		if out.row.State == proto.ComputeContainerPrepared && out.row.SetID != "" {
			ready, err = t.preparedSet(tx, out.row.SetID)
		}
		return err
	})
	if err != nil || !out.changes(before) {
		return err
	}
	if out.gone {
		t.s.computeContainerDeleted(t.id, r.ID)
		return nil
	}
	t.s.computeContainerChanged(t.id, r.ID, out.bodyChanged(before))
	for _, id := range ready {
		t.s.publishOwned(t.id, ccrow.TopicDesired, id, ccrow.ChangeUpdated)
	}
	if savedImage != "" {
		t.s.Bus.PublishChange("image", savedImage, "created")
	}
	return nil
}

// observedStates are what a node may say of a container that is to run.
var observedStates = []string{proto.ComputeContainerPending, proto.ComputeContainerPulling, proto.ComputeContainerPrepared, proto.ComputeContainerStarting,
	proto.ComputeContainerRunning, proto.ComputeContainerStopping, proto.ComputeContainerSnapshotting}

// applyReportedState moves row by the report and says whether the node no
// longer needs what the compute container holds.
func applyReportedState(row *ComputeContainer, r ccrow.Report, now time.Time) (release bool) {
	stale := r.Start < row.StartSeq ||
		(r.Generation != 0 && r.Generation < row.Generation) || (r.Binding != 0 && r.Binding < row.Binding)
	if stale {
		return false
	}
	if r.Container && r.Generation == row.Generation {
		row.Created = true
	}
	switch {
	case row.State == proto.ComputeContainerWaiting:
		return false
	case r.State == proto.ComputeContainerFailed:
		if row.State != r.State {
			row.StoppedAt = &now
		}
		row.State, row.Code, row.Message = r.State, r.Code, r.Message
		row.Desired = proto.ComputeContainerDesiredStopped
		row.IdleSince, row.KeepUntil = nil, nil
		return true
	case row.Desired == proto.ComputeContainerDesiredStopped:
		return applyWhileStopping(row, r, now)
	case slices.Contains(observedStates, r.State):
		// Saving an image of a running container does not start it again.
		saved := row.State == proto.ComputeContainerSnapshotting && row.StartedAt != nil && row.StoppedAt == nil
		if r.State == proto.ComputeContainerRunning && row.State != r.State && !saved {
			row.StartedAt, row.StoppedAt = &now, nil
		}
		row.State, row.Code, row.Message = r.State, r.Code, r.Message
	}
	return false
}

// applyWhileStopping is applyReportedState of a compute container that is to be
// stopped: only its being stopped, or the snapshot of a stopped one, counts.
func applyWhileStopping(row *ComputeContainer, r ccrow.Report, now time.Time) bool {
	switch r.State {
	case proto.ComputeContainerStopped:
		if row.State != proto.ComputeContainerStopped && row.State != proto.ComputeContainerFailed {
			row.State, row.StoppedAt = r.State, &now
		}
		// An empty code keeps why it was asked to stop.
		if r.Code != "" && row.State != proto.ComputeContainerFailed {
			row.Code, row.Message = r.Code, r.Message
		}
		return true
	case proto.ComputeContainerSnapshotting:
		if row.State == proto.ComputeContainerStopped {
			row.State = r.State
		}
	}
	return false
}
