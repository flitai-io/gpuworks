package computecontainer

import (
	"context"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
)

// IDs are the sets of the module that have members, those being deleted
// included.
func (x *Sets) IDs() ([]string, error) { return x.s.Store.SetsAcrossTenants(x.module) }

// Waiting are the sets of the module that wait for nodes, the one that has waited
// longest first.
func (x *Sets) Waiting() ([]string, error) {
	queue, err := x.s.Store.WaitingComputeContainersAcrossTenants()
	if err != nil {
		return nil, err
	}
	var out []string
	seen := map[string]bool{}
	for _, w := range queue {
		if w.Set != nil && w.Set.Module == x.module && !seen[w.Set.ID] {
			seen[w.Set.ID] = true
			out = append(out, w.Set.ID)
		}
	}
	return out, nil
}

// GPUPercent is the mean utilization of the cards each of members holds, by
// compute container; one whose cards have no sample now has no entry.
func (x *Sets) GPUPercent(ctx context.Context, members []Member) (map[string]float64, error) {
	cards, err := x.s.usage.read(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string]float64{}
	for _, m := range members {
		sum, n := 0.0, 0
		for _, index := range m.GPU.Indexes {
			if v, ok := cards[m.NodeUUID][index]; ok {
				sum, n = sum+v, n+1
			}
		}
		if n > 0 {
			out[m.ID] = sum / float64(n)
		}
	}
	return out, nil
}

// Members are the members of the sets ids that c may see, by set and in their
// order.
func (x *Sets) Members(c Caller, ids ...string) (map[string][]Member, error) {
	sets, err := x.s.Store.SetMembersAcrossTenants(ids)
	if err != nil {
		return nil, err
	}
	var rows []ccrow.ComputeContainer
	for _, members := range sets {
		for _, m := range members {
			if m.Set.Module == x.module && c.Reaches(m) {
				rows = append(rows, m)
			}
		}
	}
	shown, err := x.s.Show(c, rows...)
	if err != nil {
		return nil, err
	}
	out := map[string][]Member{}
	for i, m := range rows {
		live, _ := x.s.live.get(m.ID)
		out[m.Set.ID] = append(out[m.Set.ID], Member{PullDone: live.BytesDone, PullTotal: live.BytesTotal, ComputeContainer: shown[i], Pos: m.Set.Pos, NodeID: m.NodeID, WaitNodeID: m.WaitNodeID,
			Address: m.Set.Address, RDMA: m.Set.RDMA, Env: setEnv(m), KeepUntil: m.KeepUntil,
			NodeOnline: shown[i].NodeUUID != "" && x.s.Nodes.HasCap(shown[i].NodeUUID, proto.CapComputeContainers)})
	}
	return out, nil
}

// Member is one member of a set as its module sees it.
type Member struct {
	dto.ComputeContainer
	Pos    int
	NodeID uint
	// WaitNodeID is the node it waits for.
	WaitNodeID uint
	NodeOnline bool
	Address    string
	RDMA       bool
	// Env are the variables its module gave it, each with its owner's own value
	// where there is one.
	Env       []ccrow.Env
	KeepUntil *time.Time
	// PullDone and PullTotal are the bytes of the image while its node pulls
	// it, 0 when not known.
	PullDone, PullTotal int64
}
