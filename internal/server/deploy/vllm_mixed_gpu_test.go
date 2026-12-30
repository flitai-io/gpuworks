package deploy

import (
	"slices"
	"testing"
)

func TestVLLMMixedSM90Version(t *testing.T) {
	for version, want := range map[string]bool{"0.34.0": true, "v0.34.1": true, "0.25.1": false, "latest": false, "": false} {
		if got := SupportsVLLMMixedSM90(version); got != want {
			t.Errorf("%q: mixed GPU switches supported = %v, want %v", version, got, want)
		}
	}
}
func TestVLLMMixedSM90Defaults(t *testing.T) {
	const fusion = "--compilation-config.pass_config.fuse_allreduce_rms"
	for _, tc := range []struct {
		name            string
		tp, pp, perNode int
		wantTP          bool
	}{
		{"cross-node TP", 2, 1, 1, true},
		{"PP only", 1, 2, 1, false},
		{"TP confined to each PP stage", 2, 2, 2, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for rank := range 2 {
				p := Params{Vendor: "nvidia", VLLMMixedSM90: true, ModelPath: "/model", TensorParallel: tc.tp, PipelineParallel: tc.pp, AssignedGPUs: tc.perNode, NNodes: 2, NodeRank: rank, Headless: rank != 0}
				got := BuildVLLM(p)
				if !argvHas(got.Argv, "--max-num-seqs", "256") || !argvHas(got.Argv, "--max-num-batched-tokens", "2048") || !slices.Contains(got.Argv, "--disable-flashinfer-autotune") {
					t.Errorf("rank %d: incompatible warmup limits: %v", rank, got.Argv)
				}
				if argvHas(got.Argv, fusion, "false") != tc.wantTP {
					t.Errorf("rank %d: TP fusion policy: %v", rank, got.Argv)
				}
				for _, key := range []string{"VLLM_ALLREDUCE_USE_SYMM_MEM", "VLLM_ALLREDUCE_USE_FLASHINFER"} {
					if value, exists := got.Env[key]; exists != tc.wantTP || exists && value != "0" {
						t.Errorf("rank %d: %s=%q, want TP fallback %v", rank, key, value, tc.wantTP)
					}
				}
			}
		})
	}
}

func TestVLLMMixedSM90PreservesSettings(t *testing.T) {
	p := Params{NNodes: 2, TensorParallel: 2, Vendor: "nvidia", VLLMMixedSM90: true, Quick: LaunchConfig{MaxNumSeqs: 24, MaxNumBatchedTokens: 6144}, TemplateArgs: []string{"--enable-flashinfer-autotune"}, ExtraArgs: []string{"--compilation-config.pass_config.fuse_allreduce_rms=true"}}
	got := BuildVLLM(p).Argv
	if !argvHas(got, "--max-num-seqs", "24") || !argvHas(got, "--max-num-batched-tokens", "6144") || slices.Contains(got, "--disable-flashinfer-autotune") || slices.Contains(got, "--compilation-config.pass_config.fuse_allreduce_rms") || !slices.Contains(got, p.ExtraArgs[0]) || !slices.Contains(got, p.TemplateArgs[0]) {
		t.Errorf("explicit settings must override mixed GPU defaults: %v", got)
	}
	p.TemplateArgs = nil
	p.ExtraArgs = []string{"--no-enable-flashinfer-autotune", "-cc", "{}"}
	p.Quick = LaunchConfig{MaxNumBatchedTokens: 128}
	got = BuildVLLM(p).Argv
	if !argvHas(got, "--max-num-seqs", "128") || slices.Contains(got, "--disable-flashinfer-autotune") || slices.Contains(got, "--compilation-config.pass_config.fuse_allreduce_rms") {
		t.Errorf("honor token budget and aliases: %v", got)
	}
	p.ExtraArgs = []string{"--compilation-config.pass_config", `{"fuse_allreduce_rms":true}`}
	if got := BuildVLLM(p).Argv; !argvHas(got, p.ExtraArgs[0], p.ExtraArgs[1]) || slices.Contains(got, "--compilation-config.pass_config.fuse_allreduce_rms") {
		t.Errorf("the explicit pass_config object must own its nested options: %v", got)
	}
	p.Quick = LaunchConfig{MaxModelLen: 8192, EnableChunkedPrefill: boolp(false)}
	if got := BuildVLLM(p).Argv; !argvHas(got, "--max-num-batched-tokens", "8192") {
		t.Errorf("unchunked prefill must admit a full prompt: %v", got)
	}
}

func TestVLLMMixedSM90NoChangesOutsideScope(t *testing.T) {
	for _, p := range []Params{
		{NNodes: 1, Vendor: "nvidia", VLLMMixedSM90: true},
		{NNodes: 2, Vendor: "nvidia"},
		{NNodes: 2, Vendor: "ascend", VLLMMixedSM90: true},
	} {
		p.TensorParallel = 2
		got := BuildVLLM(p)
		if slices.Contains(got.Argv, "--max-num-seqs") || slices.Contains(got.Argv, "--max-num-batched-tokens") || slices.Contains(got.Argv, "--disable-flashinfer-autotune") || got.Env["VLLM_ALLREDUCE_USE_SYMM_MEM"] != "" {
			t.Errorf("unexpected fallback for %s on %d nodes: %v", p.Vendor, p.NNodes, got.Argv)
		}
	}
}

func TestVLLMMixedSM90WithAutoContextAndEnvOverrides(t *testing.T) {
	const symm = "VLLM_ALLREDUCE_USE_SYMM_MEM"
	const flash = "VLLM_ALLREDUCE_USE_FLASHINFER"
	for _, maxLen := range []int{-1, 0} {
		p := Params{Vendor: "nvidia", ModelPath: "/model", VLLMMixedSM90: true, TensorParallel: 2, AssignedGPUs: 1, NNodes: 2, MasterAddr: "10.0.0.1", MasterPort: 29500, NodeAddress: "10.0.0.1", Quick: LaunchConfig{MaxModelLen: maxLen, EnableChunkedPrefill: boolp(false)}, TemplateEnv: map[string]string{symm: "1"}}
		if args := BuildVLLM(p).Argv; slices.Contains(args, "--max-num-batched-tokens") {
			t.Errorf("auto context %d should leave unchunked token limit to vLLM: %v", maxLen, args)
		}
		eng, err := SelectEngine(EngineVLLM)
		if err != nil {
			t.Fatal(err)
		}
		launch, err := ResolveLaunch(ResolveLaunchInput{Engine: eng, Params: p, Image: "gpuworks/gpuworks-runner:cuda13.0-vllm0.34.0-r1", ContainerOverrides: ContainerOverrides{Env: map[string]string{flash: "1"}}})
		if err != nil {
			t.Fatal(err)
		}
		if launch.Env[symm] != "1" || launch.Env[flash] != "1" {
			t.Errorf("explicit overrides lost: %v", launch.Env)
		}
	}
}
