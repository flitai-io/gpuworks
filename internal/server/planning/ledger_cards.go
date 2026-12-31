package planning

import "gpuworks.ai/gpuworks/internal/server/store"

// pdGPUReservationReader and fleetPDGPUReservationReader are optional narrow
// store capabilities satisfied by *store.Store so reservation enforcement works
// everywhere without forcing unrelated unit-test fakes to implement them.
type pdGPUReservationReader interface {
	ActivePDGPUReservationsForNode(nodeID uint) ([]store.PDGPUReservation, error)
}

type fleetPDGPUReservationReader interface {
	ActivePDGPUReservationsByNode() (map[uint][]store.PDGPUReservation, error)
}

// chargeCardClaims charges the cards held whole outside the instances (compute
// containers, ADR 0173) on top of what the instances take: such a card is
// wholly allocated wherever something is placed.
func chargeCardClaims(allocations map[int]GPUAllocation, node *store.Node, claims map[int]string) {
	if len(claims) == 0 {
		return
	}
	for _, gpu := range node.OwnedGPUs() {
		holder, ok := claims[gpu.Index]
		if !ok {
			continue
		}
		allocation := allocations[gpu.Index]
		allocation.WholeGPUAllocated, allocation.ComputeContainer = true, holder
		allocation.AllocatedBytes, allocation.SleepingBytes = gpu.MemoryTotal, 0
		allocations[gpu.Index] = allocation
	}
}

// chargePDGPUReservations charges cards held by an active PD full-card swap
// reservation (ADR 0159) against every deployment and role other than the
// reservation's own (forDepID, forRole).
func chargePDGPUReservations(allocations map[int]GPUAllocation, node *store.Node, reservations []store.PDGPUReservation, forDepID uint, forRole string) {
	if len(reservations) == 0 {
		return
	}
	byIdx := make(map[int]store.PDGPUReservation, len(reservations))
	for _, r := range reservations {
		if forDepID != 0 && r.DeploymentID == forDepID && forRole != "" && r.Role == forRole {
			continue
		}
		byIdx[r.GPUIndex] = r
	}
	if len(byIdx) == 0 {
		return
	}
	for _, gpu := range node.OwnedGPUs() {
		if _, ok := byIdx[gpu.Index]; !ok {
			continue
		}
		allocation := allocations[gpu.Index]
		allocation.WholeGPUAllocated = true
		allocation.AllocatedBytes, allocation.SleepingBytes = gpu.MemoryTotal, 0
		allocations[gpu.Index] = allocation
	}
}
