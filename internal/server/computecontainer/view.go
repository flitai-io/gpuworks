package computecontainer

import (
	"fmt"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/serverconfig"
)

// Entry is how the site lets users in from outside: the SSH gateway and the
// addresses of ports. Empty answers mean the site has no such entry.
type Entry interface {
	// SSH is the command and the ssh_config lines that log in to cc, empty
	// until it runs; offered is whether the site has an SSH gateway at all.
	SSH(cc ccrow.ComputeContainer) (command, config string, offered bool)
	// Port is where a declared port is reached: a URL for HTTP, host:port
	// for TCP, or a code saying why it is not reachable.
	Port(cc ccrow.ComputeContainer, p ccrow.Port) (address, unavailable string)
	// Ticket signs login, a console session, in to a private port: where the
	// browser posts it, and the ticket.
	Ticket(cc ccrow.ComputeContainer, p ccrow.Port, login string) (address, ticket string)
	// Pools are the server's ports that declared ports are reached at, at most
	// one pool a protocol. Ports with host names of their own need none.
	Pools() []ccrow.EntryPool
	// Check refuses settings of the entry this server cannot serve.
	Check(settings serverconfig.ComputeContainers) error
	// State is what became of the settings on this server.
	State() dto.ComputeContainerEntryState
}

// noEntry is a site that offers no way in from outside.
type noEntry struct{}

func (noEntry) SSH(ccrow.ComputeContainer) (command, config string, offered bool) {
	return "", "", false
}

func (noEntry) Port(ccrow.ComputeContainer, ccrow.Port) (address, unavailable string) {
	return "", messages.ErrorComputeContainerEntryOff
}

func (noEntry) Ticket(ccrow.ComputeContainer, ccrow.Port, string) (address, ticket string) {
	return "", ""
}

func (noEntry) Pools() []ccrow.EntryPool { return nil }

func (noEntry) Check(serverconfig.ComputeContainers) error { return nil }

func (noEntry) State() dto.ComputeContainerEntryState { return dto.ComputeContainerEntryState{} }

// names are the names the rows of one answer refer to, read in one go.
type names struct {
	users    map[uint]string
	nodes    map[uint]ccrow.NodeName
	storages map[uint]ccrow.StorageName
	volumes  map[string]ccrow.Volume
}

// Show renders compute containers for c.
func (s *Service) Show(c Caller, list ...ccrow.ComputeContainer) ([]dto.ComputeContainer, error) {
	n, err := s.namesOf(list)
	if err != nil {
		return nil, err
	}
	policy := s.Store.ComputeContainerPolicy()
	ahead, err := s.queueAhead(list)
	if err != nil {
		return nil, err
	}
	out := make([]dto.ComputeContainer, 0, len(list))
	for _, cc := range list {
		item := s.show(c, policy, n, cc)
		if a, waits := ahead[cc.ID]; waits {
			item.QueueAhead = &a
		}
		out = append(out, item)
	}
	return out, nil
}

func (s *Service) namesOf(list []ccrow.ComputeContainer) (names, error) {
	n := names{volumes: map[string]ccrow.Volume{}}
	var users, nodes, storages []uint
	byTenant := map[uint][]string{}
	for _, cc := range list {
		users, nodes = append(users, cc.UserID), append(nodes, cc.NodeID)
		for _, k := range cc.Keys {
			users = append(users, k.UserID)
		}
		if cc.VolumeID != "" {
			byTenant[cc.TenantID] = append(byTenant[cc.TenantID], cc.VolumeID)
		}
	}
	for tenant, ids := range byTenant {
		volumes, err := s.InTenant(tenant).ComputeContainerVolumesByID(ids)
		if err != nil {
			return n, err
		}
		for _, v := range volumes {
			n.volumes[v.ID] = v
			storages, nodes = append(storages, v.StorageID), append(nodes, v.NodeID)
		}
	}
	return n, s.readNames(&n, users, nodes, storages)
}

func (s *Service) readNames(n *names, users, nodes, storages []uint) (err error) {
	if n.users, err = s.Store.UserNamesAcrossTenants(users); err != nil {
		return err
	}
	if n.nodes, err = s.Store.ComputeContainerNodeNames(nodes); err != nil {
		return err
	}
	n.storages, err = s.Store.StorageNames(storages)
	return err
}

// queueAhead is how many earlier requests for the same kind of card each
// waiting compute container of list has before it.
func (s *Service) queueAhead(list []ccrow.ComputeContainer) (map[string]int, error) {
	out := map[string]int{}
	for _, cc := range list {
		if cc.State == proto.ComputeContainerWaiting {
			out[cc.ID] = 0
		}
	}
	if len(out) == 0 {
		return out, nil
	}
	waiting, err := s.Store.WaitingComputeContainersAcrossTenants()
	if err != nil {
		return nil, err
	}
	seen, sets := map[[2]string]int{}, map[string]int{}
	for _, w := range waiting {
		kind := [2]string{w.Want.Vendor, w.Want.Model}
		at, again := seen[kind], false
		if w.Set != nil { // the members of a set are one request
			if at, again = sets[w.Set.ID]; !again {
				at = seen[kind]
				sets[w.Set.ID] = at
			}
		}
		if _, asked := out[w.ID]; asked {
			out[w.ID] = at
		}
		if !again {
			seen[kind]++
		}
	}
	return out, nil
}

func (s *Service) show(c Caller, policy ccrow.Policy, n names, cc ccrow.ComputeContainer) dto.ComputeContainer {
	node := n.nodes[cc.NodeID]
	out := dto.ComputeContainer{
		ID: cc.ID, Name: cc.Name, OwnerID: cc.UserID, Owner: n.users[cc.UserID],
		State: cc.State, Code: cc.Code, Message: cc.Message, NodeUUID: node.UUID, Node: node.Name,
		Image: cc.Image, Template: cc.Template, Privileged: cc.Privileged,
		GPU:       dto.ComputeContainerGPU{Vendor: cc.Want.Vendor, Model: cc.Want.Model, Count: cc.Want.Count, Indexes: []int{}},
		CPUMillis: cc.CPUMillis, MemoryBytes: cc.MemoryBytes,
		Mounts: []dto.ComputeContainerMount{}, Ports: []dto.ComputeContainerPort{}, SSHKeys: []dto.ComputeContainerSSHKey{}, Actions: []string{},
		WaitDeadline: cc.WaitDeadline, IdleSince: cc.IdleSince,
		CreatedAt: cc.CreatedAt, StartedAt: cc.StartedAt, StoppedAt: cc.StoppedAt,
	}
	for _, held := range cc.Held {
		out.GPU.Indexes = append(out.GPU.Indexes, held.Index)
	}
	if v, ok := n.volumes[cc.VolumeID]; ok {
		shown := showVolume(n, v)
		out.Volume = &shown
	}
	for _, m := range cc.Mounts {
		out.Mounts = append(out.Mounts, dto.ComputeContainerMount{Kind: m.Kind, ID: m.RefID, Target: m.Target})
	}
	if sn := cc.Snapshot; sn.Seq > 0 {
		out.Snapshot = &dto.ComputeContainerSnapshot{Name: sn.Name, State: sn.State, Code: sn.Code, Message: sn.Message, SizeBytes: sn.SizeBytes}
	}
	out.MovingTo, out.Network = cc.MovingTo, showReach(cc.Reach)
	if cc.MovesFrom != "" {
		out.Move = &dto.ComputeContainerMove{From: cc.MovesFrom, ComputeContainerMoveProgress: s.moves.progress(cc.ID)}
	}
	if at, stops := StopAt(policy, cc); stops {
		out.IdleStopAt, out.IdleStopSoon = &at, stopsSoon(policy, at, s.Now())
	}
	if st, ok := s.live.get(cc.ID); ok {
		out.SystemDiskBytes, out.Unisolated = st.SystemDiskBytes, st.Unisolated != ""
		if cc.State == proto.ComputeContainerRunning {
			out.ProgramExitCode, out.LimitsHidden = st.ProgramExitCode, st.LimitsHidden
		}
		if out.Pull = pullOf(cc, st); out.Pull != nil {
			out.Message = st.Message
		}
	}
	for _, a := range s.actions(c, cc) {
		out.Actions = append(out.Actions, string(a))
	}
	for _, k := range cc.Keys {
		out.SSHKeys = append(out.SSHKeys, dto.ComputeContainerSSHKey{ID: k.ID, Name: k.Name, Fingerprint: k.Fingerprint, OwnerID: k.UserID, Owner: n.users[k.UserID]})
	}
	out.SSHCommand, out.SSHConfig, out.SSHGateway = s.Entry.SSH(cc)
	for _, p := range cc.Ports {
		out.Ports = append(out.Ports, s.showPort(policy, cc, p))
	}
	return out
}

// pullOf is how far the node is with cc's image, by its last word st; nil while
// it does not pull.
func pullOf(cc ccrow.ComputeContainer, st proto.ComputeContainerStatus) *dto.ComputeContainerPull {
	if cc.State != proto.ComputeContainerPulling || st.State != proto.ComputeContainerPulling {
		return nil
	}
	out := &dto.ComputeContainerPull{BytesDone: st.BytesDone}
	if st.BytesTotal > 0 {
		out.BytesTotal = &st.BytesTotal
	}
	return out
}

func (s *Service) showPort(policy ccrow.Policy, cc ccrow.ComputeContainer, p ccrow.Port) dto.ComputeContainerPort {
	out := dto.ComputeContainerPort{Port: p.Port, Name: p.Name, Protocol: p.Protocol, Visibility: p.Visibility}
	if p.Protocol == ccrow.PortHTTP {
		out.Visibility = policy.Visibility(p)
	}
	address, unavailable := s.Entry.Port(cc, p)
	if address != "" && p.Protocol == ccrow.PortTCP && policy.Visibility(p) != ccrow.VisibilityPublic {
		address, unavailable = "", messages.ErrorComputeContainerPublicPortsOff
	}
	if out.Unavailable = unavailable; p.Protocol == ccrow.PortHTTP {
		out.URL = address
	} else {
		out.Address = address
	}
	return out
}

// ShowVolumes renders data volumes.
func (s *Service) ShowVolumes(list ...ccrow.Volume) ([]dto.ComputeContainerVolume, error) {
	var n names
	var users, nodes, storages []uint
	for _, v := range list {
		users, nodes, storages = append(users, v.UserID), append(nodes, v.NodeID), append(storages, v.StorageID)
	}
	if err := s.readNames(&n, users, nodes, storages); err != nil {
		return nil, fmt.Errorf("name what the data volumes refer to: %w", err)
	}
	out := make([]dto.ComputeContainerVolume, 0, len(list))
	for _, v := range list {
		out = append(out, showVolume(n, v))
	}
	return out, nil
}

// volumeActions is what can be done with v now, by anyone who sees it: that is
// its owner and administrators.
func volumeActions(v ccrow.Volume) []string {
	out := []string{}
	for _, a := range []struct {
		name string
		can  bool
	}{
		{"resize", v.State.CanMount()},
		{"delete", v.State.CanTrash() && v.ComputeContainerID == ""},
		{"restore", v.State.CanRestore()},
		{"purge", v.State.CanPurge() && v.ComputeContainerID == ""},
	} {
		if a.can {
			out = append(out, a.name)
		}
	}
	return out
}

func showVolume(n names, v ccrow.Volume) dto.ComputeContainerVolume {
	node, storage := n.nodes[v.NodeID], n.storages[v.StorageID]
	return dto.ComputeContainerVolume{
		ID: v.ID, Name: v.Name, OwnerID: v.UserID, Owner: n.users[v.UserID],
		StorageID: v.StorageID, Storage: storage.Name, Shared: storage.Shared, Together: together(storage.Shared, v), NodeUUID: node.UUID, Node: node.Name,
		LimitBytes: v.LimitBytes, UsedBytes: v.UsedBytes, MeasuredAt: v.MeasuredAt, Enforced: v.HoldsLimit(), MinLimitBytes: v.MinLimitBytes(),
		ComputeContainerID: v.ComputeContainerID, CreatedAt: v.CreatedAt,
		State: string(v.State), PurgeAt: v.PurgeAt, Actions: volumeActions(v),
	}
}
