package deployment

import (
	"testing"

	"gpuworks.ai/gpuworks/internal/server/chipmatch"
	"gpuworks.ai/gpuworks/internal/server/inferencecatalog"
)

// Exercise the deployment entry point: it filters named-only profiles before
// chip matching. A direct chipmatch.Select call would bypass that contract.
func TestIluvatarDuoSelectsSharedMemoryOnlyByName(t *testing.T) {
	pkg, err := inferencecatalog.LoadPackageDirectory("../../../build/inference-templates/iluvatar-mr-v100/catalog")
	if err != nil {
		t.Fatal(err)
	}
	models, err := inferencecatalog.ToFlatStoreModels(pkg.Catalog)
	if err != nil {
		t.Fatal(err)
	}
	const regular = "w4a8-vllm-iluvatar-mr-v100-tp2"
	const fallback = "w4a8-vllm-iluvatar-mr-v100-duo-tp2-shm"
	for _, m := range models {
		if m.ModelID != "qwen/qwen4-35b-a3b" {
			continue
		}
		duo := chipmatch.ReportedGPU("MR-V100 DUO", "iluvatar", "MR-V100 DUO", "")
		for _, tc := range []struct{ request, want string }{{"", regular}, {regular, regular}, {fallback, fallback}} {
			chosen, selection, err := selectInferenceSpec(m, "user", tc.request, duo, "vllm", "balanced")
			if err != nil || selection.Ambiguous || chosen == nil || chosen.Name != tc.want {
				t.Errorf("requested %q: match=%s error=%v, want %s", tc.request, selection.MatchedBy, err, tc.want)
			}
		}
		card := chipmatch.ReportedGPU("MR-V100", "iluvatar", "MR-V100", "")
		if spec, _, err := selectInferenceSpec(m, "user", fallback, card, "vllm", "balanced"); err == nil || spec != nil {
			t.Error("named DUO fallback matched an ordinary MR-V100")
		}
		return
	}
	t.Fatal("missing Qwen4 model")
}
