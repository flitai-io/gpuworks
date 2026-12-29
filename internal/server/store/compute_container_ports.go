package store

import (
	"fmt"
	"hash/fnv"
	"slices"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
)

// portsWithoutEntry are the HTTP ports of running compute containers, every tenant's,
// that hold no port of pool.
func portsWithoutEntry(db *gorm.DB, pool ccrow.PortRange) ([]ComputeContainerPort, error) {
	var out []ComputeContainerPort
	running := acrossTenants(db).db.Model(&ComputeContainer{}).Select("id").Where(whereRunning).Where("desired = ?", proto.ComputeContainerDesiredRunning)
	err := acrossTenants(db).db.Where("protocol = ? AND (entry_port < ? OR entry_port > ?) AND compute_container_id IN (?)", ccrow.PortHTTP, pool.First, pool.Last, running).
		Order("compute_container_id, pos").Find(&out).Error
	return out, err
}

// freeEntryPorts gives the ports of portsWithoutEntry a free port of pool each,
// none of them in unserved, for as many as there are. Nothing is written.
func freeEntryPorts(db *gorm.DB, pool ccrow.PortRange, unserved []int) ([]ComputeContainerPort, error) {
	missing, err := portsWithoutEntry(db, pool)
	if err != nil || len(missing) == 0 {
		return nil, err
	}
	var used []int
	if err := acrossTenants(db).db.Model(&ComputeContainerPort{}).Where("entry_port > 0").Pluck("entry_port", &used).Error; err != nil {
		return nil, err
	}
	free := map[int]bool{}
	for entry := pool.First; entry <= pool.Last; entry++ {
		free[entry] = true
	}
	for _, entry := range append(used, unserved...) {
		delete(free, entry)
	}
	given := missing[:min(len(missing), len(free))]
	for i := range given {
		given[i].EntryPort = nextFree(pool, preferredEntry(pool, given[i]), free)
		delete(free, given[i].EntryPort)
	}
	return given, nil
}

// preferredEntry is the port of pool that p is given when it is free. It follows
// from what p is, so a compute container that starts again comes back to the
// address it had, unless another took that meanwhile.
func preferredEntry(pool ccrow.PortRange, p ComputeContainerPort) int {
	h := fnv.New32a()
	fmt.Fprintf(h, "%s:%d", p.ComputeContainerID, p.Port)
	return pool.First + int(h.Sum32()%uint32(pool.Last-pool.First+1))
}

// nextFree is the first free port of pool from entry on, going round; free must
// not be empty.
func nextFree(pool ccrow.PortRange, entry int, free map[int]bool) int {
	for !free[entry] {
		if entry++; entry > pool.Last {
			entry = pool.First
		}
	}
	return entry
}

// AssignComputeContainerEntryPortsAcrossTenants gives every HTTP port of a running
// compute container that has none a free port of pool, while there are any; those
// in unserved lead nowhere and are given to none. They are given back when the
// compute container stops.
func (s *Store) AssignComputeContainerEntryPortsAcrossTenants(pool ccrow.PortRange, unserved []int) error {
	// Mostly nothing is missing, or the pool is used up: no transaction then.
	if given, err := freeEntryPorts(s.reader(), pool, unserved); err != nil || len(given) == 0 {
		return err
	}
	var changed []string
	err := s.db.Transaction(func(tx *gorm.DB) error {
		changed = nil
		given, err := freeEntryPorts(tx, pool, unserved)
		if err != nil {
			return err
		}
		for _, row := range given {
			err := computeContainerChildren(acrossTenants(tx).db, []string{row.ComputeContainerID}).Model(&ComputeContainerPort{}).Where("port = ?", row.Port).Update("entry_port", row.EntryPort).Error
			if err != nil {
				return err
			}
			changed = append(changed, row.ComputeContainerID)
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, id := range slices.Compact(changed) {
		s.Bus.Publish(bus.Event{Topic: ccrow.Topic, Key: id, Reason: ccrow.ChangeUpdated})
	}
	return nil
}

// ComputeContainerBehindEntryPortAcrossTenants is the compute container and its
// port that hold a port of the entry pool.
func (s *Store) ComputeContainerBehindEntryPortAcrossTenants(entry int) (id string, port int, err error) {
	var rows []ComputeContainerPort
	if entry > 0 {
		err = acrossTenants(s.reader()).db.Where("entry_port > 0 AND entry_port = ?", entry).Find(&rows).Error
	}
	if err == nil && len(rows) == 0 {
		err = ccrow.ErrNotFound
	}
	if err != nil {
		return "", 0, err
	}
	return rows[0].ComputeContainerID, rows[0].Port, nil
}
