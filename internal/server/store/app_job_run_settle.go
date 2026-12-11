package store

import (
	"time"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
)

// settleJobRun brings a run in line with its ranks, inside the transaction
// that changed one (ADR 0146), and returns the change reason to announce:
//
//   - The first rank to fail (the earliest end among the failed ranks) is
//     the run's failure: its code, message and exit code, and FailedRank.
//     While other ranks still run the run is canceling, so their nodes stop
//     them (approw.ChangeJobRunRanks sends every rank its body again).
//   - Once every rank has ended the run ends, releasing every rank's cards:
//     failed when a rank failed, canceled when one was canceled, succeeded
//     when all exited 0. Its exit code is the failed rank's, else rank 0's.
//   - Until then it reads pending while no rank's node took it up, running
//     once every rank has run (StartedAt), pulling in between; a cancel
//     (canceling) stays. When every rank of a multi-node run is ready, the
//     ranks get their bodies again without WaitForRanks
//     (approw.ChangeJobRunRanks).
//
// A run already ended is left alone. Every read is by primary key, and a
// run has at most appspec.MaxJobNodes ranks.
func settleJobRun(tx *gorm.DB, id string, now time.Time) (string, error) {
	var run AppJobRun
	if err := tx.Where("id = ?", id).First(&run).Error; err != nil {
		return "", err
	}
	if proto.AppJobRunFinal(run.State) {
		return approw.ChangeJobRunStatus, nil
	}
	var ranks []AppJobRunRank
	if err := tx.Where("run_id = ?", id).Order("node_rank").Find(&ranks).Error; err != nil {
		return "", err
	}
	if len(ranks) == 0 {
		return approw.ChangeJobRunStatus, nil
	}
	updates := map[string]any{"updated_at": now}
	reason := approw.ChangeJobRunStatus
	failed := run.FailedRank
	if failed == nil {
		if first := firstFailedRank(ranks); first != nil {
			r := first.NodeRank
			failed = &r
			updates["failed_rank"] = r
			updates["code"], updates["message"], updates["exit_code"] = first.Code, first.Message, first.ExitCode
		}
	}
	allFinal, allStarted, allReady, anyTaken, anyCanceled := true, true, true, false, false
	for _, k := range ranks {
		final := proto.AppJobRunFinal(k.State)
		allFinal = allFinal && final
		allStarted = allStarted && k.StartedAt != nil
		allReady = allReady && (final || jobStateRank(k.State) >= jobStateRank(proto.AppJobReady))
		anyTaken = anyTaken || (k.State != proto.AppJobPending && k.State != proto.AppJobWaiting)
		anyCanceled = anyCanceled || k.State == proto.AppJobCanceled
	}
	switch {
	case allFinal:
		state := proto.AppJobSucceeded
		switch {
		case failed != nil:
			state = proto.AppJobFailed
		case anyCanceled:
			state = proto.AppJobCanceled
		}
		updates["state"], updates["finished_at"] = state, now
		if failed == nil {
			updates["code"], updates["message"], updates["exit_code"] = ranks[0].Code, ranks[0].Message, ranks[0].ExitCode
		}
		if run.StartedAt == nil && allStarted {
			updates["started_at"] = now
		}
		if err := releaseJobRunCards(tx, id); err != nil {
			return "", err
		}
	case failed != nil && run.State != proto.AppJobCanceling:
		updates["state"] = proto.AppJobCanceling
		reason = approw.ChangeJobRunRanks
	case run.State == proto.AppJobCanceling:
	default:
		state := proto.AppJobPending
		switch {
		case allStarted:
			state = proto.AppJobRunning
		case anyTaken:
			state = proto.AppJobPulling
		}
		if jobStateRank(state) > jobStateRank(run.State) {
			updates["state"] = state
		}
		if state == proto.AppJobRunning && run.StartedAt == nil {
			updates["started_at"] = now
		}
		if len(ranks) > 1 && allReady && !allStarted {
			reason = approw.ChangeJobRunRanks
		}
	}
	if err := tx.Model(&AppJobRun{}).Where("id = ?", id).Updates(updates).Error; err != nil {
		return "", err
	}
	return reason, nil
}

// firstFailedRank is the failed rank that ended first (the lower rank on a
// tie), nil when none failed.
func firstFailedRank(ranks []AppJobRunRank) *AppJobRunRank {
	var first *AppJobRunRank
	for i := range ranks {
		k := &ranks[i]
		if k.State != proto.AppJobFailed {
			continue
		}
		if first == nil || (k.FinishedAt != nil && first.FinishedAt != nil && k.FinishedAt.Before(*first.FinishedAt)) {
			first = k
		}
	}
	return first
}
