package planning

import "gpuworks.ai/gpuworks/internal/server/store"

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
