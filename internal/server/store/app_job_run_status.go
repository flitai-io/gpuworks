package store

import (
	"errors"
	"time"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
)

// jobStateRank orders a run's states: a report never moves a run back, a
// final state is never left, and canceling (the server's) gives way only to
// a final state.
func jobStateRank(state string) int {
	switch state {
	case proto.AppJobPending:
		return 0
	case proto.AppJobPulling:
		return 1
	case proto.AppJobRunning:
		return 2
	case proto.AppJobCanceling:
		return 3
	case proto.AppJobSucceeded, proto.AppJobFailed, proto.AppJobCanceled:
		return 4
	}
	return -1
}

// jobRunEnd is the update that ends a run, and releaseJobRunCards lets its
// cards go: both in the transaction that records the end, so a card is
// placeable again exactly when its run reads ended.
func jobRunEnd(state, code, message string, exitCode *int, now time.Time) map[string]any {
	return map[string]any{
		"state": state, "code": truncate(code, appCodeMax), "message": truncate(message, appJobMessageMax),
		"exit_code": exitCode, "finished_at": now, "updated_at": now,
	}
}

func releaseJobRunCards(tx *gorm.DB, id string) error {
	return tx.Model(&AppJobRunCard{}).Where("run_id = ? AND held", id).Update("held", false).Error
}

// ApplyAppJobRunStatuses persists a batch of reports in one transaction. A
// report lands only on a run placed on the node that sent it, only when it
// moves the run forward (jobStateRank): a late running never overwrites an
// end, and a report of a run already ended changes nothing. A run's first
// running records when it started; a final state records its end and
// releases its cards. The runs it changed are announced after the commit.
func (s *Store) ApplyAppJobRunStatuses(reports []approw.JobRunReport) error {
	if len(reports) == 0 {
		return nil
	}
	now := time.Now().UTC()
	var changed []string
	err := s.db.Transaction(func(tx *gorm.DB) error {
		changed = changed[:0]
		for _, r := range reports {
			st := r.Status
			next := jobStateRank(st.State)
			if next < 0 || st.State == proto.AppJobPending || st.State == proto.AppJobCanceling {
				continue
			}
			var row AppJobRun
			err := tx.Select("ID", "NodeID", "State", "StartedAt").Where("id = ?", st.ID).First(&row).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				continue
			}
			if err != nil {
				return err
			}
			cur := jobStateRank(row.State)
			if row.NodeID != r.NodeID || cur == 4 || next < cur || (next == cur && st.State == row.State) {
				continue
			}
			if row.State == proto.AppJobCanceling && next < 4 {
				continue
			}
			var updates map[string]any
			if proto.AppJobRunFinal(st.State) {
				updates = jobRunEnd(st.State, st.Code, st.Message, st.ExitCode, now)
				if err := releaseJobRunCards(tx, row.ID); err != nil {
					return err
				}
			} else {
				updates = map[string]any{"state": st.State, "code": "", "message": truncate(st.Message, appJobMessageMax), "updated_at": now}
			}
			if st.State == proto.AppJobRunning || (proto.AppJobRunFinal(st.State) && st.ExitCode != nil) {
				if row.StartedAt == nil {
					updates["started_at"] = now
				}
			}
			if err := tx.Model(&AppJobRun{}).Where("id = ?", row.ID).Updates(updates).Error; err != nil {
				return err
			}
			changed = append(changed, row.ID)
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, id := range changed {
		s.publishApp(approw.JobRunKey(id), approw.ChangeJobRunStatus)
	}
	return nil
}

// EndAppJobRun records an end the server decides (a lost node, changed
// content, a cancel of a run its node never had) and releases the cards, in
// one transaction; a run already ended is left alone. It reports whether it
// wrote.
func (s *Store) EndAppJobRun(id, state, code, message string) (bool, error) {
	if !proto.AppJobRunFinal(state) {
		return false, errors.New("not a final job run state: " + state)
	}
	wrote := false
	err := s.db.Transaction(func(tx *gorm.DB) error {
		res := tx.Model(&AppJobRun{}).Where("id = ? AND state IN ?", id, appJobActiveStates).
			Updates(jobRunEnd(state, code, message, nil, time.Now().UTC()))
		if res.Error != nil || res.RowsAffected == 0 {
			return res.Error
		}
		wrote = true
		return releaseJobRunCards(tx, id)
	})
	if err != nil {
		return false, err
	}
	if wrote {
		s.publishApp(approw.JobRunKey(id), approw.ChangeJobRunStatus)
	}
	return wrote, nil
}

// CancelAppJobRun asks a run to end. A run already ended is returned as it
// is (a cancel is idempotent); one that has not is set canceling, for its
// node to stop, or canceled at once when immediate (its node never had it),
// which releases its cards. It reports whether it changed the run.
func (s *Store) CancelAppJobRun(id string, immediate bool) (approw.JobRun, bool, error) {
	changed := false
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var row AppJobRun
		if err := tx.Select("ID", "State").Where("id = ?", id).First(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return errAppRowNotFound
			}
			return err
		}
		if proto.AppJobRunFinal(row.State) || (row.State == proto.AppJobCanceling && !immediate) {
			return nil
		}
		changed = true
		now := time.Now().UTC()
		if immediate {
			if err := tx.Model(&AppJobRun{}).Where("id = ?", id).Updates(jobRunEnd(proto.AppJobCanceled, "", "", nil, now)).Error; err != nil {
				return err
			}
			return releaseJobRunCards(tx, id)
		}
		return tx.Model(&AppJobRun{}).Where("id = ?", id).
			Updates(map[string]any{"state": proto.AppJobCanceling, "updated_at": now}).Error
	})
	if err != nil {
		return approw.JobRun{}, false, err
	}
	if changed {
		s.publishApp(approw.JobRunKey(id), approw.ChangeJobRunCanceled)
	}
	run, err := s.AppJobRunByID(id)
	return run, changed, err
}

// DeleteAppJobRun deletes an ended run with its parameters and cards and
// returns it (its node removes the container). A run that has not ended is
// kept (approw.ErrJobRunActive): cancel it first.
func (s *Store) DeleteAppJobRun(id string) (approw.JobRun, error) {
	var row AppJobRun
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("id = ?", id).First(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return errAppRowNotFound
			}
			return err
		}
		if !proto.AppJobRunFinal(row.State) {
			return approw.ErrJobRunActive
		}
		return deleteJobRunRows(tx, []string{id})
	})
	if err != nil {
		return approw.JobRun{}, err
	}
	s.publishApp(approw.JobRunKey(id), approw.ChangeJobRunDeleted)
	return jobRunFromRow(row), nil
}

// DeleteAppInstanceWithRuns removes an instance, as DeleteAppInstance does,
// and its ended runs, in one transaction; an instance with a run that has
// not ended is kept (approw.ErrInstanceHasActiveRuns). It returns the
// removed instance and its deleted runs (their nodes remove the
// containers).
func (s *Store) DeleteAppInstanceWithRuns(id string) (approw.Instance, []approw.PrunedJobRun, error) {
	var row AppInstance
	var prefix string
	var runs []approw.PrunedJobRun
	err := s.db.Transaction(func(tx *gorm.DB) error {
		runs = nil
		if err := tx.Where("id = ?", id).First(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return errAppRowNotFound
			}
			return err
		}
		var rows []AppJobRun
		if err := tx.Select("ID", "NodeID", "State").Where("instance_id = ?", id).Find(&rows).Error; err != nil {
			return err
		}
		ids := make([]string, 0, len(rows))
		for _, r := range rows {
			if !proto.AppJobRunFinal(r.State) {
				return approw.ErrInstanceHasActiveRuns
			}
			ids = append(ids, r.ID)
			runs = append(runs, approw.PrunedJobRun{ID: r.ID, NodeID: r.NodeID})
		}
		if err := deleteJobRunRows(tx, ids); err != nil {
			return err
		}
		p, err := revokeAppKey(tx, row.GatewayKeyID, time.Now().UTC())
		if err != nil {
			return err
		}
		prefix = p
		return tx.Where("id = ?", id).Delete(&AppInstance{}).Error
	})
	if err != nil {
		return approw.Instance{}, nil, err
	}
	s.forgetAppKey(prefix)
	for _, r := range runs {
		s.publishApp(approw.JobRunKey(r.ID), approw.ChangeJobRunDeleted)
	}
	s.publishApp(id, approw.ChangeDeleted)
	return instanceFromRow(row), runs, nil
}

// AppNodeLastSeen is when a node's agent was last seen, nil when never: one
// read by primary key, for the sweep of runs on lost nodes.
func (s *Store) AppNodeLastSeen(nodeID uint) (*time.Time, error) {
	var n Node
	if err := s.reader().Select("ID", "LastSeenAt").Where("id = ?", nodeID).First(&n).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errAppRowNotFound
		}
		return nil, err
	}
	return n.LastSeenAt, nil
}
