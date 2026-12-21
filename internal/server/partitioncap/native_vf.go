package partitioncap

import (
	"gpuworks.ai/gpuworks/internal/accelerator"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// NativeSlice matches a held card by identity, independent of a recycled index.
func NativeSlice(gpu store.GPU, idents []string) bool {
	return gpu.PhysicalFunctionBDF != "" && len(idents) == 1 && idents[0] == accelerator.CardIdent(gpu.UUID, gpu.PCIeBDF)
}
