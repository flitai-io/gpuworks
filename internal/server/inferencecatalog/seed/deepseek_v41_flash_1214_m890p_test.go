package seed

import (
	"slices"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/chipmatch"
	"gpuworks.ai/gpuworks/internal/server/deploy"
	"gpuworks.ai/gpuworks/internal/server/placement"
)

func TestDeepSeekV41Flash1214M890P(t *testing.T) {
	_, spec := catalogSpec(t, "deepseek-ai/deepseek-v4.1-flash-1214", "mxfp4-sglang-ppu-m890p-tp8-1m")
	pred := chipmatch.Predicate{Vendor: spec.GPUs.Vendor, Name: spec.GPUs.Name, CC: spec.GPUs.CC}
	for _, tc := range []struct {
		name, vendor string
		want         bool
	}{
		{"ZW-M890P", "ppu", true}, {"M890P", "ppu", true}, {"PPU ZW-M890P 144GB", "ppu", true},
		{"ZW810E", "ppu", false}, {"PPU-M890", "ppu", false}, {"M890P2", "ppu", false},
		{"XM890P", "ppu", false}, {"ZW-M890P", "nvidia", false},
	} {
		if chipmatch.Evaluate(chipmatch.GPU{Name: tc.name, Vendor: tc.vendor}, pred).Matched != tc.want {
			t.Errorf("unexpected match for %s/%s", tc.vendor, tc.name)
		}
	}
	if spec.Engine != "sglang" || spec.Image != "quay.io/gpuworks/gpuworks-runner:hggc13.0-sglang0.5.23-r5" || spec.StartTimeoutSec != 7200 {
		t.Fatalf("unexpected startup configuration: %s, %s, %d", spec.Engine, spec.Image, spec.StartTimeoutSec)
	}
	if spec.Placement == nil {
		t.Fatal("missing single-node placement")
	}
	resolve := func(count, nodes int, memory float64) placement.Result {
		t.Helper()
		res, err := placement.Resolve(t.Context(), spec.Placement.Resolver, placement.GPU{
			Count: count, NNodes: nodes, MinMemoryGiB: memory, Vendor: "ppu",
		})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	for _, tc := range []struct {
		cards, nodes int
		memory       float64
	}{
		{4, 1, 126.7}, {8, 2, 126.7},
	} {
		if resolve(tc.cards, tc.nodes, tc.memory).Reason == "" {
			t.Errorf("accepted unsupported placement %+v", tc)
		}
	}
	if !slices.Equal(spec.ImageSources, []string{"docker.io/gpuworks/gpuworks-runner:hggc13.0-sglang0.5.23-r5"}) {
		t.Fatalf("unexpected r5 mirrors: %v", spec.ImageSources)
	}
	if spec.WeightBytes != 510296712944 || len(spec.Weights.Sources) != 2 ||
		spec.Weights.Sources[0].Revision != "71adb740d3f5f40f41592fe20bbcd31683f811da" ||
		spec.Weights.Sources[1].Revision != "8108c1f477ea07125394e8be834696f6f9b13cfe" {
		t.Fatal("the TP8 profile must retain the original 1214 checkpoint and its size")
	}
	res := resolve(8, 1, 96)
	if res.GPUMemoryMiBPerDevice != 0 {
		t.Fatal("unmeasured per-card memory must not override the weight estimate")
	}
	if res.Reason != "" || res.Variables["TP_SIZE"] != int64(8) {
		t.Fatalf("unexpected TP8 placement: %+v", res)
	}
	materialized, err := deploy.Materialize(deploy.MaterializeInput{
		Engine: spec.Engine, TemplateArgs: spec.Args, EngineVersion: "0.5.23",
	})
	if err != nil {
		t.Fatal(err)
	}
	engine, err := deploy.SelectEngine(spec.Engine)
	if err != nil {
		t.Fatal(err)
	}
	launch, err := deploy.ResolveLaunch(deploy.ResolveLaunchInput{
		Engine: engine, Entrypoint: spec.Entrypoint, APIContract: spec.API, PlacementVariables: res.Variables,
		Params: deploy.Params{
			ModelPath: "/model", ServedName: "deepseek", APIPort: 30000,
			AssignedGPUs: 8, TensorParallel: 8, PipelineParallel: 1,
			Quick: materialized.Quick, TemplateArgs: materialized.TemplateResidual, TemplateEnv: spec.Env,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{
		"PCCL_OOB_NET_IFNAME": "lo", "PCCL_SOCKET_IFNAME": "lo", "SGLANG_JIT_DEEPGEMM_PRECOMPILE": "0",
	} {
		if got := launch.Env[key]; got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}
	command := append(slices.Clone(launch.Entrypoint), launch.Argv...)
	for flag, value := range map[string]string{
		"--tp-size": "8", "--context-length": "1048576", "--dist-timeout": "3600",
		"--mem-fraction-static": "0.88", "--reasoning-parser": "auto", "--tool-call-parser": "auto",
	} {
		if commandFlagCount(command, flag) != 1 || !containsArgumentPair(command, flag, value) {
			t.Errorf("want exactly one %s %s in %v", flag, value, command)
		}
	}
	for _, flag := range []string{"--trust-remote-code", "--enable-metrics", "--enable-cache-report"} {
		if commandFlagCount(command, flag) != 1 {
			t.Errorf("want exactly one %s in %v", flag, command)
		}
	}
}
