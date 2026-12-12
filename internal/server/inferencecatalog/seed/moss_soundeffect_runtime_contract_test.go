package seed

import (
	"slices"
	"strings"
	"testing"
)

func assertMossOmniStageOverrides(t *testing.T, args []string) {
	t.Helper()
	const overrides = `{"0":{"gpu_memory_utilization":0.75,"enforce_eager":true},"1":{"hf_overrides":{"codec_model_name_or_path":"/models/moss-audio-tokenizer"}}}`
	if !containsArgumentPair(args, "--stage-overrides", overrides) {
		t.Errorf("launch args = %v, want the talker budget and the local codec path in separate stages", args)
	}
	for _, flag := range []string{"--hf-overrides", "--gpu-memory-utilization", "--enforce-eager", "--tensor-parallel-size"} {
		if slices.Contains(args, flag) {
			t.Errorf("launch args contain the top-level stage flag %s: %v", flag, args)
		}
	}
}

func TestMossSoundEffectStartsWithBothStagesOnOneA100(t *testing.T) {
	catalog, err := Catalog()
	if err != nil {
		t.Fatal(err)
	}
	for _, model := range catalog.Models {
		if model.ModelID != "openmoss-team/moss-soundeffect" {
			continue
		}
		for _, spec := range model.Specs {
			if spec.Name != "bf16-vllm-nvidia-general" {
				continue
			}
			if len(spec.Components) != 2 ||
				spec.Components[1].MountPath != "/models/moss-audio-tokenizer" {
				t.Fatalf("components = %+v, want primary and audio tokenizer", spec.Components)
			}
			removeAt := strings.Index(spec.PreStartScript, `rm -f "$dst/processing_moss_tts.py"`)
			copyAt := strings.Index(spec.PreStartScript, `cp "$src/processing_moss_tts.py" "$dst/processing_moss_tts.py"`)
			if removeAt < 0 || copyAt < 0 || removeAt > copyAt {
				t.Errorf("preparation must remove the linked processor before copying it: %s", spec.PreStartScript)
			}
			assertMossOmniStageOverrides(t, spec.Args)
			return
		}
		t.Fatal("MOSS-SoundEffect NVIDIA spec is missing")
	}
	t.Fatal("MOSS-SoundEffect model is missing")
}
