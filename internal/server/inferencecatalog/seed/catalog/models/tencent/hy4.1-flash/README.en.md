# Hy4.1-Flash

Tencent's 220B LatentMoE multimodal model (including 63.5B four-layer Engram lookup memory, 0.43B ViT vision encoder, and a built-in 0.85B DFly2.1 speculative decoding head with logit correction, confidence head, and private LM head): 1M native context length, text and image input, toggleable thinking, and native tool calling.

All T-Head PPU-ZW810E specs consume the official [`Tencent-Hunyuan/Hy4.1-flash-INT4`](https://modelscope.cn/models/Tencent-Hunyuan/Hy4.1-flash-INT4) checkpoint directly (132 shards, 200.60 GiB, zero offline re-quantization required) on top of the public runner image `lmsysorg/sglang-ppu:glm-5.4` (SWR mirror `gpuworks/gpuworks-runner:hggc13.3-sglang1.0.0-r1`) with a deterministic 113 KiB runtime patch archive applied before launch.

## Recipes

| Recipe | Hardware | Precision & Native HBM KV | Best For |
| --- | --- | --- | --- |
| `int4-vllm-nvidia-h20-h200-tp4-ep4` | **4 × H20 / H20-3e / H200** | INT4 W4A8 · 1,048,576 tokens | Short prompts and high concurrency, optimized for aggregate throughput |
| `int4-vllm-nvidia-h20-h200-tp4-ep4-latency` | **4 × H20 / H20-3e / H200** | INT4 W4A8 · 1,048,576 tokens | Long prompts, optimized for lower time per output token |
| `int4-sglang-ppu-810e-tp8-dfly21` | **8 × PPU-ZW810E (96 GiB)** | INT4 W4A16 + HBM Engram · BF16 KV **1.07M** · DFly2.1 (`draft=8`) | **Fastest single-stream + full 1M native BF16 KV**: **307.4 tok/s** JSON (3.68×), **226.5 tok/s** math, **1,550.2 tok/s** at C=64 (`61.0 tok/s/req`) |
| `int4-sglang-ppu-810e-tp4-dfly21` | **4 × PPU-ZW810E (96 GiB)** | INT4 W4A16 + HBM Engram · BF16 KV **546K** · DFly2.1 (`draft=8`) | **Half-node / highest per-GPU efficiency**: **289.1 tok/s** JSON, **231.8 tok/s** math, **1,292.0 tok/s** at C=64 (**323 tok/s/GPU**, +67% efficiency vs TP8); deploy `replicas=2` on an 8-card node |
| `int4-sglang-ppu-810e-tp8-throughput` | **8 × PPU-ZW810E (96 GiB)** | INT4 W4A16 + HBM Engram · BF16 KV **1.08M** · No-DFly | **Ultra-high concurrency**: **2,004.0 tok/s** E2E at C=64 (**2,735 tok/s** steady peak), **2,704.5 tok/s** E2E at C=256 (**6,074.0 tok/s** steady decode peak, 14% KV usage) |
| `int4-sglang-ppu-810e-tp4-dfly21-1m-stream` | **4 × PPU-ZW810E (96 GiB)** | INT4 W4A16 + host Engram · BF16 KV **1,048,832** | Concurrent long prompts with steadier streaming on one node |
| `int4-sglang-ppu-810e-tp8-dfly21-1m-fast-decode` | **8 × PPU-ZW810E (96 GiB)** | INT4 W4A16 + HBM Engram · BF16 KV **1,048,832** | Concurrent long prompts with steadier streaming on one node |
| `w4a8-sglang-hygon-bw-tp8-dfly21` | **8 × Hygon BW (64 GiB)** | W4A8 + CPU FP8 Engram · BF16 KV **651K** · DFly2.1 (`draft=6`) | **8-card Hygon BW low latency + >1K tok/s C=32**: **166.4 tok/s** C=1 code (**203.0** math / **177.1** code at `draft=8`), **1,012.4 tok/s** at C=32, **94%** GSM8K-100 |
| `w4a8-sglang-hygon-bw-tp8-dfly21-fp8kv` | **8 × Hygon BW (64 GiB)** | W4A8 + CPU FP8 Engram · **Native 1M FP8 LUT KV (1.02M)** · DFly2.1 | **8-card Hygon BW native 1M context**: 256-entry L1 LUT Split-K Sparse MLA with 1,023,488-token HBM KV pool, **829.5 tok/s** at C=32, **91%** GSM8K-100 |
| `w4a8-sglang-hygon-bw-tp4-dfly21` | **4 × Hygon BW (64 GiB)** | W4A8 + CPU FP8 Engram · BF16 KV **459K** · DFly2.1 (`draft=6`) | **4-card deployment & 2×4-card DP2 throughput**: **811.0 tok/s** single instance at C=32; `replicas=2` on 8 cards delivers **1,719.6 tok/s** at C=64 and **9,108.9 tok/s** 4K×16 prefill |
| `w4a8-sglang-hygon-k100ai-tp4-dfly21` | **4 × Hygon K100_AI (64 GiB)** | W4A8 INT8-MFMA + CPU FP8 Engram · BF16 KV **538K** · DFly2.1 (`draft=6`) | **4-card Hygon K100_AI low latency & top accuracy**: **101.8 tok/s** JSON, **99.9 tok/s** math (**110.7** math / **107.9** JSON at `draft=8`), **410.0 tok/s** at C=32, **96%** GSM8K-100 |
| `w4a8-sglang-hygon-k100ai-tp4-dfly21-fp8kv` | **4 × Hygon K100_AI (64 GiB)** | W4A8 INT8-MFMA + CPU FP8 Engram · **847K FP8 LUT KV** · DFly2.1 (`draft=6`) | **4-card Hygon K100_AI extended context**: 256-entry L1-LUT FP8 Online Flash Sparse MLA expanding native HBM KV pool by +57% to **846,912 tokens**, **94%** GSM8K-100 |
| `w4a8-sglang-hygon-k100ai-tp4-throughput` | **4 × Hygon K100_AI (64 GiB)** | W4A8 INT8-MFMA + CPU FP8 Engram · BF16 KV **465K** · No-DFly (`max_bs=64`) | **4-card Hygon K100_AI peak batch throughput**: **682.2 tok/s** E2E at C=64 (**834.1 tok/s** steady decode peak = **208.5 tok/s/card**, 4% KV usage) |
| `int4-vllm-rtx4090-24g-tp4-pp2-throughput` | **8 × RTX 4090 (24 GB)** | INT4 · FP8 DS MLA · DFly × 3 | 256K throughput, up to 96 active sequences per replica |
| `int4-vllm-rtx4090-24g-tp4-pp2-1m` | **8 × RTX 4090 (24 GB)** | INT4 · FP8 DS MLA · DFly × 5 | 1M context, one active sequence per replica |
| `w4a8-vllm-ascend-910b-tp8-dfly21` | **8 × Ascend 910B (64 GiB)** | W4A8 + HBM INT8 Engram · BF16 KV **1.47M** · DFly2.1 (`K=5`) | **8-card Ascend 910B low latency + 1.40× 1M native BF16 KV**: **112.5 tok/s** JSON (`3.10×`), **90.8 tok/s** math, **125.7 tok/s** GSM8K peak (**140.9** at `K=7`), **12/12** GSM8K-12, **5/5** NIAH 4K–128K |
| `w4a8-vllm-ascend-910b-tp4-dfly21` | **4 × Ascend 910B (64 GiB)** | W4A8 + CPU INT8 Engram · BF16 KV **1.42M** · DFly2.1 (`K=5`) | **4-card Ascend 910B half-node + 1.35× 1M native BF16 KV**: **91.7 tok/s** JSON, **76.7 tok/s** math, **12/12** GSM8K-12, **289.6 tok/s** at C=32; deploy `replicas=2` on 8 cards |
| `w4a8-vllm-ascend-910b-tp8-throughput` | **8 × Ascend 910B (64 GiB)** | W4A8 + HBM INT8 Engram · BF16 KV **1.46M** · No-DFly | **8-card Ascend 910B high concurrency**: **481.0 tok/s** steady at C=32, **684.8 tok/s** steady at C=64, **1,173.3 tok/s** steady aggregate at C=128 |
| `int4-vllm-mthreads-s4000-tp8-dfly21` | **8 × MTT S4000 (48 GiB)** | Official INT4 W4A16 + CPU Engram · BF16 KV **~730K** · DFly2.1 (`K=3`) | **8-card MTT S4000 low latency**: C=1 Count **37.8** / JSON **32.4** / math **32.1** / code **28.5 tok/s**, **171.9 tok/s** at C=32, **93%** GSM8K-100 |
| `int4-vllm-mthreads-s4000-tp8-128k` | **8 × MTT S4000 (48 GiB)** | Official INT4 W4A16 + CPU Engram · BF16 KV **~968K** · 128K No-DFly | **8-card MTT S4000 128K long context & batch**: **1,183–1,279 tok/s** cold prefill, **63.6×** 93.7K warm hit, **327.0 tok/s** at C=128, **94%** GSM8K-100, **5/5** NIAH 4K–124K |
| `int4-vllm-mthreads-s4000-tp4-dfly21` | **4 × MTT S4000 (48 GiB)** | Official INT4 W4A16 + CPU Engram · BF16 KV **~354K** · Same-switch P2P · DFly2.1 (`K=3`) | **Half-node / 8-card 2-replica low latency**: single-replica math **29.5** / JSON **29.0 tok/s**; `replicas=2` (DP2×TP4, zero cross-switch) delivers **110.0 tok/s** at C=8 (`15.9`/req) and **241.8 tok/s** at C=64 |
| `int4-vllm-mthreads-s4000-tp4-throughput` | **4 × MTT S4000 (48 GiB)** | Official INT4 W4A16 + CPU Engram · BF16 KV **~364K** · Same-switch P2P · No-DFly | **Half-node / 8-card 2-replica peak throughput**: single-replica **187.0 tok/s** at C=64; `replicas=2` reaches **369.3 tok/s** at C=128 and **450.0 tok/s** at C=256 (**21.2×** over baseline) |
| `maya-xs-nvidia` | **1 × NVIDIA ≥ 12 GiB** (V100, RTX 20 / 30 / 40 / 50, A100, H100, ...) | Maya-XS ~2-bit GGUF · Engram read from disk · DFly2.1 decided at first start · 64K context (256K from 16 GiB) | One consumer card; the experts that do not fit in VRAM run from host memory, see below |
| `maya-xs-8gb-nvidia` | **1 × NVIDIA ≥ 8 GiB** (RTX 3060 Ti / 3070 / 4060, ...) | Maya-XS-8GB ~2-bit GGUF · Engram read from disk · no speculation · 32K context | **Smallest card**: about 16 tok/s single-stream decode on an RTX 3060 Ti |

## What the template does for you

- **Moore Threads MTT S4000 (`mp_22`) Native MUSA Kernels + Sparse MLA Fix + Zero-MCCL Comm**: All four MTT S4000 specs consume the official unmodified `Tencent-Hunyuan/Hy4.1-flash-INT4` checkpoint (`200.61 GiB`, with 63.5B Engram offloaded to host RAM via `--engram-config '{"cpu_offload":true}'`) on top of the public `musa5.2.0-s4000-vllm-omni0.31.0-r1` runner image, compiling the bundled 95 KiB source archive `hy41-flash-mtt-s4000.tar.gz` once into persistent cache `/root/.cache/hy41-s4000` (~23 s cold build, cached across restarts). It fixes the upstream `FlashMLASparseImpl` Hopper `H=128` head-padding bug (6× faster cold prefill, +33.3% C=128 throughput, DFly GSM8K-100 recovered from 89% to 93%), adds native `v8` MUSA kernels (`2row` MoE for `M>=2`, 0.02–0.20 GiB MUSA Graph capture), enables zero-extra-KV DFly2.1 aliasing with FP8 `lm_head`, uses 3-tier `SHM-v3` + `A1_HYBRID` zero-MCCL communication on 8 cards, and sets `QWEN4_SHM_CUTOFF_ELEMS=0` on 4-card specs for pure same-switch 4-GPU one-shot P2P AllReduce (`26.62 µs`).
- **Ascend 910B MSE-W4A8 + Group-16 INT8 Engram + Custom 910B Triton Kernels**: Ascend 910B specs consume [`gpuworks/Hy4.1-flash-w4a8-Ascend`](https://www.modelscope.cn/models/gpuworks/Hy4.1-flash-w4a8-Ascend) (156.67 GiB, 2.81× smaller than BF16) on top of `cann9.3-910b-vllm0.35.0.dev2-r2` (SWR & quay.io) with a deterministic 23 KiB runtime patch (`hy41-flash-ascend-910b.tar.gz`). It fixes two upstream CANN 9.3 clamped-SwiGLU MoE / shared-expert correctness issues, fuses clamped SwiGLU+quant (`2.24×–3.84×`), HBM INT8 Engram gather, non-recompiling fused Engram hashing, iHC pre/post, MLA softmax-sink, paged KV gather/write, UB-safe int32 sparse expansion, TND varlen `npu_fusion_attention`, and Batched DFly 2.1 LM Head while reserving `1.42M–1.47M` native BF16 KV tokens on both 4-card and 8-card 910B nodes.
- **Hygon K100_AI (`gfx928`) Grouped INT8-MFMA W4A8 MoE + Zero-Workspace Online Flash Sparse MLA**: Because `gfx928` lacks `gfx936`-only DeepGEMM HIP-C/ASM and `flash_mla_cuda` binaries, K100_AI specs reuse the shared 150.28 GB W4A8 checkpoint and `dtk26.04-sglang0.5.23-r5` image with the deterministic 116 KiB `hy41-flash-k100.tar.gz` patch: enables `gfx928` 132 B/tok scaled INT8 index-K cache, replaces stock Triton MoE with a custom Grouped INT8-MFMA W4A8 MoE kernel (lock-free 1-launch bucketing, coalesced INT8 activation loads, in-register INT4 nibble unpacking into `gfx928` INT8 MFMA), and adds zero-workspace Online Flash Sparse MLA Prefill & Split-K Decode/Verify kernels supporting BF16 and 256-entry L1-LUT FP8 KV with native `attn_sink` and `topk_length` early stop.
- **Hygon BW W4A8 + Per-Row FP8 Engram + 256-entry L1 LUT Split-K Sparse MLA**: Hygon BW specs pull [`gpuworks/Hy4.1-flash-Channel-INT4-w4a8`](https://modelscope.cn/models/gpuworks/Hy4.1-flash-Channel-INT4-w4a8) (150.28 GB: per-channel W4A8 INT8 routed MoE, per-row FP8 E4M3 Engram, BF16 ViT & DFly2.1) on top of `gpuworks/gpuworks-runner:dtk26.04-sglang0.5.23-r5` with a 111 KiB deterministic runtime patch (HIP-C W4A8 repack, Split-K Sparse MLA + L1 LUT FP8 dequant, EP local-expert pre-filter, `HY4_ENGRAM_CPU_OFFLOAD=1`, `--scheduler-recv-interval 10`, and `GLOO_SOCKET_IFNAME=lo`).

- **Bit-exact SAIL DeepGEMM W4A16 nopad MoE**: repacks official `compressed-tensors` `pack-quantized` INT4 routed experts (`group_size=128`) into Marlin layout with bit-exact 4× scale expansion (`group_size=128 -> 32`, `0.0000` max error, `1.000000` cosine) and dispatches via `m_grouped_gemm_w4a16_nopad` (`SGLANG_SAIL_DEEPGEMM_MOE_TP_FUSED=0`, 1.65×–2.74× faster than fused W4A16 on PPU-ZW810E).
- **SM 8.0 native FP8/INT4 linear dequantization & INT8 IndexPool**: converts block-FP8 (`128×128`) attention projections and compact DFly2.1 `logit_correction` linears on GPU at load time via a 256-entry IEEE E4M3FN lookup table into BF16 (`acblas` BF16 Tensor Cores); replaces SM 8.9 `float8e4nv` instructions in `FlashIndexPool` with symmetric INT8 (`[-127, 127]` + FP32 scale) plus short-context extend dense window bypass (`GPUWORKS_HY4_DENSE_INDEX_SKIP=1`).
- **Engram placement and fused iHC**. The original three PPU profiles and the long-context TP8 profile keep TP-sharded Engram in HBM3. The long-context TP4 profile maps the table to host memory to leave room for BF16 KV. All use `hy4_ihc_single_pass` on SM 8.0 (1.36×–2.21× faster than unfused iHC).
- **Eliminates per-step Gloo broadcast stalls & scales prefill**: pairs `--scheduler-recv-interval 10`, `GLOO_SOCKET_IFNAME=lo`, and `--chunked-prefill-size 16384` to cut multi-rank synchronization skew (+17%–41% at C=4–32, +35.7% 64K cold prefill).

## Measured on T-Head PPU-ZW810E (2026-12-24)

Single-socket **T-Head PPU-ZW810E** (SM 8.0, 96 GiB HBM3/card, 2.06 TB/s copy BW, PPU SDK 2.2.2, SGLang 1.0.0 + `hy41-flash-ppu-810e.tar.gz`, deterministic `temperature=0.0`).

**Decode throughput and native HBM KV pool (tok/s)**

| Workload / Metric | 8 × 810E DFly2.1 (1M BF16 KV) | 4 × 810E DFly2.1 (546K BF16 KV) | 8 × 810E Throughput (No-DFly, 1M KV) |
| --- | ---: | ---: | ---: |
| Weight HBM / card | **29.5 GiB** | **~54 GiB** | **29.5 GiB** |
| Native BF16 HBM KV pool | **1,073,536 (>1M)** | **546,048** | **1,080,576 (>1M)** |
| C=1 JSON (`no_think`, 512t) | **307.4** | **289.1** | 83.2 |
| C=1 Math (`think`, 512t) | **226.5** | **231.8** | 83.6 |
| C=1 Code (`no_think`, 512t) | **192.1** | 132.7 | 83.6 |
| C=1 Chat (`no_think`, 512t) | **150.2** | 139.5 | 84.4 |
| C=8 aggregate (256t/req) | **539.8** (`102.4`/req) | **490.5** (`78.8`/req) | 489.7 |
| C=16 aggregate (256t/req) | **791.8** (`83.1`/req) | **768.2** (`67.0`/req) | 534.8 |
| C=32 aggregate (256t/req) | **1,134.6** (`70.0`/req) | **959.8** (`46.8`/req) | **1,579.5** (`91.3`/req) |
| C=64 aggregate (256t/req) | **1,550.2** (peak **1,707**) | **1,292.0** (peak **1,445**) | **2,004.0** (peak **2,735**) |
| C=256 aggregate (512t/req) | — | — | **2,704.5** (steady peak **6,074.0**) |

**Cold prefill and Radix prefix cache (`chunked_prefill_size=16384`)**

| Workload | 8 × 810E DFly2.1 | 4 × 810E DFly2.1 |
| --- | ---: | ---: |
| Cold single-stream 4K / 16K / 32K / 64K | **5,953 / 5,881 / 5,274 / 4,293 tok/s** | **5,623 / 5,689 / 5,082 / 4,198 tok/s** |
| Warm Radix hit (136K prompt, 4-card) | — | **1.29 s (105,127 tok/s)** |

**Accuracy and multimodal checks**

- **Reasoning separation & `no_think`**: pass across all three recipes.
- **Tool calling (`hunyuan` parser)**: pass across all three recipes.
- **Multimodal vision (ViT + MRoPE)**: pass across all three recipes.
- **NIAH 4K / 16K / 32K / 64K / 128K**: 100% exact recall (verified up to 136,066 prompt tokens on 4-card).
- **GSM8K-12 (`no_think`, `temp=0`)**: **12 / 12 (100.0%)**.

## Concurrent long prompts on ZW810E (2026-12-26)

When several long prompts arrive together, prefilling later prompts can stall streams that have already emitted a token. Both new profiles set `--prefill-decode-interval-min-bs` to 1, so one active decode can defer further prefill. The interval counts scheduler steps. Tokens per step depend on DFly draft acceptance. The prefill chunk size, prefill/decode interval and DFly draft token count are **4,096 / 64 / 8** on TP4 and **16,384 / 128 / 8** on TP8. EP matches TP. Both retain the native image input path.

- The **1,048,576-token** context covers input and generation together. The engine reports a maximum input of 1,048,570 tokens. Up to 64 running requests share a BF16 KV pool of 1,048,832 tokens. Available space depends on the other live sequences.
- The new TP4 profile maps the Engram table to host memory, about 118 GiB for the table alone. Allow additional RAM for loading weights and the OS. Under specific Linux transparent huge page policies it defers each rank's huge page hint until after first touch, leaving host settings unchanged. The new TP8 profile keeps the table in HBM. Both configure 64 GiB of container shared memory and require 96 GiB HBM per card. The 0.88 fraction gives GPUWorks a planning budget of 84.48 GiB. Both request 84 GiB within that budget. Runtime scratch space contributes to the higher sampled peaks below.
- At 200K input and concurrency 4, mean TPOT fell by **98.1%** on TP4 and **99.2%** on TP8 versus the published DFly profiles on the same cards. Mean per-request completion time fell by **21.2%** and **36.7%**. Prefill still dominates TTFT and batch time. Prefer the published profiles for short batches. At 8K and 32 clients, output throughput changed from 157.5 to 101.3 tok/s on TP4 and from 150.1 to 117.2 tok/s on TP8.

| Profile | Input | Clients | TTFT s | TPOT ms | Mean E2E s | Batch s | Output tok/s | Peak GiB/card |
|---|---:|---:|---:|---:|---:|---:|---:|---:|
| Published TP4 DFly | 200,000 | 1 | 76.13 | 7.14 | 77.70 | 77.70 | 2.832 | 91.29 |
| Long TP4 | 200,000 | 1 | 77.61 | 4.28 | 78.55 | 78.55 | 2.801 | 83.87 |
| Published TP8 DFly | 200,000 | 1 | 78.45 | 4.66 | 79.47 | 79.47 | 2.768 | 91.35 |
| Published TP8 throughput | 200,000 | 1 | 78.43 | 14.27 | 81.55 | 81.55 | 2.698 | 91.52 |
| Long TP8 | 200,000 | 1 | 78.45 | 3.56 | 79.23 | 79.23 | 2.777 | 89.62 |
| Published TP4 DFly | 200,000 | 4 | 191.67 | 264.64 | 249.63 | 308.29 | 2.854 | 91.29 |
| Long TP4 | 200,000 | 4 | 195.71 | 5.07 | 196.82 | 314.59 | 2.797 | 83.87 |
| Published TP8 DFly | 200,000 | 4 | 197.75 | 539.96 | 316.00 | 316.68 | 2.779 | 91.35 |
| Published TP8 throughput | 200,000 | 4 | 197.68 | 549.45 | 318.01 | 318.01 | 2.767 | 91.52 |
| Long TP8 | 200,000 | 4 | 199.11 | 4.12 | 200.01 | 318.00 | 2.767 | 89.63 |

All runs used the same INT4 revision and image on one host, with a fixed card set per TP size. All six TP4 card pairs used ICN. The TP8 set spanned NUMA domains with 11 ICN and 17 SYS pairs. Compare within each topology. A local streaming client sent the same seeded random token IDs to `/generate` at temperature 0 with EOS ignored and 220 output tokens. Prefix caching stayed on with zero token hits. Each case ran one warm-up batch and two timed batches, one simultaneous request per client. TTFT runs from dispatch to the first generated token. TPOT averages each request's first-to-last token time divided by 219. Batch time is the two-run mean. Output throughput divides total output by the sum of the two batch times including prefill. Memory is the sampled peak per card. The longest tested input was 200K. This run did not exercise a full window or repeat image tests.

## Four-GPU NVIDIA deployment and H20-3e measurements

Both recipes load the official [INT4 weights](https://modelscope.cn/models/Tencent-Hunyuan/Hy4.1-flash-INT4) (132 shards, 200.60 GiB) with `vllm/vllm-openai:hy41-flash`. See `model.yaml` for the pinned image digest. TP4 and EP4 share the same four devices. Both use BF16, FLASHMLA_SPARSE and Humming, with INT4 weights and FP8 activations for routed experts. They enable chunked prefill, prefix caching and CUDA graphs, use eight API processes. Both parsers use `hy_v4`. Each request accepts one image. Video is disabled. Allow time for loading and kernel warm-up.

We tested the ModelScope download. The [Hugging Face mirror](https://huggingface.co/tencent/Hy4.1-flash-INT4) provides a second source. The two pinned revisions have matching SHA-256 hashes for all 132 weight shards, the shard index, configuration files, tokenizer and chat template.

Placement uses the lowest visible memory reported by the driver across the four GPUs. At 140 GiB per device or more, Engram stays on the GPU. When the minimum is at least 94 GiB but below 140 GiB, both GPU families move about 118 GiB of Engram tables to host RAM. Allow extra RAM for loading, processes and the page cache. Devices below 94 GiB are ineligible.

| Setting | Short prompts and high concurrency | Long prompts |
|---|---|---|
| Memory fraction `--gpu-memory-utilization` | 0.92 | 0.92 |
| Step budget `--max-num-batched-tokens` | 32768 | 32768 |
| Sequence limit `--max-num-seqs` | 512 | 512 |
| Chunk threshold `--long-prefill-token-threshold` | Default scheduling | 4608 with `--long-prefill-token-threshold-adaptive` |
| Prefill interval `--prefill-schedule-interval` | Default of 1 step | 512 steps |
| Scheduling depth `--async-scheduling-depth` | Default of 2 | 4 |
| Speculative decoding `--speculative-config` | Off | Dynamic DFly with up to 3 draft tokens for batches of 1–64 sequences, disabled at 65–512 |

With multiple eligible requests, the threshold is the larger of 4608 and the per-step budget divided by the number of eligible requests. A single request can use the full budget. When long prompts arrive together, a response that has already started can stall behind prefill work for other requests. The long-prompt recipe shares the token budget and defers some prefill steps while decoding, when the scheduler permits. The interval counts engine steps. The number of generated tokens depends on draft acceptance. **Mean time to first token can increase.** Check both TTFT and completion time for workloads sensitive to first-token latency.

`--max-model-len 1048576` covers the chat template, text, images and generation in one request. The per-step budget bounds chunked prefill. Long requests share the KV pool, so the sequence limit does not guarantee that as many full-window requests fit at once.

### Measurement conditions

We used four H20-3e GPUs on one node with 143771 MiB per GPU, NV18 links and driver 580.126.09. Both profiles use `vllm/vllm-openai:hy41-flash`. The pinned Linux amd64 image contains vLLM `0.1.dev28226+gfb3ddf7fb.d20261222.cu130` and CUDA 13.0.3. Both tables use GPU-resident Engram. For H200 and standard 96 GB H20, we checked template matching and argument expansion only. We did not benchmark those devices. With host offload forced on H20-3e and the engine budget lowered to about 86.48 GiB per GPU, the short-prompt check with 512 clients and the 200K check with 8 clients passed. Two samples of total process PSS in the containers were about 201 and 206 GiB. Memory can peak higher.

We launched the templates in GPUWorks and sent independent random prompts through the gateway with thinking disabled and fixed output lengths. Prefix caching was enabled with zero cache hits for measured requests. Each case ran one warm-up batch and two measured batches. TTFT starts at client dispatch and includes connection wait, queueing and the gateway. TPOT is the time from the first to last nonempty output divided by the output token count minus one, averaged across requests. Throughput divides total output tokens by the sum of batch durations. Profiling ran separately. Draft acceptance on fixed-length prompts may differ from real conversations.

### Short prompts and high concurrency

With 1,024 tokens in and 1,024 out we measured one client and every multiple of eight through 512. The original sweep covered 65 cases and 33,282 measured requests. The table shows selected points. The independent check of the final two-recipe package measured 6619.55 output tokens/s at 512 clients.

| Clients | Aggregate output tokens/s | TTFT (s) | TPOT (ms) |
|---:|---:|---:|---:|
| 1 | 115.10 | 0.156 | 8.54 |
| 8 | 798.33 | 0.543 | 9.49 |
| 32 | 2145.35 | 1.734 | 13.22 |
| 64 | 3342.14 | 2.645 | 16.57 |
| 128 | 4427.28 | 4.616 | 24.40 |
| 256 | 5649.73 | 8.303 | 37.17 |
| 384 | 6176.44 | 11.850 | 50.52 |
| 512 | 6629.57 | 15.426 | 62.02 |

Above 128 clients we paced new connections at a target interval of 1.6 ms. In both 512-client batches all request headers went out before the first response finished. An earlier burst of simultaneous connections produced HTTP 502 responses. Check gateway burst capacity and long-prompt queuing under your production traffic mix.

### Long prompts

Each request generated 220 tokens. Each configuration and prompt length used two measured batches, giving 2, 8 and 16 requests at concurrency 1, 4 and 8 respectively. The baseline used the short-prompt settings on the same GPUs, image and weights. A negative change indicates lower TPOT.

| Input tokens | Clients | Baseline TPOT (ms) | Long TPOT (ms) | TPOT change | Baseline TTFT (s) | Long TTFT (s) | Baseline E2E (s) | Long E2E (s) |
|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| 100,000 | 1 | 8.52 | 4.83 | -43.3% | 6.73 | 6.71 | 8.60 | 7.76 |
| 100,000 | 4 | 47.70 | 4.54 | -90.5% | 17.88 | 22.22 | 28.33 | 23.21 |
| 100,000 | 8 | 107.66 | 7.04 | -93.5% | 31.01 | 47.42 | 54.59 | 48.96 |
| 200,000 | 1 | 8.55 | 3.97 | -53.6% | 14.43 | 14.41 | 16.30 | 15.28 |
| 200,000 | 4 | 99.66 | 6.87 | -93.1% | 36.70 | 52.12 | 58.52 | 53.62 |
| 200,000 | 8 | 229.17 | 6.61 | -97.1% | 64.70 | 100.80 | 114.89 | 102.25 |

We matched the same 48 prompts at concurrency 4 and 8. All 48 requests had lower TPOT, 8 received their first token earlier and 28 finished sooner. With 200,000 input tokens and 8 clients, mean batch duration increased from 115.08 to 116.82 seconds. A separate instance with new prompts averaged 6.13 ms TPOT at that load.

The boundary check passed with 1,048,560 input tokens and 16 generated tokens. A request with 1,048,577 input tokens returned HTTP 400 and the next short request returned HTTP 200.

## Deployment notes

- Prefer one ICN domain per replica. If the cards span domains, benchmark the intended placement.
- Persistent JIT and RTC caches are mounted at `/root/.cache/sglang` and `/root/.cache/ppu_rtccache`. For the three original PPU profiles, the very first cold start compiles `flashinfer/topk` and SAIL DeepGEMM W4A16 kernels once (~6–8 minutes); subsequent restarts reuse the cache and come online in ~75–90 seconds. Host table initialization can add substantial time for the new TP4 profile.
- On 8-card nodes prioritizing mixed concurrency with DFly2.1 enabled, either deploy `int4-sglang-ppu-810e-tp4-dfly21` with `replicas=2` (~2,584 tok/s DFly decode) or set `--speculative-num-draft-tokens 6` on `int4-sglang-ppu-810e-tp8-dfly21` (measured `206.8 tok/s` C=1 code and `2,172 tok/s` steady peak at C=64).


## Measured on Hygon BW1000 (2026-12-24)

Single-node **8 × Hygon BW1000** (`gfx936`, 64 GiB HBM2e/card, 28 full-mesh HSW links, DTK 26.04.1, SGLang 0.5.23 `dtk26.04-sglang0.5.23-r5` + `hy41-flash-bw1000.tar.gz`, checkpoint `gpuworks/Hy4.1-flash-Channel-INT4-w4a8`, deterministic `temperature=0.0`).

| Workload / Metric | 8 × BW1000 BF16 KV + DFly2.1 | 8 × BW1000 Native 1M FP8 LUT KV | 4 × BW1000 (`TP4+EP4`) | 8 × BW1000 No-DFly |
| --- | ---: | ---: | ---: | ---: |
| Weight HBM / card | **14.33 GiB** | **14.33 GiB** | **24.53 GiB** | 14.05 GiB |
| Native HBM KV pool | **651,200** | **1,023,488 (~1M)** | **459,584** | 611,392 |
| C=1 Code (`no_think`, 512t) | **166.4** (**177.1** at `draft=8`) | **146.6** | **146.6** | 55.7 |
| C=1 Math (`think`, 512t) | **152.2** (**203.0** at `draft=8`) | **120.6** | **130.7** | 55.5 |
| C=1 JSON (`no_think`, 512t) | **145.0** (**163.9** at `draft=8`) | **130.6** | **131.4** | 55.5 |
| C=16 aggregate (256t/req) | **727.6** (`93.8`/req) | **636.0** | **672.6** | 592.5 |
| C=32 aggregate (256t/req) | **1,012.4** (`76.8`/req) | **829.5** | **811.0** | 1,032.5 |
| 8K×8 concurrent cold prefill | **5,492.4 tok/s** | **5,497.1 tok/s** | **4,719.3 tok/s** | — |
| 64K Radix warm prefix hit | **95,270 tok/s** (**106,177** at `draft=8`) | **102,567 tok/s** | **106,267 tok/s** | — |
| GSM8K-100 (`no_think`) | **94 / 100 (94.0%)** | **91 / 100 (91.0%)** | — | — |
| Reasoning / Tools / Code / Vision / NIAH 4K–64K | **All PASS (2/2 · 3/3 · 3/3 · 4/4 · 5/5)** | **All PASS (2/2 · 3/3 · 3/3 · 4/4 · 5/5)** | **All PASS (2/2 · 3/3 · 3/3 · 4/4 · 5/5)** | — |

- Deploying `w4a8-sglang-hygon-bw-tp4-dfly21` with `replicas=2` on one 8-card BW1000 node delivers **852.2 tok/s** at C=16, **1,298.8 tok/s** at C=32 (`64.2 tok/s/req`), **1,719.6 tok/s** at C=64 (`215 tok/s/card`), and **9,108.9 tok/s** on 4K×16 concurrent cold prefill.
- On `w4a8-sglang-hygon-bw-tp8-dfly21`, the default `--speculative-num-draft-tokens 6` balances C=32 throughput and low latency; set it to `8` for peak single-stream speed (**203.0 tok/s** math, **177.1 tok/s** code, **163.9 tok/s** JSON).

## Measured on Hygon K100_AI (2026-12-25)

Single-node **4 × Hygon K100_AI** (`gfx928`, 64 GiB HBM2e/card, 832.2 GB/s measured HBM copy BW, PCIe topology, DTK 26.04.1, SGLang 0.5.23 `dtk26.04-sglang0.5.23-r5` + `hy41-flash-k100.tar.gz`, checkpoint `gpuworks/Hy4.1-flash-Channel-INT4-w4a8`, deterministic `temperature=0.0`).

| Workload / Metric | 4 × K100_AI BF16 KV + DFly2.1 | 4 × K100_AI 847K FP8 LUT KV | 4 × K100_AI Throughput (No-DFly) |
| --- | ---: | ---: | ---: |
| Weight HBM / card | **24.45 GiB** | **24.45 GiB** | **24.16 GiB** |
| Native HBM KV pool | **538,944** | **846,912 (+57.1%)** | **464,896** |
| C=1 JSON (`no_think`, 512t) | **101.8** (**107.9** at `draft=8`) | **90.5** | 31.4 |
| C=1 Math (`think`, 512t) | **99.9** (**110.7** at `draft=8`) | **89.4** | 31.5 |
| C=1 Code (`no_think`, 512t) | **69.5** | **66.0** | 31.4 |
| C=16 aggregate (256t/req) | **371.8** (`40.7`/req) | **294.6** (`30.4`/req) | 236.7 |
| C=32 aggregate (256t/req) | **410.0** (steady peak **437.8**) | **337.6** | **423.2** (steady peak **523.1**) |
| C=64 aggregate (256t/req) | — | — | **682.2** (steady peak **834.1**, **208.5**/card) |
| 16K cold prefill / 8K×8 concurrent prefill | **1,768.9 / 1,831.2 tok/s** | **1,874.0 / 1,968.9 tok/s** | — |
| 64K Radix warm prefix hit | **59,666.1 tok/s** (1.01 s) | **60,036.7 tok/s** (1.00 s) | — |
| GSM8K-100 (`no_think`) | **96 / 100 (96.0%)** | **94 / 100 (94.0%)** | — |
| Reasoning / Tools / Code / Vision / NIAH 4K–64K | **All PASS (2/2 · 3/3 · 3/3 · 4/4 · 5/5)** | **All PASS (2/2 · 3/3 · 3/3 · 4/4 · 5/5)** | — |

- On 4 × K100_AI, DFly2.1 boosts single-stream generation up to **3.53×** (`31.4 → 110.7 tok/s` at `draft=8`). The default latency spec uses `draft=6` to balance 100+ tok/s interactive speed with C=32 throughput; choose `w4a8-sglang-hygon-k100ai-tp4-throughput` for 32–64 concurrency workloads (**834.1 tok/s** steady decode peak).

## Eight 24 GB RTX 4090 GPUs (2026-12-28)

Each profile runs one TP4 × PP2 replica on a single host. Select all eight cards, set replicas to one and keep the default parallelism. Both accept images and use [Tencent’s INT4 checkpoint](https://huggingface.co/tencent/Hy4.1-flash-INT4/tree/511b3709fccd1889fbc2f5abb8b957fbdbaf1872), also available on [ModelScope](https://modelscope.cn/models/Tencent-Hunyuan/Hy4.1-flash-INT4).

The test host had two AMD EPYC 7663 CPUs, 503 GiB of RAM and PCIe 4.0 ×16 links. Both profiles use vLLM Backport v0.14.5-sm89. The checkpoint occupies about 215.4 GB on disk. Engram uses about 118 GiB of host RAM. The container shared memory limit is 64 GiB. Allow extra RAM and disk for loading, the OS and the image.

- **256K throughput** supports 262,144 tokens per request. The two stages run 24 and 18 layers respectively. The second stage also verifies drafts. The scheduler processes up to 1,024 tokens per step. At 512 clients, 96 requests ran concurrently and 416 queued.
- **1M context** supports 1,048,576 tokens per request with a 2,048-token step budget. A startup hook validates and applies a sparse Indexer buffer reuse patch. A near-limit request consumes most of the KV cache, so this profile runs one sequence at a time. Configure timeouts to allow for queueing.

Each point used independent random inputs for one warm-up and one measured round against the local streaming endpoint of a GPUWorks deployment. Prefix caching was enabled and every request reported zero hits. Output TPS divides all output tokens by the batch wall time. Mean TTFT includes queueing. TPOT averages each request’s first-to-last token interval divided by its output token count minus one.

| Profile | Input | Output | Clients | Peak active | Output TPS | Mean TTFT (s) | Mean TPOT (ms) |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| 256K | 1024 | 1024 | 1 | 1 | 147.20 | 0.322 | 6.484 |
| 256K | 1024 | 1024 | 8 | 8 | 552.54 | 0.968 | 11.221 |
| 256K | 1024 | 1024 | 16 | 16 | 861.96 | 1.637 | 13.596 |
| 256K | 1024 | 1024 | 32 | 32 | 1286.37 | 2.645 | 17.926 |
| 256K | 1024 | 1024 | 64 | 64 | 1720.28 | 5.529 | 25.422 |
| 256K | 1024 | 1024 | 128 | 96 | 1818.34 | 16.044 | 37.465 |
| 256K | 1024 | 1024 | 256 | 96 | 1901.88 | 47.767 | 42.878 |
| 256K | 1024 | 1024 | 512 | 96 | 2002.17 | 109.669 | 44.174 |
| 1M | 200000 | 220 | 1 | 1 | 8.84 | 22.570 | 10.571 |
| 1M | 200000 | 220 | 8 | 1 | 8.96 | 108.710 | 10.567 |

Separate boundary checks completed 261,888 input tokens plus 220 output tokens on the 256K profile and 1,048,320 plus 220 on the 1M profile. Over-limit inputs of 300,000 and 1,200,000 tokens respectively returned HTTP 400. Both services passed the subsequent health checks.

## Measured on Huawei Ascend 910B2 (2026-12-25)

Single-node **Ascend 910B2** (64 GiB HBM2e/card, HCCS, aarch64, CANN 9.3.0, vLLM-Ascend `cann9.3-910b-vllm0.35.0.dev2-r2` + `hy41-flash-ascend-910b.tar.gz`, checkpoint `gpuworks/Hy4.1-flash-w4a8-Ascend`, deterministic `temperature=0.0`).

| Workload / Metric | 8 × 910B2 DFly2.1 (`K=5`, HBM Engram) | 4 × 910B2 DFly2.1 (`K=5`, CPU Engram) | 8 × 910B2 Throughput (No-DFly, HBM Engram) |
| --- | ---: | ---: | ---: |
| Weight HBM / card | **22.62 GiB** | **23.56 GiB** | **21.70 GiB** |
| Native BF16 HBM KV pool | **1,469,779 (1.40× 1M)** | **1,415,679 (1.35× 1M)** | **1,461,982 (1.39× 1M)** |
| C=1 JSON (`no_think`, 512t) | **112.5** (`3.10×`, `acc=4.73`) | **91.7** (`acc=4.74`) | 36.3 |
| C=1 Math (`think`, 512t) | **90.8** (`acc=3.79`) | **76.7** (`acc=3.72`) | 36.5 |
| C=1 Code (`no_think`, 512t) | **85.3** (`acc=3.56`) | **65.3** (`acc=3.54`) | 36.6 |
| C=1 Chat (`no_think`, 512t) | **54.0** (`acc=2.24`) | **50.4** (`acc=2.37`) | 36.6 |
| GSM8K single-Q peak | **125.7** (`140.9` at `K=7`) | **110.6** | — |
| C=4 / C=8 steady agg (256t/req) | **145.2 / 209.3 tok/s** | **119.3 / 177.7 tok/s** | — |
| C=16 / C=32 steady agg (256t/req) | **281.0 / 345.1 tok/s** | **225.0 / 289.6 tok/s** | **326.3 / 481.0 tok/s** |
| C=64 / C=128 steady agg (256t/req) | — | — | **684.8 / 1,173.3 tok/s** |
| 128K warm prefix cache hit | **1.49 s (80,132 tok/s)** | — | — |
| GSM8K-12 (`no_think`, `temp=0`) | **12 / 12 (100.0%)** | **12 / 12 (100.0%)** | — |
| NIAH 4K–128K & Reasoning / Tools / Vision | **5/5 NIAH · 3/3 PASS** | — | — |

- On `w4a8-vllm-ascend-910b-tp8-dfly21`, keeping `num_speculative_tokens=5` delivers the best balance across math, code, concurrency, and graph memory (`3.07 GiB`); increasing it to `7` lifts JSON single-stream to **117.0 tok/s** and GSM8K peak to **140.9 tok/s** (`12/12` GSM8K-12).
- On 8-card 910B nodes needing higher DFly2.1 concurrency, deploy `w4a8-vllm-ascend-910b-tp4-dfly21` with `replicas=2` (~579 tok/s steady DFly throughput + 2 × 1.41M native BF16 KV pools).

## Measured on Moore Threads MTT S4000 (2026-12-31 — 2027-01-01)

Single-node **8 × Moore Threads MTT S4000** (`mp_22`, 48 GiB GDDR6/card, 4+4 MPB PCIe switch topology, MUSA 5.2.0, vLLM 0.31.0 `musa5.2.0-s4000-vllm-omni0.31.0-r1` + `hy41-flash-mtt-s4000.tar.gz`, official unmodified `Tencent-Hunyuan/Hy4.1-flash-INT4`, deterministic `temperature=0.0`). Ensure sufficient host RAM for CPU-offloaded 63.5B Engram tables (~118 GiB per replica; ≥ 384 GiB recommended for 2-replica DP2×TP4 on 8 cards).

**Multi-topology decode and concurrency throughput (short prompts, 256t/req, tok/s)**

| Workload / Metric | 8 × TP8 + DFly `K=3` | 8 × TP8 No-DFly 128K | 4 × Same-Switch + DFly `K=3` | 4 × Same-Switch No-DFly | 8 × DP2×TP4 + DFly | 8 × DP2×TP4 No-DFly |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| Weight VRAM / card | **14.23 GiB** | **14.63 GiB** | **25.01 GiB** | **25.08 GiB** | 25.01 GiB | 25.08 GiB |
| Native BF16 KV pool | **~730K** | **~968K** | **~354K** | **~364K** | **~707K** | **~729K** |
| C=1 Count 1..20 (tok/s) | **37.80** (**44.45** at `K=5`) | 18.2 | **35.63** | 17.1 | — | — |
| C=1 JSON / Math-Think (512t) | **32.37 / 32.10** | 18.2 | **28.99 / 29.52** | 17.1 | — | — |
| C=1 Code / Chinese (512t) | **28.45 / 26.62** | 18.2 | **27.57 / 22.65** | 17.1 | — | — |
| C=8 aggregate (256t/req) | **94.1** (`13.35`/req) | 86.7 | 74.3 | 73.9 | **110.0** (**15.87**/req) | 94.2 |
| C=16 aggregate (256t/req) | **129.8** (`9.19`/req) | 136.4 | 100.2 | 111.9 | **144.2** (`10.31`/req) | **148.2** |
| C=32 aggregate (256t/req) | **171.9** (`6.05`/req) | 179.5 | 123.3 | 139.3 | **199.0** (`7.11`/req) | **225.6** |
| C=64 aggregate (256t/req) | — | 252.3 | — | **187.0** | **241.8** | **279.0** |
| C=128 / C=256 aggregate | — | **327.0** / — | — | — | — | **369.3 / 450.0** |

**Structured fixed-length matrix (unique prompts, zero prefix-cache hit, `ignore_eos=true`)**

| Profile | Input | Output | Clients | Mean TTFT (ms) | P50 TTFT (ms) | Mean TPOT (ms) | P50 E2E (ms) | Output TPS | Total TPS | RPS |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| 8 × TP8 + DFly `K=3` | 1,385 | 512 | 1 | 1,739.6 | 1,739.6 | 37.61 | 20,956.1 | 24.43 | 90.51 | 0.048 |
| 8 × TP8 + DFly `K=3` | 1,385 | 512 | 8 | 7,007.1 | 8,168.4 | 93.43 | 54,946.6 | 73.37 | 271.85 | 0.143 |
| 8 × TP8 + DFly `K=3` | 1,384 | 512 | 32 | 20,483.3 | 21,012.2 | 234.31 | 140,777.6 | 114.47 | 423.88 | 0.224 |
| 8 × TP8 + DFly `K=3` | 5,555 | 256 | 1 | 5,406.6 | 5,406.6 | 29.20 | 12,851.3 | 19.92 | 452.14 | 0.078 |
| 8 × TP8 + DFly `K=3` | 5,555 | 256 | 16 | 43,173.1 | 42,336.0 | 238.29 | 103,884.1 | 38.71 | 878.67 | 0.151 |
| 8 × TP8 No-DFly 128K | 1,382 | 512 | 1 | 1,716.9 | 1,716.9 | 55.27 | 29,960.5 | 17.09 | 63.21 | 0.033 |
| 8 × TP8 No-DFly 128K | 1,384 | 512 | 16 | 11,486.5 | 13,042.8 | 120.84 | 73,270.3 | 111.68 | 413.57 | 0.218 |
| 8 × TP8 No-DFly 128K | 1,336 | 512 | 64 | 32,775.2 | 34,825.0 | 319.83 | 196,405.0 | 166.32 | 600.29 | 0.325 |
| 8 × TP8 No-DFly 128K | 5,359 | 256 | 1 | 4,355.1 | 4,355.1 | 58.93 | 19,383.2 | 13.21 | 289.67 | 0.052 |
| 8 × TP8 No-DFly 128K | 5,557 | 256 | 32 | 72,156.6 | 72,083.5 | 415.31 | 178,224.2 | 45.69 | 1,037.57 | 0.178 |
| 8 × TP8 No-DFly 128K | 46,918 | 256 | 1 | 38,331.3 | 38,331.3 | 59.89 | 53,603.6 | 4.78 | 880.02 | 0.019 |
| 8 × TP8 No-DFly 128K | 43,726 | 256 | 4 | 91,283.9 | 92,118.5 | 273.20 | 160,971.7 | 6.34 | 1,089.41 | 0.025 |

**Long-context prefill and quality checks**

- **Cold prefill & warm prefix cache (8 × TP8 No-DFly 128K)**: cold prefill at `5.9K / 23.5K / 46.9K / 93.7K` reaches **1,240.3 / 1,279.0 / 1,245.8 / 1,182.8 tok/s**; warm prefix-cache hits accelerate `23.5K` by **31.51×** (`581.9 ms`) and `93.7K` by **63.58×** (`1,245.3 ms`).
- **OpenAI GSM8K-100 (`temperature=0`)**: TP8 No-DFly **94 / 100 (94.0%)**, TP8 + DFly2.1 `K=3` **93 / 100 (93.0%)**.
- **NIAH**: TP8 No-DFly 128K **4K / 16K / 32K / 64K / 124K (122,796 tokens) = 5/5 PASS**; TP8 + DFly2.1 `K=3` **4K / 16K / 32K / 56K = 4/4 PASS**.
- **Vision, tools, and reasoning**: ViT + MRoPE image understanding, `hy_v4` tool calling, and `hy_v4` reasoning separation all pass.
- **4-GPU placement tip**: On 8-card 4+4 PCIe switch hosts, place each 4-card replica on four cards behind the same switch (e.g., GPUs 0–3 and GPUs 4–7) and set `replicas=2` for zero cross-switch DP2×TP4 scaling.

## Consumer GPUs (Project Maya)

One NVIDIA card of 8 GiB or more runs this model with [Project Maya](https://github.com/mw00/project-maya) 1.2.45 and its ~2-bit Maya-XS GGUF. The weights are not meant to fit in VRAM: attention and the shared layers sit on the card, the routed experts are computed by the CPU from host memory (some move to the card when it has room), and the 63 GB Engram table is read from disk a row at a time. The image `cuda12.8-maya1.2.45-r1` is compiled for sm_70, 75, 80, 86, 89, 90 and 120, from V100 to RTX 50.

- **Host**: an x86-64 CPU with AVX2, 64 GB of memory or more, and an NVMe disk. The weights are 109 GB for `maya-xs-8gb-nvidia` and 111 GB for `maya-xs-nvidia`. The template cannot enforce the memory, so check it before deploying.
- **Which recipe**: `maya-xs-nvidia` on cards of 12 GiB and up, for weights closer to the original and a longer context; `maya-xs-8gb-nvidia` on cards of 8 to 11 GiB.
- **Weights**: ModelScope `gpuworks/Hy4.1-Flash-Maya-GGUF` holds only the files these two recipes read; Hugging Face `peasantsmith/Hy4.1-Flash-Maya-GGUF` is the original repository with every size, and the template downloads only the parts it needs.
- **Thinking is on by default.** Turn it off for a request with `chat_template_kwargs.enable_thinking=false` or `reasoning_effort: "none"`.
- **Good for**: interactive use by one person or a small team. Requests are read one after another; an 8 GiB card reads new text at about 78 tok/s, so a 30K-token document takes over 6 minutes the first time, and later turns of the same conversation read only what is new (the engine parks the last two conversations in host memory, so the platform's health probe does not evict them).
- **Health check**: the engine takes one request at a time, so while it reads a long document the platform's health check waits behind it and shows a timeout for a while; it recovers by itself and nothing is restarted.
- **License**: the Tencent HY license allows use and redistribution. A separate license from Tencent is needed to offer the model as a service with more than US$50 million of revenue in 12 months, or in products with more than 100 million monthly active users.

### Measured on an RTX 3060 Ti 8 GiB (2026-12-28)

EPYC 7K62 (23-core container quota), NVMe disk, driver 595.91; a placeholder process limited the available memory to about 64 GB. One request at a time, 32K context, thinking off.

| Item | Result |
| --- | ---: |
| Start-up once the weights are there | 14–21 s |
| Peak VRAM (pictures and the 31K prompt included) | 7,395 MiB |
| Decode (math / JSON / Chinese prose) | 15.8 / 16.9 / 16.7 tok/s |
| Total output with 2 requests | 17.3 tok/s |
| Asking again in a 3.3K-token conversation (cache hit) | 0.3 s |
| Cold prefill 3.4K / 14.6K / 31K | 43 s / 187 s / 395 s (about 78 tok/s) |

Math, thinking, tool calls, code, the shapes, text and chart in pictures, and retrieval from 3.4K, 14.6K and 31K-token documents were all correct.

### Measured on RTX PRO 5000 Blackwell 72 GiB (2026-12-28)

Threadripper PRO 5955WX, driver 580.178. `maya-xs-nvidia`, 256K context, one request at a time, thinking off. A card of 60 GiB or more holds every routed expert, so nothing is left to the CPU.

| Item | Result |
| --- | ---: |
| First start, with the engine's own measurement | 62 s |
| Peak VRAM | 52,730 MiB |
| Decode (math / JSON / code / Chinese writing) | 187.9 / 172.0 / 166.1 / 80.5 tok/s |
| Total output of 2 requests | 100.0 tok/s |
| Cold prefill 3.4K / 14.6K / 31K / 84K | 1.7 s / 6.6 s / 13.7 s / 37.8 s (2,108–2,287 tok/s) |

The engine chose the DFly2.1 draft model (126.59 tok/s with it, 83.39 without). All functional and retrieval cases were correct.

### Measured on RTX PRO 4000 Blackwell SFF 24 GiB (2026-12-28)

Core Ultra 5 235 (14 cores), **64 GB of memory**, NVMe disk, driver 620.73, card limited to 70 W. `maya-xs-nvidia`, 256K context, one request at a time, thinking off.

| Item | Result |
| --- | ---: |
| First start, with the engine's own measurement | 96 s |
| Peak VRAM | 23,860 MiB |
| Decode (math / JSON / code / Chinese writing) | 38.7 / 40.7 / 43.5 / 22.2 tok/s |
| Total output of 2 requests | 29.5 tok/s |
| Cold prefill 3.4K / 14.6K / 31K / 84K | 4.8 s / 19 s / 42 s / 115 s (711–756 tok/s) |

On this host the engine chose the DFly2.1 draft model (30.53 tok/s with it, 21.08 without). Available memory stayed above 56 GiB with no out-of-memory; math, thinking, tool calls, code, pictures and retrieval at every length in the table were correct.

### Measured on RTX 2080 Ti 22 GiB (2026-12-28)

Xeon Silver 4210 (10 cores, 20 threads), 156 GB of memory, NVMe disk. Both columns use `maya-xs-nvidia`, one request at a time, thinking off; "12 GiB free" has a placeholder process holding the rest of the card.

| Item | 22 GiB, 256K context | 12 GiB free, 64K context |
| --- | ---: | ---: |
| VRAM used by the engine | 21.8 GB | 11.7 GB |
| Decode | 11–18 tok/s | 11–12 tok/s |
| Cold prefill 3.4K | 8.1 s (421 tok/s) | 7.5 s (453 tok/s) |
| Cold prefill 14.6K | 30 s (481 tok/s) | 33 s (439 tok/s) |
| Cold prefill 84K | 183 s (460 tok/s) | — |

The first start takes about a minute and a half longer, because the engine times whether the draft model pays off; on this host it did not (13.97 tok/s without it, 11.24 with it). Math, thinking, tool calls, code, pictures and retrieval at every length in the table were correct. Decode speed depends mostly on the CPU and memory bandwidth, and long-text reading mostly on the card and its VRAM.
