package deploy

import (
	"slices"
	"testing"
)

func TestKunlunVLLMFallback(t *testing.T) {
	off := false
	for _, tc := range []struct {
		name   string
		params Params
		seqs   string
		eager  bool
	}{
		{"unmatched local model", Params{Vendor: "kunlunxin"}, "256", true},
		{"small batch budget", Params{Vendor: "kunlunxin", Quick: LaunchConfig{MaxNumBatchedTokens: 32}}, "32", true},
		{"extra batch budget", Params{Vendor: "kunlunxin", ExtraArgs: []string{"--max_num_batched_tokens=64"}}, "64", true},
		{"explicit quick values", Params{Vendor: "kunlunxin", Quick: LaunchConfig{MaxNumSeqs: 8, EnforceEager: &off}}, "8", false},
		{"template graph", Params{Vendor: "kunlunxin", TemplateArgs: []string{"--max-num-seqs", "32", "--compilation-config", `{"cudagraph_mode":"PIECEWISE"}`}}, "32", false},
		{"user graph", Params{Vendor: "kunlunxin", ExtraArgs: []string{"--compilation_config={}", "--max_num_seqs=16"}}, "16", false},
		{"short graph flag", Params{Vendor: "kunlunxin", ExtraArgs: []string{"-cc", "{}"}}, "256", false},
		{"nested graph flag", Params{Vendor: "kunlunxin", ExtraArgs: []string{"-cc.cudagraph_mode=PIECEWISE"}}, "256", false},
		{"other vendor", Params{Vendor: "nvidia"}, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.params.ModelPath = "/model"
			args := normalizedFlags(BuildVLLM(tc.params).Argv)
			value, _ := LaunchFlag(args, "--max-num-seqs")
			count := 0
			for _, arg := range args {
				name, _, _ := cutArgument(arg)
				if name == "--max-num-seqs" {
					count++
				}
			}
			if value != tc.seqs || count > 1 || slices.Contains(args, "--enforce-eager") != tc.eager {
				t.Fatalf("unexpected launch: %q", args)
			}
		})
	}
}
