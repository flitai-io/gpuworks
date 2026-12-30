package store

import (
	"encoding/json"
	"strings"

	"gpuworks.ai/gpuworks/internal/proto"
)

// StorageRooms is how much more each storage on a node takes before the disk
// under it is down to the reserve (StoragePolicy.Room), by storage ID, as
// the node last measured it, without an entry
// where it was not measured.
func StorageRooms(policy StoragePolicy, node *Node) map[uint]int64 {
	if strings.TrimSpace(node.PathUsage) == "" {
		return nil
	}
	var paths []proto.PathUsage
	if json.Unmarshal([]byte(node.PathUsage), &paths) != nil {
		return nil
	}
	out := map[uint]int64{}
	for _, p := range paths {
		if p.Kind == proto.PathKindStorage && p.TotalBytes > 0 {
			out[p.StorageID] = policy.Room(p.TotalBytes, p.AvailableBytes)
		}
	}
	return out
}

// StorageRoomByNode is StorageRooms of one storage, by node ID.
func (s *Store) StorageRoomByNode(storageID uint) (map[uint]int64, error) {
	nodes, err := s.FleetNodes()
	if err != nil {
		return nil, err
	}
	policy := s.StoragePolicy()
	out := make(map[uint]int64, len(nodes))
	for i := range nodes {
		if room, ok := StorageRooms(policy, &nodes[i])[storageID]; ok {
			out[nodes[i].ID] = room
		}
	}
	return out, nil
}
