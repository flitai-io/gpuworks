package seed

import (
	"slices"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/chipmatch"
	"gpuworks.ai/gpuworks/internal/server/placement"
)

func TestGLM54BWAgentRecipe(t *testing.T) {
	const model = "zai-org/glm-5.4"
	const base = "w4a8-sglang-hygon-bw-tp8-mtp"
	_, throughput := catalogSpec(t, model, base)
	_, agent := catalogSpec(t, model, base+"-c32")
	if agent.Image != throughput.Image || agent.WeightBytes != throughput.WeightBytes ||
		agent.Weights.Quantization != throughput.Weights.Quantization {
		t.Fatal("the agent profile must keep the measured W4A8 runner and weights")
	}
	if len(throughput.Assets) != 1 || len(agent.Assets) != 2 ||
		agent.Assets[0] != throughput.Assets[0] || agent.Assets[1].File != "assets/glm54-bw1000-mtp32.tar.gz" {
		t.Fatalf("unexpected patch layering: %v", agent.Assets)
	}
	if strings.Contains(agent.PreStartScript, "apply_vision.py") || strings.Contains(agent.PreStartScript, "apply_coverage.py") || strings.Contains(agent.PreStartScript, "apply_precision.py") {
		t.Fatal("diagnostics must stay out of the production recipe")
	}
	last := -1
	for _, file := range []string{"apply_patch.py", "apply_stripe.py"} {
		i := strings.Index(agent.PreStartScript, file)
		if i <= last {
			t.Fatalf("missing or out-of-order startup step %s", file)
		}
		last = i
	}
	if agent.Env["GPUWORKS_HSW_HOT_ROWS"] != "8192" || agent.Env["SGLANG_DSA_FUSE_TOPK"] != "1" || agent.Env["HSA_USERPTR_FOR_PAGED_MEM"] != "0" {
		t.Error("expected the tested HSW staging, DSA selection and HiCache host mapping")
	}
	for flag, value := range map[string]string{
		"--image-processor-backend":        "pil",
		"--speculative-algorithm":          "NEXTN",
		"--context-length":                 "200000",
		"--max-total-tokens":               "203776",
		"--max-running-requests":           "32",
		"--max-queued-requests":            "64",
		"--limit-mm-data-per-request":      "{\"image\":4}",
		"--mm-process-config":              "{\"image\":{\"size\":{\"shortest_edge\":12544,\"longest_edge\":1605632}}}",
		"--chunked-prefill-size":           "8192",
		"--speculative-num-steps":          "3",
		"--speculative-num-draft-tokens":   "4",
		"--prefill-decode-interval":        "64",
		"--prefill-decode-interval-min-bs": "16",
		"--hicache-ratio":                  "4.0",
		"--hicache-write-policy":           "write_through",
		"--page-size":                      "64",
		"--dsa-prefill-backend":            "flashmla_sparse",
		"--dsa-decode-backend":             "flashmla_sparse",
	} {
		if !containsArgumentPair(agent.Args, flag, value) {
			t.Errorf("want %s %s", flag, value)
		}
	}
	if !slices.Contains(agent.Args, "--enable-hierarchical-cache") || slices.Contains(agent.Args, "--disable-radix-cache") || slices.Contains(agent.Args, "--language-only") || slices.Contains(agent.Args, "--language-model-only") {
		t.Error("need both hierarchical prefix caching and the vision tower")
	}
	predicate := chipmatch.Predicate{Vendor: agent.GPUs.Vendor, Name: agent.GPUs.Name}
	for name, want := range map[string]bool{
		"BW1000 64G": true,
		"BW150 64G":  false,
		"BW1100":     false,
		"K100 AI":    false,
	} {
		if chipmatch.Evaluate(chipmatch.GPU{Name: name, Vendor: "hygon"}, predicate).Matched != want {
			t.Errorf("wrong match for %s", name)
		}
	}
	for _, tc := range []struct {
		cards, nodes int
		gib          float64
		ok           bool
	}{{8, 1, 64, true}, {4, 1, 64, false}, {8, 2, 64, false}, {8, 1, 48, false}, {8, 1, 62.9, false}} {
		placed, err := placement.Resolve(t.Context(), agent.Placement.Resolver, placement.GPU{Count: tc.cards, NNodes: tc.nodes, MinMemoryGiB: tc.gib, Vendor: "hygon"})
		if err != nil {
			t.Fatal(err)
		}
		if tc.ok && placed.GPUMemoryMiBPerDevice != 58880 {
			t.Errorf("agent placement requires 58880 MiB, got %d MiB", placed.GPUMemoryMiBPerDevice)
		}
		if (placed.Reason == "") != tc.ok || (tc.ok && placed.Variables["TP_SIZE"] != int64(8)) {
			t.Errorf("placement for %+v: %+v", tc, placed)
		}
	}
}
