# Qwen4-35B-A3B on Hygon K100_AI (gfx928) Runtime Patch Recipe

## Output

Builds the deterministic runtime overlay archive:

- `internal/server/inferencecatalog/seed/catalog/models/qwen/qwen4-35b-a3b/assets/qwen4-35b-k100.tar.gz`

## Target Specs

Used by the Hygon K100_AI specs of `qwen/qwen4-35b-a3b`:

- `w8a8-sglang-hygon-k100ai-tp2-dflash2` (2-card W8A8 + DFlash2 block-8 speculative decoding, 128K context, 60-way concurrency)
- `w8a8-sglang-hygon-k100ai-tp2` (2-card W8A8 high-concurrency / 256K long-context throughput profile without external draft)
- `w8a8-sglang-hygon-k100ai-tp4-1m-dflash2` (4-card pure TP4 W8A8 + DFlash2 block-8, native 1M context, 1.59M BF16 KV pool, 80-way concurrency)
- `w8a8-sglang-hygon-k100ai-tp4-1m` (4-card pure TP4 W8A8 without external draft, native 1M context, 1.62M BF16 KV pool, 160-way concurrency)

## Rebuild and Check

```bash
python3 build/inference-templates/qwen4-35b-k100/build.py
python3 build/inference-templates/qwen4-35b-k100/build.py --check
python3 -m unittest discover -s build/inference-templates/qwen4-35b-k100 -p 'test_*.py'
```

## Verification

Verified on 2 x Hygon K100_AI (`gfx928`, 64 GiB HBM2e per card, PCIe topology) using `gpuworks/gpuworks-runner:dtk26.04-sglang0.5.23-r3` on 2026-12-26:

- **QSA `gfx928` 64 KB LDS guard (`sparse_attn.py`)**: extends the existing `gfx936` 64 KB LDS fallback across all three QSA attention paths so `head_dim=256` BF16 KV never overflows LDS on `gfx928`.
- **Direct Route-GEMV W8A8 INT8 MoE (`hcu_k100_w8a8_moe.py`)**: bypasses `moe_align_block_size` sorting and 16-row zero-padding for small decode/verify batches (`M <= 16`, 2.01x–2.60x faster per layer).
- **K100_AI W8A8 MoE Triton tuning tables (`E=256, N=256` for TP2; `E=256, N=128` for TP4; `E=64, N=512` for TP4+EP4; `M=1..8192`) + `gfx928` SKU alias (`fused_moe_triton_config.py`)**: full up/down projection configs for `device_name=K100_AI` (1.35x–3.56x faster than default config), automatically resolved on all `gfx928` SKUs including `K100_AI` and `K500SM_AI`.
- **Coalesced zero-spill single-launch GDN recurrent kernel (`hcu_k100_gdn.py`)**: `[BV=8, BK=128]` `num_warps=1, num_stages=2` supporting decode, intermediate state caching, and ReplaySSM `cache_ring=True` (1.43x–2.45x faster, bit-exact `max_diff=0.00000`).
- **2D-tiled lossless BF16 `lm_head` (`hcu_lmhead.py`)**: extends fast Triton `lm_head` dispatch through `M <= 512` for target and DFlash2 draft (1.82x–4.26x faster than rocBLAS, `max_diff=0.00000`).
- **Triton QSA request-relative prefill scorer (`hcu_k100_qsa_prefill.py`)**: replaces the HCU PyTorch fallback (9.1x–13.6x faster, bit-exact `max_diff=0.00000`), lifting 4K–30K cold prefill to 7,475–8,529 tok/s and 64K–116K cold prefill to 7,029–8,022 tok/s.
- **Mid-batch (`16 < M <= 64`) Triton INT8-MFMA dense linear (`hcu_k100_int8_linear.py`)**: complements `hipBLASLt` (`W8A8_SUPPORT_METHODS=3`) with 1.13x–1.80x speedup on KME col-major weights (`max_diff=0.00000`).
- **Production multimodal & reasoning fixes**: enables `"openai"` content-part handling for Qwen4's Python chat template (`template_manager.py`, Vision 3/3 PASS) and prevents `template_manager.force_reasoning` from overriding explicit `reasoning_effort="off"/"none"` or `enable_thinking=False` (`serving_chat.py`, streaming & non-streaming).
- **End-to-end validation (2-card `w8a8-sglang-hygon-k100ai-tp2-dflash2`)**: single-stream up to 194.5 tok/s (`code`) / 190.9 tok/s (`math_long`), 60-way `math_long` 2,415.8 tok/s (43.6 tok/s/user), 97/100 GSM8K (`thinking=on`) / 98/100 GSM8K (`thinking=off`), 6/6 NIAH 4K–30K + 64K/116K exact recall, 3/3 vision, 3/3 tool calling, 3/3 executable Python code, and 96/96 mixed-length sustained stress with zero errors.
- **End-to-end validation (4-card 1M `w8a8-sglang-hygon-k100ai-tp4-1m-dflash2` & `w8a8-sglang-hygon-k100ai-tp4-1m` on 4 × `K500SM_AI` `gfx928`, 4-NUMA PCIe, 2026-12-27)**: 1,593,728–1,617,088 BF16 KV tokens with 5.21–6.88 GB headroom per card; 6/6 cold prefill NIAH exact recall across 4K (`5,648 tok/s`), 16K (`5,865 tok/s`), 64K (`6,530 tok/s`), 256K (`3,940 tok/s`), 512K (`3,091 tok/s`), and **977K (~1M, `1,728 tok/s`)** plus hot Radix 64K (`734 ms`) / 256K (`2.19 s`); 80-way `math_long` `1,727.3 tok/s`; GSM8K-100 **97%** (`off`) / **99%** (`on`) on DFlash2 and **98%** (`off`, C=64) on no-spec; 3/3 vision, 3/3 tools, 64/64 mixed-length stress with zero errors.
