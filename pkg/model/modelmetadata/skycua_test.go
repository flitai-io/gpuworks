package modelmetadata

import (
	"context"
	"slices"
	"testing"
)

func skyCUABundleFiles() map[string]string {
	return map[string]string{
		"README.md":                                 "# SkyCUA-27B\n",
		"config.json":                               `{"model_type":"skycua","format_version":1,"files":{"backbone/config.json":{"size":42},"backbone/model.safetensors.index.json":{"size":120},"backbone/model-00001-of-00002.safetensors":{"size":10},"backbone/model-00002-of-00002.safetensors":{"size":10},"policy/config.json":{"size":30},"policy/model.safetensors":{"size":12}}}`,
		"backbone/config.json":                      `{"model_type":"qwen3_5","architectures":["Qwen3_5ForConditionalGeneration"]}`,
		"backbone/model.safetensors.index.json":     `{"weight_map":{"a":"model-00001-of-00002.safetensors","b":"model-00002-of-00002.safetensors"}}`,
		"backbone/model-00001-of-00002.safetensors": "shard-1",
		"backbone/model-00002-of-00002.safetensors": "shard-2",
		"policy/config.json":                        `{"version":3,"precision":{"backbone":"bf16"}}`,
		"policy/model.safetensors":                  "policy-weights",
	}
}

func TestSkyCUABundleIsRecognizedAsOneModel(t *testing.T) {
	r, err := Parse(context.Background(), Input{Path: "."}, memory(skyCUABundleFiles()))
	if err != nil {
		t.Fatal(err)
	}
	if !r.Recognized() {
		t.Fatalf("Recognized() = false, entries=%+v issues=%+v", r.Entries, r.Issues)
	}
	if len(r.Entries) != 1 {
		t.Fatalf("entries = %+v, want 1", r.Entries)
	}
	e := r.Entries[0]
	if e.Format != "skycua" || e.Path != "." || e.Incomplete || len(e.Missing) != 0 {
		t.Fatalf("entry = %+v", e)
	}
	if !r.Repository {
		t.Fatalf("Repository = false, want true")
	}
	for _, wantComp := range []string{"backbone", "policy"} {
		if !slices.ContainsFunc(r.Components, func(ref Reference) bool {
			return ref.Path == wantComp && ref.Role == "component"
		}) {
			t.Errorf("Components = %+v, want component %q", r.Components, wantComp)
		}
	}
	for _, iss := range r.Issues {
		if iss.Code == unrecognizedModelIssue {
			t.Errorf("recognized SkyCUA bundle still reported %+v", iss)
		}
	}
}

func TestSkyCUABundleWithoutFilesManifestStillValidatesComponents(t *testing.T) {
	files := skyCUABundleFiles()
	files["config.json"] = `{"model_type":"skycua","format_version":1}`
	r, err := Parse(context.Background(), Input{Path: "."}, memory(files))
	if err != nil {
		t.Fatal(err)
	}
	if !r.Recognized() || len(r.Entries) != 1 || r.Entries[0].Format != "skycua" {
		t.Fatalf("report = %+v", r)
	}
}

func TestSkyCUABundleMissingPolicyOrShardIsIncomplete(t *testing.T) {
	cases := []struct {
		name        string
		remove      string
		wantMissing string
	}{
		{"missing policy weights", "policy/model.safetensors", "policy/model.safetensors"},
		{"missing backbone shard", "backbone/model-00002-of-00002.safetensors", "backbone/model-00002-of-00002.safetensors"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			files := skyCUABundleFiles()
			delete(files, tc.remove)
			r, err := Parse(context.Background(), Input{Path: "."}, memory(files))
			if err != nil {
				t.Fatal(err)
			}
			if r.Recognized() {
				t.Fatalf("Recognized() = true for %s", tc.name)
			}
			in := DirInspection{Report: r, Findings: r.Findings()}
			if in.HasDeclaredFiles() {
				t.Fatalf("HasDeclaredFiles() = true for %s, findings=%+v", tc.name, in.Findings)
			}
			if len(r.Entries) != 1 || !slices.Contains(r.Entries[0].Missing, tc.wantMissing) {
				t.Fatalf("entries = %+v, want missing %q", r.Entries, tc.wantMissing)
			}
		})
	}
}

func TestSkyCUABundleRejectsUnsafeManifestPath(t *testing.T) {
	files := skyCUABundleFiles()
	files["config.json"] = `{"model_type":"skycua","format_version":1,"files":{"../escape.safetensors":{"size":10}}}`
	r, err := Parse(context.Background(), Input{Path: "."}, memory(files))
	if err != nil {
		t.Fatal(err)
	}
	if r.Recognized() {
		t.Fatalf("Recognized() = true with unsafe path")
	}
	if !slices.ContainsFunc(r.Issues, func(i Issue) bool { return i.Code == "invalid_metadata" }) {
		t.Fatalf("issues = %+v, want invalid_metadata", r.Issues)
	}
}

func TestSkyCUABundleOwnsBackboneSubdirectoryInParentContext(t *testing.T) {
	files := memory(skyCUABundleFiles())
	parent, err := Parse(context.Background(), Input{Path: "."}, files)
	if err != nil {
		t.Fatal(err)
	}
	sub, err := Parse(context.Background(), Input{
		Path: "backbone",
		Context: Context{
			Repository: parent.Repository,
			Components: parent.Components,
		},
	}, files)
	if err != nil {
		t.Fatal(err)
	}
	if !sub.Component || len(sub.Entries) != 0 {
		t.Fatalf("backbone child report = %+v, want Component=true and no standalone entries", sub)
	}
}
