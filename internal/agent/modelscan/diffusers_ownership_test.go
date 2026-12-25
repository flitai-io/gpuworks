package modelscan

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
)

func TestScanManifestSelfReference(t *testing.T) {
	// Cosmos3-Nano records its own repository in the modular loading spec.
	// A directory with the same leaf name under a different owner is not it.
	root := t.TempDir()
	const repo = "nvidia/Cosmos3-Nano"
	const other = "other/Cosmos3-Nano"
	const snapshot = "hub/models--nvidia--Cosmos3-Nano/snapshots/abc"
	mkdir(t, p(root, "hub/models--nvidia--Cosmos3-Nano/blobs"))
	for _, name := range []string{repo, other, snapshot} {
		write(t, p(root, name+"/modular_model_index.json"), `{"_class_name":"Cosmos3OmniModularPipeline","transformer":["diffusers","Cosmos3OmniTransformer",{"pretrained_model_name_or_path":"nvidia/Cosmos3-Nano","subfolder":"transformer"}]}`)
		write(t, p(root, name+"/transformer/diffusion_pytorch_model.safetensors.index.json"), `{"weight_map":{"x":"part"}}`)
		write(t, p(root, name+"/transformer/part"), "weights")
	}
	scan, err := Scan(t.Context(), root, Options{MaxDepth: 8})
	got := byRel(scan)
	self, ok := got[repo]
	if err != nil || !ok || self.Incomplete || !got[other].Incomplete {
		t.Fatalf("local and external references: %+v %v", scan.Candidates, err)
	}
	for _, scope := range []string{"", root} {
		in, err := InspectDir(t.Context(), scope, p(root, repo))
		if err != nil || !in.HasDeclaredFiles() || in.Complete() || len(in.Report.Components) != 1 || in.Report.Components[0].Path != "transformer" {
			t.Errorf("self reference: %+v %v", in, err)
		}
		in, err = InspectDir(t.Context(), scope, p(root, snapshot))
		if err != nil || !in.HasDeclaredFiles() || in.Complete() {
			t.Errorf("snapshot self reference: %+v %v", in, err)
		}
	}
	write(t, p(root, repo+"/transformer/diffusion_pytorch_model.safetensors.index.json"), `{"weight_map":{"x":"absent"}}`)
	in, err := InspectDir(t.Context(), root, p(root, repo))
	if err != nil || in.HasDeclaredFiles() || !hasFinding(in, "declared_file_missing") || hasFinding(in, "external_component") {
		t.Fatalf("self reference hid missing shard: %+v %v", in, err)
	}
}

func TestScanManifestSubfolder(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"complete", "missing"} {
		write(t, p(root, name+"/modular_model_index.json"), `{"_class_name":"Pipeline","encoder":["transformers","FutureEncoder",{"subfolder":"parts/encoder"}]}`)
		dir := name + "/parts/encoder"
		write(t, p(root, dir+"/config.json"), `{"model_type":"bert"}`)
		write(t, p(root, dir+"/model.safetensors.index.json"), `{"weight_map":{"x":"part.safetensors"}}`)
		if name == "complete" {
			write(t, p(root, dir+"/part.safetensors"), "weights")
		} else {
			write(t, p(root, name+"/encoder/other"), "unrelated")
		}
	}
	scan, err := Scan(t.Context(), root, Options{MaxDepth: 8})
	if err != nil {
		t.Fatal(err)
	}
	got := byRel(scan)
	complete, ok := got["complete"]
	if len(got) != 2 || !ok || complete.Incomplete || !got["missing"].Incomplete ||
		!strings.Contains(got["missing"].IncompleteReason, "parts/encoder/part.safetensors") {
		t.Fatalf("scan followed the key instead of the declared directory: %+v", scan.Candidates)
	}
	for _, name := range []string{"complete", "missing"} {
		child := name + "/parts/encoder"
		in, err := InspectDir(t.Context(), root, p(root, child))
		if err != nil || skippedMap(scan)[child] != proto.ScanSkipComponent || !in.Report.Component || len(in.Report.Entries) != 0 {
			t.Errorf("%s lost its owner: %+v %v", child, in, err)
		}
	}
}

func TestScanDualDiffusersManifestsKeepComponentsAndIndependentEntries(t *testing.T) {
	root := t.TempDir()
	repo := "org/pipeline"
	write(t, p(root, repo+"/README.md"), "---\npipeline_tag: image-to-video\n---\n")
	write(t, p(root, repo+"/modular_model_index.json"), `{"_class_name":"ExampleModularPipeline","transformer":["transformers","ExampleModel"]}`)
	write(t, p(root, repo+"/model_index.json"), `{"_class_name":"ExamplePipeline","transformer":["transformers","ExampleModel"],"vision_encoder":["transformers","Qwen3VLVisionModel"],"variant":["custom","Pipeline"]}`)
	hfModel(t, root, repo+"/transformer")
	write(t, p(root, repo+"/vision_encoder/config.json"), `{"architectures":["Qwen3VLVisionModel"],"model_type":"qwen3_vl"}`)
	write(t, p(root, repo+"/vision_encoder/model.safetensors"), "placeholder weights")
	write(t, p(root, repo+"/variant/model_index.json"), `{"_class_name":"VariantPipeline","encoder":["transformers","ExampleModel"]}`)
	hfModel(t, root, repo+"/variant/encoder")
	hfModel(t, root, repo+"/standalone")
	full, err := Scan(context.Background(), root, Options{MaxDepth: 8})
	if err != nil {
		t.Fatal(err)
	}
	candidates := byRel(full)
	if len(candidates) != 3 {
		t.Errorf("unexpected models: %+v", full.Candidates)
	}
	for _, rel := range []string{repo, repo + "/variant", repo + "/standalone"} {
		if c, ok := candidates[rel]; !ok || c.Incomplete {
			t.Errorf("valid entry hidden or made incomplete: %s %+v", rel, c)
		}
	}
	for _, rel := range []string{repo + "/transformer", repo + "/vision_encoder", repo + "/variant/encoder"} {
		if _, found := candidates[rel]; found || skippedMap(full)[rel] != proto.ScanSkipComponent {
			t.Errorf("component not excluded: %s %+v", rel, full)
		}
		report, err := ParseMetadataWithin(context.Background(), root, p(root, rel))
		if err != nil || !report.Component || len(report.Entries) != 0 || len(report.Tasks) != 0 {
			t.Errorf("import parsing lost ownership: %s %+v %v", rel, report, err)
		}
	}
	var paged []Candidate
	cursor := ""
	for i := 0; i < 10; i++ {
		page, err := Scan(context.Background(), root, Options{MaxDepth: 8, Limit: 1, Cursor: cursor})
		if err != nil {
			t.Fatal(err)
		}
		paged = append(paged, page.Candidates...)
		if page.Complete {
			break
		}
		if cursor == page.NextCursor {
			t.Fatal("pagination did not progress")
		}
		cursor = page.NextCursor
	}
	if !reflect.DeepEqual(full.Candidates, paged) {
		t.Fatalf("pagination changed entries: full=%+v paged=%+v", full.Candidates, paged)
	}
}

// Qwen-Image-2.1-Turbo includes sample_sigmas alongside the component pairs.
// A new class or a numeric setting must not hide the pipeline or expose its encoder.
func TestScanManifestDeclarations(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"complete", "missing", "partial"} {
		write(t, p(root, name+"/model_index.json"), `{
			"_class_name":"ExamplePipeline", "sample_sigmas":[1.0,0.978453,0.95418],
			"text_encoder":["transformers","Qwen3VLForConditionalGeneration"],
			"processor":["custom","FutureProcessor"],
			"vae":["diffusers","AutoencoderKL"]
		}`)
		write(t, p(root, name+"/processor/new.asset"), "processor")
		write(t, p(root, name+"/vae/variant.weights"), "weights")
		hfModel(t, root, name+"/text_encoder")
		write(t, p(root, name+"/text_encoder/model.safetensors.index.json"), `{"weight_map":{"x":"part.safetensors"}}`)
		if name != "missing" {
			write(t, p(root, name+"/text_encoder/part.safetensors"), "encoder")
		}
	}
	write(t, p(root, "partial/file.part"), "partial")
	got, err := Scan(t.Context(), root, Options{MaxDepth: 8})
	if err != nil {
		t.Fatal(err)
	}
	found := byRel(got)
	if len(found) != 3 {
		t.Fatalf("unexpected model entries: %v", got.Candidates)
	}
	for name, incomplete := range map[string]bool{"complete": false, "missing": true, "partial": true} {
		c, ok := found[name]
		if !ok || c.Format != "diffusers" || c.Incomplete != incomplete {
			t.Errorf("%s: %+v", name, c)
		}
		if skippedMap(got)[name+"/text_encoder"] != proto.ScanSkipComponent {
			t.Errorf("%s: encoder is no longer owned", name)
		}
	}
}
