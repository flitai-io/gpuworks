package store

import (
	"sort"
	"time"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
)

// Retention of an instance's runs (approw.MaxFinishedJobRuns,
// approw.MaxJobRunsPerInstance): runs go a whole group at a time, so an app
// that reads a group back never finds part of it gone. A run outside any
// group is a group of its own.

// retainedRun is what retention reads of a run.
type retainedRun struct {
	ID         string
	NodeID     uint
	GroupName  string
	State      string
	CreatedAt  time.Time
	FinishedAt *time.Time
}

// runUnit is the runs retention keeps or deletes together.
type runUnit struct {
	runs     []retainedRun
	newest   time.Time
	finished bool
}

// pruneJobRuns deletes an instance's runs retention no longer keeps, with
// everything that belongs to them, and returns them with their nodes.
// Walking the instance's groups newest first, it keeps every group with a
// run that has not ended, and finished groups while fewer than
// approw.MaxFinishedJobRuns finished runs are kept (the group that crosses
// the limit is kept whole); then, while the instance would keep more than
// approw.MaxJobRunsPerInstance runs, it deletes the oldest finished groups
// it kept. One read of the instance's runs through
// idx_app_job_runs_instance, bounded by this very retention.
func pruneJobRuns(tx *gorm.DB, instanceID string) ([]approw.PrunedJobRun, error) {
	var rows []AppJobRun
	err := tx.Select("ID", "NodeID", "GroupName", "State", "CreatedAt", "FinishedAt").
		Where("instance_id = ?", instanceID).Order("created_at DESC, id DESC").Find(&rows).Error
	if err != nil || len(rows) <= approw.MaxFinishedJobRuns {
		return nil, err
	}
	runs := make([]retainedRun, 0, len(rows))
	for _, r := range rows {
		runs = append(runs, retainedRun{ID: r.ID, NodeID: r.NodeID, GroupName: r.GroupName, State: r.State, CreatedAt: r.CreatedAt, FinishedAt: r.FinishedAt})
	}
	doomed := runsToPrune(runs, approw.MaxFinishedJobRuns, approw.MaxJobRunsPerInstance)
	if len(doomed) == 0 {
		return nil, nil
	}
	var old []AppJobRun
	for _, r := range doomed {
		old = append(old, AppJobRun{ID: r.ID, NodeID: r.NodeID})
	}
	out, ids, err := prunedRuns(tx, old)
	if err != nil {
		return nil, err
	}
	if err := deleteJobRunRows(tx, ids); err != nil {
		return nil, err
	}
	return out, nil
}

// runsToPrune is pruneJobRuns' rule over an instance's runs, newest first.
func runsToPrune(runs []retainedRun, keepFinished, keepAll int) []retainedRun {
	units := map[string]*runUnit{}
	var order []*runUnit
	for _, r := range runs {
		key := "group:" + r.GroupName
		if r.GroupName == "" {
			key = "run:" + r.ID
		}
		u, ok := units[key]
		if !ok {
			u = &runUnit{newest: r.CreatedAt, finished: true}
			units[key] = u
			order = append(order, u)
		}
		u.runs = append(u.runs, r)
		u.finished = u.finished && proto.AppJobRunFinal(r.State)
		if r.CreatedAt.After(u.newest) {
			u.newest = r.CreatedAt
		}
	}
	sort.SliceStable(order, func(i, j int) bool { return order[i].newest.After(order[j].newest) })
	var kept []*runUnit
	var doomed []retainedRun
	keptFinished, keptAll := 0, 0
	for _, u := range order {
		switch {
		case !u.finished:
		case keptFinished < keepFinished:
			keptFinished += len(u.runs)
		default:
			doomed = append(doomed, u.runs...)
			continue
		}
		kept = append(kept, u)
		keptAll += len(u.runs)
	}
	for i := len(kept) - 1; i >= 0 && keptAll > keepAll; i-- {
		if u := kept[i]; u.finished {
			doomed = append(doomed, u.runs...)
			keptAll -= len(u.runs)
		}
	}
	return doomed
}

// prunedRuns are runs about to be deleted with the nodes of their ranks.
func prunedRuns(tx *gorm.DB, rows []AppJobRun) ([]approw.PrunedJobRun, []string, error) {
	ids := make([]string, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r.ID)
	}
	ranks, err := jobRunRanks(tx, ids)
	if err != nil {
		return nil, nil, err
	}
	out := make([]approw.PrunedJobRun, 0, len(rows))
	for _, r := range rows {
		p := approw.PrunedJobRun{ID: r.ID, NodeID: r.NodeID}
		for _, k := range ranks[r.ID] {
			p.NodeIDs = append(p.NodeIDs, k.NodeID)
		}
		if len(p.NodeIDs) == 0 {
			p.NodeIDs = []uint{r.NodeID}
		}
		out = append(out, p)
	}
	return out, ids, nil
}

// deleteJobRunRows deletes runs with their parameters, cards, ranks and
// results, in batches the SQL variable limit allows.
func deleteJobRunRows(tx *gorm.DB, ids []string) error {
	for len(ids) > 0 {
		batch := ids[:min(len(ids), 500)]
		ids = ids[len(batch):]
		for _, model := range []any{&AppJobRunParam{}, &AppJobRunCard{}, &AppJobRunRank{}, &AppJobRunResult{}, &AppJobRunCheck{}, &AppJobRunCheckValue{},
			&AppJobRunProgressMetric{}, &AppJobRunModel{}} {
			if err := tx.Where("run_id IN ?", batch).Delete(model).Error; err != nil {
				return err
			}
		}
		if err := tx.Where("id IN ?", batch).Delete(&AppJobRun{}).Error; err != nil {
			return err
		}
	}
	return nil
}
