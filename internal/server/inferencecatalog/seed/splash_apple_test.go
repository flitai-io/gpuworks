package seed

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/placement"
)

// splashSpecs are the built-in profiles served by the Splash environment
// package, keyed by model.
var splashSpecs = map[string]string{
	museGlimmer15ModelID:                  museGlimmer15AppleSplashSpec,
	inkling2MiniModel:                     "nvfp4-splash-apple-dflash2",
	"qwen/qwen4-35b-a3b":                  "mlx4-splash-apple-dflash2",
	"qwen/qwen3.8-27b":                    "mlx4-splash-apple-dflash2",
	"ista-daslab/qwen3.8-flash-next-gguf": "q2-splash-apple-dflash2",
	"recursivesi/flint":                   "mlx-mixed34-splash-apple-dflash2",
	"ornith-ai/ornith-1.5-122b":           "mlx4-splash-apple-dflash2",
}

// Every profile that runs the Splash package shares its contract: Splash
// refuses M1/M2 GPUs, so only M3 and newer match; it needs no network at run
// time; it is held to the memory placement reserves (on its own it takes the
// whole GPU working set) and keeps its weights wired; /ready turns 200 only
// once the engine has warmed up; and its DFlash-2 drafter is a component
// mounted where --draft-model points. A new Splash profile is listed in
// splashSpecs, so none goes unchecked.
func TestSplashProfilesShareTheEngineContract(t *testing.T) {
	catalog, err := Catalog()
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]string{}
	for _, model := range catalog.Models {
		for _, spec := range model.Specs {
			if strings.Contains(spec.Image, "-splash") {
				seen[model.ModelID] = spec.Name
			}
		}
	}
	if len(seen) != len(splashSpecs) {
		t.Fatalf("Splash profiles = %v, want %v", seen, splashSpecs)
	}
	m3 := regexp.MustCompile(`(^|[^A-Za-z0-9])M([3-9]|[1-9][0-9])([^A-Za-z0-9]|$)`).String()
	for modelID, specName := range splashSpecs {
		if seen[modelID] != specName {
			t.Errorf("%s: Splash profile %q, want %q", modelID, seen[modelID], specName)
			continue
		}
		_, spec := catalogSpec(t, modelID, specName)
		name := modelID + "/" + specName
		if spec.Engine != "callable" || spec.GPUs.Vendor != "apple" || spec.GPUs.Name != m3 {
			t.Errorf("%s: engine %q vendor %q chips %q", name, spec.Engine, spec.GPUs.Vendor, spec.GPUs.Name)
		}
		if !slices.Equal(spec.Entrypoint, []string{"splash"}) || len(spec.Args) == 0 || spec.Args[0] != "serve" {
			t.Errorf("%s: entrypoint %v args %v", name, spec.Entrypoint, spec.Args)
		}
		for flag, want := range map[string]string{
			"--max-memory":        "${GPUWORKS_SPLASH_MAX_MEMORY_GIB}G",
			"--draft-model":       "/models/draft",
			"--idle-release":      "off",
			"--served-model-name": "${GPUWORKS_SERVED_MODEL_NAME}",
			"--host":              "${GPUWORKS_API_HOST}",
			"--port":              "${GPUWORKS_API_PORT}",
		} {
			i := slices.Index(spec.Args, flag)
			if i < 0 || i+1 >= len(spec.Args) || spec.Args[i+1] != want {
				t.Errorf("%s: %s is not %q in %v", name, flag, want, spec.Args)
			}
		}
		if !slices.Contains(spec.Args, "--offline") {
			t.Errorf("%s: args lack --offline", name)
		}
		if spec.API == nil || spec.API.HealthEndpoint != "/ready" {
			t.Errorf("%s: health endpoint is not /ready", name)
		}
		drafts := 0
		for _, c := range spec.Components {
			if c.Role == "speculative_draft" {
				drafts++
				if c.MountPath != "/models/draft" {
					t.Errorf("%s: drafter mounted at %q", name, c.MountPath)
				}
			}
		}
		if drafts != 1 {
			t.Errorf("%s: %d drafter components, want 1", name, drafts)
		}
		gpu := placement.GPU{Count: 1, Vendor: "apple", Names: []string{"Apple M4 Max"}, MemoriesGiB: []float64{96}, MinMemoryGiB: 96}
		result, err := placement.Resolve(context.Background(), spec.Placement.Resolver, gpu)
		if err != nil || result.Reason != "" || result.Variables["SPLASH_MAX_MEMORY_GIB"] == nil {
			t.Errorf("%s: placement on a 128 GB Mac = %+v, %v", name, result, err)
		}
		// The resolver answers a number; the launch spells it as Splash's size.
		args, err := placement.Expand(spec.Args, placement.RuntimeVariables(result, 1, 1, "/model"), true)
		if err != nil {
			t.Fatal(name, err)
		}
		if i := slices.Index(args, "--max-memory"); i < 0 || args[i+1] != fmt.Sprintf("%dG", result.GPUMemoryMiBPerDevice/1024) {
			t.Errorf("%s: --max-memory is not the reserved memory (%+v): %v", name, result, args)
		}
	}
}
