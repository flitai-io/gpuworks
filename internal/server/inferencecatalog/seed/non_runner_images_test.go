package seed

import (
	"sort"
	"strings"
	"testing"
)

// groundedOfficialRunnerSpecs are built-in specs that used to name an image
// outside the gpuworks namespace although an official runner tier already
// existed for them. Each entry records the tier the catalog now runs.
//
// The four Qwen4-35B-A3B Hygon BW SGLang specs named the raw SourceFind image
// harbor.sourcefind.cn:5443/company/dcu/sglang:0.5.23-dtk26041-hcu, which is the
// exact base of dtk26.04-sglang0.5.23-r3 (build/runner-images/matrix.yaml). The
// tier keeps that base and adds the Qwen4 compatibility and speculative-decoding
// patches the specs rely on, so the published image is the grounded replacement.
var groundedOfficialRunnerSpecs = map[string]string{
	"qwen/qwen4-35b-a3b/bf16-sglang-hygon-bw-tp2":     "gpuworks/gpuworks-runner:dtk26.04-sglang0.5.23-r3",
	"qwen/qwen4-35b-a3b/fp8-sglang-hygon-bw-tp2-128k": "gpuworks/gpuworks-runner:dtk26.04-sglang0.5.23-r3",
	"qwen/qwen4-35b-a3b/w8a8-sglang-hygon-bw-tp2":     "gpuworks/gpuworks-runner:dtk26.04-sglang0.5.23-r3",
	"qwen/qwen4-35b-a3b/w8a8-sglang-hygon-bw-tp2-mtp": "gpuworks/gpuworks-runner:dtk26.04-sglang0.5.23-r3",
}

// reviewedNonRunnerImages is the reviewed set of built-in specs that still name
// an image outside the gpuworks namespace (ADR 0130). Counts are specs, not
// models. These are model-first (0-day) builds or vendor/community images for
// which the runner line has no equivalent tier; moving one to an official tier
// must shrink this table, and a new outside image fails the test until it is
// reviewed here with its owner and migration condition.
var reviewedNonRunnerImages = map[string]int{
	// Ascend vendor vLLM-Ascend builds, all digest-pinned and covered by the
	// accelerator-specific review in upstreamAscendImages (910B/910C/A3).
	"quay.io/ascend/vllm-ascend@sha256:2cbb274af050cb5be7db7318e1c461fe22ec0643c54f1ed32aa7266513a7d421": 1,
	"quay.io/ascend/vllm-ascend@sha256:28351d337b7f9367073344240fa4e28d99794d549d577eaf317689950064150a": 2,
	"quay.io/ascend/vllm-ascend@sha256:4909659565f15e94ec70c3f8523d9f2ea3dd8a2a04c59b238fbe87f5eacdae36": 3,
	"quay.io/ascend/vllm-ascend@sha256:53a60329962f843fa4c8965c28e98c194a894e34ce5e473edf79e57cbb723188": 5,
	"quay.io/ascend/vllm-ascend@sha256:bd18973e7c9131dc6ce75437fb41178314becddecdcb71f313190c12d325ddd1": 3,
	"quay.io/ascend/vllm-ascend@sha256:e7c67329d7a7390dd472437020531a4ef289daa4f7374d11042364f80ab596b7": 1,
	"quay.io/ascend/vllm-ascend@sha256:fd7cf649218cb648b44723623e84264495744a0e076cc737c76e16b25e8a4f82": 2,

	// Upstream engine day-0 tags for models the released runner engines cannot
	// load yet (Qwen4, DeepSeek-V4.1, Kimi-K3.1-Pro, Qwen3.8-Flash-Next, Ergo,
	// Minimax-H3, LongCat-2.0 NSA). The kimi-k3.1-pro and amazon-fmr/ergo
	// recipes are pinned by their own contract tests.
	"vllm/vllm-omni:minimax-h3-image":                                   9,
	"lmsysorg/sglang:dev-dsv41":                                         8,
	"lmsysorg/sglang:qwen4":                                             5,
	"vllm/vllm-openai:kimi-k31":                                         4,
	"lmsysorg/sglang:dev-kimi-k31-pro":                                  3,
	"lmsysorg/sglang:dev-kimi-k31-pro-mi35x":                            2,
	"vllm/vllm-openai-rocm:nightly-rocm100":                             2,
	"vllm/vllm-openai:amazon-fmr-ergo":                                  2,
	"vllm/vllm-openai:nightly-647a76866b4559a74e27d1c6b55fbffe85c07ce4": 2,
	"vllm/vllm-openai:qwen4":                                            2,
	"lmsysorg/sglang-rocm:qwen38flashnext":                              1,
	"lmsysorg/sglang:dev":                                               1,
	"lmsysorg/sglang:qwen38flashnext":                                   1,
	"vllm/vllm-openai-rocm:kimi-k31":                                    1,
	"vllm/vllm-openai:v0.26.0":                                          1,
	"vllm/vllm-openai@sha256:5db74326d369be645e368454e81e0fd46e5bc0b383996254838bd776ebcd88ae": 1,

	// PPU vendor builds for Qwen4-MoE and Kimi-K3.1-Pro; the official hggc
	// tiers predate those model classes.
	"egslingjun-registry.cn-wulanchabu.cr.aliyuncs.com/egslingjun-tmp/sglang:sail-qwen4-35b-a3b-ppu2.2.1":                                             6,
	"reg.docker.alibaba-inc.com/ai_container/asllm:1.10.16-890P-pytorch2.10.0-ubuntu24.04-sail2.1.0-cuda13.0-sglang0.5.13-vllm0.23.0-py312":           4,
	"egslingjun-registry.cn-wulanchabu.cr.aliyuncs.com/egslingjun-tmp/inference-xpu-pytorch:kimi-k3.1-pro-vllm0.32.0-cuda13.0-pytorch2.13.0-20261103": 2,

	// Hygon vendor builds whose engine/model combination has no official DTK
	// tier: model-specific Hunyuan/Gemma/Qwen3.8 images, a DTK 25.04 Z100 image,
	// vLLM 0.28.1 (newer than the official 0.21 line) and the FlagOS build.
	"harbor.sourcefind.cn:5443/dcu/admin/base/custom:vllm-ubuntu22.04-dtk26.04-hunyuan-v3-0507":                                                                                      3,
	"harbor.sourcefind.cn:5443/dcu/admin/base/custom:sglang0.5.15-deepseek-v4-flash-k100ai-20260814":                                                                                 1,
	"harbor.sourcefind.cn:5443/dcu/admin/base/custom:vllm0.18.1-ubuntu22.04-dtk26.04-py3.10-20260810-qwen3.8":                                                                        1,
	"harbor.sourcefind.cn:5443/dcu/admin/base/custom:vllm023-ubuntu22.04-dtk26.04-py3.10-20260629-gemma4":                                                                            1,
	"harbor.sourcefind.cn:5443/hcu/admin/base/vllm:0.8.5-ubuntu22.04-dtk25.04.1-py3.10":                                                                                              1,
	"harbor.sourcefind.cn:5443/company/dcu/vllm:0.28.1-ubuntu22.04-dtk2610-py3.12-moe936":                                                                                            1,
	"harbor.baai.ac.cn/flagrelease-public/qwen4-35b-a3b-hygon001-gems5.5.0-tree0.7.1-cxnone-plugin0.0.0-gemsvllm0.3.0-vllm0.32.0-cp310-pt210-dtk2604-x64-6.4.0-v1.7.0c:202612041020": 1,
	"image.sourcefind.cn:5000/dcu/admin/base/pytorch@sha256:52f2f4f7d4cc3e420b379f9212e1983d52fd3fd31e7427edcf8a07bf62acc069":                                                        3,

	// AMD/community callable and DGX Spark builds. The eugr community builds
	// have no gpuworks copy yet; ADR 0130 requires rehosting them before they can
	// leave this table, which needs a registry push outside this change.
	"ghcr.io/atlas-inf/atlas-gb10:sha-9952656@sha256:339657e5eda715b54eea7ae8067ba2579b66b0cc48453da4124a97ae291440ea":      2,
	"ghcr.io/atlas-inf/atlas-strix-hip:sha-9952656@sha256:e6663ac07d21066478ff8d43d1f6b178068927b634e1992b7191f5253d5d6940": 2,
	"eugr/spark-vllm-b12x:latest":      3,
	"eugr/spark-vllm:nightly-20260704": 2,
}

// catalogImageRepository is the repository path with any registry host removed.
func catalogImageRepository(image string) string {
	if first, rest, ok := strings.Cut(image, "/"); ok {
		if strings.ContainsAny(first, ".:") || first == "localhost" {
			return rest
		}
	}
	return image
}

func inGpuworksNamespace(image string) bool {
	repository := catalogImageRepository(image)
	first, _, _ := strings.Cut(repository, "/")
	return first == "gpuworks"
}

// The specs fixed under GWKS-474 must run the official runner tier, not the
// vendor base it was built from, so a later edit cannot quietly restore the
// outside image.
func TestBuiltinCatalogGroundedSpecsUseOfficialRunnerImages(t *testing.T) {
	catalog, err := Catalog()
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, model := range catalog.Models {
		for _, spec := range model.Specs {
			where := model.ModelID + "/" + spec.Name
			want, ok := groundedOfficialRunnerSpecs[where]
			if !ok {
				continue
			}
			seen[where] = true
			if spec.Image != want {
				t.Errorf("%s runs %q, want the official runner %q", where, spec.Image, want)
			}
			if !inGpuworksNamespace(spec.Image) {
				t.Errorf("%s runs %q, which is outside the gpuworks namespace", where, spec.Image)
			}
		}
	}
	for where := range groundedOfficialRunnerSpecs {
		if !seen[where] {
			t.Errorf("%s no longer exists; update groundedOfficialRunnerSpecs", where)
		}
	}
}

// Everything left outside the gpuworks namespace is a reviewed ADR 0130
// exception. The counts are the ratchet: a new outside image, or a new spec on
// an existing one, fails until it is reviewed and listed.
func TestBuiltinCatalogNonRunnerImagesMatchTheReviewedExceptions(t *testing.T) {
	catalog, err := Catalog()
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]int{}
	total := 0
	for _, model := range catalog.Models {
		for _, spec := range model.Specs {
			if inGpuworksNamespace(spec.Image) {
				continue
			}
			got[spec.Image]++
			total++
		}
	}
	for image, want := range reviewedNonRunnerImages {
		if got[image] != want {
			t.Errorf("%q is used by %d specs, want the reviewed %d", image, got[image], want)
		}
	}
	var unexpected []string
	for image := range got {
		if _, ok := reviewedNonRunnerImages[image]; !ok {
			unexpected = append(unexpected, image)
		}
	}
	sort.Strings(unexpected)
	for _, image := range unexpected {
		t.Errorf("new outside-gpuworks image %q (used by %d specs); review it and add it to reviewedNonRunnerImages", image, got[image])
	}
	const wantTotal = 95
	if total != wantTotal {
		t.Errorf("non-runner specs = %d, want the reviewed %d", total, wantTotal)
	}
}

func TestCatalogImageNamespaceReadsAnyRegistry(t *testing.T) {
	for _, tc := range []struct {
		image string
		want  bool
	}{
		{"gpuworks/gpuworks-runner:dtk26.04-sglang0.5.23-r3", true},
		{"quay.io/gpuworks/gpuworks-runner:cuda13.0-vllm0.30.0-r4", true},
		{"swr.cn-southwest-2.myhuaweicloud.com/gpuworks/gpuworks-runner:hggc13.0-sglang0.5.23-r1", true},
		{"gpuworks/strata:0.1-gw6", true},
		{"vllm/vllm-openai:v0.26.0", false},
		{"harbor.sourcefind.cn:5443/company/dcu/sglang:0.5.23-dtk26041-hcu", false},
		{"notgpuworks/gpuworks-runner:r1", false},
	} {
		if got := inGpuworksNamespace(tc.image); got != tc.want {
			t.Errorf("inGpuworksNamespace(%q) = %v, want %v", tc.image, got, tc.want)
		}
	}
}
