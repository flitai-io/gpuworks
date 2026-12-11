package store

import (
	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
)

// appJobRunDeletion is what deleteAppJobRunsTx deleted.
type appJobRunDeletion struct {
	// rows are the deleted runs, in the order asked.
	rows []AppJobRun
	// ranks are each deleted run's ranks, without their cards.
	ranks map[string][]approw.JobRank
	// instanceOf is each deleted run's instance.
	instanceOf map[string]string
}

// pruned is the deleted runs with the nodes of their ranks (rank 0's node
// for a run that has none), whose containers go.
func (d appJobRunDeletion) pruned() []approw.PrunedJobRun {
	out := make([]approw.PrunedJobRun, 0, len(d.rows))
	for _, r := range d.rows {
		p := approw.PrunedJobRun{ID: r.ID, NodeID: r.NodeID}
		for _, k := range d.ranks[r.ID] {
			p.NodeIDs = append(p.NodeIDs, k.NodeID)
		}
		if len(p.NodeIDs) == 0 {
			p.NodeIDs = []uint{r.NodeID}
		}
		out = append(out, p)
	}
	return out
}

// appJobRunTables are the tables that hold a run's rows by run_id, the
// leaves its deletion removes before the run.
var appJobRunTables = []any{&AppJobRunParam{}, &AppJobRunCard{}, &AppJobRunRank{}, &AppJobRunResult{}, &AppJobRunCheck{},
	&AppJobRunCheckValue{}, &AppJobRunProgressMetric{}, &AppJobRunModel{}}

// deleteAppJobRunsTx removes the job runs ids with their parameters, cards,
// ranks, progress, models and results, one statement per table however
// many (ADR 0138 decision 1). A run not there is errAppRowNotFound; one
// that has not ended is kept (approw.ErrJobRunActive): cancel it first. It
// returns what it deleted and each refused run's outcome. The models a run
// created stay, naming it (models.app_job_run_id).
func deleteAppJobRunsTx(tx *gorm.DB, ids []string) (appJobRunDeletion, map[string]error, error) {
	ids = uniqueStrings(ids)
	found := map[string]AppJobRun{}
	if err := inChunks(ids, func(chunk []string) error {
		var rows []AppJobRun
		if err := tx.Where("id IN ?", chunk).Find(&rows).Error; err != nil {
			return err
		}
		for _, r := range rows {
			found[r.ID] = r
		}
		return nil
	}); err != nil {
		return appJobRunDeletion{}, nil, err
	}
	outcomes := map[string]error{}
	out := appJobRunDeletion{ranks: map[string][]approw.JobRank{}, instanceOf: map[string]string{}}
	var doomed []string
	for _, id := range ids {
		row, ok := found[id]
		switch {
		case !ok:
			outcomes[id] = errAppRowNotFound
		case !proto.AppJobRunFinal(row.State):
			outcomes[id] = approw.ErrJobRunActive
		default:
			doomed = append(doomed, id)
			out.rows = append(out.rows, row)
			out.instanceOf[id] = row.InstanceID
		}
	}
	if len(doomed) == 0 {
		return out, outcomes, nil
	}
	if err := inChunks(doomed, func(chunk []string) error {
		ranks, err := jobRunRanks(tx, chunk)
		if err != nil {
			return err
		}
		for id, r := range ranks {
			out.ranks[id] = r
		}
		for _, model := range appJobRunTables {
			if err := tx.Where("run_id IN ?", chunk).Delete(model).Error; err != nil {
				return err
			}
		}
		return tx.Where("id IN ?", chunk).Delete(&AppJobRun{}).Error
	}); err != nil {
		return appJobRunDeletion{}, nil, err
	}
	return out, outcomes, nil
}

// DeleteAppJobRun deletes an ended run with its parameters, ranks, cards and results
// and returns it, with its ranks (their nodes remove the containers). A run
// that has not ended is kept (approw.ErrJobRunActive): cancel it first.
func (s *Store) DeleteAppJobRun(id string) (approw.JobRun, error) {
	var gone appJobRunDeletion
	var outcomes map[string]error
	if err := s.db.Transaction(func(tx *gorm.DB) error {
		var err error
		gone, outcomes, err = deleteAppJobRunsTx(tx, []string{id})
		return err
	}); err != nil {
		return approw.JobRun{}, err
	}
	if err := outcomes[id]; err != nil {
		return approw.JobRun{}, err
	}
	s.publishDeletedAppJobRuns(gone)
	if len(gone.rows) == 0 {
		return approw.JobRun{}, errAppRowNotFound
	}
	out := jobRunFromRow(gone.rows[0])
	out.Ranks = gone.ranks[id]
	return out, nil
}

// publishDeletedAppJobRuns announces a committed deletion of runs: their
// nodes remove the containers.
func (s *Store) publishDeletedAppJobRuns(gone appJobRunDeletion) {
	for _, r := range gone.rows {
		s.publishApp(approw.JobRunKey(r.ID), approw.ChangeJobRunDeleted)
	}
}

// appWorkspaceReapChunk is the most workspaces the sweep of lost
// workspaces deletes in one transaction.
const appWorkspaceReapChunk = 100

// appWorkspaceTables are the tables that hold a workspace's rows by
// workspace_id, the leaves its deletion removes before the workspace.
var appWorkspaceTables = []any{&AppWorkspaceArg{}, &AppWorkspaceEnv{}, &AppWorkspaceLabel{}, &AppWorkspaceMount{}, &AppWorkspacePort{}}

// deleteAppWorkspacesTx removes the workspaces ids with their command,
// environment, labels, mounts, ports and cards, one statement per table
// however many (ADR 0138 decision 1). Nothing keeps a workspace: its caller
// decides (its node removed the container, its node is gone, or the record
// of a lost node ran out). Ids not there are skipped. It returns the rows
// it deleted, in the order asked, for the caller to announce.
func deleteAppWorkspacesTx(tx *gorm.DB, ids []string) ([]AppWorkspace, error) {
	ids = uniqueStrings(ids)
	found := map[string]AppWorkspace{}
	if err := inChunks(ids, func(chunk []string) error {
		var rows []AppWorkspace
		if err := tx.Where("id IN ?", chunk).Find(&rows).Error; err != nil {
			return err
		}
		for _, r := range rows {
			found[r.ID] = r
		}
		return nil
	}); err != nil {
		return nil, err
	}
	var doomed []string
	var rows []AppWorkspace
	for _, id := range ids {
		if row, ok := found[id]; ok {
			doomed = append(doomed, id)
			rows = append(rows, row)
		}
	}
	if len(doomed) == 0 {
		return nil, nil
	}
	if err := inChunks(doomed, func(chunk []string) error {
		for _, model := range appWorkspaceTables {
			if err := tx.Where("workspace_id IN ?", chunk).Delete(model).Error; err != nil {
				return err
			}
		}
		if err := tx.Where("run_id IN ? AND holder = ?", chunk, approw.HolderWorkspace).Delete(&AppJobRunCard{}).Error; err != nil {
			return err
		}
		return tx.Where("id IN ?", chunk).Delete(&AppWorkspace{}).Error
	}); err != nil {
		return nil, err
	}
	return rows, nil
}

// publishDeletedAppWorkspaces announces a committed deletion of
// workspaces.
func (s *Store) publishDeletedAppWorkspaces(rows []AppWorkspace) {
	for _, r := range rows {
		s.publishApp(approw.WorkspaceKey(r.ID), approw.ChangeWorkspaceDeleted)
	}
}
