package planning

import (
	"encoding/json"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/accelerator"
	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/deploy"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/parallelism"
	"gpuworks.ai/gpuworks/internal/server/scheduler"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func findWarning(warnings []messages.Warning, code string) *messages.Warning {
	for i := range warnings {
		if warnings[i].Code == code {
			return &warnings[i]
		}
	}
	return nil
}

// Reproduces the GWKS-1233 H20-3e (143771 MiB) + Qwen3-14B (27.5 GiB) whole-card
// evaluation with gpu_memory_utilization=0.55 against operator-enabled cards
// held by 122.5-133.2 GiB external processes vs non-enabled held cards.
func TestWholeCardForeignOccupancyStartupWarning(t *testing.T) {
	const h20Total int64 = 143771 << 20
	st := foreignStore(t)
	now := time.Now().UTC()
	encode := func(proc proto.CardProcess) string {
		raw, err := json.Marshal([]proto.CardProcess{proc})
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	assets, _ := json.Marshal([]proto.AssetReport{{Backend: accelerator.BackendNVIDIALogical, Root: "/assets", Files: []string{"libvgpu.so"}}})
	node := &store.Node{
		UUID: "h20-gwks-1233", Name: "172-30-8-111", State: store.NodeStateOnline,
		OS: "linux", Arch: "amd64", RuntimeDriver: "docker",
		Framework: "cuda", FrameworkVersion: "13.0", GPUVendor: "nvidia",
		PartitionSafetyProtocol: proto.PartitionSafetyForeignTracked,
		PartitionAssets:         string(assets),
		GPUs: []store.GPU{
			// GPU 0: operator-enabled, 131485138944 B (122.5 GiB) held outside -> ~17.9 GiB physical free.
			{Index: 0, Ident: "pci:0000:10:00.0", UUID: "GPU-h20-0", Name: "NVIDIA H20-3e", Vendor: "nvidia", ArchID: "sm_90", ComputeCapability: "9.0",
				MemoryTotal: h20Total, HealthStatus: "OK", SchedulingAllowedAt: &now,
				ForeignProcesses: encode(proto.CardProcess{PID: 1001, Name: "VLLM::EngineCore", MemoryBytes: 131485138944})},
			// GPU 1: clean card.
			{Index: 1, Ident: "pci:0000:20:00.0", UUID: "GPU-h20-1", Name: "NVIDIA H20-3e", Vendor: "nvidia", ArchID: "sm_90", ComputeCapability: "9.0",
				MemoryTotal: h20Total, HealthStatus: "OK"},
			// GPU 3: operator-enabled, 30 GiB held outside -> ~110.4 GiB physical free (enough for 0.55*140.4 = 77.2 GiB).
			{Index: 3, Ident: "pci:0000:30:00.0", UUID: "GPU-h20-3", Name: "NVIDIA H20-3e", Vendor: "nvidia", ArchID: "sm_90", ComputeCapability: "9.0",
				MemoryTotal: h20Total, HealthStatus: "OK", SchedulingAllowedAt: &now,
				ForeignProcesses: encode(proto.CardProcess{PID: 1003, Name: "python3", MemoryBytes: 30 << 30})},
			// GPU 4: operator-enabled, 143027863552 B (133.2 GiB) held outside -> ~7.2 GiB physical free.
			{Index: 4, Ident: "pci:0000:40:00.0", UUID: "GPU-h20-4", Name: "NVIDIA H20-3e", Vendor: "nvidia", ArchID: "sm_90", ComputeCapability: "9.0",
				MemoryTotal: h20Total, HealthStatus: "OK", SchedulingAllowedAt: &now,
				ForeignProcesses: encode(proto.CardProcess{PID: 1004, Name: "sglang::scheduler_TP0_EP0", MemoryBytes: 143027863552})},
			// GPU 5: NOT operator-enabled, 131485138944 B held outside -> refused for whole-card.
			{Index: 5, Ident: "pci:0000:50:00.0", UUID: "GPU-h20-5", Name: "NVIDIA H20-3e", Vendor: "nvidia", ArchID: "sm_90", ComputeCapability: "9.0",
				MemoryTotal: h20Total, HealthStatus: "OK",
				ForeignProcesses: encode(proto.CardProcess{PID: 1005, Name: "VLLM::EngineCore", MemoryBytes: 131485138944})},
		},
	}
	var probes []proto.PartitionProbeResult
	for _, g := range node.GPUs {
		idx := g.Index
		probes = append(probes, proto.PartitionProbeResult{Backend: accelerator.BackendNVIDIALogical, GPUIndex: &idx, Status: proto.PartitionProbePassed})
	}
	probeJSON, _ := json.Marshal(probes)
	node.PartitionProbes = string(probeJSON)
	model := &store.Model{WeightBytes: int64(27.5 * float64(int64(1)<<30))}
	base := Input{
		Model: model, Node: node, Engine: "vllm",
		Quick:   deploy.LaunchConfig{Dtype: "bfloat16", MaxModelLen: 1024, GPUMemUtil: 0.55},
		Consent: scheduler.Consent{CardsChosen: true},
	}

	t.Run("operator-enabled GPU 0 warns on whole-card startup shortfall", func(t *testing.T) {
		in := base
		in.GPUIndexes = []int{0}
		out := in.Evaluate(st)
		if !out.Result.OK || out.Result.Plan == nil || out.Result.Plan.GPUIndexes[0] != 0 {
			t.Fatalf("GPU 0 whole-card = ok %v %+v, want ADR 0068 operator-enabled override admitted", out.Result.OK, out.Result.Message)
		}
		w := findWarning(out.Warnings, messages.WarningPlanningForeignOccupancyStartup)
		if w == nil {
			t.Fatalf("expected %s warning, got %+v", messages.WarningPlanningForeignOccupancyStartup, out.Warnings)
		}
		if w.Params["gpus"] != "0" || w.Params["foreign_gib"] != "122.5" || w.Params["required_gib"] != "77.2" || w.Params["available_gib"] != "17.9" {
			t.Fatalf("warning params = %+v", w.Params)
		}
	})

	t.Run("operator-enabled GPU 4 warns with tighter remaining memory", func(t *testing.T) {
		in := base
		in.GPUIndexes = []int{4}
		out := in.Evaluate(st)
		if !out.Result.OK {
			t.Fatalf("GPU 4 whole-card = %+v", out.Result.Message)
		}
		w := findWarning(out.Warnings, messages.WarningPlanningForeignOccupancyStartup)
		if w == nil {
			t.Fatalf("expected %s warning, got %+v", messages.WarningPlanningForeignOccupancyStartup, out.Warnings)
		}
		if w.Params["gpus"] != "4" || w.Params["foreign_gib"] != "133.2" || w.Params["required_gib"] != "77.2" || w.Params["available_gib"] != "7.2" {
			t.Fatalf("warning params = %+v", w.Params)
		}
	})

	t.Run("TP2 across GPU 0 and GPU 4 names both and uses binding GPU 4 figures", func(t *testing.T) {
		in := base
		in.GPUIndexes = []int{0, 4}
		in.Parallel = parallelism.Spec{TP: 2}
		out := in.Evaluate(st)
		if !out.Result.OK {
			t.Fatalf("TP2 [0,4] = %+v", out.Result.Message)
		}
		w := findWarning(out.Warnings, messages.WarningPlanningForeignOccupancyStartup)
		if w == nil {
			t.Fatalf("expected %s warning, got %+v", messages.WarningPlanningForeignOccupancyStartup, out.Warnings)
		}
		if w.Params["gpus"] != "0, 4" || w.Params["foreign_gib"] != "133.2" || w.Params["available_gib"] != "7.2" {
			t.Fatalf("warning params = %+v", w.Params)
		}
	})

	t.Run("operator-enabled card with enough room emits no warning", func(t *testing.T) {
		in := base
		in.GPUIndexes = []int{3}
		out := in.Evaluate(st)
		if !out.Result.OK {
			t.Fatalf("GPU 3 = %+v", out.Result.Message)
		}
		if w := findWarning(out.Warnings, messages.WarningPlanningForeignOccupancyStartup); w != nil {
			t.Fatalf("unexpected warning on card with enough free memory: %+v", w)
		}
	})

	t.Run("clean GPU 1 emits no warning", func(t *testing.T) {
		in := base
		in.GPUIndexes = []int{1}
		out := in.Evaluate(st)
		if !out.Result.OK {
			t.Fatalf("GPU 1 = %+v", out.Result.Message)
		}
		if w := findWarning(out.Warnings, messages.WarningPlanningForeignOccupancyStartup); w != nil {
			t.Fatalf("unexpected warning on clean card: %+v", w)
		}
	})

	t.Run("dGPU partition on GPU 0 does not emit whole-card startup warning", func(t *testing.T) {
		in := base
		in.Model = &store.Model{WeightBytes: 1 << 30}
		in.Quick.GPUMemUtil = 0.9
		in.GPUIndexes = []int{0}
		in.VRAMLimitBytes = 8 << 30
		in.PartitionBackend = accelerator.BackendNVIDIALogical
		out := in.Evaluate(st)
		if !out.Result.OK {
			t.Fatalf("8 GiB partition on GPU 0 = %+v", out.Result.Message)
		}
		if w := findWarning(out.Warnings, messages.WarningPlanningForeignOccupancyStartup); w != nil {
			t.Fatalf("unexpected whole-card warning on partition: %+v", w)
		}
	})

	t.Run("non-enabled GPU 5 is refused with gpus_held_outside_platform", func(t *testing.T) {
		in := base
		in.GPUIndexes = []int{5}
		out := in.Evaluate(st)
		if out.Result.OK || out.Result.Message.Code != scheduler.ReasonGPUsHeldOutsidePlatform {
			t.Fatalf("GPU 5 whole-card = ok %v %+v, want %s", out.Result.OK, out.Result.Message, scheduler.ReasonGPUsHeldOutsidePlatform)
		}
		if w := findWarning(out.Warnings, messages.WarningPlanningForeignOccupancyStartup); w != nil {
			t.Fatalf("refused evaluation should not carry startup warning: %+v", w)
		}
	})

	t.Run("unloaded evaluation never leaks transient foreign occupancy warning", func(t *testing.T) {
		in := base
		in.GPUIndexes = []int{0}
		in.Unloaded = true
		out := in.Evaluate(st)
		if w := findWarning(out.Warnings, messages.WarningPlanningForeignOccupancyStartup); w != nil {
			t.Fatalf("unloaded evaluation leaked foreign warning: %+v", w)
		}
	})

	t.Run("non-utilization-sized engine uses PerGPUBytes instead of MemoryTotal*GPUMemUtil", func(t *testing.T) {
		// On GPU 0, ~17.9 GiB is physically free beside the 122.5 GiB foreign process.
		// Engine "callable" does not size itself by gpu_memory_utilization (UtilizationIsShare == false):
		// a 27.5 GiB model warns with PerGPUBytes (~29.5 GiB), while a 10 GiB model fits without warning.
		in := base
		in.Engine = "callable"
		in.GPUIndexes = []int{0}
		out := in.Evaluate(st)
		if !out.Result.OK || out.Result.Plan == nil {
			t.Fatalf("callable 27.5 GiB on GPU 0 = ok %v %+v", out.Result.OK, out.Result.Message)
		}
		w := findWarning(out.Warnings, messages.WarningPlanningForeignOccupancyStartup)
		if w == nil {
			t.Fatalf("expected %s warning for callable 27.5 GiB model, got %+v", messages.WarningPlanningForeignOccupancyStartup, out.Warnings)
		}
		if w.Params["required_gib"] != startupGiB(out.Result.Plan.PerGPUBytes) || w.Params["available_gib"] != "17.9" {
			t.Fatalf("callable warning params = %+v, want required_gib=%s available_gib=17.9", w.Params, startupGiB(out.Result.Plan.PerGPUBytes))
		}
		small := in
		small.Model = &store.Model{WeightBytes: 10 << 30}
		smallOut := small.Evaluate(st)
		if !smallOut.Result.OK {
			t.Fatalf("callable 10 GiB on GPU 0 = %+v", smallOut.Result.Message)
		}
		if w := findWarning(smallOut.Warnings, messages.WarningPlanningForeignOccupancyStartup); w != nil {
			t.Fatalf("callable 10 GiB fits in 17.9 GiB free and should not warn: %+v", w)
		}
	})

	t.Run("sleeping residue and foreign occupancy combine when computing free memory", func(t *testing.T) {
		// 140.4 GiB card with 50 GiB foreign + 20 GiB sleeping residue -> 70.4 GiB free.
		// Whole-card startup at util=0.55 needs 77.2 GiB (> 70.4 GiB), while without
		// sleeping residue 90.4 GiB would be enough; verify both are deducted.
		snap := scheduler.NodeSnapshot{
			GPUs: []scheduler.GPU{{
				Index: 0, MemoryTotal: h20Total, Schedulable: true,
				HeldOutsidePlatform: true, ForeignBytes: 50 << 30, SleepingBytes: 20 << 30,
			}},
		}
		req := scheduler.Request{GPUMemUtil: 0.55, UtilizationIsShare: true}
		res := scheduler.Result{OK: true, Plan: &scheduler.Plan{GPUIndexes: []int{0}, PerGPUBytes: 30 << 30}}
		warnings := foreignWholeCardStartupWarnings(snap, req, res)
		w := findWarning(warnings, messages.WarningPlanningForeignOccupancyStartup)
		if w == nil {
			t.Fatalf("expected %s when sleeping + foreign leave 70.4 GiB < 77.2 GiB", messages.WarningPlanningForeignOccupancyStartup)
		}
		if w.Params["gpus"] != "0" || w.Params["foreign_gib"] != "50.0" || w.Params["required_gib"] != "77.2" || w.Params["available_gib"] != "70.4" {
			t.Fatalf("combined sleeping+foreign params = %+v", w.Params)
		}
		// Without sleeping residue, 90.4 GiB free >= 77.2 GiB -> no warning.
		snap.GPUs[0].SleepingBytes = 0
		if got := foreignWholeCardStartupWarnings(snap, req, res); len(got) != 0 {
			t.Fatalf("without sleeping residue expected no warning, got %+v", got)
		}
	})
}
