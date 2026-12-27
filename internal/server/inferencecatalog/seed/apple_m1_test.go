package seed

import (
	"context"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/chipmatch"
	"gpuworks.ai/gpuworks/internal/server/placement"
)

// m1WorkingSetsGiB is what Metal lets the GPU use on the M1 Macs with the most
// memory of their kind: an M1 Max with 64 GB and an M1 Ultra with 128 GB.
var m1WorkingSetsGiB = map[string]float64{"Apple M1 Max": 48, "Apple M1 Ultra": 96}

// TestBuiltinAppleModelsCoverM1 requires every built-in model with an Apple
// spec to have one an M1 Mac can deploy. The fastest Mac engine, Splash, needs
// an M3 or newer, so a model that ships only a Splash spec offers an M1 or M2
// owner nothing; it also needs a llama.cpp, vllm-metal or MLX spec.
//
//	go test ./internal/server/inferencecatalog/seed -run '^TestBuiltinAppleModelsCoverM1$'
func TestBuiltinAppleModelsCoverM1(t *testing.T) {
	catalog, err := Catalog()
	if err != nil {
		t.Fatal(err)
	}
	models := 0
	for _, model := range catalog.Models {
		apple, reasons := 0, []string{}
		covered := false
		for _, spec := range model.Specs {
			if !strings.EqualFold(strings.TrimSpace(spec.GPUs.Vendor), "apple") {
				continue
			}
			apple++
			predicate := chipmatch.Predicate{Vendor: spec.GPUs.Vendor, CC: spec.GPUs.CC, Name: spec.GPUs.Name, ArchID: spec.GPUs.ArchID}
			for name, memory := range m1WorkingSetsGiB {
				gpu := chipmatch.ReportedGPU(name, "apple", "", "")
				if !chipmatch.Select(gpu, []chipmatch.Spec{{GPUs: predicate}}, nil).Matched {
					reasons = append(reasons, spec.Name+": does not match "+name)
					continue
				}
				if spec.Placement == nil || strings.TrimSpace(spec.Placement.Resolver) == "" {
					covered = true
					continue
				}
				result, err := placement.Resolve(context.Background(), spec.Placement.Resolver, placement.GPU{
					Count: 1, NNodes: 1, TensorParallel: 1, PipelineParallel: 1, DataParallel: 1, Vendor: "apple", Automatic: true,
					MinMemoryGiB: memory, Indexes: []int{0}, Names: []string{name}, MemoriesGiB: []float64{memory},
				})
				if err != nil {
					t.Errorf("%s/%s: %v", model.ModelID, spec.Name, err)
					continue
				}
				if result.Reason != "" {
					reasons = append(reasons, spec.Name+" on "+name+": "+result.Reason)
					continue
				}
				covered = true
			}
		}
		if apple == 0 {
			continue
		}
		models++
		if !covered {
			t.Errorf("%s has %d Apple specs and none an M1 Mac can deploy; add a llama.cpp, vllm-metal or MLX spec without an M3+ gpus.name (%s)",
				model.ModelID, apple, strings.Join(reasons, "; "))
		}
	}
	if models == 0 {
		t.Fatal("found no built-in model with an Apple spec")
	}
	t.Logf("checked %d models with Apple specs", models)
}
