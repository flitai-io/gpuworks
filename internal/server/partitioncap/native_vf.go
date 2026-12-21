package partitioncap

import (
	"slices"

	"gpuworks.ai/gpuworks/internal/accelerator"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// NativeVFPool describes maintenance of a hardware partition. Each VF is
// allocated exclusively, so this never offers software quota adjustment.
type NativeVFPool struct {
	Count  int
	Counts []int
	Busy   []int
}

// NativeSlice matches a held card by identity, independent of a recycled index.
func NativeSlice(gpu store.GPU, idents []string) bool {
	return gpu.PhysicalFunctionBDF != "" && len(idents) == 1 && idents[0] == accelerator.CardIdent(gpu.UUID, gpu.PCIeBDF)
}

// The same inventory rules power the action on the physical card and its POST.
// Never infer a free PF from missing children of a held card.
func (r Reports) NativePool(pf store.GPU, claimed func(int) bool) *NativeVFPool {
	node := r.node
	if node == nil || claimed == nil {
		return nil
	}
	host := accelerator.HostRuntime{OS: node.OS, Arch: node.Arch, Driver: node.RuntimeDriver}
	counts := accelerator.NativeVFCounts(pf.Vendor, pf.Name, pf.ArchID, pf.MemoryTotal)
	if node.State != store.NodeStateOnline || accelerator.NativeVFRuntimeMismatch(pf.Vendor, host) != nil ||
		len(counts) == 0 ||
		pf.Index < 0 || pf.UUID == "" || pf.PCIeBDF == "" || pf.PhysicalFunctionBDF != "" {
		return nil
	}
	pool := &NativeVFPool{Counts: counts}
	check := func(g store.GPU) {
		if claimed(g.Index) || g.HeldOutsidePlatform() || g.SchedulingHeldBy != "" {
			pool.Busy = append(pool.Busy, g.Index)
		}
	}
	check(pf)
	seen := map[int]bool{pf.Index: true}
	for _, g := range node.GPUs {
		if g.PhysicalFunctionBDF == "" || accelerator.NormalizeBDF(g.PhysicalFunctionBDF) != accelerator.NormalizeBDF(pf.PCIeBDF) {
			continue
		}
		if g.Index < 0 || seen[g.Index] || g.Ownership != "" || g.Vendor != pf.Vendor || g.UUID == "" || g.PCIeBDF == "" {
			return nil
		}
		seen[g.Index] = true
		pool.Count++
		check(g)
	}
	if pool.Count == 0 && pf.Healthy() {
		return pool
	}
	if slices.Contains(counts, pool.Count) && pf.Ownership == accelerator.CardHeldElsewhere {
		return pool
	}
	return nil
}
