package deploy

import (
	"fmt"
	"path"
	"regexp"
	"strconv"
	"strings"

	"gpuworks.ai/gpuworks/internal/accelerator"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// deepSeekMLA names DeepSeek's V-series language models (deepseek_v3,
// DeepseekV3ForCausalLM), the ones whose attention is MLA. The vision-language
// checkpoints behind DeepSeek-OCR (deepseek_vl_v2, DeepseekOCRForCausalLM)
// carry the name and ordinary attention: an fp8 KV cache is not theirs to
// have, and on a PPU its kernel does not compile.
var deepSeekMLA = regexp.MustCompile(`(?i)deepseek[_-]?v[0-9]`)

// quirk is a data-driven correction: when match(p) is true, apply(b,p,env) runs
// after quick-params and before user extra_args. Quirks use injectKV/injectFlag,
// so they never override a flag the user set.
type quirk struct {
	name  string
	match func(p Params) bool
	apply func(b *builder, p Params, env map[string]string)
}

// quirks is the ordered correction table. New model families = new entries
// here, tracking vllm's support cadence (plan §11). Deliberately kept small:
// every entry is a deviation from stock engine behaviour that must be
// justified.
var quirks = []quirk{
	{
		name: "deepseek-mla-fp8-kv",
		// DeepSeek MLA runs its KV cache in fp8 (fp8_ds_mla); force kv-cache-dtype.
		match: func(p Params) bool {
			if vendorIs(p, accelerator.VendorAscend) {
				return false
			}
			return deepSeekMLA.MatchString(p.ModelType) || deepSeekMLA.MatchString(p.Arch)
		},
		apply: func(b *builder, _ Params, _ map[string]string) {
			b.injectKV("--kv-cache-dtype", "fp8")
		},
	},
	{
		name: "minimax-block-size",
		match: func(p Params) bool {
			return containsFold(p.ModelType, "minimax") || containsFold(p.Arch, "minimax")
		},
		apply: func(b *builder, _ Params, _ map[string]string) {
			b.injectKV("--block-size", "128")
		},
	},
	{
		name: "apple-loopback",
		// vLLM's engine core joins its process group over gloo on the loopback
		// interface named here, and macOS calls it lo0: with Linux's "lo" the
		// engine dies at startup (measured on a MacBook Pro with vllm-metal 0.31).
		// A Mac has no NCCL to point anywhere.
		match: func(p Params) bool { return vendorIs(p, accelerator.VendorApple) },
		apply: func(_ *builder, _ Params, env map[string]string) {
			env["GLOO_SOCKET_IFNAME"] = "lo0"
			delete(env, "NCCL_SOCKET_IFNAME")
		},
	},
	{
		name: "ascend-loopback",
		// Single-node vLLM-Ascend runs intra-node collectives over HCCL and
		// tensor-parallel sockets; on multi-NIC or host-network nodes, leaving
		// them unset lets HCCL pick a non-loopback or down interface and fail
		// with HCCL error code 19. Multi-node and PD launches set their own
		// host interfaces through computeNetworkEnv, vllmPDEnv, or agent-side
		// interface resolution, so this applies only to single-node non-PD
		// launches. Ascend has no NCCL to point anywhere.
		match: func(p Params) bool {
			return p.NNodes <= 1 && p.PD == nil && accelerator.NormalizeVendor(p.Vendor) == accelerator.VendorAscend
		},
		apply: func(_ *builder, _ Params, env map[string]string) {
			env["HCCL_SOCKET_IFNAME"] = "lo"
			env["TP_SOCKET_IFNAME"] = "lo"
			delete(env, "NCCL_SOCKET_IFNAME")
		},
	},
	{
		name: "turing-no-bf16",
		// NVIDIA cards below compute capability 8.0 lack native bf16 support.
		// The decision comes from the probed hardware fact, never from an image
		// label or a free-form architecture name.
		match: func(p Params) bool {
			if !vendorIs(p, accelerator.VendorNVIDIA) {
				return false
			}
			cc, err := strconv.ParseFloat(strings.TrimSpace(p.ComputeCapability), 64)
			return err == nil && cc < 8.0
		},
		apply: func(b *builder, _ Params, _ map[string]string) {
			b.injectKV("--dtype", "float16")
		},
	},
}

// Persist r1's warmup limits once, when creating the deployment. Rebuilding
// an older deployment from its stored fields must never acquire new flags.
func applyKunlunR1Defaults(in MaterializeInput, unset map[string]struct{}, values map[string]any) {
	if _, disabled := unset["max_num_seqs"]; !disabled && values["max_num_seqs"] == nil {
		limit := 256
		if raw := values["max_num_batched_tokens"]; raw != nil {
			if budget, err := strconv.Atoi(fmt.Sprint(raw)); err == nil && budget > 0 {
				limit = min(limit, budget)
			}
		}
		values["max_num_seqs"] = limit
	}
	if _, disabled := unset["enforce_eager"]; disabled || values["enforce_eager"] != nil {
		return
	}
	for _, layer := range [][]string{in.TemplateArgs, in.ExtraArgs} {
		for _, arg := range layer {
			name, _, _ := strings.Cut(arg, "=")
			root, _, _ := strings.Cut(strings.ReplaceAll(name, "_", "-"), ".")
			switch root {
			case "--compilation-config", "-cc", "--enforce-eager", "--no-enforce-eager":
				return
			}
		}
	}
	values["enforce_eager"] = true
}

func applyQuirks(b *builder, p Params, env map[string]string) {
	for _, q := range quirks {
		if q.match(p) {
			q.apply(b, p, env)
		}
	}
}

func containsFold(s, sub string) bool {
	return s != "" && strings.Contains(strings.ToLower(s), strings.ToLower(sub))
}

func vendorIs(p Params, vendor string) bool {
	return strings.EqualFold(strings.TrimSpace(p.Vendor), vendor)
}

// UsesKunlunFP8PLE recognizes the FP8 embedding loader selected by the OAM
// profiles, including the old PP profiles and their offline, retagged copies.
// The runtime switch is part of the template snapshot. A profile without it
// can still select the published loader by its immutable manifest.
func (s CatalogSelection) UsesKunlunFP8PLE(engine, image string) bool {
	if engine != EngineVLLM || s.ModelID != "qwen/qwen4-35b-a3b" || s.Quantization != "fp8" {
		return false
	}
	const r2 = "xre5.0.21.46-vllm0.25.1-r2"
	const r2Digest = "sha256:9a4bc028df50a8e65ab74f6bc58cc77b69c32ec5537a052e4217d91d9b528aa0"
	// r3 changes the VF sampler only. Its FP8 embedding loader still
	// requires TP1 and PP1, even on a whole card.
	const r3 = "xre5.0.21.46-vllm0.25.1-r3"
	const r3Digest = "sha256:04f52716db051578df03808f38f37a1012afbbea12579c31206777e69d9c9f3e"
	usesPLE := func(ref string) bool {
		return kunlunRunner(ref, r2, r2Digest) || kunlunRunner(ref, r3, r3Digest)
	}
	if s.Env["GPUWORKS_QWEN4_BLOCK_FP16"] == "1" || usesPLE(image) {
		return true
	}
	// A pinned reference identifies its own content. For a site tag, the
	// catalog can also declare other pull references for that very image.
	if !strings.Contains(image, "@") && !strings.HasPrefix(image, "sha256:") {
		for _, ref := range s.ImageSourcesFor(image) {
			if usesPLE(ref) {
				return true
			}
		}
	}
	return false
}

func kunlunRunner(image, tag, digest string) bool {
	ref, pinned, ok := strings.Cut(image, "@")
	if ok {
		return pinned == digest
	}
	return image == digest || path.Base(ref) == "gpuworks-runner:"+tag
}

func (s CatalogSelection) CheckPLEParallelism(engine, image string, tp, pp int) error {
	if (tp > 1 || pp > 1) && s.UsesKunlunFP8PLE(engine, image) {
		return messages.NewProductError(messages.ErrorKunlunPLEParallelism,
			"the Qwen4 FP8 PLE loader requires TP1 and PP1",
			map[string]any{"tp": max(tp, 1), "pp": max(pp, 1)})
	}
	return nil
}
