# Radeon PRO W7800 / W7900 (gfx1100) vLLM candidate profiles

## Deliverables

- [qwen3.yaml](qwen3.yaml): unverified throughput profiles for `qwen/qwen3-0.6b`
  and `qwen/qwen3-8b` (`bf16-vllm-amd-gfx1100`, 1 × `gfx1100`,
  `gpuworks/gpuworks-runner:rocm7.2.3-vllm0.30.0-r1`).
- [qwen3.8-27b.yaml](qwen3.8-27b.yaml): unverified candidate profiles for
  `qwen/qwen3.8-27b` on 48 GB `gfx1100` cards (Radeon PRO W7800 48 GB / W7900 /
  W7900D) using `quay.io/gpuworks/gpuworks-runner:rocm10.0-vllm0.33.0-r2`
  (complementing the verified built-in 1 × 48 GB `int4-vllm-amd-gfx1100-w7900`
  profile):
  - `int4-vllm-amd-gfx1100-mtp`: 1 × 48 GB INT4 (`RedHatAI/Qwen3.8-27B-INT4`)
    enabling the bundled `model_mtp.safetensors` (`qwen3_5_mtp`, `k=3`) and
    `--attention-backend TRITON_ATTN`.
  - `bf16-vllm-amd-gfx1100-tp2`: 2 × 48 GB full-precision BF16
    (`Qwen/Qwen3.8-27B`, `TP=2`, 64K context).

## Import

Import [qwen3.yaml](qwen3.yaml) or [qwen3.8-27b.yaml](qwen3.8-27b.yaml) in
**Inference Templates → Import Template**.

## Verification Status

- `qwen3.yaml` (2026-11): control-plane checks used a simulated Radeon PRO W7900;
  live hardware inference and throughput are pending.
- `qwen3.8-27b.yaml` (2026-12-30):
  - Control-plane import, `chipmatch`, `placement.Resolve`, `deploy.Materialize`,
    and `planning.Input.Evaluate` verified via
    `internal/server/inferencecatalog/seed/amd_gfx1100_deepseek_v4_candidate_test.go`.
  - Baseline `RedHatAI/Qwen3.8-27B-INT4` on `rocm10.0-vllm0.33.0-r2` was
    verified live on 1 × Radeon PRO W7900D 48 GB (reasoning + `qwen3_coder`
    tool call passed); live MTP speculative acceptance / greedy parity for
    `int4-vllm-amd-gfx1100-mtp` and 2-card `TP=2` BF16 runs for
    `bf16-vllm-amd-gfx1100-tp2` are pending hardware validation.

Follow the [AMD hardware validation guide](../../../docs/dev/amd-hardware-validation.md)
to collect runtime evidence before promoting to the built-in catalog.
