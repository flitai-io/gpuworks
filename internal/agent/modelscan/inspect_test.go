package modelscan

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"gpuworks.ai/gpuworks/pkg/model/modelmetadata"
)

func writeModelFiles(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func hasFinding(in modelmetadata.DirInspection, check string) bool {
	return slices.ContainsFunc(in.Findings, func(f modelmetadata.Finding) bool { return f.Check == check })
}

func TestInspectDirDeclarationWire(t *testing.T) {
	dir := writeModelFiles(t, map[string]string{"model_index.json": "{", "data": "x"})
	in, err := InspectDir(t.Context(), "", dir)
	if err != nil || len(in.Report.Entries) != 0 || !in.ChecksComponentDeclarations || !hasFinding(in, "metadata_unreadable") {
		t.Fatalf("malformed manifest lost its capability hint: %+v (%v)", in, err)
	}

	const manifest = `{"_class_name":"Pipeline","encoder":["vendor","FutureEncoder"]}`
	for _, tc := range []struct {
		name, index string
		present     bool
	}{
		{"verified", `{"weight_map":{"x":"part"}}`, true},
		{"missing", `{"weight_map":{"x":"absent"}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := writeModelFiles(t, map[string]string{
				"model_index.json":                     manifest,
				"encoder/model.safetensors.index.json": tc.index,
				"encoder/part":                         "weights",
			})
			in, err := InspectDir(t.Context(), "", dir)
			if err != nil {
				t.Fatal(err)
			}
			b, err := json.Marshal(in)
			if err != nil {
				t.Fatal(err)
			}
			var wire struct {
				Checks bool `json:"checks_component_declarations"`
				Report struct {
					Entries []map[string]any `json:"entries"`
				} `json:"report"`
			}
			if err := json.Unmarshal(b, &wire); err != nil || !wire.Checks || len(wire.Report.Entries) != 1 {
				t.Fatalf("inspection: %s (%v)", b, err)
			}
			entry := wire.Report.Entries[0]
			value, set := entry["declared_files_present"]
			if entry["incomplete"] != true || set != tc.present || (set && value != true) {
				t.Fatalf("entry: %s", b)
			}
			var decoded modelmetadata.DirInspection
			if err := json.Unmarshal(b, &decoded); err != nil || decoded.HasDeclaredFiles() != tc.present || decoded.Complete() {
				t.Fatalf("round trip: %s (%v)", b, err)
			}
		})
	}
	for _, tc := range []struct {
		entry   string
		present bool
	}{
		{`{"incomplete":true,"declared_files_present":true}`, true},
		{`{"incomplete":true,"declared_files_present":false}`, false},
		{`{"incomplete":true}`, false},
	} {
		var in modelmetadata.DirInspection
		if err := json.Unmarshal([]byte(`{"report":{"entries":[`+tc.entry+`]}}`), &in); err != nil || in.HasDeclaredFiles() != tc.present || in.Complete() {
			t.Errorf("entry %s: %+v %v", tc.entry, in, err)
		}
	}
}

// Inspection states what a directory holds and never refuses it for what it
// holds: a directory the rules reject still comes back with its report, its
// findings and, when its bytes are sound, its size.
func TestInspectDirStatesFindingsInsteadOfRefusing(t *testing.T) {
	for _, c := range []struct {
		name  string
		files map[string]string
		check string
		sized bool
	}{
		{"complete transformers model", map[string]string{"config.json": `{"model_type":"qwen3"}`, "model.safetensors": "weights"}, "", true},
		{"index lists a missing shard", map[string]string{"config.json": `{"model_type":"qwen3"}`, "model-00001-of-00002.safetensors": "weights",
			"model.safetensors.index.json": `{"weight_map":{"a":"model-00001-of-00002.safetensors","b":"model-00002-of-00002.safetensors"}}`}, modelmetadata.CheckDeclaredFileMissing, true},
		// A truncated config.json is broken bytes, which no engine reads either.
		{"broken config", map[string]string{"config.json": "{", "model.safetensors": "weights"}, "metadata_unreadable", true},
		{"unfinished download", map[string]string{"config.json": `{"model_type":"qwen3"}`, "model.safetensors": "weights", "model-2.safetensors.part": "partial"}, modelmetadata.CheckUnfinishedDownload, false},
		{"empty directory", map[string]string{}, modelmetadata.CheckEmptyModelDir, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := writeModelFiles(t, c.files)
			in, err := InspectDir(context.Background(), "", dir)
			if err != nil {
				t.Fatalf("inspection refused the directory: %v", err)
			}
			if in.Path != dir {
				t.Fatalf("path=%q", in.Path)
			}
			if c.check == "" && (!in.Report.Recognized() || slices.ContainsFunc(in.Findings, func(f modelmetadata.Finding) bool { return f.Check != "unknown_task" })) {
				t.Fatalf("a complete model has findings: %+v", in)
			}
			if c.check != "" && !hasFinding(in, c.check) {
				t.Fatalf("want %s: %+v", c.check, in.Findings)
			}
			if (in.SizeBytes > 0) != c.sized {
				t.Fatalf("size=%d", in.SizeBytes)
			}
		})
	}
}

func TestInspectDirRefusesWhatItCannotInspect(t *testing.T) {
	dir := writeModelFiles(t, map[string]string{"model.safetensors": "weights"})
	for name, path := range map[string]string{"absent": filepath.Join(dir, "missing"), "a file": filepath.Join(dir, "model.safetensors")} {
		t.Run(name, func(t *testing.T) {
			if _, err := InspectDir(context.Background(), "", path); err == nil {
				t.Fatal("inspected")
			}
		})
	}
	if _, err := InspectDir(context.Background(), dir, t.TempDir()); err == nil {
		t.Fatal("a directory outside the storage root was inspected")
	}
}

func TestInspectDirHalogenRequiresDownloadedTokenizer(t *testing.T) {
	header := make([]byte, 128)
	copy(header, "HGN1")
	binary.LittleEndian.PutUint32(header[4:], 2)
	binary.LittleEndian.PutUint64(header[32:], uint64(len(header)))
	copy(header[40:], "inkling2-mini")
	const tokenizer = "tokenizer/tokenizer.json"
	const pointer = "version https://git-lfs.github.com/spec/v1\noid sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef\nsize 26178678\n"
	dir := writeModelFiles(t, map[string]string{"inkling2-mini.hgn": string(header), tokenizer: pointer})
	inspect := func() modelmetadata.DirInspection {
		t.Helper()
		result, err := InspectDir(context.Background(), "", dir)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	result := inspect()
	if result.Report.Recognized() || !slices.ContainsFunc(result.Findings, func(f modelmetadata.Finding) bool {
		return f.Path == tokenizer && f.Check == "invalid_metadata"
	}) {
		t.Fatalf("pointer passed or lacked a tokenizer diagnostic: %+v", result)
	}
	if err := os.WriteFile(filepath.Join(dir, tokenizer), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := inspect(); !got.Report.Recognized() {
		t.Fatalf("text-only directory after tokenizer download: %+v", got.Findings)
	}
}

// The manifest itself supplies bytes even when its declared components have none.
func TestManifestEmptyComponent(t *testing.T) {
	for _, tc := range []struct {
		name, file, manifest string
		allowed              bool
	}{
		{"known", "model_index.json", `{"_class_name":"Pipeline","part":["diffusers","UNet2DModel"]}`, false},
		{"unfamiliar", "modular_model_index.json", `{"_class_name":"Pipeline","part":["transformers","FutureProcessor"]}`, false},
		{"dense", "modules.json", `[{"path":"part","type":"sentence_transformers.models.Dense"}]`, false},
		{"stateless", "modules.json", `[{"path":"part","type":"sentence_transformers.models.Normalize"}]`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := writeModelFiles(t, map[string]string{"repo/" + tc.file: tc.manifest})
			if err := os.Mkdir(p(root, "repo/part"), 0o755); err != nil {
				t.Fatal(err)
			}
			in, err := InspectDir(t.Context(), root, p(root, "repo"))
			if err != nil || in.HasDeclaredFiles() != tc.allowed || in.Complete() != tc.allowed {
				t.Fatalf("inspection: %+v, %v", in, err)
			}
			if !tc.allowed && !slices.ContainsFunc(in.Findings, func(f modelmetadata.Finding) bool {
				return f.Check == modelmetadata.CheckDeclaredFileMissing && f.Path == "part"
			}) {
				t.Errorf("missing component path: %+v", in.Findings)
			}
			scan, err := Scan(t.Context(), root, Options{})
			if err != nil || len(scan.Candidates) != 1 || scan.Candidates[0].Incomplete == tc.allowed {
				t.Fatalf("scan: %+v, %v", scan, err)
			}
		})
	}
}
