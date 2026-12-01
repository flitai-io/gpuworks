package engine

import (
	agentruntime "gpuworks.ai/gpuworks/internal/agent/runtime"
)

// GrantDevices gives ws the cards at indexes exactly as an instance's
// container gets them (the vendor-neutral device injection: a typed
// runtime.DeviceGrant and the vendor's environment), for a container this
// engine does not run: an app's job run. Nothing else of an instance's is
// added. No cards is a CPU-only workload and grants nothing; a vendor whose
// runtime must be told its devices refuses that (DeviceSelectionError). On
// an error ws is left as it was.
func (e *Engine) GrantDevices(ws *agentruntime.WorkloadSpec, indexes []int) error {
	if len(indexes) == 0 {
		return nil
	}
	granted := *ws
	granted.GPUIndexes = append([]int(nil), indexes...)
	if err := e.applyDeviceInjection(&granted, granted.GPUIndexes); err != nil {
		return err
	}
	*ws = granted
	return nil
}
