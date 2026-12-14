package inferencecatalog

import (
	"slices"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/placement"
)

func TestFlashTrialsRequireEightCardsAcrossTheSelectedHosts(t *testing.T) {
	pkg, err := LoadPackageDirectory("../../../build/inference-templates/kunlun-oam-flash-256k/catalog")
	if err != nil {
		t.Fatal(err)
	}
	if len(pkg.Catalog.Models) != 2 {
		t.Fatalf("got %d Flash models", len(pkg.Catalog.Models))
	}
	for _, model := range pkg.Catalog.Models {
		t.Run(model.ModelID, func(t *testing.T) {
			wantSpecs := 2
			if model.ModelID == "qwen/qwen3.8-flash-next" {
				wantSpecs = 1
			}
			if len(model.Specs) != wantSpecs {
				t.Fatalf("got %d profiles, want %d", len(model.Specs), wantSpecs)
			}
			for _, spec := range model.Specs {
				if model.ModelID == "qwen/qwen3.8-flash-next" {
					const name = "bf16-vllm-kunlun-oam-tp8-piecewise-r2"
					const image = "swr.cn-southwest-2.myhuaweicloud.com/gpuworks/gpuworks-runner:xre5.0.21.46-vllm0.25.1-r2"
					if spec.Name != name || spec.Image != image {
						t.Fatalf("unexpected Flash-Next profile %s with image %s", spec.Name, spec.Image)
					}
					if slices.Contains(spec.Args, "--speculative-config") || !slices.Contains(spec.Args, "--no-enable-prefix-caching") {
						t.Fatalf("public r2 Flash-Next must omit MTP and disable prefix caching: %v", spec.Args)
					}
				}
				if spec.Placement == nil {
					t.Fatal("profile missing placement", spec.Name)
				}
				hosts := 1
				if strings.HasSuffix(spec.Name, "-two-host") {
					hosts = 2
				}
				for _, shape := range []struct{ cards, nodes, tp int }{
					{8, 1, 8}, {8, 1, 0}, {4, 2, 8}, {4, 2, 0}, {8, 2, 8}, {4, 1, 8}, {4, 2, 4},
				} {
					gpu := placement.GPU{Count: shape.cards, NNodes: shape.nodes, MinMemoryGiB: 96, RuntimeDriver: "docker", TensorParallel: shape.tp, PipelineParallel: 1, DataParallel: 1}
					got, err := placement.Resolve(t.Context(), spec.Placement.Resolver, gpu)
					want := shape.nodes == hosts && hosts*shape.cards == 8 && (shape.tp == 0 || shape.tp == 8)
					if err != nil || (got.Reason == "") != want {
						t.Errorf("%s %+v: reason=%q err=%v", spec.Name, shape, got.Reason, err)
					}
				}
			}
		})
	}
}
