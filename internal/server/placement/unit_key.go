package placement

import (
	"slices"
	"strconv"
	"strings"
)

// ShapeKey encodes the unit's rank nodes and chosen cards for PD. Card
// order within a rank does not change its shape.
func (u Unit) ShapeKey() string {
	return u.shapeKey(false)
}

// ReplicaShapeKey encodes an ordinary replica's rank nodes and pinned cards.
// An echoed card can pin an ordinary rank when it has no operator choice.
func (u Unit) ReplicaShapeKey() string {
	return u.shapeKey(true)
}

func (u Unit) shapeKey(ordinaryReplica bool) string {
	var b strings.Builder
	for i, rank := range u.Ranks() {
		if i > 0 {
			b.WriteByte(';')
		}
		b.WriteString(rank.NodeUUID)
		b.WriteByte('/')
		pins := rank.GPUIndexes
		if ordinaryReplica {
			pins = rank.ReplicaPins()
		}
		gpus := slices.Clone(pins)
		slices.Sort(gpus)
		for j, gpu := range gpus {
			if j > 0 {
				b.WriteByte(',')
			}
			b.WriteString(strconv.Itoa(gpu))
		}
	}
	return b.String()
}
