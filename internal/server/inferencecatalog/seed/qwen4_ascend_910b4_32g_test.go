package seed

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/placement"
)

const (
	qwen4Ascend32GFastSpec     = "w4a8-vllm-ascend-910b-tp2-dflash2-32g-fast"
	qwen4Ascend32GBalancedSpec = "w4a8-vllm-ascend-910b-tp2-dflash2-32g-balanced"
	qwen4Ascend32GMTP2Spec     = "w4a8-vllm-ascend-910b-tp2-mtp2-32g"
)

func TestQwen4Ascend910B4Optimized32GiBSpecs(t *testing.T) {
	cases := []struct {
		name           string
		scenario       string
		assetFile      string
		wantSpecMethod string
		wantSpecTokens int
		wantComponents int
		wantFiles      []string
	}{
		{
			name:           qwen4Ascend32GFastSpec,
			scenario:       "latency",
			assetFile:      "assets/qwen4-35b-a3b-910b4-dflash2-fast.tar.gz",
			wantSpecMethod: "dflash",
			wantSpecTokens: 7,
			wantComponents: 2,
			wantFiles:      []string{"chat_template.txt", "install.sh", "apply_patches.py", "dflash2_fast_conv.py", "qsa_metadata_ascend.py"},
		},
		{
			name:           qwen4Ascend32GBalancedSpec,
			scenario:       "balanced",
			assetFile:      "assets/qwen4-35b-a3b-910b4-dflash2-fast.tar.gz",
			wantSpecMethod: "dflash",
			wantSpecTokens: 3,
			wantComponents: 2,
			wantFiles:      []string{"chat_template.txt", "install.sh", "apply_patches.py", "dflash2_fast_conv.py", "qsa_metadata_ascend.py"},
		},
		{
			name:           qwen4Ascend32GMTP2Spec,
			scenario:       "throughput",
			assetFile:      "assets/qwen4-35b-a3b-910b4-mtp2-throughput.tar.gz",
			wantSpecMethod: "mtp",
			wantSpecTokens: 2,
			wantComponents: 0,
			wantFiles: []string{
				"chat_template.txt", "install.sh", "apply_patches.py",
				"qsa_metadata_ascend.py", "textgr_adaptive_append.py",
				"qsa_indexer_draft_update.py",
			},
		},
	}

	_, base := catalogSpec(t, qwen4AscendModelID, qwen4DFlash2Spec32)

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, spec := catalogSpec(t, qwen4AscendModelID, tc.name)
			if spec.Scenario != tc.scenario {
				t.Errorf("scenario = %q, want %q", spec.Scenario, tc.scenario)
			}
			if spec.Image != base.Image {
				t.Errorf("image = %q, want pinned %q", spec.Image, base.Image)
			}
			if len(spec.Assets) != 1 || spec.Assets[0].File != tc.assetFile || spec.Assets[0].UnpackTo != qwen4AscendChatDir {
				t.Fatalf("assets = %+v, want %s -> %s", spec.Assets, tc.assetFile, qwen4AscendChatDir)
			}
			assertAssetMatchesShippedFile(t, spec.Name, spec.Assets[0].File, spec.Assets[0].SHA256, spec.Assets[0].SizeBytes)

			if len(spec.PreStartArgv) != 2 || spec.PreStartArgv[0] != "/bin/bash" || spec.PreStartArgv[1] != qwen4DFlash2Install {
				t.Errorf("pre_start_argv = %v, want /bin/bash %s", spec.PreStartArgv, qwen4DFlash2Install)
			}

			entries := readCatalogArchive(t, spec.Assets[0].File)
			if len(entries) != len(tc.wantFiles) {
				t.Fatalf("archive entries = %d, want %d", len(entries), len(tc.wantFiles))
			}
			for _, f := range tc.wantFiles {
				if _, ok := entries[f]; !ok {
					t.Errorf("archive missing %s", f)
				}
			}
			if digest := fmt.Sprintf("%x", sha256.Sum256(entries[qwen4AscendChatEntry])); digest != qwen4AscendChatSHA {
				t.Errorf("chat_template.txt sha256 = %s, want %s", digest, qwen4AscendChatSHA)
			}
			if strings.Contains(string(entries["apply_patches.py"]), "/patches/") {
				t.Error("apply_patches.py must resolve sibling files via __file__, not hardcoded /patches/")
			}

			for _, pair := range [][2]string{
				{"--max-model-len", "131072"},
				{"--max-num-seqs", "64"},
				{"--tensor-parallel-size", "2"},
			} {
				if !containsArgumentPair(spec.Args, pair[0], pair[1]) {
					t.Errorf("missing %s %s", pair[0], pair[1])
				}
			}

			raw := ""
			for i := 0; i+1 < len(spec.Args); i++ {
				if spec.Args[i] == "--speculative-config" {
					raw = spec.Args[i+1]
				}
			}
			var sc struct {
				Method string `json:"method"`
				Tokens int    `json:"num_speculative_tokens"`
			}
			if err := json.Unmarshal([]byte(raw), &sc); err != nil {
				t.Fatalf("speculative-config %q: %v", raw, err)
			}
			if sc.Method != tc.wantSpecMethod || sc.Tokens != tc.wantSpecTokens {
				t.Errorf("speculative = %+v, want %s/%d", sc, tc.wantSpecMethod, tc.wantSpecTokens)
			}
			if len(spec.Components) != tc.wantComponents {
				t.Errorf("components = %d, want %d", len(spec.Components), tc.wantComponents)
			}

			// Placement checks: accept exactly two 32 GiB cards on one node.
			for _, pt := range []struct {
				desc   string
				count  int
				nodes  int
				memGiB []float64
				wantOK bool
			}{
				{"two 32 GiB cards", 2, 1, []float64{32, 32}, true},
				{"one 32 GiB card", 1, 1, []float64{32}, false},
				{"two 64 GiB cards", 2, 1, []float64{64, 64}, false},
				{"two nodes", 2, 2, []float64{32, 32}, false},
			} {
				res, err := placement.Resolve(context.Background(), spec.Placement.Resolver, placement.GPU{
					Count: pt.count, NNodes: pt.nodes, Vendor: "ascend", MemoriesGiB: pt.memGiB,
				})
				if err != nil {
					t.Fatal(err)
				}
				if got := res.Reason == ""; got != pt.wantOK {
					t.Errorf("%s: accepted=%t, want %t (reason=%q)", pt.desc, got, pt.wantOK, res.Reason)
				}
			}
		})
	}
}
