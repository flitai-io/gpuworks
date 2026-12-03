package api

import (
	"sort"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/planning"
)

// overviewJobRuns names the job runs that hold a card of the ledger in
// out.JobRuns, by ID order, and returns each one's position: one read of
// those runs, joined to their instances, for the whole fleet.
func (a *apiHandlers) overviewJobRuns(ledger *planning.FleetLedger, out *dto.SchedulingOverview) (map[string]int, error) {
	held := map[string]bool{}
	for _, cards := range ledger.Cards {
		for _, card := range cards {
			if card.JobRun != "" {
				held[card.JobRun] = true
			}
		}
	}
	at := make(map[string]int, len(held))
	if len(held) == 0 {
		return at, nil
	}
	ids := make([]string, 0, len(held))
	for id := range held {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	named, err := a.d.Store.JobRunOccupants(ids)
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		run, ok := named[id]
		if !ok {
			// Ended between the ledger's read and this one: name it by its ID.
			run.ID = id
		}
		at[id] = len(out.JobRuns)
		out.JobRuns = append(out.JobRuns, dto.OverviewJobRun{
			ID: run.ID, App: run.App, Job: run.Job, InstanceID: run.InstanceID, InstanceName: run.InstanceName,
		})
	}
	return at, nil
}

// overviewWorkspaces names the workspaces that hold a card of the ledger
// in out.Workspaces, by ID order, and returns each one's position: one read
// of those workspaces, joined to their instances, for the whole fleet.
func (a *apiHandlers) overviewWorkspaces(ledger *planning.FleetLedger, out *dto.SchedulingOverview) (map[string]int, error) {
	held := map[string]bool{}
	for _, cards := range ledger.Cards {
		for _, card := range cards {
			if card.Workspace != "" {
				held[card.Workspace] = true
			}
		}
	}
	at := make(map[string]int, len(held))
	if len(held) == 0 {
		return at, nil
	}
	ids := make([]string, 0, len(held))
	for id := range held {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	named, err := a.d.Store.WorkspaceOccupants(ids)
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		w, ok := named[id]
		if !ok {
			// Deleted between the ledger's read and this one.
			w.ID = id
		}
		at[id] = len(out.Workspaces)
		out.Workspaces = append(out.Workspaces, dto.OverviewWorkspace{
			ID: w.ID, Name: w.Name, App: w.App, InstanceID: w.InstanceID, InstanceName: w.InstanceName,
		})
	}
	return at, nil
}
