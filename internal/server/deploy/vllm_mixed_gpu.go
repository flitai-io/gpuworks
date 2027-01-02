package deploy

import "strings"

// SupportsVLLMMixedSM90 checks the version that exposes both FlashInfer controls.
func SupportsVLLMMixedSM90(version string) bool {
	match := imageTagLeadVersion.FindStringSubmatch(strings.ToLower(strings.TrimSpace(version)))
	return match != nil && compareVersion(match[1], "0.34.0") >= 0
}

// vLLM chooses these defaults independently per host. Different warmup shapes
// and one-sided collectives stall the group before the first request.
func vllmMixedSM90Defaults(b *builder, p Params, q *LaunchConfig, env map[string]string) {
	if q.MaxNumSeqs == 0 {
		q.MaxNumSeqs = 256
		if q.MaxNumBatchedTokens > 0 {
			q.MaxNumSeqs = min(q.MaxNumSeqs, q.MaxNumBatchedTokens)
		}
	}
	if q.MaxNumBatchedTokens == 0 {
		if q.EnableChunkedPrefill == nil || *q.EnableChunkedPrefill {
			q.MaxNumBatchedTokens = max(2048, q.MaxNumSeqs)
		} else if q.MaxModelLen > 0 {
			q.MaxNumBatchedTokens = max(2048, q.MaxNumSeqs, q.MaxModelLen)
		}
	}
	if !b.blocked["--enable-flashinfer-autotune"] && !b.blocked["--no-enable-flashinfer-autotune"] && !b.blocked["--kernel-config"] && !b.blocked["--kernel-config.enable-flashinfer-autotune"] {
		b.injectFlag("--disable-flashinfer-autotune")
	}
	if p.TensorParallel <= max(1, p.AssignedGPUs) {
		return
	}
	env["VLLM_ALLREDUCE_USE_SYMM_MEM"] = "0"
	env["VLLM_ALLREDUCE_USE_FLASHINFER"] = "0"
	const fuse = "--compilation-config.pass_config.fuse_allreduce_rms"
	if !b.blocked["--compilation-config"] && !b.blocked["-cc"] && !b.blocked["--compilation-config.pass-config"] && !b.blocked[normalizeLongFlag(fuse)] {
		b.injectKV(fuse, "false")
	}
}
