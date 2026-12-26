package engine

import (
	"log/slog"
	"slices"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/accelerator"
	"gpuworks.ai/gpuworks/internal/proto"
)

func TestReconcileHygonWakeRequiresRebuildForAffectedRunner(t *testing.T) {
	const image = "mirror.example/gpuworks/gpuworks-runner:dtk26.04-vllm0.21.0-r4"
	for _, tc := range []struct {
		name    string
		image   string
		vendor  string
		level   int
		target  int
		rebuild bool
		calls   []string
	}{
		{name: "L1 to L2 also wakes the old engine", image: image, vendor: accelerator.VendorHygon, level: proto.SleepLevelL1, target: proto.SleepLevelL2, rebuild: true},
		{name: "affected L2 wake", image: image, vendor: accelerator.VendorHygon, level: proto.SleepLevelL2, rebuild: true},
		{name: "L2 to L1 must wake before sleeping again", image: image, vendor: accelerator.VendorHygon, level: proto.SleepLevelL2, target: proto.SleepLevelL1, rebuild: true},
		{name: "digest alone does not identify the affected tag", image: "gpuworks/gpuworks-runner@sha256:" + strings.Repeat("b", 64), vendor: accelerator.VendorHygon, level: proto.SleepLevelL2,
			calls: []string{"POST /wake_up?tags=weights", "POST /collective_rpc", "POST /wake_up?tags=kv_cache", "POST /reset_prefix_cache"}},
		{name: "tag with digest", image: image + "@sha256:" + strings.Repeat("a", 64), vendor: accelerator.VendorHygon, level: proto.SleepLevelL2, rebuild: true},
		{name: "L1 wake on the affected image", image: image, vendor: accelerator.VendorHygon, level: proto.SleepLevelL1, rebuild: true},
		{name: "other runner L1 wakes normally", image: "gpuworks/gpuworks-runner:dtk26.04-vllm0.21.0-r5", vendor: accelerator.VendorHygon, level: proto.SleepLevelL1, calls: []string{"POST /wake_up"}},
		{name: "other vendor L1 wakes normally", image: image, vendor: accelerator.VendorNVIDIA, level: proto.SleepLevelL1, calls: []string{"POST /wake_up"}},
		{name: "another Hygon image", image: "gpuworks/gpuworks-runner:dtk26.04-vllm0.21.0-r5", vendor: accelerator.VendorHygon, level: proto.SleepLevelL2,
			calls: []string{"POST /wake_up?tags=weights", "POST /collective_rpc", "POST /wake_up?tags=kv_cache", "POST /reset_prefix_cache"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newSleepHTTPServer(t)
			var statuses []proto.InstanceStatus
			e := newHermeticEngine(&headlessTestDriver{}, func(st proto.InstanceStatus) {
				statuses = append(statuses, st)
			}, slog.Default(), t.TempDir())
			e.prober = namedVendorProber{vendor: tc.vendor}
			spec := proto.InstanceDesiredState{UUID: "hygon-sleeper", Engine: "vllm", Image: tc.image,
				Sleepable: true, DesiredSleep: tc.target, APIPort: h.port(t)}
			e.setSleepLevelLocked(spec.UUID, tc.level)
			e.instanceLocked(spec.UUID).servingEpoch = 7
			e.reconcileSleep(t.Context(), spec)
			if len(statuses) != 1 {
				t.Fatalf("reports = %+v, want one terminal result", statuses)
			}
			st := statuses[0]
			if tc.rebuild {
				if st.State != proto.InstFailed || st.RuntimeFailure == nil || st.RuntimeFailure.Code != proto.ErrorSleepStateUncertain || st.Phase != proto.PhaseSleep {
					t.Fatalf("affected wake = %+v, want a failed generation in the sleep phase", st)
				}
				if e.servingEpochLocked(spec.UUID) != 0 {
					t.Fatal("the old generation must be removed from the serving watch")
				}
			} else if st.State != proto.InstRunning || st.SleepLevel != 0 {
				t.Fatalf("supported wake = %+v, want running and awake", st)
			}
			if !slices.Equal(h.calls, tc.calls) {
				t.Fatalf("engine calls = %v, want %v", h.calls, tc.calls)
			}
		})
	}
}

func TestHygonPrewarmDoesNotWakeAnAffectedRunner(t *testing.T) {
	for _, tc := range []struct {
		tag   string
		calls []string
	}{
		{"dtk26.04-vllm0.21.0-r4", nil},
		{"dtk26.04-vllm0.21.0-r5", []string{"POST /sleep?level=1", "POST /wake_up"}},
	} {
		t.Run(tc.tag, func(t *testing.T) {
			h := newSleepHTTPServer(t)
			e := newHermeticEngine(&headlessTestDriver{}, func(proto.InstanceStatus) {}, slog.Default(), t.TempDir())
			e.prober = namedVendorProber{vendor: accelerator.VendorHygon}
			spec := proto.InstanceDesiredState{
				UUID: "hygon-prewarm", Engine: "vllm", Image: "gpuworks/gpuworks-runner:" + tc.tag,
				Sleepable: true, APIPort: h.port(t),
			}
			if err := e.prewarmSleep(t.Context(), spec, "container"); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(h.calls, tc.calls) {
				t.Fatalf("prewarm calls = %v, want %v", h.calls, tc.calls)
			}
		})
	}
}
