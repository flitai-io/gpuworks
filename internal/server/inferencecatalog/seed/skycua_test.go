package seed

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"testing"

	"gpuworks.ai/gpuworks/internal/engines"
	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/deploy"
	"gpuworks.ai/gpuworks/internal/server/planning"
	"gpuworks.ai/gpuworks/internal/server/scheduler"
	"gpuworks.ai/gpuworks/internal/server/store"
)

const skycua27BModelID = "accio-lab/skycua-27b"

func TestSkyCUA27BContracts(t *testing.T) {
	const wantCUDAImage = "gpuworks/gpuworks-runner:cuda13.0-skycua0.1.0-r1@sha256:1e37b740224cbae179c78a8722fd0fbc279e620dd460b07f36216467ffb40960"
	wantCUDASources := []string{
		"swr.cn-southwest-2.myhuaweicloud.com/gpuworks/gpuworks-runner:cuda13.0-skycua0.1.0-r1@sha256:1e37b740224cbae179c78a8722fd0fbc279e620dd460b07f36216467ffb40960",
		"quay.io/gpuworks/gpuworks-runner:cuda13.0-skycua0.1.0-r1@sha256:1e37b740224cbae179c78a8722fd0fbc279e620dd460b07f36216467ffb40960",
	}
	const wantPPUImage = "gpuworks/gpuworks-runner:hggc13.0-skycua0.1.0-r1@sha256:8e171f6580498dea92bcbb2ad28b4503bc29e20af144ac02dac9060bcb77e248"
	wantPPUSources := []string{
		"swr.cn-southwest-2.myhuaweicloud.com/gpuworks/gpuworks-runner:hggc13.0-skycua0.1.0-r1@sha256:8e171f6580498dea92bcbb2ad28b4503bc29e20af144ac02dac9060bcb77e248",
	}

	for _, tc := range []struct {
		specName       string
		wantVendor     string
		wantCC         string
		wantImage      string
		wantSources    []string
		wantEntrypoint []string
		wantSlow       bool
	}{
		{
			specName:       "bf16-skycua-nvidia",
			wantVendor:     "nvidia",
			wantCC:         ">=8.0",
			wantImage:      wantCUDAImage,
			wantSources:    wantCUDASources,
			wantEntrypoint: []string{"tini", "--", "/opt/skycua/serve.sh"},
			wantSlow:       false,
		},
		{
			specName:       "bf16-skycua-split-nvidia",
			wantVendor:     "nvidia",
			wantCC:         ">=8.0",
			wantImage:      wantCUDAImage,
			wantSources:    wantCUDASources,
			wantEntrypoint: []string{"tini", "--", "/opt/skycua/serve.sh"},
			wantSlow:       true,
		},
		{
			specName:       "bf16-skycua-ppu",
			wantVendor:     "ppu",
			wantImage:      wantPPUImage,
			wantSources:    wantPPUSources,
			wantEntrypoint: []string{"/opt/skycua/serve.sh"},
			wantSlow:       false,
		},
		{
			specName:       "bf16-skycua-split-ppu",
			wantVendor:     "ppu",
			wantImage:      wantPPUImage,
			wantSources:    wantPPUSources,
			wantEntrypoint: []string{"/opt/skycua/serve.sh"},
			wantSlow:       true,
		},
	} {
		t.Run(tc.specName, func(t *testing.T) {
			_, spec := catalogSpec(t, skycua27BModelID, tc.specName)
			if spec.Engine != engines.Callable {
				t.Fatalf("engine = %q, want callable", spec.Engine)
			}
			if spec.GPUs.Vendor != tc.wantVendor || spec.GPUs.CC != tc.wantCC {
				t.Fatalf("gpus = %+v, want vendor=%q cc=%q", spec.GPUs, tc.wantVendor, tc.wantCC)
			}
			if spec.Image != tc.wantImage {
				t.Fatalf("image = %q, want %q", spec.Image, tc.wantImage)
			}
			if !slices.Equal(spec.ImageSources, tc.wantSources) {
				t.Fatalf("image_sources = %v, want %v", spec.ImageSources, tc.wantSources)
			}
			if !slices.Equal(spec.Entrypoint, tc.wantEntrypoint) {
				t.Fatalf("entrypoint = %v, want %v", spec.Entrypoint, tc.wantEntrypoint)
			}
			if spec.API == nil || spec.API.HealthEndpoint != "/readyz" {
				t.Fatalf("api.health_endpoint = %+v, want /readyz", spec.API)
			}
			routeMethods := map[string][]string{}
			for _, r := range spec.API.Routes {
				routeMethods[r.Path] = r.Methods
			}
			for path, wantMethods := range map[string][]string{
				"/v1/cua/act":  {"POST"},
				"/v1/cua/info": {"GET"},
				"/readyz":      {"GET"},
				"/healthz":     {"GET"},
			} {
				if !slices.Equal(routeMethods[path], wantMethods) {
					t.Errorf("route %s methods = %v, want %v", path, routeMethods[path], wantMethods)
				}
			}
			hasSlow := slices.Contains(spec.Args, "--slow")
			if hasSlow != tc.wantSlow {
				t.Errorf("has --slow = %v, want %v (args=%v)", hasSlow, tc.wantSlow, spec.Args)
			}
		})
	}
}

func TestSkyCUA27BPlacementMatrix(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "skycua.db"), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	paths, err := json.Marshal([]proto.PathUsage{{Kind: "models", AvailableBytes: 2 << 40}})
	if err != nil {
		t.Fatal(err)
	}

	type check struct {
		name    string
		vendor  string
		gpuName string
		cards   int
		gib     int64
		fits    bool
	}
	cases := map[string][]check{
		"bf16-skycua-nvidia": {
			{name: "1x48GiB L40S rejected", vendor: "nvidia", gpuName: "NVIDIA H20-3e", cards: 1, gib: 48, fits: false},
			{name: "1x80GiB H100 accepted", vendor: "nvidia", gpuName: "NVIDIA H20-3e", cards: 1, gib: 80, fits: true},
			{name: "1x141GiB H20-3e accepted", vendor: "nvidia", gpuName: "NVIDIA H20-3e", cards: 1, gib: 141, fits: true},
			{name: "2x80GiB rejected for unified", vendor: "nvidia", gpuName: "NVIDIA H20-3e", cards: 2, gib: 80, fits: false},
		},
		"bf16-skycua-split-nvidia": {
			{name: "1x141GiB rejected for split", vendor: "nvidia", gpuName: "NVIDIA H20-3e", cards: 1, gib: 141, fits: false},
			{name: "2x48GiB rejected for split", vendor: "nvidia", gpuName: "NVIDIA H20-3e", cards: 2, gib: 48, fits: false},
			{name: "2x80GiB accepted for split", vendor: "nvidia", gpuName: "NVIDIA H20-3e", cards: 2, gib: 80, fits: true},
			{name: "2x141GiB H20-3e accepted for split", vendor: "nvidia", gpuName: "NVIDIA H20-3e", cards: 2, gib: 141, fits: true},
		},
		"bf16-skycua-ppu": {
			{name: "1x48GiB PPU rejected", vendor: "ppu", gpuName: "PPU-ZW810E", cards: 1, gib: 48, fits: false},
			{name: "1x96GiB ZW810E accepted", vendor: "ppu", gpuName: "PPU-ZW810E", cards: 1, gib: 96, fits: true},
			{name: "1x141GiB M890P accepted", vendor: "ppu", gpuName: "PPU-M890P", cards: 1, gib: 141, fits: true},
			{name: "2x96GiB rejected for unified", vendor: "ppu", gpuName: "PPU-ZW810E", cards: 2, gib: 96, fits: false},
		},
		"bf16-skycua-split-ppu": {
			{name: "1x96GiB rejected for split", vendor: "ppu", gpuName: "PPU-ZW810E", cards: 1, gib: 96, fits: false},
			{name: "2x48GiB rejected for split", vendor: "ppu", gpuName: "PPU-ZW810E", cards: 2, gib: 48, fits: false},
			{name: "2x96GiB ZW810E accepted for split", vendor: "ppu", gpuName: "PPU-ZW810E", cards: 2, gib: 96, fits: true},
		},
	}

	for specName, checks := range cases {
		model, spec := catalogSpec(t, skycua27BModelID, specName)
		meta, err := json.Marshal(model.ModelConfig)
		if err != nil {
			t.Fatal(err)
		}
		for _, tc := range checks {
			t.Run(specName+"/"+tc.name, func(t *testing.T) {
				gpus := make([]store.GPU, tc.cards)
				cards := make([]deploy.CardFacts, tc.cards)
				idxs := make([]int, tc.cards)
				for i := 0; i < tc.cards; i++ {
					gpus[i] = store.GPU{Index: i, Name: tc.gpuName, Vendor: tc.vendor, MemoryTotal: tc.gib << 30}
					cards[i] = deploy.CardFacts{Name: gpus[i].Name, MemoryTotalBytes: gpus[i].MemoryTotal}
					idxs[i] = i
				}
				node := &store.Node{UUID: "gpu-node", GPUVendor: tc.vendor, GPUs: gpus, PathUsage: string(paths)}
				materialized, err := deploy.Materialize(deploy.MaterializeInput{
					Engine: spec.Engine, TemplateArgs: spec.Args, Cards: cards,
				})
				if err != nil {
					t.Fatal(err)
				}
				out := (planning.Input{
					Model:              &store.Model{Name: model.ModelID, Meta: string(meta), WeightBytes: spec.WeightBytes},
					Node:               node,
					Engine:             spec.Engine,
					Quick:              materialized.Quick,
					GPUIndexes:         idxs,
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
				}
			})
		}
	}
}
