# Qwen4-35B-A3B on Hygon K100_AI (gfx928) Runtime Patch Recipe

## Output

Builds the deterministic runtime overlay archive:

- `internal/server/inferencecatalog/seed/catalog/models/qwen/qwen4-35b-a3b/assets/qwen4-35b-k100.tar.gz`

## Target Specs

Used by the Hygon K100_AI specs of `qwen/qwen4-35b-a3b`:

- `w8a8-sglang-hygon-k100ai-tp2-dflash2` (2-card W8A8 + DFlash2 block-8 speculative decoding, 128K context, 60-way concurrency)
- `w8a8-sglang-hygon-k100ai-tp2` (2-card W8A8 high-concurrency / 256K long-context throughput profile without external draft)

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
- **K100_AI W8A8 MoE Triton tuning tables (`E=256, N=256`, `M=1..8192`)**: full up/down projection configs for `device_name=K100_AI` (1.35x–3.40x faster than default config).
- **Coalesced zero-spill single-launch GDN recurrent kernel (`hcu_k100_gdn.py`)**: `[BV=8, BK=128]` `num_warps=1, num_stages=2` supporting decode, intermediate state caching, and ReplaySSM `cache_ring=True` (1.43x–2.45x faster, bit-exact `max_diff=0.00000`).
- **2D-tiled lossless BF16 `lm_head` (`hcu_lmhead.py`)**: extends fast Triton `lm_head` dispatch through `M <= 512` for target and DFlash2 draft (1.82x–4.26x faster than rocBLAS, `max_diff=0.00000`).
- **Triton QSA request-relative prefill scorer (`hcu_k100_qsa_prefill.py`)**: replaces the HCU PyTorch fallback (9.1x–13.6x faster, bit-exact `max_diff=0.00000`), lifting 4K–30K cold prefill to 7,475–8,529 tok/s and 64K–116K cold prefill to 7,029–8,022 tok/s.
- **Mid-batch (`16 < M <= 64`) Triton INT8-MFMA dense linear (`hcu_k100_int8_linear.py`)**: complements `hipBLASLt` (`W8A8_SUPPORT_METHODS=3`) with 1.13x–1.80x speedup on KME col-major weights (`max_diff=0.00000`).
- **Production multimodal & reasoning fixes**: enables `"openai"` content-part handling for Qwen4's Python chat template (`template_manager.py`, Vision 3/3 PASS) and prevents `template_manager.force_reasoning` from overriding explicit `reasoning_effort="off"/"none"` or `enable_thinking=False` (`serving_chat.py`, streaming & non-streaming).
- **End-to-end validation (`w8a8-sglang-hygon-k100ai-tp2-dflash2`)**: single-stream up to 194.5 tok/s (`code`) / 190.9 tok/s (`math_long`), 60-way `math_long` 2,415.8 tok/s (43.6 tok/s/user), 97/100 GSM8K (`thinking=on`) / 98/100 GSM8K (`thinking=off`), 6/6 NIAH 4K–30K + 64K/116K exact recall, 3/3 vision, 3/3 tool calling, 3/3 executable Python code, and 96/96 mixed-length sustained stress with zero errors.
