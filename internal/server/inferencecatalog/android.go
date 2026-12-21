package inferencecatalog

import (
	"slices"

	"gpuworks.ai/gpuworks/internal/accelerator"
	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// AndroidTemplate is a native APK preset, with no OCI image or Linux argv.
// Start is empty for catalog entries the standalone APK cannot load yet.
type AndroidTemplate struct {
	ID, Name, Repo, ModelFile, Operation, Start string
}

// MobiInfer-Android v0.5.6, ModelInfo.AVAILABLE_MODELS on NPU_HEXAGON.
// The two MOSS variants share a repository, but have distinct DiT files.
var hexagonTemplates = []AndroidTemplate{
	{proto.AndroidQ2K, "Qwen4-35B-A3B (Q2_K, NPU)", "fengerhu1/Qwen4-35B-A3B-gguf-hexagon-q2k", "models/qwen4-les-hexagon.gguf", "openai.chat", "start"},
	{"qwen4-35b-a3b", "Qwen4-35B-A3B (Q3_K Compact, NPU)", "fengerhu1/Qwen4-35B-A3B-gguf-hexagon-q3k-compact", "models/qwen4-les-hexagon.gguf", "openai.chat", ""},
	{proto.AndroidQ40, "Qwen4-35B-A3B (Q4_0, NPU)", "fengerhu1/Qwen4-35B-A3B-gguf-hexagon-q4_0", "models/qwen4-les-hexagon.gguf", "openai.chat", "start-q40"},
	{"qwen35-35b-a3b-q2k", "Qwen3.5-35B-A3B (Q2_K, NPU)", "fengerhu1/Qwen3.5-35B-A3B-gguf-hexagon-q2k", "models/qwen35-les-hexagon.gguf", "openai.chat", ""},
	{"qwen35-35b-a3b-q3km", "Qwen3.5-35B-A3B (Q3_K_M, NPU)", "fengerhu1/Qwen3.5-35B-A3B-gguf-hexagon-q3km", "models/qwen35-les-hexagon.gguf", "openai.chat", ""},
	{"qwen35-35b-a3b", "Qwen3.5-35B-A3B (Q4_K_M, NPU)", "fengerhu1/Qwen3.5-35B-A3B-gguf-hexagon", "models/qwen35-les-hexagon.gguf", "openai.chat", ""},
	{"q2k-full", "MiniCPM-V-4.7 35B-A3B (Q2_K, NPU)", "fengerhu1/MiniCPM-V-4.7-35B-A3B-gguf-hexagon-q2k", "dense/minicpm47-q2kdense-q1exp-30tps.gguf", "openai.chat", ""},
	{"minicpm-v-4_7", "MiniCPM-V-4.7 35B-A3B (Q3, NPU)", "fengerhu1/MiniCPM-V-4.7-35B-A3B-gguf-hexagon", "minicpm47-les-hexagon.gguf", "openai.chat", ""},
	{"sage-a1.5", "Sage-A1.5 35B-A3B (Q4_K_M, NPU)", "fengerhu1/Sage-A1.5-gguf-hexagon", "models/sage-a1.5-les-hexagon.gguf", "openai.chat", ""},
	{"qwen3-30b-a3b", "Qwen3-30B-A3B (Q4_K_M, NPU)", "fengerhu1/Qwen3-30B-A3B-gguf-hexagon", "models/qwen3-30b-a3b-les-hexagon.gguf", "openai.chat", ""},
	{"qwen3-vl-4b-instruct", "Qwen3-VL-4B (Q4_K_M)", "Qwen/Qwen3-VL-4B-Instruct-GGUF", "Qwen3VL-4B-Instruct-Q4_K_M.gguf", "openai.chat", ""},
	{"sd-moss-image-fp16", "MOSS-Image FP16 (4-step distill)", "fengerhu1/moss-image-hexagon", "moss-4step-distill-f16.gguf", "openai.image.generate", ""},
	{"sd-moss-image-q4", "MOSS-Image Q4 (8-step)", "fengerhu1/moss-image-hexagon", "moss-turbo8-q4km-f16t.gguf", "openai.image.generate", ""},
}

func AndroidTemplates(vendor, arch string) []AndroidTemplate {
	if vendor != accelerator.FrameworkVendor("hexagon") {
		return nil
	}
	if _, ok := accelerator.QualcommChip(arch); !ok {
		return nil
	}
	return append([]AndroidTemplate(nil), hexagonTemplates...)
}

// AndroidModels is the intersection of the native catalog and this live
// session's verified bundles. Never infer an installation from the chip.
func AndroidModels(n *store.Node, caps []string) []string {
	if n == nil || n.OS != "android" || n.Arch != "arm64" || n.State != store.NodeStateOnline || !n.Scheduling.TakesReplicas() || len(n.GPUs) != 1 || !n.GPUs[0].CanTakeWork() {
		return nil
	}
	var ids []string
	for _, p := range AndroidTemplates(n.GPUVendor, n.GPUs[0].ArchID) {
		if p.Start != "" && slices.Contains(caps, proto.AndroidBundleCap+p.ID) {
			ids = append(ids, p.ID)
		}
	}
	return ids
}

// AndroidModelName identifies a native deployment even while its device is offline.
func AndroidModelName(id string) string {
	for _, item := range hexagonTemplates {
		if item.ID == id && item.Start != "" {
			return item.Name
		}
	}
	return id
}
