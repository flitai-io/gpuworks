package app

import (
	"context"

	"gpuworks.ai/gpuworks/internal/server/api"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/computecontainer"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccentry"
	"gpuworks.ai/gpuworks/internal/server/network"
	"gpuworks.ai/gpuworks/internal/server/planning"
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
func (a *App) newComputeContainers(st *store.Store, master string, transfers computecontainer.Transfers, networks *network.Service) *computecontainer.Service {
	serverPorts := func() []int { return serverconfig.Ports(a.cfg.bindings()) }
	doors := ccentry.NewDoors(ccentry.Config{File: a.cfg.ComputeContainers, Settings: func() serverconfig.ComputeContainers { return st.ComputeContainerPolicy().Entry },
		ServerPorts: serverPorts, Machine: a.settings.host, Master: master, Accounts: st, ServerTLS: a.cfg.TLSCertFile != "", TLS: a.cfg.listenerTLS,
		Bus: st.Bus, Topics: []string{sshkeys.Topic, store.AccountStateTopic, store.TenantStateTopic}, SettingsTopic: "setting", Log: a.log,
		Record: func(ctx context.Context, login auth.Claims, sess sshgateway.Session) (func(in, out int64), error) {
			return st.RecordSSHSession(ctx, store.SSHLogin{Account: login, Fingerprint: sess.Fingerprint, ClientAddr: sess.RemoteAddr}, sess.Container)
		}})
	service := computecontainer.New(computecontainer.Config{Store: st, InTenant: computecontainer.InTenant(st.InTenant), Nodes: a.hub, Transfers: transfers, Metrics: a.obs.fan, Entry: doors, Log: a.log,
		HostAccess:    func() bool { return a.cfg.AllowContainerHostAccess && st.SecurityPolicy().ContainerHostAccess },
		NodeAddresses: networks.Addresses, ServerPorts: serverPorts, HostKey: func(container string) (string, error) { return ccentry.ContainerHostKey(master, container) }})
	doors.Open(service)
	a.hub.SetComputeContainers(service)
	a.computeContainers = computeContainers{Service: service, doors: doors}
	return service
}

// ComputeContainerSets are the sets of compute containers this module runs, a
// whole node to a member (ADR 0174); the server's own lists leave them out.
func (h *Host) ComputeContainerSets() *computecontainer.Sets {
	h.mustBeOpen("ComputeContainerSets")
	return h.app.computeContainers.SetsOf(h.name)
}

// ComputeContainerCaller is api.ModuleComputeContainerCaller for this module.
func (h *Host) ComputeContainerCaller(ctx context.Context, action string) (computecontainer.Caller, error) {
	return api.ModuleComputeContainerCaller(ctx, h.st, h.name, action)
}

// NodeGroups says which nodes can run programs that talk to each other.
func (h *Host) NodeGroups() planning.NodeGroups {
	return planning.NodeGroups{Rows: h.st, Networks: network.New(h.st, network.StoreCatalog{Store: h.st})}
}
