package engine

import (
	"context"

	"gpuworks.ai/gpuworks/internal/agent/gpu"
	agentruntime "gpuworks.ai/gpuworks/internal/agent/runtime"
)

// GrantDevices gives ws the cards at indexes exactly as an instance's
// container gets them (the vendor-neutral device injection: a typed
// runtime.DeviceGrant and the vendor's environment), for a container this
// engine does not run: an app's job run. Nothing else of an instance's is
// added. No cards is a CPU-only workload and grants nothing; a vendor whose
// runtime must be told its devices refuses that (DeviceSelectionError). On
// an error ws is left as it was.
//
// A privileged workload sees every device of the host, so the vendor's
// library there counts the host's cards: its visibility variables name the
// granted cards as the host does (hostVisibility), not renumbered from
// zero.
func (e *Engine) GrantDevices(ws *agentruntime.WorkloadSpec, indexes []int) error {
	if len(indexes) == 0 {
		return nil
	}
	granted := *ws
	granted.GPUIndexes = append([]int(nil), indexes...)
	if err := e.applyDeviceInjection(&granted, granted.GPUIndexes); err != nil {
		return err
	}
	if ws.Privileged {
		e.hostVisibility(&granted, indexes)
	}
	*ws = granted
	return nil
}

// hostVisibility sets the visibility variables of a privileged workload's
// grant to the host's identities of its cards: what the vendor's injection
// gives a container that sees the host's whole /dev (runtime.ViewHost),
// asked through the same vendor-neutral path. Only variables the grant set
// change; a vendor whose host view cannot be resolved keeps the grant's.
func (e *Engine) hostVisibility(ws *agentruntime.WorkloadSpec, indexes []int) {
	if e.prober == nil {
		return
	}
	target := agentruntime.TargetOf(e.Driver())
	target.View = agentruntime.ViewHost
	inj := gpu.ResolveInjection(context.Background(), e.prober, gpu.InjectionRequest{Indexes: indexes, Runtime: target, NNodes: 1, DockerArgs: ws.DockerArgs, Env: ws.Env})
	if inj.Failure != nil || inj.UnsupportedReason != "" {
		return
	}
	for key, value := range inj.Env {
		if _, set := ws.Env[key]; set {
			ws.Env[key] = value
		}
	}
}
