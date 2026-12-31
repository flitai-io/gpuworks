package store

import (
	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/proto"
)

// withoutNode are the states in which a compute container has nothing of a node: no
// cards, no memory and no place on its network.
var withoutNode = []string{proto.ComputeContainerWaiting, proto.ComputeContainerStopped, proto.ComputeContainerFailed}

// memoryGiven is, by node, the memory the compute containers on the nodes on names,
// but self, have been given: those that hold their cards, or would if they had any.
func memoryGiven(db *gorm.DB, on func(*gorm.DB) *gorm.DB, self string) (map[uint]int64, error) {
	var rows []struct {
		NodeID uint
		Given  int64
	}
	err := on(acrossTenants(db).db.Model(&ComputeContainer{})).Select("node_id, SUM(memory_bytes) AS given").
		Where("id <> ? AND state NOT IN ?", self, withoutNode).
		Group("node_id").Find(&rows).Error
	out := make(map[uint]int64, len(rows))
	for _, r := range rows {
		out[r.NodeID] = r.Given
	}
	return out, err
}

func onNodes(ids []uint) func(*gorm.DB) *gorm.DB {
	return func(q *gorm.DB) *gorm.DB { return q.Where("node_id IN ?", ids) }
}
