package store

import (
	"errors"
	"time"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/appspec"
	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
)

// jobStateRank orders a rank's states, and a run's: a report never moves
// them back, a final state is never left, and canceling (the server's, a
// run's only) gives way only to a final state.
func jobStateRank(state string) int {
	switch state {
	case proto.AppJobWaiting, proto.AppJobPending:
		return 0
	case proto.AppJobPulling:
		return 1
	case proto.AppJobReady:
		return 2
	case proto.AppJobRunning:
		return 3
	case proto.AppJobCanceling:
		return 4
	case proto.AppJobSucceeded, proto.AppJobFailed, proto.AppJobCanceled:
		return jobStateFinal
	}
	return -1
}

const jobStateFinal = 5

// appJobRankActiveStates are the states of a rank that has not ended.
var appJobRankActiveStates = []string{proto.AppJobWaiting, proto.AppJobPending, proto.AppJobPulling, proto.AppJobReady, proto.AppJobRunning}

// jobRankEnd is the update that ends one rank.
func jobRankEnd(state, code, message string, exitCode *int, now time.Time) map[string]any {
	return map[string]any{
		"state": state, "code": truncate(code, appCodeMax), "message": truncate(message, appJobMessageMax),
		"exit_code": exitCode, "finished_at": now, "updated_at": now,
	}
}

func releaseJobRunCards(tx *gorm.DB, id string) error {
	return tx.Model(&AppJobRunCard{}).Where("run_id = ? AND held", id).Update("held", false).Error
}

// jobRunChange is what a write did to a run, for the announcement after the
// commit.
type jobRunChange struct {
	id     string
	reason string
}

// ApplyAppJobRunStatuses persists a batch of reports in one transaction. A
// report lands on the rank of the run placed on the node that sent it, and
// only when it moves that rank forward (jobStateRank): a late running never
// overwrites an end, and a report of a rank already ended changes nothing.
// A rank's first running records when it started; a final state records its
// end. The run then follows its ranks (settleJobRun): it ends, releasing
// every rank's cards, once every rank has; a rank's failure makes the others
// be canceled; the last rank to be ready lets them all start. The runs it
// changed are announced after the commit.
func (s *Store) ApplyAppJobRunStatuses(reports []approw.JobRunReport) error {
	if len(reports) == 0 {
		return nil
	}
	now := time.Now().UTC()
	// A final report's result file, and a progress file, are checked
	// before the transaction.
	results := make([]*approw.JobRankResult, len(reports))
	progress := make([]*appspec.JobProgress, len(reports))
	for i, r := range reports {
		if proto.AppJobRunFinal(r.Status.State) {
			results[i] = reportedResult(r.Status)
		}
		progress[i] = reportedProgress(r.Status.ProgressFile)
	}
	var changed []jobRunChange
	err := s.db.Transaction(func(tx *gorm.DB) error {
		changed = changed[:0]
		for i, r := range reports {
			st := r.Status
			next := jobStateRank(st.State)
			if next < 0 || st.State == proto.AppJobPending || st.State == proto.AppJobCanceling || st.State == proto.AppJobWaiting {
				continue
			}
			var rank AppJobRunRank
			err := tx.Where("run_id = ? AND node_id = ?", st.ID, r.NodeID).First(&rank).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				continue
			}
			if err != nil {
				return err
			}
			cur := jobStateRank(rank.State)
			if p := progress[i]; p != nil && cur != jobStateFinal && rank.State != proto.AppJobWaiting {
				// Progress alone is written in the batch's transaction and
				// announced to no one: nothing follows a snapshot.
				if err := storeRankProgress(tx, rank.RunID, rank.NodeRank, *p, now); err != nil {
					return err
				}
			}
			if cur == jobStateFinal || next < cur || (next == cur && st.State == rank.State) || rank.State == proto.AppJobWaiting {
				continue
			}
			var updates map[string]any
			if proto.AppJobRunFinal(st.State) {
				updates = jobRankEnd(st.State, st.Code, st.Message, st.ExitCode, now)
			} else {
				updates = map[string]any{"state": st.State, "code": "", "message": truncate(st.Message, appJobMessageMax), "updated_at": now}
			}
			if (st.State == proto.AppJobRunning || (proto.AppJobRunFinal(st.State) && st.ExitCode != nil)) && rank.StartedAt == nil {
				updates["started_at"] = now
			}
			if err := tx.Model(&AppJobRunRank{}).Where("run_id = ? AND node_rank = ?", rank.RunID, rank.NodeRank).Updates(updates).Error; err != nil {
				return err
			}
			if res := results[i]; res != nil {
				if err := storeRankResult(tx, rank.RunID, rank.NodeRank, rank.NodeID, res, now); err != nil {
					return err
				}
			}
			reason, err := settleJobRun(tx, rank.RunID, now)
			if err != nil {
				return err
			}
			changed = append(changed, jobRunChange{id: rank.RunID, reason: reason})
		}
		return nil
	})
	if err != nil {
		return err
	}
	s.announceJobRuns(changed)
	return nil
}

func (s *Store) announceJobRuns(changed []jobRunChange) {
	for _, c := range changed {
		s.publishApp(approw.JobRunKey(c.id), c.reason)
	}
}

// EndAppJobRunRank records an end of one rank the server decides (its node
// lost, its body unrenderable, a cancel its node never had): the rank ends
// in state, and the run follows its ranks as on a report (settleJobRun). A
// rank already ended is left alone. It reports whether it wrote.
func (s *Store) EndAppJobRunRank(id string, rank int, state, code, message string) (bool, error) {
	if !proto.AppJobRunFinal(state) {
		return false, errors.New("not a final job run state: " + state)
	}
	var change *jobRunChange
	err := s.db.Transaction(func(tx *gorm.DB) error {
		change = nil
		now := time.Now().UTC()
		res := tx.Model(&AppJobRunRank{}).Where("run_id = ? AND node_rank = ? AND state IN ?", id, rank, appJobRankActiveStates).
			Updates(jobRankEnd(state, code, message, nil, now))
		if res.Error != nil || res.RowsAffected == 0 {
			return res.Error
		}
		reason, err := settleJobRun(tx, id, now)
		if err != nil {
			return err
		}
		change = &jobRunChange{id: id, reason: reason}
		return nil
	})
	if err != nil || change == nil {
		return false, err
	}
	s.announceJobRuns([]jobRunChange{*change})
	return true, nil
}

// EndAppJobRun records an end of a whole run the server decides (changed
// content, a cancel of a run no node had taken up): every rank that has not
// ended ends in state, the first of them carrying the failure, and the run
// ends with them, releasing its cards, in one transaction. A run already
// ended is left alone. It reports whether it wrote.
func (s *Store) EndAppJobRun(id, state, code, message string) (bool, error) {
	if !proto.AppJobRunFinal(state) {
		return false, errors.New("not a final job run state: " + state)
	}
	wrote := false
	var reason string
	err := s.db.Transaction(func(tx *gorm.DB) error {
		wrote = false
		now := time.Now().UTC()
		var run AppJobRun
		if err := tx.Select("ID", "State").Where("id = ?", id).First(&run).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		if proto.AppJobRunFinal(run.State) {
			return nil
		}
		res := tx.Model(&AppJobRunRank{}).Where("run_id = ? AND state IN ?", id, appJobRankActiveStates).
			Updates(jobRankEnd(state, code, message, nil, now))
		if res.Error != nil {
			return res.Error
		}
		wrote = true
		var err error
		reason, err = settleJobRun(tx, id, now)
		return err
	})
	if err != nil || !wrote {
		return false, err
	}
	s.announceJobRuns([]jobRunChange{{id: id, reason: reason}})
	return true, nil
}

// CancelAppJobRun asks a run to end. A run already ended is returned as it
// is (a cancel is idempotent); one that has not is set canceling, for the
// nodes of its ranks to stop, or canceled at once when immediate (no node
// ever had it), which releases its cards. It reports whether it changed the
// run.
func (s *Store) CancelAppJobRun(id string, immediate bool) (approw.JobRun, bool, error) {
	changed := false
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var err error
		changed, err = cancelJobRunTx(tx, id, immediate, time.Now().UTC())
		return err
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

// cancelJobRunTx is CancelAppJobRun inside tx.
func cancelJobRunTx(tx *gorm.DB, id string, immediate bool, now time.Time) (bool, error) {
	var row AppJobRun
	if err := tx.Select("ID", "State").Where("id = ?", id).First(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return false, errAppRowNotFound
		}
		return false, err
	}
	if proto.AppJobRunFinal(row.State) || (row.State == proto.AppJobCanceling && !immediate) {
		return false, nil
	}
	if immediate {
		if err := tx.Model(&AppJobRunRank{}).Where("run_id = ? AND state IN ?", id, appJobRankActiveStates).
			Updates(jobRankEnd(proto.AppJobCanceled, "", "", nil, now)).Error; err != nil {
			return false, err
		}
		if err := tx.Model(&AppJobRun{}).Where("id = ?", id).Updates(map[string]any{"state": proto.AppJobCanceling, "updated_at": now}).Error; err != nil {
			return false, err
		}
		_, err := settleJobRun(tx, id, now)
		return true, err
	}
	return true, tx.Model(&AppJobRun{}).Where("id = ?", id).
		Updates(map[string]any{"state": proto.AppJobCanceling, "updated_at": now}).Error
}

// DeleteAppJobRun deletes an ended run with its parameters, ranks, cards and results
// and returns it, with its ranks (their nodes remove the containers). A run
// that has not ended is kept (approw.ErrJobRunActive): cancel it first.
func (s *Store) DeleteAppJobRun(id string) (approw.JobRun, error) {
	var out approw.JobRun
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var row AppJobRun
		if err := tx.Where("id = ?", id).First(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return errAppRowNotFound
			}
			return err
		}
		if !proto.AppJobRunFinal(row.State) {
			return approw.ErrJobRunActive
		}
		ranks, err := jobRunRanks(tx, []string{id})
		if err != nil {
			return err
		}
		out = jobRunFromRow(row)
		out.Ranks = ranks[id]
		return deleteJobRunRows(tx, []string{id})
	})
	if err != nil {
		return approw.JobRun{}, err
	}
	s.publishApp(approw.JobRunKey(id), approw.ChangeJobRunDeleted)
	return out, nil
}

// DeleteAppInstanceWithRuns removes an instance, as DeleteAppInstance does,
// and its ended runs, in one transaction; an instance with a run that has
// not ended is kept (approw.ErrInstanceHasActiveRuns). It returns the
// removed instance and its deleted runs, with the nodes of their ranks
// (which remove the containers).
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
		for _, r := range rows {
			if !proto.AppJobRunFinal(r.State) {
				return approw.ErrInstanceHasActiveRuns
			}
		}
		pruned, ids, err := prunedRuns(tx, rows)
		if err != nil {
			return err
		}
		runs = pruned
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
