package seed

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/deploy"
	"gpuworks.ai/gpuworks/internal/server/planning"
	"gpuworks.ai/gpuworks/internal/server/scheduler"
	"gpuworks.ai/gpuworks/internal/server/store"
)

const museGlimmer15AppleSplashSpec = "q4k-splash-apple-dflash2"

// Splash runs on M3 or newer: the spec's chip selector takes the names Apple
// nodes report (the normalized chip, or the full brand string) for M3 and
// later, and refuses M1 and M2, whose GPUs Splash rejects at start.
func TestMuseGlimmer15AppleSplashChipSelector(t *testing.T) {
	_, spec := catalogSpec(t, museGlimmer15ModelID, museGlimmer15AppleSplashSpec)
	if spec.GPUs.Vendor != "apple" {
		t.Fatalf("vendor = %q, want apple", spec.GPUs.Vendor)
	}
	selector := regexp.MustCompile(spec.GPUs.Name)
	for name, want := range map[string]bool{
		"M3": true, "M3 Pro": true, "M4 Max": true, "Apple M4 Max": true, "M5": true, "M5 Ultra": true,
		"M1": false, "M1 Max": false, "Apple M1 Pro": false, "M2 Ultra": false,
	} {
		if got := selector.MatchString(name); got != want {
			t.Errorf("selector matches %q = %v, want %v", name, got, want)
		}
	}
}

// The resolver holds Splash to a 32 GiB Metal budget, which it passes as
// --max-memory, and refuses Macs whose GPU working set cannot hold it.
func TestMuseGlimmer15AppleSplashPlacement(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "apple.db"), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	paths, err := json.Marshal([]proto.PathUsage{{Kind: "models", AvailableBytes: 2 << 40}})
	if err != nil {
		t.Fatal(err)
	}
	model, spec := catalogSpec(t, museGlimmer15ModelID, museGlimmer15AppleSplashSpec)
	meta, err := json.Marshal(model.ModelConfig)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		mib  int64
		fits bool
	}{
		// Metal's working set: 3/4 of memory above 32 GiB, 2/3 up to it.
		{name: "128 GB M4 Max (96 GiB working set)", mib: 96 * 1024, fits: true},
		{name: "48 GB M4 Pro (36 GiB working set)", mib: 36 * 1024, fits: true},
		{name: "36 GB M3 Pro (27 GiB working set)", mib: 27 * 1024, fits: false},
		{name: "24 GB M4 (16 GiB working set)", mib: 16 * 1024, fits: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gpu := store.GPU{Index: 0, Name: "M4 Max", Vendor: "apple", MemoryTotal: tc.mib << 20}
			node := &store.Node{UUID: "mac-node", GPUVendor: "apple", GPUs: []store.GPU{gpu}, PathUsage: string(paths)}
			materialized, err := deploy.Materialize(deploy.MaterializeInput{
				Engine: spec.Engine, TemplateArgs: spec.Args,
				Cards: []deploy.CardFacts{{Name: gpu.Name, MemoryTotalBytes: gpu.MemoryTotal}},
			})
			if err != nil {
				t.Fatal(err)
			}
			out := (planning.Input{
				Model:              &store.Model{Name: model.ModelID, Meta: string(meta), WeightBytes: spec.WeightBytes},
				Node:               node,
				Engine:             spec.Engine,
				Quick:              materialized.Quick,
				GPUIndexes:         []int{0},
				RuntimeWeightBytes: spec.RuntimeWeightBytes,
				PlacementResolver:  spec.Placement.Resolver,
			}).Evaluate(st)
			if out.Result.OK != tc.fits || out.PlacementError != nil {
				t.Fatalf("admitted=%v, want %v, result=%+v, placement error=%v", out.Result.OK, tc.fits, out.Result, out.PlacementError)
			}
			if !tc.fits {
				if !slices.ContainsFunc(out.Result.Explain.Rejected, func(r scheduler.Rejected) bool {
					return r.Reason.Code == "placement_rejected" || r.Reason.Code == scheduler.ReasonNoFit
				}) {
					t.Fatalf("expected placement/capacity refusal: %+v", out.Result)
				}
				return
			}
			if got := out.Placement.Variables["SPLASH_MAX_MEMORY_GIB"]; fmt.Sprint(got) != "32" {
				t.Fatalf("SPLASH_MAX_MEMORY_GIB = %v, want 32", got)
			}
		})
	}
}

// The launch names the files and the draft where the components mount them,
// caps Splash at the placement's budget and probes /ready, which turns 200
// only once the engine has warmed up.
func TestMuseGlimmer15AppleSplashLaunch(t *testing.T) {
	_, spec := catalogSpec(t, museGlimmer15ModelID, museGlimmer15AppleSplashSpec)
	if !slices.Equal(spec.Entrypoint, []string{"splash"}) {
		t.Fatalf("entrypoint = %v, want [splash]", spec.Entrypoint)
	}
	flag := func(name string) string {
		i := slices.Index(spec.Args, name)
		if i < 0 || i+1 >= len(spec.Args) {
			t.Fatalf("args lack %s: %v", name, spec.Args)
		}
		return spec.Args[i+1]
	}
	if spec.Args[0] != "serve" {
		t.Fatalf("first arg = %q, want serve", spec.Args[0])
	}
	mounts := map[string]string{}
	for _, c := range spec.Components {
		mounts[c.Role] = c.MountPath
	}
	if mounts["primary"] != "/models/target" || mounts["speculative_draft"] != "/models/draft" {
		t.Fatalf("component mounts = %v", mounts)
	}
	for name, want := range map[string]string{
		"--model-dir":               "/models/target/Muse-Glimmer-1.5-30B-INT4-Q4_K.gguf",
		"--mmproj":                  "/models/target/mmproj-Muse-Glimmer-1.5-30B-INT4.gguf",
		"--draft-model":             "/models/draft",
		"--max-memory":              "${GPUWORKS_SPLASH_MAX_MEMORY_GIB}G",
		"--served-model-name":       "${GPUWORKS_SERVED_MODEL_NAME}",
		"--port":                    "${GPUWORKS_API_PORT}",
		"--kv-format":               "q4_gs32_zpf16",
		"--max-concurrent-requests": "16",
		"--idle-release":            "off",
	} {
		if got := flag(name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	if !slices.Contains(spec.Args, "--offline") {
		t.Errorf("args lack --offline: a package must not need the network at run time")
	}
	if spec.API.HealthEndpoint != "/ready" {
		t.Errorf("health endpoint = %q, want /ready", spec.API.HealthEndpoint)
	}
}
