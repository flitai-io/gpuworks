package api

import (
	"gpuworks.ai/gpuworks/internal/server/hardwarecatalog"
	"testing"
)

func TestAndroidTemplateChips(t *testing.T) {
	chip, ok := hardwarecatalog.LookupByNameOrAlias("Adreno 840")
	if !ok {
		t.Fatal("missing Android SoC")
	}
	dto := templateChipDTO(chip)
	if dto.Vendor != "qualcomm" || dto.ArchID != "SM8850" || len(dto.AndroidTemplates) != 13 {
		t.Fatalf("bad chip %+v", dto)
	}
	seen := map[string]bool{}
	for _, item := range dto.AndroidTemplates {
		if item.ModelFile == "" || item.Repo == "" || seen[item.ID] {
			t.Fatalf("bad preset %+v", item)
		}
		seen[item.ID] = true
		if item.Start == "start" && item.Repo != "fengerhu1/Qwen4-35B-A3B-gguf-hexagon-q2k" {
			t.Fatal("start would load the wrong quantization")
		}
	}
	chip.Vendor = "nvidia"
	if len(templateChipDTO(chip).AndroidTemplates) != 0 {
		t.Fatal("Android preset offered to CUDA")
	}
}
