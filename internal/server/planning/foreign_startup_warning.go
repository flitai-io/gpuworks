package planning

import (
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/scheduler"
)

// foreignWholeCardStartupWarnings warns when a whole-card plan lands on an
// operator-enabled card whose known outside-platform occupancy leaves less
// physical memory free than the engine will try to reserve at startup.
//
// Per ADR 0068 items 1 and 14, an operator-enabled held card remains admissible
// for whole-card work without subtracting ForeignBytes from whole-card
// capacity. Surfacing this warning in evaluation ensures operators are not
// given a silent ok=true when startup will almost certainly fail with CUDA OOM.
func foreignWholeCardStartupWarnings(snap scheduler.NodeSnapshot, req scheduler.Request, result scheduler.Result) []messages.Warning {
	if !result.OK || result.Plan == nil || req.PerGPULimitBytes > 0 {
		return nil
	}
	byIndex := make(map[int]scheduler.GPU, len(snap.GPUs))
	for _, g := range snap.GPUs {
		byIndex[g.Index] = g
	}
	var affected []int
	var binding scheduler.GPU
	var bindingFree, bindingRequired int64
	for _, index := range result.Plan.GPUIndexes {
		g, ok := byIndex[index]
		if !ok || g.SharedByMemory || !g.HeldOutsidePlatform || g.ForeignBytes <= 0 || g.MemoryTotal <= 0 {
			continue
		}
		free := max(g.MemoryTotal-g.SleepingBytes-g.ForeignBytes, 0)
		required := result.Plan.PerGPUBytes
		if req.UtilizationIsShare && req.GPUMemUtil > 0 {
			if reserve := int64(float64(g.MemoryTotal) * req.GPUMemUtil); reserve > required {
				required = reserve
			}
		}
		if required <= free {
			continue
		}
		if len(affected) == 0 || free < bindingFree || (free == bindingFree && g.ForeignBytes > binding.ForeignBytes) {
			binding, bindingFree, bindingRequired = g, free, required
		}
		affected = append(affected, index)
	}
	if len(affected) == 0 {
		return nil
	}
	return []messages.Warning{messages.NewWarning(messages.WarningPlanningForeignOccupancyStartup, map[string]any{
		"gpus":          joinInts(affected),
		"foreign_gib":   startupGiB(binding.ForeignBytes),
		"required_gib":  startupGiB(bindingRequired),
		"available_gib": startupGiB(bindingFree),
	})}
}
