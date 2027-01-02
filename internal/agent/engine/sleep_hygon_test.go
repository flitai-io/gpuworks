package engine

import (
	"log/slog"
	"slices"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/internal/proto"
)

func TestReconcileHygonWakeRequiresRebuildForAffectedRunner(t *testing.T) {
	const image = "mirror.example/gpuworks/gpuworks-runner:dtk26.04-vllm0.21.0-r4"
	for _, tc := range []struct {
		name    string
		image   string
		imageID string
		level   int
		target  int
		rebuild bool
		calls   []string
	}{
		{name: "L1 to L2 also wakes the old engine", image: image, level: proto.SleepLevelL1, target: proto.SleepLevelL2, rebuild: true},
		{name: "retagged runner from config", image: "mirror.example/org/repacked:prod", imageID: hygonR4Config, level: proto.SleepLevelL1, rebuild: true},
		{name: "pinned manifest", image: "mirror.example/runner@" + hygonR4Manifest, level: proto.SleepLevelL2, rebuild: true},
		{name: "foreign namespace", image: "example.org/notgpuworks/gpuworks-runner:dtk26.04-vllm0.21.0-r4", level: proto.SleepLevelL1, calls: []string{"POST /wake_up"}},
		{name: "affected L2 wake", image: image, level: proto.SleepLevelL2, rebuild: true},
		{name: "L2 to L1 must wake before sleeping again", image: image, level: proto.SleepLevelL2, target: proto.SleepLevelL1, rebuild: true},
		{name: "digest alone does not identify the affected tag", image: "gpuworks/gpuworks-runner@sha256:" + strings.Repeat("b", 64), level: proto.SleepLevelL2,
			calls: []string{"POST /wake_up?tags=weights", "POST /collective_rpc", "POST /wake_up?tags=kv_cache", "POST /reset_prefix_cache"}},
		{name: "tag with digest", image: image + "@sha256:" + strings.Repeat("a", 64), level: proto.SleepLevelL2, rebuild: true},
		{name: "L1 wake on the affected image", image: image, level: proto.SleepLevelL1, rebuild: true},
		{name: "other runner L1 wakes normally", image: "gpuworks/gpuworks-runner:dtk26.04-vllm0.21.0-r5", level: proto.SleepLevelL1, calls: []string{"POST /wake_up"}},
		{name: "another Hygon image", image: "gpuworks/gpuworks-runner:dtk26.04-vllm0.21.0-r5", level: proto.SleepLevelL2,
			calls: []string{"POST /wake_up?tags=weights", "POST /collective_rpc", "POST /wake_up?tags=kv_cache", "POST /reset_prefix_cache"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newSleepHTTPServer(t)
			var statuses []proto.InstanceStatus
			e := newHermeticEngine(&headlessTestDriver{}, func(st proto.InstanceStatus) {
				statuses = append(statuses, st)
			}, slog.Default(), t.TempDir())
			spec := proto.InstanceDesiredState{UUID: "hygon-sleeper", Engine: "vllm", Image: tc.image,
				Sleepable: true, DesiredSleep: tc.target, APIPort: h.port(t)}
			e.setSleepLevelLocked(spec.UUID, tc.level)
			e.processLocked(spec.UUID).imageID = tc.imageID
			e.instanceLocked(spec.UUID).servingEpoch = 7
			e.reconcileSleep(t.Context(), spec)
			if len(statuses) != 1 {
				t.Fatalf("reports = %+v, want one terminal result", statuses)
			}
			st := statuses[0]
			if tc.rebuild {
				if st.State != proto.InstRemoving || st.RuntimeFailure != nil {
					t.Fatalf("affected wake = %+v, want a planned retirement without spending a retry", st)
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

const (
	hygonR4Manifest = "sha256:f7126ace70e3cf628f398668903a34ad0678268c964947e9b72943f35c66ad57"
	hygonR4Config   = "sha256:615cf5a56b94a5c38a39bba8e950544cc4f0a4531795c529a99e66bc59fc3cfb"
)

func TestProbeAndReportHygonSkipsUnsafeSleepPrewarm(t *testing.T) {
	for _, tc := range []struct {
		name, image, id string
		skip            bool
	}{
		{"tag", "gpuworks/gpuworks-runner:dtk26.04-vllm0.21.0-r4", "", true},
		{"private mirror", "local/runner:release", hygonR4Config, true},
		{"another revision", "gpuworks/gpuworks-runner:dtk26.04-vllm0.21.0-r5", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newSleepHTTPServer(t)
			var got reports
			e := newHermeticEngine(&headlessTestDriver{status: runtime.Status{Exists: true, Running: true}}, got.add, slog.Default(), t.TempDir())
			spec := proto.InstanceDesiredState{UUID: "hygon-prewarm", Engine: "vllm", Image: tc.image, Sleepable: true, SleepGen: 3, APIPort: h.port(t), StartTimeout: 10}
			e.processLocked(spec.UUID).imageID = tc.id
			if !e.probeAndReport(t.Context(), spec, "this-engine") || got.last().State != proto.InstRunning {
				t.Fatalf("expected a healthy instance, got %+v", got.all)
			}
			optimizing := false
			for _, st := range got.all {
				optimizing = optimizing || st.State == proto.InstOptimizing
			}
			if optimizing == tc.skip || slices.Contains(h.calls, "POST /sleep?level=1") == tc.skip || slices.Contains(h.calls, "POST /wake_up") == tc.skip {
				t.Fatalf("skip=%t, reports=%v, calls=%v", tc.skip, got.states(), h.calls)
			}
			if !tc.skip {
				return
			}
			e.mu.Lock()
			process := e.processOfLocked(spec.UUID)
			e.mu.Unlock()
			if !process.prewarmed || !process.sleepKnown || process.sleepLevel != 0 || process.sleepGen != spec.SleepGen {
				t.Fatalf("expected confirmed awake without a prewarm: %+v", process)
			}
			spec.SleepGen++
			count := len(got.all)
			e.reconcileSleep(t.Context(), spec)
			if len(got.all) != count+1 || got.last().SleepGen != spec.SleepGen {
				t.Fatalf("missing newer sleep acknowledgement: %+v", got.last())
			}
		})
	}
}
