# Ling-3.3-flash SGLang 1.0.0 Runtime Patch for T-Head PPU-ZW810E (SM 8.0)

## Output

Builds the deterministic runtime asset archive:

- `internal/server/inferencecatalog/seed/catalog/models/inclusionai/ling-3.3-flash/assets/ling33-flash-ppu-810e.tar.gz`

Unpacked to `/opt/gpuworks/ling33-flash-ppu-810e` and applied before launch via `python3 /opt/gpuworks/ling33-flash-ppu-810e/apply_patch.py` with `PYTHONPATH=/opt/gpuworks/ling33-flash-ppu-810e`.

## Target model and specs

Used by all T-Head PPU-ZW810E SGLang specs of `inclusionai/ling-3.3-flash` (`inclusionAI/Ling-3.3-flash`, 560B total / 25B active 72-layer hybrid 63 KDA + 9 CSA MLA MoE VL + optional `inclusionAI/Ling-3.3-flash-dspark` 6.43B draft model).

## What it does

1. **Ling-3.3-flash & DSpark architecture support on SGLang 1.0.0**:
   - Installs the 21 Ling CSA (`Compressed Sparse Attention`) and kernel modules (`ling.py`, `csa_attention.py`, `csa_indexer.py`, `csa_scoring.py`, `csa_mqa.py`, `csa_select.py`, `ling_csa_cache.py`, etc.) and applies `patches/pr61523_core.patch` (upstream SGLang PR `#61523` for `BailingMoeV3VLForConditionalGeneration` / `Ling-3.3-flash` and `LingV3ForCausalLMDSparkMLA`).
   - Patches `sglang/srt/hf_transformers/config.py` so `bailing_moe_v3_vl` multimodal configs load cleanly.
2. **Online 2D block-FP8 (`[128, 128]`) → PPU SM 8.0 BF16 Dense + W4A8/INT8 MoE streaming adapter (`sitecustomize.py`)**:
   - Consumes the official `inclusionAI/Ling-3.3-flash` FP8 checkpoint directly with EP-filtered safetensors streaming (cuts per-rank disk I/O by `ep_size`).
   - Keeps all dense/KDA/CSA/shared-expert/ViT linear layers in BF16 (`acblas` BF16 Tensor Cores) and enables KDA 6-way `fused_qkvbfg_proj` (`b_proj` fused into BF16 GEMM, saving 63 small GEMM launches per step).
   - Quantizes routed MoE experts on GPU at load time into either MSE-optimal per-channel signed INT4 (`w4a8`, SAIL DeepGEMM `m_grouped_gemm_int8_int4_bf16_nt_{nopad,masked}`, 2x smaller VRAM) or per-channel symmetric INT8 (`int8`, near-lossless), preserving `swiglu_limit=10` clamping on layers 64–71.
3. **SM 8.0 native CSA INT8 Indexer + Triton Paged INT8 MQA + adaptive SAIL FlashMLA**:
   - Replaces Hopper-only FP8 CSA indexing with native PPU SM 8.0 INT8 (`deep_gemm.per_token_cast_to_int8` + `deep_gemm.int8_mqa_logits` for prefill).
   - Adds a graph-safe Triton SM 8.0 Paged INT8 MQA logits kernel (`_triton_paged_int8_mqa_kernel`) using native INT8 Tensor Cores (`tl.dot`) directly over compressed CSA pages with device-side `num_blocks` early exit (>150x faster than gathered dense fallback on short–64K contexts).
   - Dispatches sparse MLA adaptively on SAIL: `flash_mla_with_kvcache(indices=...)` for `rows <= 8` (3.61x faster at `bs=1, sq=1`, 1.39x at `bs=1, sq=5`) and unpadded `flash_mla_sparse_fwd` for `rows > 8`, plus fixes metadata row slicing when DeepEP/TP padding trims query rows.
4. **SM 8.0 DSpark SWA-2048 & KDA verify tuning**:
   - Enables `TritonAttnBackend` for DSpark draft attention with exact `draft_context_window_size` (SWA 2048) sliding-window truncation across eager and CUDA Graph replay (avoiding FlashInfer cooperative-launch limits on 64-SM PPU-ZW810E).
   - Tunes `fused_kda_conv_gating_verify` `KDA_VERIFY_BLOCK_V` from 4 to 16 for 64-SM PPU-ZW810E (1.60x faster at TP8, bit-exact).

## Verification

Verified on 2026-12-27 on T-Head PPU-ZW810E (96 GiB HBM3/card, SM 8.0, PPU SDK 2.2.2) with `swr.cn-southwest-2.myhuaweicloud.com/gpuworks/gpuworks-runner:hggc13.3-sglang1.0.0-r2@sha256:4db785756b3dfea5b40aaa12e80a8c64b931fb6b3c1a1a2652195bc04dce6d4c` and official `inclusionAI/Ling-3.3-flash` + `inclusionAI/Ling-3.3-flash-dspark` across all four catalog specs:

- `w4a8-sglang-ppu-810e-tp8-dspark` (8 cards): 1,751,488-token BF16 KV pool, 179.8 tok/s math / 172.4 tok/s JSON C=1 (up to 235.1 tok/s steady), 1,131.3 tok/s E2E at C=32 (1,955.8 tok/s steady peak at C=48), 12/12 GSM8K-12, 5/5 NIAH 4K-128K, 3/3 reasoning/tool/vision.
- `w4a8-sglang-ppu-810e-tp8-throughput` (8 cards): 2,276,032-token BF16 KV pool, 1,549.2 tok/s E2E at C=64, 2,340.7 tok/s E2E at C=128 (2,724.2 tok/s steady peak).
- `int8-sglang-ppu-810e-tp8-dspark` (8 cards): 572,160-token BF16 KV pool, 108.4 tok/s math / 105.2 tok/s code C=1 (143.1 tok/s steady), 650.9 tok/s at C=32, 12/12 GSM8K-12, 5/5 NIAH 4K-128K, 3/3 reasoning/tool/vision.
- `w4a8-sglang-ppu-810e-tp4-dspark` (4 cards): 360,832-token BF16 KV pool, 102.6 tok/s math / 88.7 tok/s JSON C=1 (120.1 tok/s steady), 300.3 tok/s E2E at C=8 (428.2 tok/s steady at C=6), 5/5 NIAH 4K-128K, 3/3 reasoning/tool/vision.

## Rebuild and test

Run from the repository root:

```sh
python3 -B build/inference-templates/ling33-flash-ppu-810e/build.py
python3 -B build/inference-templates/ling33-flash-ppu-810e/build.py --check
python3 -B -m unittest discover -s build/inference-templates/ling33-flash-ppu-810e -p 'test_*.py'
```
