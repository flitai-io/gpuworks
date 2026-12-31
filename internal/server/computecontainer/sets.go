package computecontainer

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
)

// Sets are the compute containers a compiled module makes and runs together
// (ADR 0174). The module keeps what the set is, says who may have one, picks the
// nodes and their network and gives the members their environment. The service
// gives a set all those nodes or none, starts the members together, keeps others
// out and lets the members in to each other, and everything one compute container
// can do, a member can.
type Sets struct {
	s      *Service
	module string
}

// setModules are the modules of this build that have sets. They are named before
// the server serves, and only read then.
type setModules struct{ names []string }

func (m *setModules) has(name string) bool { return slices.Contains(m.names, name) }

// SetsOf are the sets of module. The service leaves them out of its own lists,
// and what is done to all members to the module.
func (s *Service) SetsOf(module string) *Sets {
	if !s.sets.has(module) {
		s.sets.names = append(s.sets.names, module)
	}
	return &Sets{s: s, module: module}
}

// PeerName is what the other members call the one at pos.
func PeerName(pos int) string { return "node-" + strconv.Itoa(pos) }

// NewSet asks for a set.
type NewSet struct {
	// ID is the module's own for it, unique among the sets of all modules.
	ID string
	// Request describes every member; its GPU, size, volume name and Wait are
	// not read. A volume on a storage all nodes share is one for all members, on
	// any other each member has one of its own.
	Request dto.ComputeContainerCreateRequest
	Orders  []MemberOrder
	SetLimits
}

// MemberOrder is the node a module chose for a member, and what it gives it.
type MemberOrder struct {
	Pos    int
	NodeID uint
	// Address is the node's address the members use among themselves.
	Address string
	RDMA    bool
	Env     []ccrow.Env
}

// SetLimits bound a claim of nodes.
type SetLimits struct {
	// MaxMachines is how many nodes the owner's sets may have together, 0 for
	// any number.
	MaxMachines int
	// Wait queues the set when a node is not free.
	Wait bool
}

// Create makes a set and starts it on the nodes chosen for it. An error that wraps
// *ccrow.BusyError says that not all of them are free.
func (x *Sets) Create(ctx context.Context, c Caller, set NewSet) error {
	s, req := x.s, set.Request
	if set.ID == "" || len(set.Orders) == 0 || len(set.Orders) > ccrow.MaxMembers {
		return invalid("members", ReasonRange)
	}
	if req.Privileged {
		if err := s.mayPrivilege(c); err != nil {
			return err
		}
	}
	req.GPU, req.Size = dto.ComputeContainerGPURequest{}, nil
	cc, _, err := s.requested(ctx, c, req)
	if err != nil {
		return err
	}
	if cc.WebPasswordHash, err = passwordHash("web_password", req.WebPassword); err != nil {
		return err
	}
	policy := s.Store.ComputeContainerPolicy()
	if err := publicAllowed(policy, cc.Ports...); err != nil {
		return err
	}
	files, err := x.files(c, req, policy, len(set.Orders))
	if err != nil {
		return err
	}
	members := make([]ccrow.ComputeContainer, len(set.Orders))
	for i := range members {
		members[i] = cc
		members[i].Name = cc.Name + "-" + strconv.Itoa(i)
		if err := checkName("name", members[i].Name); err != nil {
			return err
		}
		members[i].Set = &ccrow.Member{ID: set.ID, Module: x.module, Pos: i}
	}
	members[0].VolumeID = files.existing
	claim, err := x.claim(ctx, policy, cc, files.mounted, set.Orders, set.SetLimits)
	if err != nil {
		return err
	}
	err = c.Writes(c.TenantID).CreateComputeContainerSet(members, files.volumes, policy.MaxVolumes, claim)
	return s.startRefusal(cc, plan{want: claim.Places[0].Want}, err)
}

// setFiles are the data volumes of a new set.
type setFiles struct {
	existing string          // that the first member is to mount
	volumes  []*ccrow.Volume // to make, by member
	mounted  *ccrow.Volume   // what a member mounts, for the storage it needs
}

// together says whether containers on several nodes can mount v at once.
func together(shared bool, v ccrow.Volume) bool {
	return shared && v.Format == proto.ComputeContainerVolumeDirectory
}

func (x *Sets) files(c Caller, req dto.ComputeContainerCreateRequest, policy ccrow.Policy, members int) (setFiles, error) {
	out := setFiles{volumes: make([]*ccrow.Volume, members)}
	volume, created, err := x.s.requestedVolume(c, req, policy)
	if err != nil || volume == nil {
		return out, err
	}
	out.mounted = volume
	storages, err := x.s.Store.StorageNames([]uint{volume.StorageID})
	if err != nil {
		return out, err
	}
	shared := storages[volume.StorageID].Shared
	if shared && created != nil && (req.Volume.HardLimit == nil || !*req.Volume.HardLimit) {
		created.Format = proto.ComputeContainerVolumeDirectory
	}
	switch {
	// A disk is attached to one node at a time.
	case created == nil && !together(shared, *volume):
		return out, invalid("volume.id", ReasonConflict)
	case created == nil:
		out.existing = volume.ID
	case shared && created.Format != proto.ComputeContainerVolumeDirectory:
		return out, invalid("volume.hard_limit", ReasonConflict)
	case shared:
		out.volumes[0] = created
	default:
		for i := range out.volumes {
			own := *created
			own.Name += "-" + strconv.Itoa(i)
			if err := checkName("volume.name", own.Name); err != nil {
				return out, err
			}
			out.volumes[i] = &own
		}
	}
	return out, nil
}

// claim checks that the nodes of orders can take members like cc and says what the
// store is asked for.
func (x *Sets) claim(ctx context.Context, policy ccrow.Policy, cc ccrow.ComputeContainer, volume *ccrow.Volume, orders []MemberOrder, limits SetLimits) (ccrow.SetClaim, error) {
	out := ccrow.SetClaim{MaxMachines: limits.MaxMachines}
	fit, err := x.fit(ctx, policy, cc, volume)
	if err != nil {
		return out, err
	}
	used := map[uint]bool{}
	for _, o := range orders {
		i := slices.IndexFunc(fit.nodes, func(n Node) bool { return n.ID == o.NodeID })
		if i < 0 || used[o.NodeID] {
			return out, notFound("node")
		}
		used[o.NodeID] = true
		n := fit.nodes[i]
		want, why := fit.on(n)
		if why != "" {
			return out, plan{refused: map[uint]string{n.ID: why}}.noNode()
		}
		want.NodeID = n.ID
		room := usable(policy, n)
		out.Places = append(out.Places, ccrow.Place{Pos: o.Pos, Want: want, Address: o.Address, RDMA: o.RDMA, Env: o.Env,
			Candidate: ccrow.Candidate{NodeID: n.ID, CPUMillis: room.CPUMillis, MemoryBytes: room.MemoryBytes, ShmBytes: room.MemoryBytes / 2, NodeMemoryBytes: room.MemoryBytes}})
	}
	if limits.Wait {
		until := x.s.Now().UTC().Add(time.Duration(policy.WaitHours) * time.Hour)
		out.Wait = &until
	}
	return out, nil
}

// rows are the members of set id when c may change them.
func (x *Sets) rows(c Caller, id string) ([]ccrow.ComputeContainer, error) {
	sets, err := x.s.Store.SetMembersAcrossTenants([]string{id})
	if err != nil {
		return nil, err
	}
	members := sets[id]
	if len(members) == 0 || members[0].Set.Module != x.module || !c.Reaches(members[0]) {
		return nil, notFound("compute_container")
	}
	if members[0].Privileged && !c.PlatformAdmin {
		return members, notFound("compute_container")
	}
	return members, nil
}

// Start starts the members named by orders, which are stopped or failed. One whose
// container is on a node goes on there.
func (x *Sets) Start(ctx context.Context, c Caller, id string, orders []MemberOrder, limits SetLimits) error {
	members, err := x.rows(c, id)
	if err != nil {
		return err
	}
	cc := members[0]
	claim, err := x.claimAgain(ctx, members, orders, limits)
	if err != nil {
		return err
	}
	return x.s.startRefusal(cc, plan{want: claim.Places[0].Want}, c.Writes(cc.TenantID).StartComputeContainerSet(id, claim))
}

// Claim asks again for the nodes of set id, which waits for them. The module does
// that for as long as it wants the set to run, on the leader; the service only
// ends the wait. An error that wraps *ccrow.BusyError says that it still waits.
func (x *Sets) Claim(ctx context.Context, id string, orders []MemberOrder, limits SetLimits) error {
	sets, err := x.s.Store.SetMembersAcrossTenants([]string{id})
	if err != nil {
		return err
	}
	if len(sets[id]) == 0 || sets[id][0].Set.Module != x.module {
		return notFound("compute_container")
	}
	cc := sets[id][0]
	limits.Wait = false
	claim, err := x.claimAgain(ctx, sets[id], orders, limits)
	if err != nil {
		return err
	}
	return x.s.startRefusal(cc, plan{want: claim.Places[0].Want}, x.s.InTenant(cc.TenantID).ClaimWaitingComputeContainerSet(id, claim))
}

func (x *Sets) claimAgain(ctx context.Context, members []ccrow.ComputeContainer, orders []MemberOrder, limits SetLimits) (ccrow.SetClaim, error) {
	cc := members[0]
	for _, o := range orders {
		if i := slices.IndexFunc(members, func(m ccrow.ComputeContainer) bool { return m.Set.Pos == o.Pos }); i >= 0 && members[i].Created && members[i].NodeID != o.NodeID {
			return ccrow.SetClaim{}, plan{refused: map[uint]string{o.NodeID: NodeNotSelected}}.noNode()
		}
	}
	if len(orders) == 0 {
		return ccrow.SetClaim{}, stateConflict(cc)
	}
	if err := x.s.hostOpen(cc.Privileged); err != nil {
		return ccrow.SetClaim{}, err
	}
	volume, err := x.s.volumeOf(cc)
	if err != nil {
		return ccrow.SetClaim{}, err
	}
	return x.claim(ctx, x.s.Store.ComputeContainerPolicy(), cc, volume, orders, limits)
}

// Stop stops every member; a set that waits leaves the queue.
func (x *Sets) Stop(c Caller, id string) error {
	return x.change(c, id, ccrow.SetOrder{Change: ccrow.SetStop})
}

// Restart starts the containers of all members again.
func (x *Sets) Restart(c Caller, id string) error {
	return x.change(c, id, ccrow.SetOrder{Change: ccrow.SetRestart})
}

// Delete removes the containers and their files; data volumes and saved images
// stay. The members are gone once their nodes say so.
func (x *Sets) Delete(c Caller, id string) error {
	return x.change(c, id, ccrow.SetOrder{Change: ccrow.SetDelete})
}

// Keep puts the idle stop off for hours, at most the site's limit.
func (x *Sets) Keep(c Caller, id string, hours int) error {
	if hours < 1 || hours > x.s.Store.ComputeContainerPolicy().MaxKeepHours {
		return invalid("hours", ReasonRange)
	}
	until := x.s.Now().UTC().Add(time.Duration(hours) * time.Hour)
	return x.change(c, id, ccrow.SetOrder{Change: ccrow.SetKeep, KeepUntil: &until})
}

func (x *Sets) change(c Caller, id string, order ccrow.SetOrder) error {
	members, err := x.rows(c, id)
	ends := order.Change == ccrow.SetStop || order.Change == ccrow.SetDelete
	if err != nil && (len(members) == 0 || !ends) {
		return err
	}
	cc := members[0]
	if order.Change == ccrow.SetRestart {
		if err := x.s.hostOpen(cc.Privileged); err != nil {
			return err
		}
	}
	return refusal(cc, c.Writes(cc.TenantID).ChangeComputeContainerSet(id, order))
}

// Replace gives the member at order.Pos another node, with a new container there,
// and deletes the old one, which its node may learn of much later. A volume all
// members share comes along; one of the old node's own storage stays there, and
// the member gets a new one. env is what the environment of the others becomes, by
// position; one whose own changes is made anew with its files.
func (x *Sets) Replace(ctx context.Context, c Caller, id string, order MemberOrder, env map[int][]ccrow.Env, maxMachines int) error {
	members, err := x.rows(c, id)
	if err != nil {
		return err
	}
	at := slices.IndexFunc(members, func(m ccrow.ComputeContainer) bool { return m.Set.Pos == order.Pos })
	if at < 0 {
		return notFound("compute_container")
	}
	cc := members[at]
	if err := x.s.hostOpen(cc.Privileged); err != nil {
		return err
	}
	policy := x.s.Store.ComputeContainerPolicy()
	volume, own, err := x.volumeThere(cc, members[0])
	if err != nil {
		return err
	}
	fresh := cc
	fresh.Created, fresh.NodeID = false, 0
	claim, err := x.claim(ctx, policy, fresh, volume, []MemberOrder{order}, SetLimits{MaxMachines: maxMachines})
	if err != nil {
		return err
	}
	err = c.Writes(cc.TenantID).ReplaceComputeContainerSetMember(id, ccrow.Replacement{Place: claim.Places[0], Volume: own, Env: env,
		MaxMachines: maxMachines, MaxVolumes: policy.MaxVolumes})
	return x.s.startRefusal(cc, plan{want: claim.Places[0].Want}, err)
}

// volumeThere is the volume the member cc will mount on another node, and the one
// to make when its own cannot come along.
func (x *Sets) volumeThere(cc, first ccrow.ComputeContainer) (volume, own *ccrow.Volume, err error) {
	if cc.VolumeID == "" {
		volume, err = x.s.volumeOf(first)
		if err != nil || volume == nil || volume.NodeID != 0 {
			return nil, nil, err
		}
		return volume, nil, nil
	}
	old, err := x.s.volumeOf(cc)
	if err != nil || old.NodeID == 0 {
		return old, nil, err
	}
	taken, err := x.s.InTenant(cc.TenantID).ComputeContainerVolumes(cc.UserID)
	if err != nil {
		return nil, nil, err
	}
	fresh := ccrow.Volume{TenantID: old.TenantID, UserID: old.UserID, StorageID: old.StorageID, LimitBytes: old.LimitBytes, Format: old.Format}
	for n := 2; ; n++ {
		suffix := fmt.Sprintf("-%d", n)
		fresh.Name = old.Name[:min(len(old.Name), ccrow.MaxName-len(suffix))] + suffix
		if !slices.ContainsFunc(taken, func(v ccrow.Volume) bool { return v.Name == fresh.Name }) {
			return &fresh, &fresh, nil
		}
	}
}
