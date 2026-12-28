package app

import (
	"context"

	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/computecontainer"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccentry"
	"gpuworks.ai/gpuworks/internal/server/portgateway"
	"gpuworks.ai/gpuworks/internal/server/serverconfig"
	"gpuworks.ai/gpuworks/internal/server/sshgateway"
	"gpuworks.ai/gpuworks/internal/server/sshkeys"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// compute containers are the compute containers and the ways into them.
type computeContainers struct {
	*computecontainer.Service
	doors *ccentry.Doors
}

// newComputeContainers builds the compute containers and their doors (ADR 0173).
func (a *App) newComputeContainers(st *store.Store, master string) *computecontainer.Service {
	entry := ccentry.Addresses{Keys: portgateway.NewKeys(master), HTTP: a.cfg.ComputeContainers.HTTPEntry(a.settings.host, a.cfg.TLSCertFile != "")}
	entry.SSHHost, entry.SSHPort = a.cfg.ComputeContainers.SSHEndpoint(a.settings.host)
	var doors *ccentry.Doors
	service := computecontainer.New(computecontainer.Config{Store: st, InTenant: computecontainer.InTenant(st.InTenant), Nodes: a.hub, Metrics: a.obs.fan, Entry: entry, EntryPool: entry.EntryPool(), Log: a.log,
		EntryUnserved: func() []int { return doors.Unserved() },
		ServerPorts:   func() []int { return serverconfig.Ports(a.cfg.bindings()) }})
	a.hub.SetComputeContainers(service)
	doors = ccentry.NewDoors(ccentry.Config{Addresses: entry, SSHListen: a.cfg.ComputeContainers.SSHListen, Master: master, Containers: service, Accounts: st, TLS: a.cfg.listenerTLS,
		Bus: st.Bus, Topics: []string{sshkeys.Topic, store.AccountStateTopic, store.TenantStateTopic}, Log: a.log,
		Record: func(ctx context.Context, login auth.Claims, sess sshgateway.Session) (func(in, out int64), error) {
			return st.RecordSSHSession(ctx, store.SSHLogin{Account: login, Fingerprint: sess.Fingerprint, ClientAddr: sess.RemoteAddr}, sess.Container)
		}})
	a.computeContainers = computeContainers{Service: service, doors: doors}
	return service
}
