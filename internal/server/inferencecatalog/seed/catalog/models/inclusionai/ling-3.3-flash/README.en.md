# Ling-3.3-flash

InclusionAI's 560B total / 25B active multimodal hybrid MoE model (72 layers: 63 Kimi Delta Attention linear layers + 9 Compressed Sparse Attention MLA layers, 512 routed experts with top-8 routing, Qwen3-MoE ViT vision encoder, and optional 6.43B 3-layer MLA DSpark speculative draft model): native 1M (`1,048,576`) context length, text / image / video input, toggleable reasoning, and native tool calling (`ling3` parser).

All T-Head PPU-ZW810E specs consume the official [`inclusionAI/Ling-3.3-flash`](https://modelscope.cn/models/inclusionAI/Ling-3.3-flash) block-FP8 checkpoint directly (53 shards, 527.79 GiB, zero offline re-quantization required) on top of `gpuworks/gpuworks-runner:hggc13.3-sglang1.0.0-r2` (public Huawei Cloud SWR & Docker Hub mirrors) with a deterministic 75 KiB runtime patch archive applied before launch.

## Recipes

| Recipe | Hardware | Precision & Native HBM KV | Best For |
| --- | --- | --- | --- |
| `w4a8-sglang-ppu-810e-tp8-dspark` | **8 × PPU-ZW810E (96 GiB)** | W4A8 MoE + BF16 Dense · BF16 KV **1.75M** · DSpark (`block=4, draft=5`) | **Default low-latency + full 1M native BF16 KV**: **179.8 tok/s** math, **172.4 tok/s** JSON (up to **235.1 tok/s** steady), **1,131.3 tok/s** E2E at C=32 (**1,955.8 tok/s** steady peak at C=48), **12/12** GSM8K-12, **5/5** NIAH 4K–128K |
| `w4a8-sglang-ppu-810e-tp8-throughput` | **8 × PPU-ZW810E (96 GiB)** | W4A8 MoE + BF16 Dense · BF16 KV **2.27M** · DeepEP (No-DSpark) | **Peak high-concurrency throughput & dual-1M KV**: **1,549.2 tok/s** E2E at C=64 (**1,908.4** steady), **2,340.7 tok/s** E2E at C=128 (**2,724.2 tok/s** steady peak = **340.5 tok/s/GPU**) |
| `int8-sglang-ppu-810e-tp8-dspark` | **8 × PPU-ZW810E (96 GiB)** | INT8 MoE + BF16 Dense · BF16 KV **572K** · DSpark (`block=4, draft=5`) | **Near-lossless INT8 precision + fast DSpark**: **108.4 tok/s** math, **105.2 tok/s** code (**143.1 tok/s** steady), **650.9 tok/s** at C=32, **12/12** GSM8K-12, **5/5** NIAH 4K–128K |
| `w4a8-sglang-ppu-810e-tp4-dspark` | **4 × PPU-ZW810E (96 GiB)** | W4A8 MoE + BF16 Dense · BF16 KV **360K** · DSpark (`block=4, draft=5`) | **Half-node 560B deployment / dual-replica on 8 cards**: **102.6 tok/s** math, **88.7 tok/s** JSON (**120.1 tok/s** steady), **300.3 tok/s** at C=8 (**428.2 tok/s** steady at C=6), **5/5** NIAH 4K–128K |

## What the template does for you

- **Zero-offline-conversion block-FP8 (`[128, 128]`) → PPU SM 8.0 streaming adapter**: streams official `inclusionAI/Ling-3.3-flash` shards directly with EP local-expert pre-filtering (cutting per-rank disk I/O by `ep_size`, loading 560B weights in ~35–47 s from local storage). Keeps all dense, KDA, CSA, shared-expert, and ViT linears in BF16 (`acblas` BF16 Tensor Cores) and converts routed MoE experts on GPU into MSE-optimal per-channel signed INT4 (`w4a8`, `38.06 GiB/card` on 8 cards, `73.95 GiB/card` on 4 cards) or symmetric per-channel INT8 (`int8`, `69.59 GiB/card`).
- **KDA 6-way GEMM fusion & 64-SM verify tuning**: fuses `b_proj` into `fused_qkvbfg_proj` across all 63 KDA layers when dense linears run in BF16 (eliminating 63 small GEMM launches per decode step) and tunes `fused_kda_conv_gating_verify` `KDA_VERIFY_BLOCK_V` from 4 to 16 for 64-SM PPU-ZW810E (1.60× faster, bit-exact).
- **SM 8.0 native CSA INT8 Indexer + Triton Paged INT8 MQA + adaptive SAIL FlashMLA**: replaces Hopper-only FP8 CSA indexing with native SM 8.0 INT8 (`deep_gemm.per_token_cast_to_int8` + `deep_gemm.int8_mqa_logits` prefill + graph-safe Triton Paged INT8 MQA Tensor Core kernel over compressed pages with device-side `num_blocks` early exit), and adaptively selects `flash_mla_with_kvcache(indices=...)` (`rows <= 8`) vs unpadded `flash_mla_sparse_fwd` (`rows > 8`).
- **SM 8.0 DSpark SWA-2048 speculative decoding**: patches `TritonAttnBackend` to support DSpark's `draft_context_window_size=2048` across eager execution and full CUDA Graph replay (avoiding FlashInfer cooperative-launch limits on 64-SM cards), achieving 70%–92% draft acceptance (up to `5.5` tokens/step) with 3×–4× single-stream speedup.

## Measured on T-Head PPU-ZW810E (2026-12-27)

Single-socket **T-Head PPU-ZW810E** (SM 8.0, 96 GiB HBM3/card, PPU SDK 2.2.2, SGLang 1.0.0 `hggc13.3-sglang1.0.0-r2` + `ling33-flash-ppu-810e.tar.gz`, deterministic `temperature=0.0`).

**Decode throughput and native HBM KV pool (tok/s)**

| Workload / Metric | 8 × 810E W4A8 + DSpark (1.75M KV) | 8 × 810E W4A8 + DeepEP (2.27M KV) | 8 × 810E INT8 + DSpark (572K KV) | 4 × 810E W4A8 + DSpark (360K KV) |
| --- | ---: | ---: | ---: | ---: |
| Weight HBM / card (target + draft) | **38.06 + 1.57 GiB** | **39.81 GiB** | **69.59 + 1.76 GiB** | **73.95 + 3.00 GiB** |
| Native BF16 HBM KV pool | **1,751,488 (>1.75M)** | **2,276,032 (>2.27M)** | **572,160** | **360,832** |
| C=1 Math (512t) | **179.8** | 46.5 | **108.4** | **102.6** |
| C=1 JSON (512t) | **172.4** (peak **235.1**) | 48.2 | **95.9** (peak **143.1**) | **88.7** (peak **120.1**) |
| C=1 Code (512t) | **127.9** | 48.3 | **105.2** | **74.3** |
| C=1 Chat (512t) | **121.3** | 48.4 | 67.5 | **72.2** |
| C=4 aggregate (256t/req) | **376.9** (`94.2`/req) | 165.5 | **287.5** (`71.9`/req) | **233.6** (`58.4`/req) |
| C=16 aggregate (256t/req) | **792.7** (`49.5`/req) | 563.5 | **509.8** (`31.9`/req) | 206.5 (steady **428.2** at C=6) |
| C=32 aggregate (256t/req) | **1,131.3** (steady **1,526.5**) | 962.3 | **650.9** | **311.8** |
| C=48 / C=64 aggregate (256t/req) | **1,156.8** at C=48 (steady **1,955.8**) | **1,549.2** at C=64 (steady **1,908.4**) | 586.4 at C=64 | 296.7 at C=64 |
| C=128 aggregate (256t/req) | — | **2,340.7** (steady peak **2,724.2**) | — | — |

**Long-context cold prefill, Radix prefix cache, and accuracy (`chunked_prefill_size=16384`)**

| Metric | 8 × 810E W4A8 + DSpark | 8 × 810E INT8 + DSpark | 4 × 810E W4A8 + DSpark |
| --- | ---: | ---: | ---: |
| Cold prefill 16K / 32K / 64K / 128K | **4,484 / 6,861 / 7,794 / 7,634 tok/s** | **5,186 / 7,748 / 8,304 / 7,853 tok/s** | **3,206 / 5,581 / 6,122 / 5,865 tok/s** |
| Warm Radix hit (64K / 128K) | **126,356 / 194,177 tok/s** | **69,908 / 88,384 tok/s** | **72,412 / 112,351 tok/s** |
| NIAH 4K / 16K / 32K / 64K / 128K | **5 / 5 (100%)** | **5 / 5 (100%)** | **5 / 5 (100%)** |
| GSM8K-12 (`temp=0`) | **12 / 12 (100%)** | **12 / 12 (100%)** | **11 / 12** |
| Reasoning / Tool Calling (`ling3`) / Vision | **3 / 3 PASS** | **3 / 3 PASS** | **3 / 3 PASS** |

## Deployment notes

- Keep all GPUs of a replica within one ICN interconnect domain (single socket on 16-card dual-socket PPU-ZW810E servers).
- For full **1M (`1,048,576`) context length**, use either `w4a8-sglang-ppu-810e-tp8-dspark` (**1.75M** native BF16 KV pool) or `w4a8-sglang-ppu-810e-tp8-throughput` (**2.27M** native BF16 KV pool). The 8-card INT8 spec (`572K` KV) and 4-card W4A8 spec (`360K` KV) target maximum weight precision and half-node cost efficiency respectively.
- Persistent JIT and RTC caches are mounted at `/root/.cache/sglang` and `/root/.cache/ppu_rtccache`. The very first cold launch compiles SAIL DeepGEMM kernels once (~5–8 minutes); subsequent restarts reuse the cache and come online in ~165–280 seconds from local storage.
- The DSpark draft model (`inclusionAI/Ling-3.3-flash-dspark`, 11.97 GiB) is currently sourced from Hugging Face; if a site has no direct Hugging Face access, either mirror it into the local model library or deploy `w4a8-sglang-ppu-810e-tp8-throughput` (which requires only the target model available on both ModelScope and Hugging Face).
