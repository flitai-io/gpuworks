package store

import (
	"errors"
	"time"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
)

// Waiting runs (ADR 0149, approw.MaxWaitingRuns): a run created with a wait
// whose cards are not available is stored waiting and holds nothing; the
// service claims for it later (ClaimWaitingAppJobRun), oldest first. Every
// claim treats the cards an earlier waiting run wants on the same node as
// busy (approw.CardBusyQueued), inside its transaction: a rank that names
// cards wants those, a rank that picks by rule wants every card of its node.
// The reads are node-scoped (the partial index idx_app_job_run_ranks_waiting)
// or over the waiting runs alone (idx_app_job_runs_waiting).

// waitingState selects the waiting runs and ranks. It is written as a
// literal, the partial indexes' own WHERE, and the reads name the index
// (waitingRuns, waitingRanks): the state index would read every waiting
// run and sort them, the node index every rank of the node.
const (
	waitingState = "state = '" + proto.AppJobWaiting + "'"
	waitingRuns  = "app_job_runs INDEXED BY idx_app_job_runs_waiting"
	waitingRanks = "app_job_run_ranks INDEXED BY idx_app_job_run_ranks_waiting"
)

// runOrder is where a run stands among the waiting runs: by creation, then
// ID. A nil order is a new run, after every waiting one.
type runOrder struct {
	createdAt time.Time
	id        string
}

func (o *runOrder) after(createdAt time.Time, id string) bool {
	if o == nil {
		return true
	}
	return createdAt.Before(o.createdAt) || (createdAt.Equal(o.createdAt) && id < o.id)
}

// markQueued marks the idle cards of node that a waiting run earlier than
// order wants busy (approw.CardBusyQueued).
func markQueued(tx *gorm.DB, nodeID uint, order *runOrder, cards []approw.NodeCard) error {
	all, named, err := queuedCards(tx, nodeID, order)
	if err != nil || (!all && len(named) == 0) {
		return err
	}
	for i := range cards {
		if cards[i].Busy == "" && (all || named[cards[i].Index]) {
			cards[i].Busy = approw.CardBusyQueued
		}
	}
	return nil
}

// queuedCards are the cards of a node the waiting runs before order want:
// all of them when one of those picks by rule there, else the ones they
// name.
func queuedCards(tx *gorm.DB, nodeID uint, order *runOrder) (bool, map[int]bool, error) {
	var ranks []AppJobRunRank
	if err := tx.Table(waitingRanks).Select("run_id", "node_rank", "rule").Where("node_id = ? AND "+waitingState, nodeID).Find(&ranks).Error; err != nil {
		return false, nil, err
	}
	// The waiting workspaces of the node queue with the runs, by when they
	// began to wait (ADR 0150): one queue per card for both.
	all, named, err := queuedWorkspaceCards(tx, nodeID, order)
	if err != nil || all {
		return all, nil, err
	}
	if len(ranks) == 0 {
		return false, named, nil
	}
	ids := make([]string, 0, len(ranks))
	for _, k := range ranks {
		ids = append(ids, k.RunID)
	}
	var runs []AppJobRun
	if err := tx.Select("ID", "CreatedAt").Where("id IN ?", ids).Find(&runs).Error; err != nil {
		return false, nil, err
	}
	earlier := map[string]bool{}
	for _, r := range runs {
		if order == nil || (r.ID != order.id && order.after(r.CreatedAt, r.ID)) {
			earlier[r.ID] = true
		}
	}
	var namedRuns []string
	for _, k := range ranks {
		if !earlier[k.RunID] {
			continue
		}
		if k.Rule != "" {
			return true, nil, nil
		}
		namedRuns = append(namedRuns, k.RunID)
	}
	if len(namedRuns) == 0 {
		return false, named, nil
	}
	var indexes []int
	if err := tx.Model(&AppJobRunCard{}).Where("run_id IN ? AND node_id = ?", namedRuns, nodeID).Pluck("gpu_index", &indexes).Error; err != nil {
		return false, nil, err
	}
	for _, i := range indexes {
		named[i] = true
	}
	return false, named, nil
}

// waitable reports whether a claim's refusal may pass with time: a card
// that is busy (not missing, not one the job cannot use), too few idle
// cards, or ranks that resolved to different counts.
func waitable(err error) bool {
	var busy *approw.CardClaimError
	var short *approw.CardsShortError
	var mismatch *approw.RankCardsMismatchError
	switch {
	case errors.As(err, &busy):
		return busy.Reason != approw.CardMissing && busy.Reason != approw.CardVendor && busy.Reason != approw.CardMemory
	case errors.As(err, &short), errors.As(err, &mismatch):
		return true
	}
	return false
}

// checkWaitLimits refuses one more waiting run past the caps: the waiting
// runs are read through their partial index, at most MaxWaitingRuns rows.
func checkWaitLimits(tx *gorm.DB, instanceID string) error {
	var instances []string
	if err := tx.Table(waitingRuns).Where(waitingState).Limit(approw.MaxWaitingRuns).Pluck("instance_id", &instances).Error; err != nil {
		return err
	}
	if len(instances) >= approw.MaxWaitingRuns {
		return &approw.WaitLimitError{Scope: approw.WaitScopePlatform, Limit: approw.MaxWaitingRuns}
	}
	own := 0
	for _, id := range instances {
		if id == instanceID {
			own++
		}
	}
	if own >= approw.MaxWaitingRunsPerInstance {
		return &approw.WaitLimitError{Scope: approw.WaitScopeInstance, Limit: approw.MaxWaitingRunsPerInstance}
	}
	return nil
}

// waitingCards are the card rows of a waiting run: the cards its ranks
// name, not held.
func waitingCards(runID string, ranks []approw.NewJobRank) []AppJobRunCard {
	var out []AppJobRunCard
	for rank, want := range ranks {
		for _, c := range want.Cards {
			out = append(out, AppJobRunCard{RunID: runID, NodeRank: rank, GPUIndex: c.Index, NodeID: want.NodeID, Holder: approw.HolderJobRun})
		}
	}
	return out
}

// WaitingAppJobRuns are the waiting runs, oldest first, at most limit, with
// their ranks (rules included) and named cards: one walk of the partial
// index idx_app_job_runs_waiting, then the ranks and cards by run ID.
func (s *Store) WaitingAppJobRuns(limit int) ([]approw.JobRun, error) {
	var rows []AppJobRun
	if err := s.db.Table(waitingRuns).Where(waitingState).Order("created_at, id").Limit(limit).Find(&rows).Error; err != nil {
		return nil, err
	}
	return fillJobRuns(s.db, rows)
}

// ClaimWaitingAppJobRun claims the cards of waiting run in.ID, as creating
// it would have: every rank's cards (named or by rule, as in.Ranks say;
// the service rebuilds them from the run and its job), its ports and the
// models its ranks read, in one transaction that treats cards the waiting
// runs before it want as busy. The run then reads pending and is announced
// as created (its nodes get it). A refusal leaves it waiting and returns
// why (the claim's errors); a run that is no longer waiting is
// approw.ErrNotWaiting.
func (s *Store) ClaimWaitingAppJobRun(in approw.NewJobRun) (approw.JobRun, error) {
	now := time.Now().UTC()
	ranks := newRanks(in)
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var row AppJobRun
		if err := tx.Where("id = ?", in.ID).First(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return errAppRowNotFound
			}
			return err
		}
		if row.State != proto.AppJobWaiting {
			return approw.ErrNotWaiting
		}
		if err := checkRunPorts(tx, row.NodeID, in.MasterPort, ranks); err != nil {
			return err
		}
		cards, perRank, err := claimRanks(tx, in.ID, ranks, &runOrder{createdAt: row.CreatedAt, id: row.ID})
		if err != nil {
			return err
		}
		if err := tx.Where("run_id = ?", in.ID).Delete(&AppJobRunCard{}).Error; err != nil {
			return err
		}
		for i := range cards {
			if err := tx.Create(&cards[i]).Error; err != nil {
				return err
			}
		}
		for rank, want := range ranks {
			if err := tx.Model(&AppJobRunRank{}).Where("run_id = ? AND node_rank = ?", in.ID, rank).
				Updates(map[string]any{"state": proto.AppJobPending, "endpoint_port": want.EndpointPort, "updated_at": now}).Error; err != nil {
				return err
			}
			if err := storeRankModels(tx, in.ID, rank, want.Models); err != nil {
				return err
			}
		}
		return tx.Model(&AppJobRun{}).Where("id = ?", in.ID).Updates(map[string]any{
			"state": proto.AppJobPending, "gpu_count": perRank, "master_port": in.MasterPort, "updated_at": now,
		}).Error
	})
	if err != nil {
		return approw.JobRun{}, err
	}
	s.publishApp(approw.JobRunKey(in.ID), approw.ChangeJobRunCreated)
	return s.AppJobRunByID(in.ID)
}

// AppJobRunWaitBlocker says why waiting run in.ID cannot claim its cards
// now: the claim's refusal, as ClaimWaitingAppJobRun would meet it, read
// with reads alone (nil when it could claim now: its turn comes with the
// next pass).
func (s *Store) AppJobRunWaitBlocker(in approw.NewJobRun, createdAt time.Time) error {
	_, _, err := claimRanks(s.reader(), in.ID, newRanks(in), &runOrder{createdAt: createdAt, id: in.ID})
	return err
}
