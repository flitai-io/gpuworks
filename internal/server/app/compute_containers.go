package app

import (
	"gpuworks.ai/gpuworks/internal/server/computecontainer"
	"gpuworks.ai/gpuworks/internal/server/serverconfig"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// newComputeContainers builds the compute containers (ADR 0173).
func (a *App) newComputeContainers(st *store.Store) *computecontainer.Service {
	a.computeContainers = computecontainer.New(computecontainer.Config{Store: st, InTenant: computecontainer.InTenant(st.InTenant), Nodes: a.hub, Metrics: a.obs.fan, Log: a.log,
		ServerPorts: func() []int { return serverconfig.Ports(a.cfg.bindings()) }})
	a.hub.SetComputeContainers(a.computeContainers)
	return a.computeContainers
}
