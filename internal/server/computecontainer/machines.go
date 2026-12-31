package computecontainer

import (
	"context"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
)

// Machine is a node as a module picks the nodes of a set.
type Machine struct {
	ID     uint
	UUID   string
	Name   string
	Labels map[string]string
	// Vendor, Model and Cards are its cards, which a member gets all of, and
	// CPUMillis and MemoryBytes what comes with them.
	Vendor, Model string
	Cards         int
	CPUMillis     int64
	MemoryBytes   int64
	// Free: nobody has any of it now. KeptFor is the set or the compute
	// container that waits for it first, "" for none.
	Free    bool
	KeptFor string
	// HasImage: it need not pull the image.
	HasImage bool
	// Refused is why it can take no member at all (Node*), "" when it can.
	Refused string
}

// Machines are the site's nodes for a set as req describes one: its image,
// volume, mounts and privilege count, and an empty one asks for none. Which of
// them are open to sets is the module's to say.
func (x *Sets) Machines(ctx context.Context, c Caller, req dto.ComputeContainerCreateRequest) ([]Machine, error) {
	s := x.s
	if req.Privileged {
		if err := s.mayPrivilege(c); err != nil {
			return nil, err
		}
	}
	cc := ccrow.ComputeContainer{TenantID: c.TenantID, UserID: c.UserID, Privileged: req.Privileged}
	var err error
	if req.Image != "" {
		if cc.Image, err = s.requestedImage(c, req.Image); err != nil {
			return nil, err
		}
	}
	if cc.Mounts, err = s.requestedMounts(req.Mounts); err != nil {
		return nil, err
	}
	var volume *ccrow.Volume
	if v := req.Volume; v != nil && v.ID != "" {
		found, err := s.FindVolume(c, v.ID)
		if err != nil {
			return nil, err
		}
		volume = &found
	} else if v != nil {
		volume = &ccrow.Volume{StorageID: v.StorageID}
	}
	return x.machines(ctx, cc, volume)
}

// MachinesFor are the nodes for the members of set id as they are, for a start, a
// claim or a replacement.
func (x *Sets) MachinesFor(ctx context.Context, id string) ([]Machine, error) {
	sets, err := x.s.Store.SetMembersAcrossTenants([]string{id})
	if err != nil {
		return nil, err
	}
	if len(sets[id]) == 0 || sets[id][0].Set.Module != x.module {
		return nil, notFound("compute_container")
	}
	cc := sets[id][0]
	volume, err := x.s.volumeOf(cc)
	if err != nil {
		return nil, err
	}
	return x.machines(ctx, cc, volume)
}

func (x *Sets) machines(ctx context.Context, cc ccrow.ComputeContainer, volume *ccrow.Volume) ([]Machine, error) {
	policy := x.s.Store.ComputeContainerPolicy()
	fit, err := x.fit(ctx, policy, cc, volume)
	if err != nil {
		return nil, err
	}
	waiting, err := x.s.Store.WaitingComputeContainersAcrossTenants()
	if err != nil {
		return nil, err
	}
	kept := map[uint]string{}
	for _, w := range waiting {
		if w.WaitNodeID != 0 && kept[w.WaitNodeID] == "" {
			kept[w.WaitNodeID] = w.ID
			if w.Set != nil {
				kept[w.WaitNodeID] = w.Set.ID
			}
		}
	}
	out := make([]Machine, 0, len(fit.nodes))
	for _, n := range fit.nodes {
		want, why := fit.on(n)
		room := usable(policy, n)
		out = append(out, Machine{ID: n.ID, UUID: n.UUID, Name: n.Name, Labels: n.Labels, Vendor: want.Vendor, Model: want.Model, Cards: want.Count,
			CPUMillis: room.CPUMillis, MemoryBytes: room.MemoryBytes, HasImage: fit.images[n.ID], Refused: why, KeptFor: kept[n.ID],
			Free: n.MemoryGiven == 0 && freeCards(n, want) == want.Count})
	}
	return out, nil
}

// setFit says which nodes can take a member.
type setFit struct {
	nodes  []Node
	images map[uint]bool // that hold the image
	pulls  bool          // the others can pull it
	files  Files
	policy ccrow.Policy
	want   ccrow.Want
}

// fit is what the members of a set like cc need of a node, volume being the one
// they mount or one like it.
func (x *Sets) fit(ctx context.Context, policy ccrow.Policy, cc ccrow.ComputeContainer, volume *ccrow.Volume) (setFit, error) {
	s := x.s
	out := setFit{policy: policy, want: ccrow.Want{Machine: true, Set: true, Privileged: cc.Privileged}}
	var err error
	if out.nodes, err = s.fleet.read(ctx); err != nil {
		return out, err
	}
	if cc.Image != "" {
		if out.images, err = s.Store.NodesWithImage(cc.Image); err != nil {
			return out, err
		}
	}
	if out.pulls, err = s.pullable(cc); err != nil {
		return out, err
	}
	shared, err := s.sharedDirs()
	if err != nil {
		return out, err
	}
	var storage uint
	if volume != nil {
		storage = volume.StorageID
		if out.files.Room, err = s.roomFor(storage, 0); err != nil {
			return out, err
		}
	}
	there, err := s.reachOf(storage, cc.Mounts, shared)
	out.files.There = there.on
	return out, err
}

// on is what a member gets on n, and why it cannot be there ("" when it can).
func (f setFit) on(n Node) (ccrow.Want, string) {
	want := everyCard(f.want, n)
	switch why := refuse(f.policy, n, want, f.files); {
	case why != "":
		return want, why
	case want.Count == 0:
		return want, NodeCards
	case !f.pulls && !f.images[n.ID]:
		return want, NodeImage
	}
	return want, ""
}
