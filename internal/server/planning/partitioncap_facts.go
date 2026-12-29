package planning

import (
	"gpuworks.ai/gpuworks/internal/server/partitioncap"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// PartitionNode projects a store.Node onto the pure value facts partitioncap
// consumes, preserving OwnedGPUs filtering.
func PartitionNode(node *store.Node) *partitioncap.Node {
	if node == nil {
		return nil
	}
	owned := node.OwnedGPUs()
	ownedGPUs := make([]partitioncap.GPU, len(owned))
	for i := range owned {
		ownedGPUs[i] = *PartitionGPU(&owned[i])
	}
	allGPUs := make([]partitioncap.GPU, len(node.GPUs))
	for i := range node.GPUs {
		allGPUs[i] = *PartitionGPU(&node.GPUs[i])
	}
	return &partitioncap.Node{
		Name:                    node.Name,
		UUID:                    node.UUID,
		Online:                  node.State == store.NodeStateOnline,
		OS:                      node.OS,
		GPUVendor:               node.GPUVendor,
		Arch:                    node.Arch,
		Framework:               node.Framework,
		FrameworkVersion:        node.FrameworkVersion,
		RuntimeDriver:           node.RuntimeDriver,
		PartitionAssets:         node.PartitionAssets,
		PartitionProbes:         node.PartitionProbes,
		PartitionSafetyProtocol: node.PartitionSafetyProtocol,
		OwnedGPUs:               ownedGPUs,
		GPUs:                    allGPUs,
	}
}

// PartitionGPU projects one store.GPU onto the pure value facts partitioncap
// consumes.
func PartitionGPU(gpu *store.GPU) *partitioncap.GPU {
	if gpu == nil {
		return nil
	}
	return &partitioncap.GPU{
		Index:               gpu.Index,
		UUID:                gpu.UUID,
		Name:                gpu.Name,
		Vendor:              gpu.Vendor,
		ArchID:              gpu.ArchID,
		PCIeBDF:             gpu.PCIeBDF,
		PhysicalFunctionBDF: gpu.PhysicalFunctionBDF,
		MemoryTotal:         gpu.MemoryTotal,
		Ownership:           gpu.Ownership,
		Healthy:             gpu.Healthy(),
		HeldOutsidePlatform: gpu.HeldOutsidePlatform(),
		SchedulingHeldBy:    string(gpu.SchedulingHeldBy),
	}
}
