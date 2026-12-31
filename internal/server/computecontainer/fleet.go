package computecontainer

import (
	"context"
	"sync"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
)

// fleetFor is how long one look at the fleet serves. Reading a thousand nodes
// for every request would not scale, and a stale look costs nothing: it only
// ranks, the claim checks the cards.
const fleetFor = 2 * time.Second

// fleetView shares one look at the fleet among the requests of a moment.
type fleetView struct {
	look func(context.Context) ([]Node, error)
	now  func() time.Time

	mu    sync.Mutex
	at    time.Time
	nodes []Node
}

func newFleetView(read func(context.Context) ([]Node, error), now func() time.Time) *fleetView {
	return &fleetView{look: read, now: now}
}

// read returns nodes the caller must not change. Callers that find the look
// too old wait for the one of them that takes a new one.
func (v *fleetView) read(ctx context.Context) ([]Node, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if !v.at.IsZero() && v.now().Sub(v.at) < fleetFor {
		return v.nodes, nil
	}
	nodes, err := v.look(ctx)
	if err != nil {
		return nil, err
	}
	v.nodes, v.at = nodes, v.now()
	return nodes, nil
}

// nodes looks at the whole fleet: the rows, and which agents are there.
func (c Config) nodes(ctx context.Context) ([]Node, error) {
	rows, err := c.Store.ComputeContainerNodes(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Node, 0, len(rows))
	for _, n := range rows {
		out = append(out, Node{Node: n, Capable: c.Nodes.HasCap(n.UUID, proto.CapComputeContainers),
			Privileged: c.Nodes.HasCap(n.UUID, proto.CapPrivilegedComputeContainers)})
	}
	return out, nil
}

// reach is where what a compute container mounts can be read.
type reach []map[uint]bool

func (r reach) on(nodeID uint) bool {
	for _, nodes := range r {
		if !nodes[nodeID] {
			return false
		}
	}
	return true
}

// reachOf is the reach of a compute container's volume, shared directories and
// models.
func (s *Service) reachOf(volumeStorage uint, list []ccrow.Mount, shared map[uint]ccrow.SharedDir) (reach, error) {
	storages := map[uint]bool{}
	if volumeStorage != 0 {
		storages[volumeStorage] = true
	}
	var out reach
	for _, m := range list {
		if m.Kind == ccrow.MountShared {
			storages[shared[m.RefID].StorageID] = true
			continue
		}
		paths, err := s.Store.ModelPathsByNode(m.RefID)
		if err != nil {
			return nil, err
		}
		nodes := make(map[uint]bool, len(paths))
		for id := range paths {
			nodes[id] = true
		}
		out = append(out, nodes)
	}
	for id := range storages {
		nodes, err := s.Store.StorageReadyNodes(id)
		if err != nil {
			return nil, err
		}
		out = append(out, nodes)
	}
	return out, nil
}

// roomFor reports of a node whether storage storageID takes bytes more there
// and keeps the site's reserve. A full disk turns every data volume that is
// being written to on it read-only (package volumedisk), so none is added,
// grown or started on one that is close. A node that did not measure it is
// taken to have room.
func (s *Service) roomFor(storageID uint, bytes int64) (func(nodeID uint) bool, error) {
	rooms, err := s.Store.StorageRoomByNode(storageID)
	if err != nil {
		return nil, err
	}
	return func(nodeID uint) bool {
		room, measured := rooms[nodeID]
		return !measured || room >= bytes
	}, nil
}

func (s *Service) sharedDirs() (map[uint]ccrow.SharedDir, error) {
	list, err := s.Store.ComputeContainerSharedDirs()
	if err != nil {
		return nil, err
	}
	out := make(map[uint]ccrow.SharedDir, len(list))
	for _, d := range list {
		out[d.ID] = d
	}
	return out, nil
}
