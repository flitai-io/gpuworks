package inferencecatalog

import (
	"testing"

	"gpuworks.ai/gpuworks/internal/server/placement"
)

func TestFlashTrialRequiresEightCardsOnOneNode(t *testing.T) {
	pkg, err := LoadPackageDirectory("../../../build/inference-templates/kunlun-oam-flash-256k/catalog")
	if err != nil {
		t.Fatal(err)
	}
	if len(pkg.Catalog.Models) != 1 || pkg.Catalog.Models[0].ModelID != "zai-org/glm-5.3-flash" {
		t.Fatalf("got %d Flash models", len(pkg.Catalog.Models))
	}
	for _, model := range pkg.Catalog.Models {
		t.Run(model.ModelID, func(t *testing.T) {
			if len(model.Specs) != 1 || model.Specs[0].Placement == nil {
				t.Fatal("expected one placement-guarded trial")
			}
			for _, tc := range []struct {
				cards, nodes, tp int
				allowed          bool
			}{{8, 1, 0, true}, {8, 1, 8, true}, {4, 2, 8, false}, {8, 1, 4, false}} {
				gpu := placement.GPU{Count: tc.cards, NNodes: tc.nodes, MinMemoryGiB: 96, RuntimeDriver: "docker", TensorParallel: tc.tp, PipelineParallel: 1, DataParallel: 1}
				got, err := placement.Resolve(t.Context(), model.Specs[0].Placement.Resolver, gpu)
				if err != nil || (got.Reason == "") != tc.allowed {
					t.Errorf("cards=%d nodes=%d tp=%d: reason=%q err=%v", tc.cards, tc.nodes, tc.tp, got.Reason, err)
				}
			}
		})
	}
}
