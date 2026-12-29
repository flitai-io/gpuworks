package seed

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/deploy"
	"gpuworks.ai/gpuworks/internal/server/placement"
)

func TestQwen4HygonK100AISpecs(t *testing.T) {
	specs := []struct {
		name           string
		scenario       string
		cards          int
		contextLength  string
		maxRunning     string
		mambaRatio     string
		memFraction    string
		wantDFlash2    bool
		wantComponents int
	}{
		{
			name:           "w8a8-sglang-hygon-k100ai-tp2-dflash2",
			scenario:       "latency",
			cards:          2,
			contextLength:  "131072",
			maxRunning:     "80",
			mambaRatio:     "3.2",
			memFraction:    "0.88",
			wantDFlash2:    true,
			wantComponents: 2,
		},
		{
			name:           "w8a8-sglang-hygon-k100ai-tp2",
			scenario:       "throughput",
			cards:          2,
			contextLength:  "262144",
			maxRunning:     "160",
			mambaRatio:     "1.6",
			memFraction:    "0.88",
			wantDFlash2:    false,
			wantComponents: 0,
		},
		{
			name:           "w8a8-sglang-hygon-k100ai-tp4-1m-dflash2",
			scenario:       "latency",
			cards:          4,
			contextLength:  "1048576",
			maxRunning:     "80",
			mambaRatio:     "1.0",
			memFraction:    "0.85",
			wantDFlash2:    true,
			wantComponents: 2,
		},
		{
			name:           "w8a8-sglang-hygon-k100ai-tp4-1m",
			scenario:       "throughput",
			cards:          4,
			contextLength:  "1048576",
			maxRunning:     "160",
			mambaRatio:     "1.0",
			memFraction:    "0.85",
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

			// GPU name matching: must match K100_AI and K500SM_AI (gfx928 OEM), reject bare K500/K100/BW1000.
			re := regexp.MustCompile(spec.GPUs.Name)
			for _, good := range []string{"K100_AI", "K100AI", "K500SM_AI"} {
				if spec.GPUs.Vendor != "hygon" || !re.MatchString(good) {
					t.Errorf("spec %s should match Hygon %s (vendor=%q pattern=%q)", tc.name, good, spec.GPUs.Vendor, spec.GPUs.Name)
				}
			}
			for _, bad := range []string{"BW1000", "K500", "K100", "K100_AI-X", "K500SM_AI-X"} {
				if re.MatchString(bad) {
					t.Errorf("spec %s must not match Hygon %s (pattern=%q)", tc.name, bad, spec.GPUs.Name)
				}
			}

			// Placement checks: accepts exact card count x 64GB, rejects other counts and 32GB cards.
			okRes, err := placement.Resolve(t.Context(), spec.Placement.Resolver, placement.GPU{
				Vendor: "hygon", Count: tc.cards, NNodes: 1, MinMemoryGiB: 64,
			})
			if err != nil || okRes.Reason != "" || okRes.Variables["TP_SIZE"] != int64(tc.cards) {
				t.Fatalf("%dx64GB placement failed: %+v, err=%v", tc.cards, okRes, err)
			}
			otherCards := 4
			if tc.cards == 4 {
				otherCards = 2
			}
			for _, bad := range []placement.GPU{
				{Vendor: "hygon", Count: 1, NNodes: 1, MinMemoryGiB: 64},
				{Vendor: "hygon", Count: otherCards, NNodes: 1, MinMemoryGiB: 64},
				{Vendor: "hygon", Count: 8, NNodes: 1, MinMemoryGiB: 64},
				{Vendor: "hygon", Count: tc.cards, NNodes: 1, MinMemoryGiB: 32},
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
					AssignedGPUs:   tc.cards,
					TensorParallel: tc.cards,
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
				"--tp-size":                 strconv.Itoa(tc.cards),
				"--attention-backend":       "fa3",
				"--page-size":               "64",
				"--context-length":          tc.contextLength,
				"--chunked-prefill-size":    "8192",
				"--scheduler-recv-interval": "10",
				"--mamba-ssm-dtype":         "bfloat16",
				"--mamba-full-memory-ratio": tc.mambaRatio,
				"--mem-fraction-static":     tc.memFraction,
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
				"HSA_FORCE_FINE_GRAIN_PCIE":    "1",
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
