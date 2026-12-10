package inferencecatalog

import (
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
				wantSpecs++ // also runs on the public single-host r2 image
			}
			if len(model.Specs) != wantSpecs {
				t.Fatalf("got %d profiles, want %d", len(model.Specs), wantSpecs)
			}
			for _, spec := range model.Specs {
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
