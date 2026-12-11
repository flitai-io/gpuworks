package app

import (
	"log/slog"

	"gpuworks.ai/gpuworks/internal/server/agentupgrade"
	"gpuworks.ai/gpuworks/internal/server/apps"
	"gpuworks.ai/gpuworks/internal/server/batch"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/server/tasks"
)

// The store answers each owner's task reads.
var (
	_ apps.JobTaskStore = (*store.Store)(nil)
	_ batch.TaskRepo    = batchRepo{}
	_ tasks.StoreRows   = (*store.Store)(nil)
	_ tasks.Lookup      = taskLookup{}
)

// taskLookup resolves a task page's names over the store. Accounts are read
// in the default tenant, named: the session's claims carry no tenant until
// ADR 0094's later steps, and only the default tenant exists.
type taskLookup struct {
	*store.Store
	accounts *store.TenantStore
}

func (l taskLookup) TaskUsernames(ids []uint) (map[uint]string, error) {
	return l.accounts.UsernamesByID(ids)
}

// newTaskCenter assembles the task center (ADR 0148) from each owner's
// provider: app job runs, batches and benchmark runs users submit; model
// transfers, image transfers, agent upgrades and network tests the
// platform runs; and what runs on a node.
func newTaskCenter(st *store.Store, appSvc *apps.Service, batches *batch.Service, upgrades *agentupgrade.Service, log *slog.Logger) *tasks.Service {
	providers := []tasks.Provider{
		appSvc.JobRunTasks(),
		batches.Tasks(),
		tasks.BenchmarkProvider{Store: st},
		tasks.ModelFileProvider{Store: st},
		tasks.ImageTransferProvider{Store: st},
		tasks.NetworkTestProvider{Store: st},
		appSvc.WorkspaceSnapshotTasks(),
	}
	if upgrades != nil {
		providers = append(providers, upgrades.Tasks())
	}
	occupants := []tasks.OccupantSource{tasks.InferenceOccupants{Store: st}, appSvc.InstanceOccupants(), appSvc.JobRunOccupants(), appSvc.WorkspaceOccupants()}
	lookup := taskLookup{Store: st, accounts: st.InTenant(store.DefaultTenantID)}
	return tasks.New(lookup, providers, occupants, log)
}
