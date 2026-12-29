package modelscan

import (
	"encoding/binary"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/pkg/model/modelmetadata"
)

// Fields from engine/weights/dsw.h in MiaAI-Lab/DeepSeek-V4.1-Flash-1214-4x-DGX-Sparks
// at 2f87081. Checked against all four headers of the ModelScope 1214 Pico
// export at 4a59075e. Keep the header offsets but shrink the payload for tests.
func dswFile(rank, world uint32, model string) string {
	b := make([]byte, 8192)
	copy(b, "DSGB10W1")
	le := binary.LittleEndian
	le.PutUint32(b[8:], 2)
	le.PutUint32(b[12:], 4096)
	le.PutUint32(b[16:], rank)
	le.PutUint32(b[20:], world)
	le.PutUint64(b[56:], uint64(len(b)))
	copy(b[72:136], model)
	return string(b)
}

func TestDSWScanAndOwnership(t *testing.T) {
	const config = `{"architectures":["ExampleForCausalLM"]}`
	files := map[string]string{
		"split/west/config.json":                         config,
		"split/west/vision/config.json":                  config,
		"split/west/vision/model.safetensors.index.json": `{"weight_map":{"x":"vision.safetensors"}}`,
		"split/west/vision/vision.safetensors":           "weights",
		"single/any-name.dsw":                            dswFile(0, 1, "solo"),
	}
	for rank, dir := range []string{"north", "east", "south", "west"} {
		files["split/"+dir+"/weights.DSW"] = dswFile(uint32(rank), 4, "split")
		files["flat/"+dir+".dsw"] = dswFile(uint32(rank), 4, "flat")
	}
	root := writeModelFiles(t, files)
	scan, err := Scan(t.Context(), root, Options{MaxDepth: 8})
	if err != nil {
		t.Fatal(err)
	}
	got := byRel(scan)
	if len(scan.Candidates) != 3 {
		t.Fatalf("expected three separate models: %+v", scan.Candidates)
	}
	for _, name := range []string{"single", "flat", "split"} {
		if c := got[name]; c.Format != "dsw" || c.Incomplete {
			t.Errorf("%s: %+v", name, c)
		}
		for _, scope := range []string{root, ""} {
			in, err := InspectDir(t.Context(), scope, p(root, name))
			if err != nil || !in.HasDeclaredFiles() || in.Complete() {
				t.Fatalf("%s: admission or removal changed: %+v %v", name, in.Findings, err)
			}
			if name == "split" && (in.Report.ConfigRaw != config || !slices.Equal(in.Report.Tasks, []string{"text-generation"})) {
				t.Errorf("lost nested metadata: %+v", in.Report)
			}
		}
	}
	for _, name := range []string{"split/west", "split/west/vision"} {
		in, err := InspectDir(t.Context(), root, p(root, name))
		if err != nil || !hasFinding(in, modelmetadata.CheckModelComponent) || in.HasDeclaredFiles() {
			t.Errorf("%s exposed as a model: %+v %v", name, in.Findings, err)
		}
	}
}

func TestDSWGroupEvidence(t *testing.T) {
	for _, tc := range []struct {
		name  string
		files map[string]string
	}{
		{"renamed non-DSW", map[string]string{"config.json": `{"model_type":"bert"}`, "project.dsw": strings.Repeat("x", 8192)}},
		{"truncated", map[string]string{"part.dsw": dswFile(0, 1, "one")[:4096]}},
		{"duplicate rank", map[string]string{"a.dsw": dswFile(0, 2, "one"), "b.dsw": dswFile(0, 2, "one")}},
		{"out of range", map[string]string{"a.dsw": dswFile(3, 2, "one")}},
		{"huge group", map[string]string{"a.dsw": dswFile(0, ^uint32(0), "one")}},
		{"different counts", map[string]string{"a.dsw": dswFile(0, 2, "one"), "b.dsw": dswFile(1, 3, "one")}},
		{"different models", map[string]string{"a/x.dsw": dswFile(0, 2, "one"), "b/y.dsw": dswFile(1, 2, "two")}},
		{"partial node", map[string]string{"slice/file.dsw": dswFile(0, 4, "one")}},
		{"unfinished", map[string]string{"full.dsw": dswFile(0, 1, "one"), "pending.part": "download"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in, err := InspectDir(t.Context(), "", writeModelFiles(t, tc.files))
			if err != nil || in.HasDeclaredFiles() || in.Complete() {
				t.Fatalf("unexpected admission: %+v %v", in, err)
			}
		})
	}
}

// A missing DSW file cannot turn an auxiliary vision tower into an
// independent model or make a different checkpoint a component by name.
func TestDSWMissingRank(t *testing.T) {
	for _, independent := range []bool{false, true} {
		t.Run(fmt.Sprintf("independent=%v", independent), func(t *testing.T) {
			files := map[string]string{}
			for i := 0; i < 4; i++ {
				dir := fmt.Sprintf("pack/shard%d", i)
				files[fmt.Sprintf("%s/aux/data-%d.bin", dir, i)] = "data"
				if i != 0 {
					files[fmt.Sprintf("%s/part%d.dsw", dir, i)] = dswFile(uint32(i), 4, "model")
				}
			}
			sub := "pack/shard0/vision"
			if independent {
				sub = "pack/shard0"
			}
			files[sub+"/config.json"] = `{"model_type":"bert"}`
			files[sub+"/model.safetensors"] = "weights"
			root := writeModelFiles(t, files)
			scan, err := Scan(t.Context(), root, Options{MaxDepth: 8})
			if err != nil {
				t.Fatal(err)
			}
			got := byRel(scan)
			if !got["pack"].Incomplete || !strings.Contains(got["pack"].IncompleteReason, "shard0/part0.dsw") {
				t.Errorf("lost missing rank: %+v", scan.Candidates)
			}
			_, visible := got[sub]
			in, err := InspectDir(t.Context(), root, p(root, sub))
			if err != nil || visible != independent || in.HasDeclaredFiles() != independent || in.Report.Component == independent {
				t.Errorf("wrong ownership: %+v %v", in.Report, err)
			}
		})
	}
}

// With insufficient evidence to group siblings the individual shard stays
// forceable, and unrelated downloads keep their source identity.
func TestDSWNeedsDistinctPeers(t *testing.T) {
	for _, tc := range []struct{ name, extra string }{
		{"single", ""},
		{"duplicate", dswFile(0, 4, "one")},
		{"different model", dswFile(1, 4, "two")},
		{"different world", dswFile(1, 3, "one")},
		{"bad peer", dswFile(1, 4, "one")[:4096]},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]string{
				"org/partial/a.dsw":             dswFile(0, 4, "one"),
				"org/.cache/hidden.dsw":         dswFile(2, 4, "one"),
				"org/sibling/.msc":              "",
				"org/sibling/config.json":       `{"model_type":"bert"}`,
				"org/sibling/model.safetensors": "weights",
			}
			if tc.extra != "" {
				files["org/another/b.dsw"] = tc.extra
			}
			root := writeModelFiles(t, files)
			scan, err := Scan(t.Context(), root, Options{})
			got := byRel(scan)
			if err != nil || got["org"].Format != "" || got["org/sibling"].Source != SourceModelScope || !got["org/partial"].Incomplete {
				t.Errorf("unexpected repository scope: %+v, %v", scan, err)
			}
			in, err := InspectDir(t.Context(), root, p(root, "org/partial"))
			if err != nil || in.HasDeclaredFiles() || hasFinding(in, modelmetadata.CheckModelComponent) || !hasFinding(in, modelmetadata.CheckDeclaredFileMissing) {
				t.Errorf("partial directory lost its override: %+v, %v", in, err)
			}
		})
	}
}

func TestDSWHeaderEvidence(t *testing.T) {
	for _, size := range []int{8, 391} {
		root := writeModelFiles(t, map[string]string{"truncated.dsw": dswFile(0, 1, "model")[:size]})
		in, err := InspectDir(t.Context(), "", root)
		if err != nil || in.HasDeclaredFiles() || !hasFinding(in, "invalid_metadata") {
			t.Errorf("%d-byte header: %+v, %v", size, in.Findings, err)
		}
	}
	root := writeModelFiles(t, map[string]string{"part.dsw": dswFile(0, 1, "model"), "assets/file": "data"})
	if err := os.Symlink("assets", p(root, "folder.dsw")); err != nil {
		t.Fatal(err)
	}
	in, err := InspectDir(t.Context(), "", root)
	if err != nil || !in.HasDeclaredFiles() || hasFinding(in, "metadata_unreadable") {
		t.Fatalf("directory symlink disrupted the group: %+v, %v", in, err)
	}
}

func TestDSWInvalidHeaderCannotSetGroupSize(t *testing.T) {
	root := writeModelFiles(t, map[string]string{
		"a.dsw": dswFile(0, 2, "model")[:4096],
		"b.dsw": dswFile(1, 4, "model"),
		"c.dsw": dswFile(2, 4, "model"),
	})
	in, err := InspectDir(t.Context(), "", root)
	if err != nil || in.HasDeclaredFiles() || len(in.Report.Entries) != 1 || !slices.Equal(in.Report.Entries[0].Files, []string{"b.dsw", "c.dsw"}) || !hasFinding(in, "invalid_metadata") {
		t.Fatalf("invalid header affected valid peers: %+v, %v", in, err)
	}
}

func TestDSWMultipleMissingCompanions(t *testing.T) {
	files := map[string]string{}
	for i := range 4 {
		dir := fmt.Sprintf("pack/shard%d", i)
		files[fmt.Sprintf("%s/aux/data-%d.bin", dir, i)] = "data"
		if i < 2 {
			files[dir+"/vision/config.json"] = `{"model_type":"bert"}`
			files[dir+"/vision/model.safetensors"] = "weights"
		} else {
			files[fmt.Sprintf("%s/part%d.dsw", dir, i)] = dswFile(uint32(i), ^uint32(0), "one")
		}
	}
	root := writeModelFiles(t, files)
	scan, err := Scan(t.Context(), root, Options{})
	if err != nil || len(scan.Candidates) != 1 || !byRel(scan)["pack"].Incomplete {
		t.Errorf("companion escaped: %+v, %v", scan, err)
	}
	for _, sub := range []string{"pack/shard0/vision", "pack/shard1/vision"} {
		in, err := InspectDir(t.Context(), root, p(root, sub))
		if err != nil || in.HasDeclaredFiles() || !hasFinding(in, modelmetadata.CheckModelComponent) {
			t.Errorf("unexpected ownership for %s: %+v, %v", sub, in, err)
		}
	}
}

// The 1214 Pico rank includes a component with a copy of the parent's
// config.json. Keep it attached to the rank even on a single-node copy.
func TestDSWSingleRankKeepsItsOwnComponents(t *testing.T) {
	const config = `{"model_type":"example","tower_config":{"model_type":"example_tower"}}`
	for _, tc := range []struct {
		name, config string
		component    bool
	}{
		{"tower", config, true},
		{"unrelated", config, false},
		{"tower", `{"model_type":"independent"}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sub := "repo/slice/" + tc.name
			root := writeModelFiles(t, map[string]string{
				"repo/slice/config.json":   config,
				"repo/slice/part.dsw":      dswFile(0, 4, "example"),
				sub + "/config.json":       tc.config,
				sub + "/model.safetensors": "weights",
			})
			scan, err := Scan(t.Context(), root, Options{})
			got := byRel(scan)
			_, visible := got[sub]
			if err != nil || got["repo"].Format != "" || !got["repo/slice"].Incomplete || visible == tc.component {
				t.Fatalf("unexpected rank or companion: %+v, %v", scan, err)
			}
			in, err := InspectDir(t.Context(), root, p(root, sub))
			if err != nil || hasFinding(in, modelmetadata.CheckModelComponent) != tc.component {
				t.Fatalf("unexpected component status: %+v, %v", in.Findings, err)
			}
		})
	}
}
