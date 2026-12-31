package seed

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/inferencecatalog"
)

func TestEmbeddedSpecGuidesNameRealSpecs(t *testing.T) {
	catalog, err := Catalog()
	if err != nil {
		t.Fatal(err)
	}
	for _, model := range catalog.Models {
		var selectors [][]string
		for _, name := range []string{model.ReadmeZHCN, model.ReadmeEN} {
			if name == "" {
				continue
			}
			file := "catalog/models/" + model.ModelID + "/" + name
			data, err := embeddedCatalog.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			_, bySpec, err := inferencecatalog.SpecGuides(string(data))
			if err != nil {
				t.Errorf("%s: %v", file, err)
				continue
			}
			selectors = append(selectors, slices.Sorted(maps.Keys(bySpec)))
			for key, text := range bySpec {
				found := false
				for _, spec := range model.Specs {
					if key == model.Source+":"+spec.Name {
						found = true
						break
					}
				}
				if !found {
					t.Errorf("%s: unknown guide selector %q", file, key)
				}
				if key == "upstream:int4-vllm-amd-gfx1201-r9700" && model.ModelID == "qwen/qwen3.8-27b" && (!strings.Contains(text, "2048") || !strings.Contains(text, "512") || !strings.Contains(text, "3 ")) {
					t.Errorf("%s: R9700 measurements need their own workload context", file)
				}
			}
		}
		if len(selectors) == 2 && !slices.Equal(selectors[0], selectors[1]) {
			t.Errorf("%s: guide selectors differ between zh-CN %q and en %q", model.ModelID, selectors[0], selectors[1])
		}
	}
}
