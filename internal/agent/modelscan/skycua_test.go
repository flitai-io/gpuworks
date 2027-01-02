package modelscan

import (
	"os"
	"path/filepath"
	"testing"
)

func skyCUAFixture(t *testing.T) (string, string) {
	t.Helper()
	storage := t.TempDir()
	root := filepath.Join(storage, "SkyCUA-27B")
	for file, body := range map[string]string{
		"README.md":                                 "# SkyCUA-27B\n",
		"config.json":                               `{"model_type":"skycua","format_version":1,"files":{"backbone/config.json":{"size":60},"backbone/model.safetensors.index.json":{"size":70},"backbone/model-00001-of-00001.safetensors":{"size":7},"policy/config.json":{"size":35},"policy/model.safetensors":{"size":14}}}`,
		"backbone/config.json":                      `{"model_type":"qwen3_5","architectures":["Qwen3_5ForConditionalGeneration"]}`,
		"backbone/model.safetensors.index.json":     `{"weight_map":{"a":"model-00001-of-00001.safetensors"}}`,
		"backbone/model-00001-of-00001.safetensors": "weights",
		"policy/config.json":                        `{"version":3,"precision":{"backbone":"bf16"}}`,
		"policy/model.safetensors":                  "policy-weights",
	} {
		write(t, p(root, file), body)
	}
	return storage, root
}

func TestSkyCUALocalRegistrationAndScan(t *testing.T) {
	storage, root := skyCUAFixture(t)
	for _, scope := range []string{"", storage} {
		inspection, err := InspectDir(t.Context(), scope, root)
		if err != nil || !inspection.Complete() || !inspection.HasDeclaredFiles() {
			t.Fatalf("root (scope %q): %+v, %v", scope, inspection, err)
		}
		if len(inspection.Report.Entries) != 1 || inspection.Report.Entries[0].Format != "skycua" {
			t.Fatalf("entries (scope %q): %+v", scope, inspection.Report.Entries)
		}
		if scope != "" {
			backbone, err := InspectDir(t.Context(), scope, filepath.Join(root, "backbone"))
			if err != nil || backbone.Complete() || !backbone.Report.Component || len(backbone.Report.Entries) != 0 {
				t.Errorf("backbone child (scope %q): %+v, %v", scope, backbone, err)
			}
		}
	}

	result, err := Scan(t.Context(), storage, Options{MaxDepth: 8})
	candidate, found := byRel(result)["SkyCUA-27B"]
	if err != nil || !found || len(result.Candidates) != 1 || candidate.Incomplete {
		t.Fatalf("scan: %+v, %v", result, err)
	}
}

func TestSkyCUAIncompleteBlocksRegistration(t *testing.T) {
	for _, missing := range []string{"policy", "policy/model.safetensors", "backbone/model-00001-of-00001.safetensors"} {
		t.Run(missing, func(t *testing.T) {
			storage, root := skyCUAFixture(t)
			if err := os.RemoveAll(filepath.Join(root, missing)); err != nil {
				t.Fatal(err)
			}
			inspection, err := InspectDir(t.Context(), storage, root)
			if err != nil || inspection.Complete() || inspection.HasDeclaredFiles() {
				t.Fatalf("missing %s should fail registration: %+v, %v", missing, inspection, err)
			}
		})
	}
}
