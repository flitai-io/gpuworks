package seed

import (
	"slices"
	"strconv"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/deploy"
	"gpuworks.ai/gpuworks/internal/server/placement"
)

func TestHy41FlashPPULongContext(t *testing.T) {
	engine, err := deploy.SelectEngine(deploy.EngineSGLang)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name                            string
		cards                           int
		offload, chunk, interval, draft string
	}{
		{"int4-sglang-ppu-810e-tp4-dfly21-1m-stream", 4, "1", "4096", "64", "8"},
		{"int4-sglang-ppu-810e-tp8-dfly21-1m-fast-decode", 8, "0", "16384", "128", "8"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			model, spec := catalogSpec(t, "tencent/hy4.1-flash", tc.name)
			if model.ContextLength != 1<<20 || !slices.Contains(model.InputModalities, "image") {
				t.Fatal("expected a 1M context and image input")
			}
			resolve := func(cards, nodes int, memory float64) placement.Result {
				t.Helper()
				result, err := placement.Resolve(t.Context(), spec.Placement.Resolver, placement.GPU{
					Count: cards, NNodes: nodes, MinMemoryGiB: memory, Vendor: "ppu",
				})
				if err != nil {
					t.Fatal(err)
				}
				return result
			}
			for _, gpu := range []struct {
				cards, nodes int
				memory       float64
			}{
				{tc.cards / 2, 1, 96}, {tc.cards, 2, 96}, {tc.cards, 1, 80},
			} {
				if resolve(gpu.cards, gpu.nodes, gpu.memory).Reason == "" {
					t.Errorf("placement accepted %+v", gpu)
				}
			}
			result := resolve(tc.cards, 1, 96)
			// A peak HBM sample includes temporary buffers and would exceed
			// the planner's 96 GiB x 0.88 budget for these profiles.
			if result.Reason != "" || result.GPUMemoryMiBPerDevice != 84*1024 {
				t.Fatalf("unexpected 96 GiB placement %+v", result)
			}
			launch, err := deploy.ResolveLaunch(deploy.ResolveLaunchInput{
				Engine: engine,
				Params: deploy.Params{
					ModelPath: "/model", APIPort: 30000, TensorParallel: tc.cards,
					TemplateArgs: spec.Args, TemplateEnv: spec.Env,
				},
				PlacementVariables: result.Variables, APIContract: spec.API,
			})
			if err != nil {
				t.Fatal(err)
			}
			if got := launch.Env["HY4_ENGRAM_CPU_OFFLOAD"]; got != tc.offload {
				t.Errorf("HY4_ENGRAM_CPU_OFFLOAD=%q, want %s", got, tc.offload)
			}
			command := append(slices.Clone(launch.Entrypoint), launch.Argv...)
			if slices.Contains(command, "--disable-radix-cache") || !slices.Contains(command, "--enable-cache-report") {
				t.Error("expected prefix caching with cache reporting")
			}
			for flag, want := range map[string]string{
				"--tp-size":                        strconv.Itoa(tc.cards),
				"--ep-size":                        strconv.Itoa(tc.cards),
				"--context-length":                 "1048576",
				"--max-total-tokens":               "1048832",
				"--page-size":                      "64",
				"--mem-fraction-static":            "0.88",
				"--max-running-requests":           "64",
				"--chunked-prefill-size":           tc.chunk,
				"--prefill-decode-interval":        tc.interval,
				"--prefill-decode-interval-min-bs": "1",
				"--speculative-algorithm":          "DFLY",
				"--speculative-num-draft-tokens":   tc.draft,
			} {
				got, count := commandFlagValue(command, flag), commandFlagCount(command, flag)
				if count != 1 || got != want {
					t.Errorf("%s=%q (%d flags), want %s once", flag, got, count, want)
				}
			}
		})
	}
}
