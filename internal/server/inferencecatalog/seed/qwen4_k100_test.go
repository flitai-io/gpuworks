package seed

import (
	"regexp"
	"slices"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/deploy"
	"gpuworks.ai/gpuworks/internal/server/placement"
)

func TestQwen4HygonK100AISpecs(t *testing.T) {
	specs := []struct {
		name           string
		scenario       string
		contextLength  string
		maxRunning     string
		mambaRatio     string
		wantDFlash2    bool
		wantComponents int
	}{
		{
			name:           "w8a8-sglang-hygon-k100ai-tp2-dflash2",
			scenario:       "latency",
			contextLength:  "131072",
			maxRunning:     "80",
			mambaRatio:     "3.2",
			wantDFlash2:    true,
			wantComponents: 2,
		},
		{
			name:           "w8a8-sglang-hygon-k100ai-tp2",
			scenario:       "throughput",
			contextLength:  "262144",
			maxRunning:     "160",
			mambaRatio:     "1.6",
			wantDFlash2:    false,
			wantComponents: 0,
		},
	}

	for _, tc := range specs {
		t.Run(tc.name, func(t *testing.T) {
			model, spec := catalogSpec(t, "qwen/qwen4-35b-a3b", tc.name)
			if spec.Scenario != tc.scenario {
				t.Errorf("scenario = %q, want %q", spec.Scenario, tc.scenario)
			}
			if spec.Image != "gpuworks/gpuworks-runner:dtk26.04-sglang0.5.23-r3" {
				t.Errorf("image = %q, want dtk26.04-sglang0.5.23-r3", spec.Image)
			}
			if len(spec.Components) != tc.wantComponents {
				t.Errorf("components count = %d, want %d", len(spec.Components), tc.wantComponents)
			}
			if len(spec.Assets) != 1 || spec.Assets[0].File != "assets/qwen4-35b-k100.tar.gz" {
				t.Fatalf("unexpected assets: %+v", spec.Assets)
			}

			// GPU name matching: must match K100_AI and reject BW1000.
			re := regexp.MustCompile(spec.GPUs.Name)
			if spec.GPUs.Vendor != "hygon" || !re.MatchString("K100_AI") {
				t.Errorf("spec %s should match Hygon K100_AI (vendor=%q pattern=%q)", tc.name, spec.GPUs.Vendor, spec.GPUs.Name)
			}
			if re.MatchString("BW1000") {
				t.Errorf("spec %s must not match Hygon BW1000 (pattern=%q)", tc.name, spec.GPUs.Name)
			}

			// Placement checks: accepts 2x64GB, rejects 1 card, 4 cards, and 32GB cards.
			okRes, err := placement.Resolve(t.Context(), spec.Placement.Resolver, placement.GPU{
				Vendor: "hygon", Count: 2, NNodes: 1, MinMemoryGiB: 64,
			})
			if err != nil || okRes.Reason != "" || okRes.Variables["TP_SIZE"] != int64(2) {
				t.Fatalf("2x64GB placement failed: %+v, err=%v", okRes, err)
			}
			for _, bad := range []placement.GPU{
				{Vendor: "hygon", Count: 1, NNodes: 1, MinMemoryGiB: 64},
				{Vendor: "hygon", Count: 4, NNodes: 1, MinMemoryGiB: 64},
				{Vendor: "hygon", Count: 2, NNodes: 1, MinMemoryGiB: 32},
			} {
				res, err := placement.Resolve(t.Context(), spec.Placement.Resolver, bad)
				if err != nil || res.Reason == "" {
					t.Errorf("expected placement rejection for %+v, got %+v err=%v", bad, res, err)
				}
			}

			engine, err := deploy.SelectEngine(spec.Engine)
			if err != nil {
				t.Fatal(err)
			}
			launch, _, err := deploy.ResolveLaunchWithWarnings(deploy.ResolveLaunchInput{
				Engine:             engine,
				Entrypoint:         spec.Entrypoint,
				APIContract:        spec.API,
				PlacementVariables: okRes.Variables,
				PreStartScript:     spec.PreStartScript,
				Params: deploy.Params{
					Vendor:         "hygon",
					AssignedGPUs:   2,
					TensorParallel: 2,
					ModelPath:      "/model",
					APIPort:        30000,
					TemplateArgs:   spec.Args,
					TemplateEnv:    spec.Env,
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			cmd := append(slices.Clone(launch.Entrypoint), launch.Argv...)

			if !slices.Contains(model.InputModalities, "image") || slices.Contains(cmd, "--language-only") {
				t.Error("K100_AI specs must keep multimodal image input enabled")
			}
			for flag, want := range map[string]string{
				"--tp-size":                 "2",
				"--attention-backend":       "fa3",
				"--page-size":               "64",
				"--context-length":          tc.contextLength,
				"--chunked-prefill-size":    "8192",
				"--scheduler-recv-interval": "10",
				"--mamba-ssm-dtype":         "bfloat16",
				"--mamba-full-memory-ratio": tc.mambaRatio,
				"--mem-fraction-static":     "0.88",
				"--max-running-requests":    tc.maxRunning,
				"--reasoning-parser":        "qwen3",
				"--tool-call-parser":        "qwen3_coder",
			} {
				if got := commandFlagValue(cmd, flag); got != want || commandFlagCount(cmd, flag) != 1 {
					t.Errorf("flag %s = %q (count=%d), want %q once", flag, got, commandFlagCount(cmd, flag), want)
				}
			}
			if !slices.Contains(cmd, "--disable-custom-all-reduce") {
				t.Error("K100_AI PCIe specs must pass --disable-custom-all-reduce")
			}
			if tc.wantDFlash2 {
				if got := commandFlagValue(cmd, "--speculative-algorithm"); got != "DFLASH" {
					t.Errorf("--speculative-algorithm = %q, want DFLASH", got)
				}
				if got := commandFlagValue(cmd, "--speculative-dflash-block-size"); got != "8" {
					t.Errorf("--speculative-dflash-block-size = %q, want 8", got)
				}
			} else if slices.Contains(cmd, "--speculative-algorithm") {
				t.Error("throughput spec must not enable speculative decoding")
			}
			for k, want := range map[string]string{
				"W8A8_SUPPORT_METHODS":         "3",
				"SGLANG_USE_AITER":             "0",
				"SGLANG_USE_AITER_LINEAR_ATTN": "0",
				"SGLANG_ROCM_USE_AITER_MOE":    "0",
				"GPUWORKS_QSA_BOLTOPS_DECODE":  "1",
				"HSA_USERPTR_FOR_PAGED_MEM":    "0",
			} {
				if got := launch.Env[k]; got != want {
					t.Errorf("env %s = %q, want %q", k, got, want)
				}
			}
			if !strings.Contains(launch.PreStartScript, "/opt/gpuworks/qwen4-35b-k100/apply_patch.py") {
				t.Errorf("pre_start_script missing apply_patch.py: %q", launch.PreStartScript)
			}
		})
	}
}
