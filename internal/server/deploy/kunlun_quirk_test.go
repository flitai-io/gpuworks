package deploy

import (
	"slices"
	"testing"
)

func TestKunlunVLLMFallback(t *testing.T) {
	r1 := "mirror.example/gpuworks-runner:xre5.0.21.46-vllm0.25.1-r1"
	for _, tc := range []struct {
		name, image string
		raw         map[string]any
		extra       []string
		base        *LaunchConfig
		seqs        int
		eager       bool
	}{
		{name: "new r1", image: r1, seqs: 256, eager: true},
		{name: "small token budget", image: r1, raw: map[string]any{"max_num_batched_tokens": 64}, seqs: 64, eager: true},
		{name: "graph", image: r1, extra: []string{"--compilation-config", "{}"}, seqs: 256},
		{name: "explicit", image: r1, raw: map[string]any{"enforce_eager": false, "max_num_seqs": 8}, seqs: 8},
		{name: "other image", image: "mirror.example/runner:r3"},
		{name: "existing r1", image: r1, base: &LaunchConfig{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := Materialize(MaterializeInput{Engine: EngineVLLM, Command: &EffectiveCommand{InterpretEngineDialect: true}, Image: tc.image, Raw: tc.raw, ExtraArgs: tc.extra, Base: tc.base})
			if err != nil {
				t.Fatal(err)
			}
			args := BuildVLLM(Params{Vendor: "kunlunxin", ModelPath: "/model", Quick: out.Quick, ExtraArgs: out.UserResidual}).Argv
			if out.Quick.MaxNumSeqs != tc.seqs || slices.Contains(args, "--enforce-eager") != tc.eager {
				t.Fatalf("unexpected materialized config %+v or launch %q", out.Quick, args)
			}
		})
	}
}

func TestKunlunPLEImageIdentity(t *testing.T) {
	const r2 = "sha256:9a4bc028df50a8e65ab74f6bc58cc77b69c32ec5537a052e4217d91d9b528aa0"
	const r1 = "sha256:33d94768ff9a895bdc8874cae09940aede1b0e88218e52ed52231b8f86a91beb"
	for _, tc := range []struct {
		image           string
		loader, limited bool
	}{
		{"mirror.invalid/renamed@" + r2, false, true},
		{"mirror.invalid/gpuworks-runner:xre5.0.21.46-vllm0.25.1-r3", false, true},
		{"mirror.invalid/site@sha256:04f52716db051578df03808f38f37a1012afbbea12579c31206777e69d9c9f3e", false, true},
		{"mirror.invalid/gpuworks-runner:xre5.0.21.46-vllm0.25.1-r3@" + r1, false, false},
		{r2, false, true},
		{"mirror.invalid/gpuworks-runner:xre5.0.21.46-vllm0.25.1-r2@" + r1, false, false},
		{"mirror.invalid/site:v9", true, true},
		{"mirror.invalid/site:v9", false, false},
	} {
		s := CatalogSelection{ModelID: "qwen/qwen4-35b-a3b", Quantization: "fp8"}
		if tc.loader {
			s.Env = map[string]string{"GPUWORKS_QWEN4_BLOCK_FP16": "1"}
		}
		if got := s.UsesKunlunFP8PLE(EngineVLLM, tc.image); got != tc.limited {
			t.Errorf("%s, loader=%t: limited=%t", tc.image, tc.loader, got)
		}
	}
	site := CatalogSelection{ModelID: "qwen/qwen4-35b-a3b", Quantization: "fp8", Image: "mirror.invalid/custom:site", ImageSources: []string{"mirror.invalid/upstream@" + r2}}
	if !site.UsesKunlunFP8PLE(EngineVLLM, site.Image) || site.UsesKunlunFP8PLE(EngineVLLM, "unrelated.invalid/runner:v3") {
		t.Fatal("declared mirrors should only identify the selected catalog image")
	}

}
