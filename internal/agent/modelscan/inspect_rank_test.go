package modelscan

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/pkg/model/modelmetadata"
)

// dswFile builds test headers at the offsets of the Pico export (dsw_test.go).
// Directory names intentionally disagree with alphabetical rank ordering.
func TestInspectRankDirectories(t *testing.T) {
	files := map[string]string{
		"export/west/w.dsw":            dswFile(0, 2, "model"),
		"export/east/e.dsw":            dswFile(1, 2, "model"),
		"export/west/vision/tower.bin": "tower",
		"export/east/engram/shard":     "tables",
		"export/notes":                 "notes",
	}
	var total int64
	for _, data := range files {
		total += int64(len(data))
	}
	root := writeModelFiles(t, files)
	for _, scope := range []string{"", root} {
		in, err := InspectDir(t.Context(), scope, p(root, "export"))
		if err != nil || !in.HasDeclaredFiles() || in.Complete() || in.SizeBytes != total {
			t.Fatalf("whole model changed: %+v %v", in, err)
		}
		b, err := json.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
		type rankWire struct {
			Rank      int    `json:"rank"`
			Subfolder string `json:"subfolder"`
			SizeBytes int64  `json:"size_bytes"`
		}
		var wire struct {
			Ranks []rankWire `json:"rank_directories"`
		}
		want := []rankWire{
			{0, "west", int64(len(files["export/west/w.dsw"]) + len(files["export/west/vision/tower.bin"]))},
			{1, "east", int64(len(files["export/east/e.dsw"]) + len(files["export/east/engram/shard"]))},
		}
		if err := json.Unmarshal(b, &wire); err != nil || !slices.Equal(wire.Ranks, want) {
			t.Fatalf("wrong rank evidence: %s, %v", b, err)
		}
	}
}

// A link is not a self-contained file. Existing registration can still
// recognize the full directory, but splitting must not move data across ranks.
func TestInspectRankDirectoriesRequireIndependentTrees(t *testing.T) {
	for _, tc := range []struct{ name, target string }{
		{"sibling file", "../east/weights.dsw"},
		{"sibling directory", "../east"},
		{"outside", "../../notes"},
		{"dangling", "missing"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := writeModelFiles(t, map[string]string{
				"m/west/weights.dsw": dswFile(0, 2, "m"), "m/east/weights.dsw": dswFile(1, 2, "m"), "notes": "notes",
			})
			if err := os.Symlink(tc.target, filepath.Join(root, "m", "west", "extra")); err != nil {
				t.Fatal(err)
			}
			in, err := InspectDir(t.Context(), root, p(root, "m"))
			if err != nil || !in.HasDeclaredFiles() || in.Complete() {
				t.Fatalf("changed registration: %+v %v", in, err)
			}
			checkNoRankEvidence(t, in)
		})
	}
}

func checkNoRankEvidence(t *testing.T, in modelmetadata.DirInspection) {
	t.Helper()
	raw, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	var wire map[string]json.RawMessage
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatal(err)
	}
	if wire["rank_directories"] != nil || wire["rank_revision"] != nil {
		t.Fatalf("unexpected rank directories: %s", raw)
	}
}

func TestInspectRankDirectoryRevisions(t *testing.T) {
	other := strings.Repeat("a", 40)
	mv := modelmetadata.ModelScopeVersionMarker
	marker := `{"source":"modelscope","source_id":"org/model","revision":"` + sha + `"}`
	const meta = ".huggingface/download/file.metadata"
	for _, tc := range []struct {
		name     string
		files    map[string]string
		want, hf string
		conflict bool
	}{
		{"branch", map[string]string{mv: "Revision:master,CreatedAt:1"}, "", "", false},
		{"same", map[string]string{CompletionMarker: marker, "west/" + mv: "Revision:" + strings.ToUpper(sha), "east/" + meta: sha}, sha, "", false},
		{"modelscope", map[string]string{mv: "Revision:" + sha + ",CreatedAt:1"}, sha, "", false},
		{"huggingface", map[string]string{meta: sha}, sha, sha, false},
		{"different ranks", map[string]string{"west/" + mv: "Revision:" + sha, "east/" + meta: other}, "", "", true},
		{"different providers", map[string]string{CompletionMarker: marker, meta: other}, "", other, true},
		{"mixed metadata", map[string]string{meta: sha, meta + ".metadata": other}, "", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.files["west/weights.dsw"] = dswFile(0, 2, "pair")
			tc.files["east/weights.dsw"] = dswFile(1, 2, "pair")
			dir := writeModelFiles(t, tc.files)
			in, err := InspectDir(t.Context(), "", dir)
			if err != nil || !in.HasDeclaredFiles() || in.Complete() || in.Revision != tc.hf {
				t.Fatalf("registration changed: %+v, %v", in, err)
			}
			if tc.conflict {
				checkNoRankEvidence(t, in)
				if in.RankFinding == nil || in.RankFinding.Check != modelmetadata.CheckRankRevisionConflict || hasFinding(in, modelmetadata.CheckRankRevisionConflict) {
					t.Fatalf("missing split-only version conflict: %+v", in)
				}
				if tc.name == "different ranks" && in.RankFinding.Path != "east" {
					t.Fatalf("wrong conflicting directory: %+v", in.RankFinding)
				}
				return
			}
			if in.RankFinding != nil {
				t.Fatalf("spurious conflict: %+v", in.RankFinding)
			}
			if len(in.RankDirectories) != 2 || in.RankRevision != tc.want {
				t.Fatalf("unexpected revision %q, directories %+v", in.RankRevision, in.RankDirectories)
			}
		})
	}
}

func TestInspectRankDirectoriesNoExternalRevision(t *testing.T) {
	root := writeModelFiles(t, map[string]string{
		"version":                 "Revision:" + sha,
		"export/west/weights.dsw": dswFile(0, 2, "pair"),
		"export/east/weights.dsw": dswFile(1, 2, "pair"),
	})
	if err := os.Symlink("../version", p(root, "export/"+modelmetadata.ModelScopeVersionMarker)); err != nil {
		t.Fatal(err)
	}
	in, err := InspectDir(t.Context(), root, p(root, "export"))
	if err != nil || in.RankRevision != "" || len(in.RankDirectories) != 2 {
		t.Fatalf("external marker: %+v, %v", in, err)
	}
}

func TestInspectRankDirectoriesRequireWholeGroup(t *testing.T) {
	a, b := dswFile(0, 2, "m"), dswFile(1, 2, "m")
	for _, tc := range []struct {
		name  string
		files map[string]string
	}{
		{"flat", map[string]string{"a.dsw": a, "b.dsw": b}},
		{"partial", map[string]string{"a/w.dsw": a}},
		{"duplicate", map[string]string{"a/w.dsw": a, "b/w.dsw": a}},
		{"different model", map[string]string{"a/w.dsw": a, "b/w.dsw": dswFile(1, 2, "other")}},
		{"different world", map[string]string{"a/w.dsw": a, "b/w.dsw": dswFile(1, 3, "m")}},
		{"invalid header", map[string]string{"a/w.dsw": a, "b/w.dsw": b, "c/w.dsw": b[:100]}},
		{"unfinished", map[string]string{"a/w.dsw": a, "b/w.dsw": b, "b/inflight.part": "x"}},
		{"mixed", map[string]string{"a/w.dsw": a, "b/w.dsw": b, "other.gguf": splitFixture("llama", "model", 0, 0)}},
		{"whole", map[string]string{"config.json": `{"model_type":"test"}`, "model.safetensors": "other"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in, err := InspectDir(t.Context(), "", writeModelFiles(t, tc.files))
			if err != nil {
				t.Fatal(err)
			}
			checkNoRankEvidence(t, in)
		})
	}
}

// Entry identification alone does not establish admissibility. Preserve all
// inspection findings for the server, including unrelated malformed metadata.
func TestInspectRankDirectoriesKeepFindings(t *testing.T) {
	dir := writeModelFiles(t, map[string]string{"a/a.dsw": dswFile(0, 2, "m"), "b/b.dsw": dswFile(1, 2, "m"), "other.gguf": "gguf"})
	in, err := InspectDir(t.Context(), "", dir)
	if err != nil || !hasFinding(in, "invalid_gguf") || in.Complete() {
		t.Fatalf("missing inspection finding: %+v, %v", in, err)
	}
}
