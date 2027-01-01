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
	const wantImage = "gpuworks/gpuworks-runner:cuda13.0-skycua0.1.0-r1@sha256:1e37b740224cbae179c78a8722fd0fbc279e620dd460b07f36216467ffb40960"
	wantSources := []string{
		"swr.cn-southwest-2.myhuaweicloud.com/gpuworks/gpuworks-runner:cuda13.0-skycua0.1.0-r1@sha256:1e37b740224cbae179c78a8722fd0fbc279e620dd460b07f36216467ffb40960",
		"quay.io/gpuworks/gpuworks-runner:cuda13.0-skycua0.1.0-r1@sha256:1e37b740224cbae179c78a8722fd0fbc279e620dd460b07f36216467ffb40960",
	}

	for _, tc := range []struct {
		specName string
		wantSlow bool
	}{
		{specName: "bf16-skycua-nvidia", wantSlow: false},
		{specName: "bf16-skycua-split-nvidia", wantSlow: true},
	} {
		t.Run(tc.specName, func(t *testing.T) {
			_, spec := catalogSpec(t, skycua27BModelID, tc.specName)
			if spec.Engine != engines.Callable {
				t.Fatalf("engine = %q, want callable", spec.Engine)
			}
			if spec.GPUs.Vendor != "nvidia" || spec.GPUs.CC != ">=8.0" {
				t.Fatalf("gpus = %+v, want nvidia cc>=8.0", spec.GPUs)
			}
			if spec.Image != wantImage {
				t.Fatalf("image = %q, want %q", spec.Image, wantImage)
			}
			if !slices.Equal(spec.ImageSources, wantSources) {
				t.Fatalf("image_sources = %v, want %v", spec.ImageSources, wantSources)
			}
			if !slices.Equal(spec.Entrypoint, []string{"tini", "--", "/opt/skycua/serve.sh"}) {
				t.Fatalf("entrypoint = %v", spec.Entrypoint)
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
		name  string
		cards int
		gib   int64
		fits  bool
	}
	cases := map[string][]check{
		"bf16-skycua-nvidia": {
			{name: "1x48GiB L40S rejected", cards: 1, gib: 48, fits: false},
			{name: "1x80GiB H100 accepted", cards: 1, gib: 80, fits: true},
			{name: "1x141GiB H20-3e accepted", cards: 1, gib: 141, fits: true},
			{name: "2x80GiB rejected for unified", cards: 2, gib: 80, fits: false},
		},
		"bf16-skycua-split-nvidia": {
			{name: "1x141GiB rejected for split", cards: 1, gib: 141, fits: false},
			{name: "2x48GiB rejected for split", cards: 2, gib: 48, fits: false},
			{name: "2x80GiB accepted for split", cards: 2, gib: 80, fits: true},
			{name: "2x141GiB H20-3e accepted for split", cards: 2, gib: 141, fits: true},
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
					gpus[i] = store.GPU{Index: i, Name: "NVIDIA H20-3e", Vendor: "nvidia", MemoryTotal: tc.gib << 30}
					cards[i] = deploy.CardFacts{Name: gpus[i].Name, MemoryTotalBytes: gpus[i].MemoryTotal}
					idxs[i] = i
				}
				node := &store.Node{UUID: "gpu-node", GPUVendor: "nvidia", GPUs: gpus, PathUsage: string(paths)}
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
