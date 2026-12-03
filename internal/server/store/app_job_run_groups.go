package store

import (
	"time"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/appspec"
	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
)

// Run groups (docs/how-to/run-apps.md "Run groups"): a name an app gives
// several runs of one instance, to list, cancel and summarize them
// together. The platform attaches no order to a group's runs.

// groupRuns reads the runs of one group of an instance (ID and state; the
// creation and end times when full): one walk of idx_app_job_runs_group.
func groupRuns(db *gorm.DB, instanceID, group string, full bool) ([]AppJobRun, error) {
	fields := []string{"ID", "State"}
	if full {
		fields = append(fields, "CreatedAt", "FinishedAt")
	}
	var rows []AppJobRun
	err := db.Select(fields).Where("instance_id = ? AND group_name = ?", instanceID, group).Order("created_at, id").Find(&rows).Error
	return rows, err
}

// ActiveAppJobRunsInGroup are the IDs of a group's runs that have not ended,
// with their ranks, for the caller to tell which ones no node ever had.
func (s *Store) ActiveAppJobRunsInGroup(instanceID, group string) ([]approw.JobRun, error) {
	rows, err := groupRuns(s.reader(), instanceID, group, false)
	if err != nil {
		return nil, err
	}
	var active []string
	byID := map[string]AppJobRun{}
	for _, r := range rows {
		if !proto.AppJobRunFinal(r.State) {
			active = append(active, r.ID)
			byID[r.ID] = r
		}
	}
	if len(active) == 0 {
		return nil, nil
	}
	ranks, err := jobRunRanks(s.reader(), active)
	if err != nil {
		return nil, err
	}
	out := make([]approw.JobRun, 0, len(active))
	for _, id := range active {
		out = append(out, approw.JobRun{ID: id, State: byID[id].State, Ranks: ranks[id]})
	}
	return out, nil
}

// CancelAppJobRuns cancels runs of one instance in one transaction, each as
// CancelAppJobRun does (immediate says which ones no node ever had); a run
// of another instance, or one that is gone, is left alone. It returns the
// IDs of the runs it changed.
func (s *Store) CancelAppJobRuns(instanceID string, ids []string, immediate map[string]bool) ([]string, error) {
	var changed []string
	err := s.db.Transaction(func(tx *gorm.DB) error {
		changed = nil
		var mine []string
		if err := tx.Model(&AppJobRun{}).Where("instance_id = ? AND id IN ?", instanceID, ids).Order("id").Pluck("id", &mine).Error; err != nil {
			return err
		}
		now := time.Now().UTC()
		for _, id := range mine {
			did, err := cancelJobRunTx(tx, id, immediate[id], now)
			if err != nil {
				return err
			}
			if did {
				changed = append(changed, id)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, id := range changed {
		s.publishApp(approw.JobRunKey(id), approw.ChangeJobRunCanceled)
	}
	return changed, nil
}

// AppJobRunGroup summarizes one group of an instance, or ErrNotFound when
// it has no run.
func (s *Store) AppJobRunGroup(instanceID, group string) (approw.JobRunGroup, error) {
	rows, err := groupRuns(s.reader(), instanceID, group, true)
	if err != nil {
		return approw.JobRunGroup{}, err
	}
	if len(rows) == 0 {
		return approw.JobRunGroup{}, errAppRowNotFound
	}
	out := approw.JobRunGroup{Name: group, Counts: map[string]int{}, FirstCreated: rows[0].CreatedAt.UTC(), LastCreated: rows[len(rows)-1].CreatedAt.UTC()}
	out.RunIDs = make([]string, 0, len(rows))
	for _, r := range rows {
		out.RunIDs = append(out.RunIDs, r.ID)
		out.Counts[r.State]++
		if r.FinishedAt != nil && (out.LastFinished == nil || r.FinishedAt.After(*out.LastFinished)) {
			at := r.FinishedAt.UTC()
			out.LastFinished = &at
		}
	}
	verdicts, err := groupVerdicts(s.reader(), instanceID, group)
	if err != nil {
		return approw.JobRunGroup{}, err
	}
	out.Verdicts = verdicts
	return out, nil
}

// groupVerdicts counts the ended runs of a group by their result's verdict
// (a run's is the worst of its ranks' taken files; a run that reported none
// is not counted): one walk of idx_app_job_runs_group joined to the results
// by their primary key.
func groupVerdicts(db *gorm.DB, instanceID, group string) (map[string]int, error) {
	var rows []struct {
		RunID   string
		Verdict string
	}
	err := db.Table("app_job_run_results AS r").Select("r.run_id, r.verdict").
		Joins("JOIN app_job_runs AS j ON j.id = r.run_id").
		Where("j.instance_id = ? AND j.group_name = ? AND j.state IN ? AND r.verdict <> ''", instanceID, group,
			[]string{proto.AppJobSucceeded, proto.AppJobFailed, proto.AppJobCanceled}).
		Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	byRun := map[string]string{}
	for _, r := range rows {
		byRun[r.RunID] = appspec.WorstVerdict(byRun[r.RunID], r.Verdict)
	}
	out := map[string]int{}
	for _, v := range byRun {
		out[v]++
	}
	return out, nil
}

// ActiveAppJobRunsVia counts the runs of an instance created via via that
// have not ended: what bounds the runs an app has running at once.
func (s *Store) ActiveAppJobRunsVia(instanceID, via string) (int, error) {
	var n int64
	err := s.reader().Model(&AppJobRun{}).
		Where("instance_id = ? AND created_via = ? AND state IN ?", instanceID, via, appJobActiveStates).Count(&n).Error
	return int(n), err
}

// AppUsername is the name of the account a run was created for (the
// platform's one tenant, as every app read is), "" with ErrNotFound for one
// that is gone.
func (s *Store) AppUsername(id uint) (string, error) {
	u, err := s.UserByID(id)
	if err != nil {
		return "", appNotFound(err)
	}
	return u.Username, nil
}
