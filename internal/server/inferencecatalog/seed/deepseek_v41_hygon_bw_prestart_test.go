package seed

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestDeepSeekV41HygonBWVisionRouting(t *testing.T) {
	_, spec := catalogSpec(t, "deepseek-ai/deepseek-v4.1-flash-1214", "w4a8-sglang-hygon-bw-dp8-dspark")
	if !slices.Equal(spec.DockerArgs, []string{"--cap-add=SYS_NICE"}) {
		t.Fatalf("unexpected Engram runtime options: %v", spec.DockerArgs)
	}
	python, err := exec.LookPath("python3")
	if err != nil {
		python, err = exec.LookPath("python")
		if err != nil {
			t.Skip("Python is required to exercise the runner patch")
		}
	}
	const runnerPath = "/usr/local/lib/python3.10/dist-packages/sglang/srt"
	_, script, ok := strings.Cut(spec.PreStartScript, "python3 - <<'GPUWORKS_PATCH'\n")
	script, _, end := strings.Cut(script, "\nGPUWORKS_PATCH")
	if !ok || !end || !strings.Contains(script, runnerPath) {
		t.Fatal("missing BW vision routing patch")
	}
	root := t.TempDir()
	script = strings.ReplaceAll(script, runnerPath, filepath.ToSlash(root))
	path := filepath.Join(root, "multimodal", "dsv41", "vl_routing.py")
	model := filepath.Join(root, "models", "deepseek_v4.py")
	for _, file := range []string{path, model} {
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
	}
	// Keep the image row's input residual and the text row's Engram output.
	const engram = `from types import SimpleNamespace

class Token:
    def __eq__(self, image_id):
        assert image_id == 42
        return self
    def __getitem__(self, idx):
        return [True, False]

class torch:
    @staticmethod
    def where(mask, before, after):
        return [x if keep else y for keep, x, y in zip(mask, before, after)]

def forward(self, state, input_ids):
    hidden_states = [30, 40]
    return torch.where(
                        (input_ids == self.config.image_token_id)[:, None, None],
                        before_engram,
                        hidden_states,
                    )

cfg = SimpleNamespace(config=SimpleNamespace(image_token_id=42))
assert forward(cfg, SimpleNamespace(residual=[3, 4]), Token()) == [3, 40]
`
	if err := os.WriteFile(model, []byte(engram), 0600); err != nil {
		t.Fatal(err)
	}

	// Match the r5 gate and EPLB call sites without requiring torch or a GPU.
	const source = `from dataclasses import dataclass, replace

@dataclass(frozen=True)
class SharedExpertsConfig:
    slots: int = 0

@dataclass
class TopKConfig:
    top_k: int
    shared_experts: SharedExpertsConfig

    @property
    def num_shared_topk_slots(self):
        return self.shared_experts.slots

def vision_topk(config):
    num_shared_topk_slots = config.num_shared_topk_slots
    assert 0 <= num_fused_shared_experts < config.top_k <= 16
    assert num_fused_shared_experts == num_shared_topk_slots
    num_shared = config.num_fused_shared_experts
    routed_count = config.top_k - num_shared
    return replace(config, top_k=routed_count, num_fused_shared_experts=0) if num_shared else config

for slots in (0, 1):
    cfg = TopKConfig(8, SharedExpertsConfig(slots))
    routed = vision_topk(cfg)
    assert routed.top_k == 8 - slots and routed.num_shared_topk_slots == 0
    assert cfg.num_shared_topk_slots == slots
`
	write := func(src string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(src), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(source)
	for range 2 {
		if out, err := exec.Command(python, "-c", script).CombinedOutput(); err != nil {
			t.Fatalf("apply patch: %v: %s", err, out)
		}
		for _, file := range []string{path, model} {
			if out, err := exec.Command(python, file).CombinedOutput(); err != nil {
				t.Fatalf("run %s: %v: %s", file, err, out)
			}
		}
	}
	changed := strings.Replace(source, "num_fused_shared_experts=0", "unexpected_field=0", 1)
	write(changed)
	if err := exec.Command(python, "-c", script).Run(); err == nil {
		t.Fatal("expected incompatible source to fail before patching")
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != changed {
		t.Fatalf("incompatible source must stay intact: %v", err)
	}
}
