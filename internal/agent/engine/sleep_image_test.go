package engine

import (
	"context"
	"log/slog"
	"testing"

	"gpuworks.ai/gpuworks/internal/agent/gpu"
	"gpuworks.ai/gpuworks/internal/proto"
)

func TestLegacyAscendL2OrderIsRejectedBeforeTouchingTheEngine(t *testing.T) {
	for _, cur := range []int{0, proto.SleepLevelL1} {
		h := newSleepHTTPServer(t)
		var report proto.InstanceStatus
		e := NewWithProber(&headlessTestDriver{}, func(status proto.InstanceStatus) { report = status }, slog.Default(), t.TempDir(), &gpu.FixedProber{VendorName: "ascend"})
		spec := proto.InstanceDesiredState{
			UUID: "legacy", Sleepable: true, APIPort: h.port(t), DesiredSleep: proto.SleepLevelL2,
			Image: "gpuworks/gpuworks-runner:cann9.1-910b-vllm0.26.0rc1-r2",
		}
		e.setSleepLevelLocked(spec.UUID, cur)
		e.reconcileSleep(context.Background(), spec)
		if len(h.calls) != 0 || report.State != proto.InstRunning || report.Phase != proto.PhaseSleep ||
			report.SleepLevel != cur || report.SleepTarget == nil || *report.SleepTarget != proto.SleepLevelL2 || report.Message == "" {
			t.Fatalf("refusal at level %d: calls=%v status=%+v", cur, h.calls, report)
		}
	}
}
