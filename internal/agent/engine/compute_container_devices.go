package engine

import (
	"gpuworks.ai/gpuworks/internal/agent/gpu"
	agentruntime "gpuworks.ai/gpuworks/internal/agent/runtime"
)

// GrantDevices gives a compute container its cards through the device
// injection an instance's container goes through, on the given indexes. With
// no indexes the workload is granted no card, whatever its image says: where a
// node's default runtime would add cards on its own, the grant switches them
// off or names the runtime that adds none. A refusal leaves cc as it was.
func (e *Engine) GrantDevices(cc *agentruntime.WorkloadSpec, indexes []int) error {
	if len(indexes) == 0 && e.prober != nil {
		if _, ok := gpu.UngrantedLaunch(e.prober, agentruntime.TargetOf(e.Driver())); !ok {
			cc.Grant.RuntimeClass = agentruntime.PlainRuntimeClass
			return nil
		}
	}
	granted := *cc
	granted.GPUIndexes = append([]int(nil), indexes...)
	if err := e.applyDeviceInjection(&granted, granted.GPUIndexes); err != nil {
		return err
	}
	*cc = granted
	return nil
}
