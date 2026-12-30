package modelmetadata

import (
	"context"
	"slices"
	"testing"
)

func TestCheckpointPreservesFormatOwnedFileSelection(t *testing.T) {
	for _, tc := range []struct {
		name, format string
		files        map[string]string
		want         []string
		incomplete   bool
		noEntry      bool
	}{
		{
			name: "native mistral ignores unrelated transformers index", format: "mistral",
			files: map[string]string{"params.json": `{"dim":4096}`, "tekken.json": `{}`, "consolidated.safetensors": "native weights", "model.safetensors.index.json": `{"weight_map":{"x":"missing-hf-export.safetensors"}}`},
			want:  []string{"consolidated.safetensors"},
		},
		{
			name: "native mistral does not claim unrelated weights", noEntry: true,
			files: map[string]string{"params.json": `{"dim":4096}`, "tekken.json": `{}`, "adapter_model.safetensors": "adapter weights"},
		},
		{
			name: "diffusers component ignores unrelated transformers index", format: "diffusers",
			files: map[string]string{"model_index.json": `{"_class_name":"ExamplePipeline","transformer":["diffusers","FluxTransformer2DModel"]}`, "transformer/config.json": `{}`, "transformer/diffusion_pytorch_model.bin": "diffusion weights", "transformer/model.safetensors.index.json": `{"weight_map":{"x":"missing-hf-export.safetensors"}}`},
			want:  []string{"transformer/diffusion_pytorch_model.bin"},
		},
		{
			name: "dense component ignores unrelated broken index", format: "sentence-transformers",
			files: map[string]string{"modules.json": `[{"path":"dense","type":"sentence_transformers.models.Dense"}]`, "dense/config.json": `{"in_features":4,"out_features":2}`, "dense/model.safetensors": "dense weights", "dense/optimizer.safetensors.index.json": `{`},
			want:  []string{"dense/model.safetensors"},
		},
		{
			name: "dense component does not adopt adapter weights", format: "sentence-transformers", incomplete: true,
			files: map[string]string{"modules.json": `[{"path":"dense","type":"sentence_transformers.models.Dense"}]`, "dense/config.json": `{"in_features":4,"out_features":2}`, "dense/adapter_model.safetensors": "adapter weights"},
		},
		{
			name: "canonical index selects default checkpoint alongside another export", format: "transformers",
			files: map[string]string{"config.json": `{"model_type":"example"}`, "model.safetensors.index.json": `{"weight_map":{"x":"default.safetensors"}}`, "alternate.safetensors.index.json": `{"weight_map":{"x":"alternate.safetensors"}}`, "default.safetensors": "default weights", "alternate.safetensors": "alternate weights"},
			want:  []string{"default.safetensors"},
		},
		{
			name: "indexed bin precedes incomplete unindexed safetensors export", format: "transformers",
			files: map[string]string{"config.json": `{"model_type":"example"}`, "pytorch_model.bin.index.json": `{"weight_map":{"x":"weights.bin"}}`, "weights.bin": "indexed weights", "model-00001-of-00002.safetensors": "unfinished alternative export"},
			want:  []string{"weights.bin"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, err := Parse(context.Background(), Input{}, memory(tc.files))
			if err != nil {
				t.Fatal(err)
			}
			if tc.noEntry {
				if len(r.Entries) != 0 {
					t.Fatalf("unrelated weights adopted: %+v", r)
				}
				return
			}
			if len(r.Entries) != 1 {
				t.Fatalf("previously recognized layout rejected: %+v", r)
			}
			e := r.Entries[0]
			if e.Format != tc.format || e.Incomplete != tc.incomplete || (tc.want != nil && !slices.Equal(e.Files, tc.want)) {
				t.Fatalf("entry=%+v issues=%+v", e, r.Issues)
			}
		})
	}
}

func TestComponentIndexPrecedesLooseWeights(t *testing.T) {
	for _, tc := range []struct{ file, spec, loose string }{
		{"model_index.json", `{"_class_name":"Pipeline","encoder":["transformers","BertModel"]}`, "model.safetensors"},
		{"modular_model_index.json", `{"_class_name":"Pipeline","encoder":["diffusers","FutureModel"]}`, "diffusion_pytorch_model.bin"},
		{"modules.json", `[{"path":"encoder","type":"sentence_transformers.models.Dense"}]`, "model.safetensors"},
	} {
		t.Run(tc.file, func(t *testing.T) {
			files := map[string]string{
				tc.file:                                        tc.spec,
				"encoder/" + tc.loose:                          "loose weights",
				"encoder/variant.safetensors.index.json":       `{"weight_map":{"a":"chunk"}}`,
				"encoder/optimizer.safetensors.index.json":     "{}",
				"encoder/adapter_model.safetensors.index.json": "{}",
			}
			report, findings := parsedFindings(t, files)
			missing, ok := findingOf(findings, CheckDeclaredFileMissing)
			if !ok || missing.Path != "encoder/chunk" || (DirInspection{Report: report, Findings: findings}).HasDeclaredFiles() {
				t.Fatalf("loose weights hid missing shard: %+v", findings)
			}
			files["encoder/chunk"] = "weights"
			report, findings = parsedFindings(t, files)
			in := DirInspection{Report: report, Findings: findings}
			if !in.HasDeclaredFiles() || in.Complete() {
				t.Fatalf("restored shard, unverified configuration: %+v", in)
			}
		})
	}
}

func TestComponentIndexFollowsLibraryAcrossClassNames(t *testing.T) {
	for _, class := range []string{"FutureEncoder", "FutureModel", "FutureScheduler"} {
		t.Run(class, func(t *testing.T) {
			files := map[string]string{
				"model_index.json":                                       `{"_class_name":"Pipeline","encoder":["diffusers","` + class + `"]}`,
				"encoder/config.json":                                    "{}",
				"encoder/model.safetensors.index.json":                   `{"weight_map":{"x":"other"}}`,
				"encoder/diffusion_pytorch_model.safetensors.index.json": `{"weight_map":{"x":"part"}}`,
				"encoder/other":                                          "weights",
			}
			report, findings := parsedFindings(t, files)
			missing, ok := findingOf(findings, CheckDeclaredFileMissing)
			if !ok || missing.Path != "encoder/part" || (DirInspection{Report: report, Findings: findings}).HasDeclaredFiles() {
				t.Fatalf("wrong export selected: %+v", findings)
			}
			delete(files, "encoder/other")
			files["encoder/part"] = "weights"
			report, findings = parsedFindings(t, files)
			if !(DirInspection{Report: report, Findings: findings}).HasDeclaredFiles() {
				t.Fatalf("unrelated export required: %+v", findings)
			}
		})
	}
}

func TestComponentOnlyIndexIsNotLostToAClassHint(t *testing.T) {
	for _, class := range []string{"FutureEncoder", "AutoencoderKL", "FutureScheduler"} {
		t.Run(class, func(t *testing.T) {
			report, findings := parsedFindings(t, map[string]string{
				"model_index.json":                     `{"_class_name":"Pipeline","encoder":["diffusers","` + class + `"]}`,
				"encoder/model.safetensors.index.json": `{"weight_map":{"x":"part"}}`,
			})
			missing, ok := findingOf(findings, CheckDeclaredFileMissing)
			if !ok || missing.Path != "encoder/part" || (DirInspection{Report: report, Findings: findings}).HasDeclaredFiles() {
				t.Fatalf("the only index was not checked: %+v", findings)
			}
		})
	}
}

func TestComponentVariantFollowsLibrary(t *testing.T) {
	for _, tc := range []struct {
		library, class, own, other string
	}{
		{"diffusers", "UNet2DModel", "diffusion_pytorch_model.fp16.safetensors", "model.safetensors"},
		{"transformers", "BertModel", "model.fp16.safetensors", "diffusion_pytorch_model.safetensors"},
		{"diffusers", "FutureEncoder", "diffusion_pytorch_model.fp16.bin", "pytorch_model.fp16.bin"},
	} {
		t.Run(tc.class, func(t *testing.T) {
			files := map[string]string{
				"model_index.json":                 `{"_class_name":"Pipeline","part":["` + tc.library + `","` + tc.class + `"]}`,
				"part/config.json":                 "{}",
				"part/" + tc.own + ".index.json":   `{"weight_map":{"x":"own"}}`,
				"part/" + tc.other + ".index.json": `{"weight_map":{"x":"other"}}`,
				"part/other":                       "weights",
			}
			report, findings := parsedFindings(t, files)
			missing, ok := findingOf(findings, CheckDeclaredFileMissing)
			if !ok || missing.Path != "part/own" || (DirInspection{Report: report, Findings: findings}).HasDeclaredFiles() {
				t.Fatalf("missing variant shard hidden: %+v", findings)
			}
			delete(files, "part/other")
			files["part/own"] = "weights"
			report, findings = parsedFindings(t, files)
			in := DirInspection{Report: report, Findings: findings}
			if !in.HasDeclaredFiles() || in.Complete() || !slices.Equal(report.Entries[0].Files, []string{"part/own"}) {
				t.Fatalf("wrong variant: %+v", in)
			}
		})
	}
}

func TestComponentLooseVariantDoesNotUseForeignIndex(t *testing.T) {
	const prefix = "part/diffusion_pytorch_model.fp16"
	for _, name := range []string{prefix + ".safetensors", prefix + "-00001-of-00002.safetensors"} {
		t.Run(name, func(t *testing.T) {
			files := map[string]string{
				"model_index.json":                  `{"_class_name":"Pipeline","part":["diffusers","UNet2DModel"]}`,
				"part/config.json":                  "{}",
				"part/model.safetensors.index.json": `{"weight_map":{"x":"other"}}`,
				name:                                "weights",
			}
			if name != prefix+".safetensors" {
				const second = prefix + "-00002-of-00002.safetensors"
				report, findings := parsedFindings(t, files)
				missing, ok := findingOf(findings, CheckDeclaredFileMissing)
				if !ok || missing.Path != second || (DirInspection{Report: report, Findings: findings}).HasDeclaredFiles() {
					t.Fatalf("wrong missing shard: %+v", findings)
				}
				files[second] = "weights"
			}
			report, findings := parsedFindings(t, files)
			in := DirInspection{Report: report, Findings: findings}
			if !in.HasDeclaredFiles() || in.Complete() || !slices.Contains(report.Entries[0].Files, name) {
				t.Fatalf("variant alone must allow registration and keep deletion strict: %+v", in)
			}
		})
	}
}
