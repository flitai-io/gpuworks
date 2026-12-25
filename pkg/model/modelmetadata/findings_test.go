package modelmetadata

import (
	"context"
	"slices"
	"strings"
	"testing"
)

func findingOf(findings []Finding, check string) (Finding, bool) {
	i := slices.IndexFunc(findings, func(f Finding) bool { return f.Check == check })
	if i < 0 {
		return Finding{}, false
	}
	return findings[i], true
}

func qwenImageFiles(over map[string]string) map[string]string {
	files := map[string]string{
		"model_index.json":                                `{"_class_name":"QwenImagePipeline","scheduler":["diffusers","FlowMatchEulerDiscreteScheduler"],"transformer":["diffusers","QwenImageTransformer2DModel"],"vae":["diffusers","AutoencoderKLQwenImage"],"processor":["transformers","Qwen3VLProcessor"],"text_encoder":["transformers","Qwen3VLForConditionalGeneration"]}`,
		"scheduler/scheduler_config.json":                 `{"_class_name":"FlowMatchEulerDiscreteScheduler"}`,
		"transformer/config.json":                         `{"_class_name":"QwenImageTransformer2DModel"}`,
		"transformer/diffusion_pytorch_model.safetensors": "weights",
		"vae/config.json":                                 `{"_class_name":"AutoencoderKLQwenImage"}`,
		"vae/diffusion_pytorch_model.safetensors":         "weights",
		"processor/preprocessor_config.json":              `{}`,
		"text_encoder/config.json":                        `{"model_type":"qwen3_vl"}`,
		"text_encoder/model-00001-of-00002.safetensors":   "weights",
		"text_encoder/model-00002-of-00002.safetensors":   "weights",
		"text_encoder/model.safetensors.index.json":       `{"weight_map":{"a":"model-00001-of-00002.safetensors","b":"model-00002-of-00002.safetensors"}}`,
	}
	for name, body := range over {
		if body == "" {
			delete(files, name)
		} else {
			files[name] = body
		}
	}
	return files
}

func parsedFindings(t *testing.T, files map[string]string) (Report, []Finding) {
	t.Helper()
	r, err := Parse(context.Background(), Input{Path: "."}, memory(files))
	if err != nil {
		t.Fatal(err)
	}
	return r, r.Findings()
}

// The GWKS-199 case: GPUWorks has no contract for two component classes the
// pipeline really uses. The model is sound; only the unverified components
// are reported, nothing missing.
func TestComponentWithoutContractIsReportedUnverified(t *testing.T) {
	r, findings := parsedFindings(t, qwenImageFiles(nil))
	if r.Recognized() {
		t.Fatalf("an unverified component was recognized as complete: %+v", r)
	}
	for _, f := range findings {
		if f.Check != "unverified_component" && f.Check != "unknown_task" {
			t.Errorf("a sound model has a %s finding: %+v", f.Check, f)
		}
	}
	if _, ok := findingOf(findings, "unverified_component"); !ok {
		t.Fatalf("findings=%+v", findings)
	}
}

func TestMissingFilesNameWhoRequiresThem(t *testing.T) {
	for _, c := range []struct {
		name   string
		remove string
		check  string
		path   string
	}{
		// The pipeline's manifest names the component directory.
		{"component directory", "vae/config.json,vae/diffusion_pytorch_model.safetensors", CheckDeclaredFileMissing, "vae"},
		// Only GPUWorks' contract for an AutoencoderKL asks for config.json.
		{"contract config", "vae/config.json", CheckContractFileMissing, "vae/config.json"},
	} {
		t.Run(c.name, func(t *testing.T) {
			over := map[string]string{}
			for _, name := range strings.Split(c.remove, ",") {
				over[name] = ""
			}
			_, findings := parsedFindings(t, qwenImageFiles(over))
			missing := slices.IndexFunc(findings, func(f Finding) bool {
				return f.Path == c.path && (f.Check == CheckDeclaredFileMissing || f.Check == CheckContractFileMissing)
			})
			if missing < 0 || findings[missing].Check != c.check {
				t.Fatalf("want %s at %s: %+v", c.check, c.path, findings)
			}
		})
	}
}

// A shard the model's own index lists is missing: the model says so, not a
// GPUWorks contract.
func TestShardTheIndexListsIsDeclaredMissing(t *testing.T) {
	r, findings := parsedFindings(t, map[string]string{
		"config.json":                      `{"model_type":"qwen3"}`,
		"model-00001-of-00002.safetensors": "weights",
		"model.safetensors.index.json":     `{"weight_map":{"a":"model-00001-of-00002.safetensors","b":"model-00002-of-00002.safetensors"}}`,
	})
	missing, ok := findingOf(findings, CheckDeclaredFileMissing)
	if r.Recognized() || !ok || missing.Path != "model-00002-of-00002.safetensors" {
		t.Fatalf("findings=%+v", findings)
	}
}

func TestEntryFindings(t *testing.T) {
	for _, c := range []struct {
		name   string
		report Report
		check  string
	}{
		{"nothing recognized", Report{}, CheckNoModelEntry},
		{"component of a model", Report{Component: true}, CheckModelComponent},
		{"two entries", Report{Entries: []Entry{{Path: "a", Format: "gguf"}, {Path: "b", Format: "gguf"}}}, CheckMultipleModelEntries},
		// Incomplete with nothing to say why still says so.
		{"unexplained", Report{Entries: []Entry{{Path: ".", Incomplete: true}}, Issues: []Issue{{Path: ".", Code: "unknown_task"}}}, CheckIncompleteEntry},
	} {
		t.Run(c.name, func(t *testing.T) {
			if c.report.Recognized() {
				t.Fatal("recognized")
			}
			if _, ok := findingOf(c.report.Findings(), c.check); !ok {
				t.Fatalf("want %s: %+v", c.check, c.report.Findings())
			}
		})
	}
	complete := Report{Entries: []Entry{{Path: ".", Format: "transformers"}}, Issues: []Issue{{Path: ".", Code: "unknown_task"}}}
	if !complete.Recognized() {
		t.Fatal("one complete entry not recognized")
	}
	if findings := complete.Findings(); len(findings) != 1 || findings[0].Check != "unknown_task" {
		t.Fatalf("a complete entry's note: %+v", findings)
	}
}

// Ordinary registration needs one complete entry and whole bytes.
func TestDirInspectionComplete(t *testing.T) {
	complete := Report{Entries: []Entry{{Path: "."}}}
	for _, c := range []struct {
		name string
		in   DirInspection
		want bool
	}{
		{"complete", DirInspection{Report: complete}, true},
		{"unfinished download", DirInspection{Report: complete, Findings: []Finding{{Check: CheckUnfinishedDownload, Path: "a.part"}}}, false},
		{"empty", DirInspection{Report: complete, Findings: []Finding{{Check: CheckEmptyModelDir}}}, false},
		{"not recognized", DirInspection{Report: Report{}}, false},
	} {
		if got := c.in.Complete(); got != c.want {
			t.Errorf("%s: complete=%v", c.name, got)
		}
	}
}

// An unfamiliar class and a guessed filename can both be harmless. Neither
// may mask a missing directory, a bad index, or a shard named by that index.
func TestManifestRegistrationAndRemoval(t *testing.T) {
	const index = "text_encoder/model.safetensors.index.json"
	const shard = "text_encoder/model-00002-of-00002.safetensors"
	for _, tc := range []struct {
		name        string
		changes     map[string]string
		allowed     bool
		check, path string
	}{
		{"Qwen image", nil, true, CheckUnverifiedComponent, "text_encoder"},
		{"guessed config", map[string]string{"vae/config.json": ""}, true, CheckContractFileMissing, "vae/config.json"},
		{"new asset layout", map[string]string{"processor/preprocessor_config.json": "", "processor/v2/assets.data": "data"}, true, CheckUnverifiedComponent, "processor"},
		{"missing component directory", map[string]string{"processor/preprocessor_config.json": ""}, false, CheckDeclaredFileMissing, "processor"},
		{"missing indexed shard", map[string]string{shard: "", "text_encoder/model.safetensors": "unrelated"}, false, CheckDeclaredFileMissing, shard},
		{"missing shard and guessed config", map[string]string{shard: "", "vae/config.json": ""}, false, CheckDeclaredFileMissing, shard},
		{"bad index", map[string]string{index: "{"}, false, "metadata_unreadable", index},
		{"empty shard", map[string]string{shard: ""}, false, "metadata_unreadable", shard},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := qwenImageFiles(tc.changes)
			if tc.name == "empty shard" {
				files[shard] = ""
			}
			report, findings := parsedFindings(t, files)
			in := DirInspection{Report: report, Findings: findings}
			if in.HasDeclaredFiles() != tc.allowed || in.Complete() {
				t.Fatalf("registration=%v removal=%v findings=%+v", in.HasDeclaredFiles(), in.Complete(), findings)
			}
			if !slices.ContainsFunc(findings, func(f Finding) bool { return f.Check == tc.check && f.Path == tc.path }) {
				t.Fatalf("missing %s at %s: %+v", tc.check, tc.path, findings)
			}
		})
	}
}

func TestManifestChecksSurviveNewComponentClasses(t *testing.T) {
	for _, tc := range []struct {
		name, file, manifest string
	}{
		{"diffusers", "model_index.json", `{"_class_name":"Pipeline","encoder":["vendor","FutureEncoder"]}`},
		{"modular", "modular_model_index.json", `{"_class_name":"Pipeline","encoder":["vendor","FutureEncoder"]}`},
		{"sentence", "modules.json", `[{"path":"encoder","type":"vendor.FutureEncoder"}]`},
		{"known class with alternate index", "model_index.json", `{"_class_name":"Pipeline","encoder":["transformers","BertModel"]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]string{tc.file: tc.manifest, "encoder/variant.safetensors.index.json": `{"weight_map":{"x":"chunk"}}`}
			report, findings := parsedFindings(t, files)
			missing, ok := findingOf(findings, CheckDeclaredFileMissing)
			if !ok || missing.Path != "encoder/chunk" || (DirInspection{Report: report, Findings: findings}).HasDeclaredFiles() {
				t.Fatalf("missing chunk accepted: %+v", findings)
			}
			files["encoder/chunk"] = "data"
			report, findings = parsedFindings(t, files)
			in := DirInspection{Report: report, Findings: findings}
			if !in.HasDeclaredFiles() || in.Complete() {
				t.Fatalf("restored chunk: %+v", in)
			}
		})
	}
}

func TestPipelineSettingsDoNotGrantDeletion(t *testing.T) {
	for _, name := range diffusersManifestNames {
		report, findings := parsedFindings(t, map[string]string{
			name:                              `{"_class_name":"ExamplePipeline","steps":[1,0.5,-1e-2],"scheduler":["diffusers","EulerScheduler"]}`,
			"scheduler/scheduler_config.json": `{}`,
		})
		in := DirInspection{Report: report, Findings: findings}
		if !in.HasDeclaredFiles() || in.Complete() || len(report.Components) != 1 || report.Components[0].Path != "scheduler" {
			t.Fatalf("%s: %+v", name, in)
		}
	}
}

// A root Sentence Transformers module shares its index with the Transformers
// rule. Repeated reads past the small document cache spend the next module's
// read budget (LocalView), even when every shard exists.
func TestManifestSharedIndexReadOnce(t *testing.T) {
	const root = "repo/model.safetensors.index.json"
	files := map[string]string{
		"repo/config.json":                       `{"model_type":"bert"}`,
		"repo/modules.json":                      `[{"path":"","type":"custom.Encoder"},{"path":"head","type":"custom.Head"}]`,
		root:                                     `{"weight_map":{"x":"part"}}` + strings.Repeat(" ", 3<<20),
		"repo/part":                              "weights",
		"repo/head/model.safetensors.index.json": `{"weight_map":{"y":"part"}}`,
		"repo/head/part":                         "weights",
	}
	view := memory(files)
	report, err := Parse(t.Context(), Input{Path: "repo"}, view)
	if err != nil || len(report.Entries) != 1 || !report.Entries[0].HasRequiredFiles() ||
		!slices.Equal(report.Entries[0].Files, []string{"repo/part", "repo/head/part"}) {
		t.Fatalf("shared index: %+v %v", report, err)
	}
	var size int64
	for _, contents := range files {
		size += int64(len(contents))
	}
	if view.readBytes > size {
		t.Fatalf("read %d bytes from %d bytes of files", view.readBytes, size)
	}
}
