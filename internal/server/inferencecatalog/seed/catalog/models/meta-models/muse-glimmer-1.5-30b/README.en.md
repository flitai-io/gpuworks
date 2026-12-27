# Muse Glimmer 1.5 30B

Meta's 29.6B dense multimodal reasoning model supporting text and image inputs, up to 1M context length, tool calling, and chain-of-thought reasoning. Its 52-layer architecture interleaves 39 sliding-window attention layers (window 2048) with 13 full-attention layers (2 KV heads) and pairs with an official DFlash-2 block-diffusion draft model (`meta-models/Muse-Glimmer-1.5-30B-assistant`), making it well suited for local developer coding and agentic tool-use workflows.

## Profiles

| Profile | Target hardware | Engine | Quantization | Notes |
|---|---|---|---|---|
| `bf16-vllm-nvidia-general` | Ampere+ NVIDIA GPUs | vLLM 0.34.0 | BF16 | Balanced multi-GPU serving; disables video warmup by default for 4 × 24 GiB cards |
| `q4k-llamacpp-nvidia-24g` | Single 24 GiB+ NVIDIA GPU | llama.cpp b13499 | Q4_K | Single-GPU DFlash-2 speculative decoding with Q8_0 KV cache for lowest single-stream latency |
| `nvfp4-vllm-nvidia-blackwell` | Blackwell (SM100 / SM120) | vLLM 0.34.0 | NVFP4 | High-concurrency single-GPU serving |
| `nvfp4-vllm-nvidia-ada-dflash2` | Single 24 GiB+ Ada Lovelace GPU (SM 8.9: RTX 4090 / 4090D / L40 / L40S) | vLLM 0.34.0 | NVFP4 + DFlash-2 | **Recommended for RTX 4090**: Marlin W4A16 + official NVFP4 DFlash-2 draft + FP8 KV cache, 128K context (151K KV pool), low single-stream latency with up to 16 concurrent requests |
| `nvfp4-vllm-nvidia-ada` | Single 24 GiB+ Ada Lovelace GPU (SM 8.9: RTX 4090 / 4090D / L40 / L40S) | vLLM 0.34.0 | NVFP4 | High-throughput RTX 4090 profile without draft overhead: 542K KV tokens (4.14× at 128K context), up to 1,330 output tok/s aggregate at C=32 |
| `nvfp4-vllm-nvidia-ada-1m` | 2 × 24 GiB+ (TP=2) or 1 × 48 GiB+ (TP=1) Ada Lovelace GPUs (SM 8.9) | vLLM 0.34.0 | NVFP4 | **Full 1M context on RTX 4090**: FP8 KV yields 3.70M KV tokens on 2 × 24 GiB RTX 4090 (3.53× concurrency at 1M), verified with 943.7K-token NIAH 100% recall |
| `bf16-vllm-ascend-910b` | Huawei Ascend 910B (CANN 9.3) | vLLM-Ascend 0.34.0rc1 | BF16 | Balanced multi-NPU serving for 32 GiB (4 NPUs) and 64 GiB (2/4 NPUs) Ascend 910B with ACL Graph, long-context prefill, and vision |
| `bf16-vllm-ascend-910b-dflash2` | Huawei Ascend 910B (CANN 9.3) | vLLM-Ascend 0.34.0rc1 | BF16 + DFlash-2 | Low-latency speculative decoding with the bundled DFlash-2 assistant and `cudagraph_capture_sizes=[1,16,32,64]`; supports 4 × 32 GiB and 2/4 × 64 GiB 910B |
| `bf16-vllm-ppu-810e-dflash2` | 1 or 2 × T-Head PPU-ZW810E (96 GiB) | vLLM 0.34.0 | BF16 + DFlash-2 | **Recommended**: low-latency coding/agentic profile; lossless BF16 + DFlash-2 fits on 1 card (256K default, up to 1M on TP=2) with bundled 1.5 vision and `to=commentary` parser fixes |
| `bf16-vllm-ppu-810e` | 1 or 2 × T-Head PPU-ZW810E (96 GiB) | vLLM 0.34.0 | BF16 | Non-speculative baseline with full 1M native context out of the box on 1 or 2 cards |
| `int4-vllm-amd-gfx1100-w7900` | One AMD Radeon PRO W7900 / W7900D (gfx1100, 48 GB) | vLLM 0.33.0 (`rocm10.0-vllm0.33.0-r2`) | INT4 W4A16 AWQ | Community AWQ checkpoint (RDNA3 has no FP8/FP4 matrix units), 32K context; tool-call and reasoning parsers `muse_glimmer` |
| `int4-vllm-amd-gfx1201-r9700` | One AMD Radeon AI PRO R9700 (gfx1201, 32 GB) | vLLM 0.33.0 (`rocm10.0-vllm0.33.0-r2`) | INT4 W4A16 AWQ | Same AWQ checkpoint as the W7900 spec, 32K context, up to 16 concurrent requests, no video input; tool-call and reasoning parsers `muse_glimmer` |
| `q4k-splash-apple-dflash2` | Mac with Apple M3 or newer, macOS 26.4+, 48 GB+ memory | Splash 1.9.1 | Q4_K + DFlash-2 | Local inference on a Mac: Metal kernels, DFlash-2 speculative decoding and Neural Engine-assisted prefill; with 4-bit KV a 32 GiB memory budget holds the 1M context, 16 concurrent lanes |
| `q4k-llamacpp-apple` | Any Apple silicon Mac (M1/M2 included), macOS 15+, 32 GB+ memory | llama.cpp b13584 | Q4_K | For Macs that cannot run Splash; 4 slots with 32K context each on a 32 GB Mac and 64K each from 36 GB |

## Benchmark results (NVIDIA GPU & Huawei Ascend 910B)

Recorded on 2026-12-19 to 2026-12-20 (UTC+8) using a unified benchmark harness covering single-stream (chat / code / math), concurrent throughput (`max_tokens=256`), long-context NIAH prefill, and tool-calling / vision checks.

### Single GeForce RTX 3090 (24 GiB) · `q4k-llamacpp-nvidia-24g`

Engine `llama.cpp` b13499 (`Q4_K` + `mmproj` + `DFlash-2` `draft-n-max=15` + `-ctk q8_0 -ctv q8_0 -c 65536 -np 4`):

- Single-stream decode: **76.8 tok/s** (chat), **89.9 tok/s** (code), and **139–170 tok/s** on short reasoning prompts (+63%–91% over the 47.1 tok/s non-speculative baseline)
- Prefill & concurrency: C=1 **89.1 tok/s** (TTFT p50 328 ms); Q8_0 KV cache restores 4K prefill from 138 tok/s to **854 tok/s** (6.2×) and achieves **677 tok/s** at 16K with 100% NIAH pass at 4K/16K
- Functional checks: tool calling passed, reasoning parsing passed

### 4 × GeForce RTX 3090 (24 GiB per GPU, TP=4) · `bf16-vllm-nvidia-general`

Engine `vLLM 0.34.0` (`cuda13.0-vllm0.34.0-r1`, `--limit-mm-per-prompt '{"image":4,"video":0}'`):

- Single-stream decode: **42.0 tok/s** (chat), **41.8 tok/s** (code), TTFT **153–168 ms**
- Concurrent aggregate throughput: C=1 **41.4 tok/s** → C=4 **152.8 tok/s** (40.0 tok/s/user) → C=8 **279.0 tok/s** (37.1 tok/s/user, TTFT p50 453 ms)
- Prefill: 4K **2,051 tok/s**, 16K **2,230 tok/s**, 100% NIAH pass at 4K/16K
- Functional checks: tool calling passed, vision input passed (TTFT 258 ms)

### 4 × Ascend 910B4 (32 GiB per NPU, TP=4) · `bf16-vllm-ascend-910b`

Engine `vLLM-Ascend 0.34.0rc1` (`cann9.3-910b-vllm0.34.0rc1-r2`, ACL Graph + `torch.compile`):

- Single-stream decode: **29.9 tok/s** (chat), **29.6 tok/s** (code), TTFT **205–249 ms**
- Concurrent aggregate throughput: C=1 **30.0 tok/s** → C=4 **113.3 tok/s** (29.2 tok/s/user) → C=8 **214.1 tok/s** (27.8 tok/s/user, TTFT p50 372 ms)
- Prefill: 4K **3,169 tok/s**, 16K **3,857 tok/s**, 100% NIAH pass at 4K/16K
- Functional checks: tool calling passed, vision input passed (TTFT 375 ms)

### Ascend 910B (32 GiB / 64 GiB) · `bf16-vllm-ascend-910b-dflash2`

Engine `vLLM-Ascend 0.34.0rc1` (`cann9.3-910b-vllm0.34.0rc1-r2`, bundled `meta-models/Muse-Glimmer-1.5-30B-assistant` with `num_speculative_tokens=15`, `fuse_qknorm_rope=false`, `cudagraph_capture_sizes=[1,16,32,64]`, and `PYTORCH_NPU_ALLOC_CONF=expandable_segments:True`):

- **4 × Ascend 910B4 (32 GiB per NPU, PCIe PHB+SYS, TP=4)**: single-stream **42.6 tok/s** (chat), **71.8 tok/s** (code, 2.43×), **92.3 tok/s** (math, 3.18×); C=4 aggregate **137.4 tok/s** (54.7 tok/s/user); 16K prefill **3,900 tok/s**, 16K NIAH decode **132.8 tok/s**; tool calling and vision passed
- **2 × Ascend 910B3 (64 GiB per NPU, full-mesh HCCS, TP=2)**: 140K-token NPU KV cache; single-stream **43.3 tok/s** (chat), **80.5 tok/s** (code), **94.6 tok/s** (math); C=4 aggregate **139.9 tok/s** (61.4 tok/s/user); 16K prefill **4,304 tok/s**, 16K NIAH decode **146.4 tok/s**; 4K/16K NIAH, tool calling, and vision passed
- **4 × Ascend 910B3 (64 GiB per NPU, full-mesh HCCS, TP=4)**: 259K-token NPU KV cache; single-stream **57.9 tok/s** (chat), **98.4 tok/s** (code), **125.6 tok/s** (math), TTFT **241–280 ms**; C=4 aggregate **258.1 tok/s** (74.0 tok/s/user, TTFT p50 332 ms); 4K prefill **4,716 tok/s**, 16K prefill **7,384 tok/s**, 16K NIAH decode **173.0 tok/s**; 4K/16K NIAH, tool calling, and vision passed

### Single RTX PRO 6000 Blackwell (96 GiB) · `nvfp4-vllm-nvidia-blackwell`

Engine `vLLM 0.34.0` (`cuda13.0-vllm0.34.0-r1`, FP8 KV cache):

- Single-stream decode: **71.1–71.7 tok/s**
- Concurrent aggregate throughput: C=16 **1,013.7–1,029.7 tok/s**
- Prefill: 4K–64K **4,387–5,782 tok/s**, 100% NIAH pass across 4K/16K/32K/64K
- Functional checks: tool calling passed, vision input passed

### Single GeForce RTX 4090 (24 GiB, SM 8.9) · `nvfp4-vllm-nvidia-ada-dflash2` & `nvfp4-vllm-nvidia-ada`

Recorded on 2026-12-27 with `gpuworks/gpuworks-runner:cuda13.0-vllm0.34.0-r1` and the bundled `muse-glimmer-1.5-nvidia-nvfp4-vllm.tar.gz` patch (`MarlinNvFp4LinearKernel` + `MarlinMxfp8LinearKernel`, FP8 KV cache, `--max-model-len 131072`, `--limit-mm-per-prompt '{"image":4,"video":0}'`, streaming SSE at `temperature=0`):

| Profile | VRAM / KV pool | Single-stream (chat / code / math, 512 tok) | Concurrent aggregate output (256 tok) | Long-context NIAH prefill & decode |
|---|---|---|---|---|
| `nvfp4-vllm-nvidia-ada-dflash2` (`0.90` util, DFlash-2 `num_spec=15`) | 22.8 / 24.5 GiB (151,451 KV tok, 1.16× @ 128K) | **92.2 / 91.1 / 206.7 tok/s** (TTFT 158–174 ms); `reasoning_effort=low` code refactor (1024 tok) **199.0 tok/s** (TPOT 5.03 ms) | C=1 **137.8** (~151.9/user) → C=4 **339.1** (~104.2/user) → C=8 **410.1** (~66.5/user) → C=16 **505.1 tok/s** (TTFT p50 1.69 s) | 4K–64K (73.6K tok) prefill **2,475–2,769 tok/s**, decode **175–229 tok/s**; 118.6K NIAH prefill **2,640 tok/s**, decode **141.7 tok/s**, 100% recall |
| `nvfp4-vllm-nvidia-ada` (`0.92` util, no draft) | 22.3 / 24.5 GiB (542,780 KV tok, 4.14× @ 128K) | **53.5 / 53.7 / 53.5 tok/s** (TPOT 18.6 ms, TTFT 237–291 ms) | C=1 **51.2** → C=4 **191.8** → C=8 **383.8** → C=16 **754.9** (~50.3/user, TTFT p50 326 ms) → C=32 **1,329.9 tok/s** (~46.7/user, total 2,410.4 tok/s, TTFT p50 667 ms) | 4K–64K (73.6K tok) prefill **2,808–2,866 tok/s**, decode **53.5–54.2 tok/s**, 100% recall |
| `nvfp4-vllm-nvidia-ada-1m` (2 × RTX 4090 24 GiB, TP=2, `0.90` util) | 22.3 / 24.5 GiB per GPU (3,703,375 KV tok, **3.53× @ 1M**) | **80.9 / 81.0 / 80.9 tok/s** (TPOT 12.35 ms, TTFT 257–282 ms) | C=1 **75.4** → C=4 **241.2** → C=8 **413.0** → C=16 **612.9** (TTFT p50 539 ms) → C=32 **965.4 tok/s** (total 1,749.8 tok/s, TTFT p50 894 ms) | 16K–294K prefill **1,879–2,046 tok/s**, decode **81–88 tok/s**; **943,702-token (~1M)** NIAH prefill **1,516 tok/s**, decode **77.9 tok/s**, 100% recall |

- **DFlash-2 engine acceptance counter**: across the sweep, 2,141 draft steps proposed 32,115 draft tokens and accepted 7,728 tokens, averaging **4.61 output tokens/step** (24.1% draft-token acceptance).
- **Prefix cache hit**: on `nvfp4-vllm-nvidia-ada-dflash2`, an 8,302-token shared prefix dropped TTFT from 2,417 ms to **320 ms** (**7.5×** speedup).
- **Functional checks**: both profiles passed structured `tool_calls`, separated `reasoning` / `to=commentary` output, and 1.5 multimodal image recognition (`Red square`, TTFT 390–404 ms).

## Benchmark results (Apple Mac Studio M4 Max 128 GB) · `q4k-splash-apple-dflash2`

Measured on 2026-12-21 on a Mac Studio (M4 Max, 16-core CPU / 40-core GPU, 128 GB unified memory, macOS 26.5) with the environment package `gpuworks/gpuworks-runner:metal26.4-splash1.9.1-r1`, streaming through the GPUWorks gateway (default sampling with reasoning, 1,024 output tokens per single-stream request, 512 per concurrent request). The baseline is llama.cpp b13584 (Metal, `-fa on -ctk q8_0 -ctv q8_0 -np 4`) on the same Mac with the same weights.

| Metric | Splash 1.9.1 + DFlash-2 (this profile) | llama.cpp b13584, no speculation | llama.cpp b13584 + DFlash-2 |
|---|---|---|---|
| Single-stream decode (code / math / JSON / Chinese chat) | **77–84 / 89 / 100–102 / 55–59 tok/s** | 28.6 tok/s | 24–40 tok/s |
| Single-stream TTFT | 0.13–0.37 s | 0.21–0.51 s | 0.22–0.53 s |
| Aggregate throughput at 4 / 8 / 16 concurrent | **117 / 132 / 141 tok/s** | 56 / 60 / 60 tok/s | 32 / 36 / 34 tok/s |
| TTFT P50 at 16 concurrent | **1.7 s** | 51.5 s | 82.7 s |
| Prefill at 7K / 27K / 107K tokens | **519 / 493 / 378 tok/s** | 242 tok/s (7K) | 243 tok/s (7K) |

- Single-stream decode is **2–3.6×** non-speculative llama.cpp. Reading the 15.7 GB of Q4_K weights caps plain decode on an M4 Max at about 30–35 tok/s, which llama.cpp already reaches; the gain comes from Splash's DFlash-2, which accepts about 3 tokens per decode cycle.
- Prefill is about **2×** llama.cpp: Splash calibrates the Neural Engine at start and hands it part of the FFN for long prompts.
- `--max-concurrent-requests 16`: with Splash's default 4 lanes, 16 concurrent requests queue (TTFT P50 23.5 s); with 16 lanes TTFT P50 drops to 1.7 s and aggregate throughput rises from 118 to 141 tok/s, with no change to a single stream.
- `--kv-format q4_gs32_zpf16` stores the 4-bit KV the model was trained with; decode measured the same as INT8 KV, a 107K-token prompt completed within the 32 GiB budget, and Splash reports the full 1M context.
- Splash 1.9.0 (same as 1.9.1) and MLX 4-bit weights (`mlx-community/Muse-Glimmer-1.5-30B-MLX-4bit`, same as GGUF Q4_K) were also measured on this Mac; the profile uses Meta's GGUF, which ships the vision projector.
- From Deploy to ready took about 2 minutes (pulling the 121 MB package, warm-up and Neural Engine calibration, weights already on the node). Tool calls, image input (`image_url`) and turning thinking off with `reasoning_effort` all passed.

## Benchmark results (T-Head PPU-ZW810E 96 GiB HBM3)

Recorded on 2026-12-20 with `swr.cn-southwest-2.myhuaweicloud.com/gpuworks/gpuworks-runner:hggc13.0-vllm0.34.0-r1` and the bundled `muse-glimmer-1.5-vllm.tar.gz` patch, using streaming requests at `temperature=0` (`--generation-config auto`, `--enable-prefix-caching`, `--limit-mm-per-prompt '{"image":4,"video":0}'`).

### Latency and throughput

| Configuration | Context / KV pool capacity | C=1 coding (512 tok avg) | C=1 code refactor (`reasoning_effort=low`, 1024 tok) | C=4 aggregate (256 tok) | Prefix cache hit (7,239 tok) |
|---|---|---|---|---|---|
| 1 × PPU-ZW810E · `bf16-vllm-ppu-810e` (baseline) | 1M / 1,517,216 tok (1.45× @ 1M) | 35.5 tok/s (TPOT 28.22 ms, TTFT 171.6 ms) | 35.8 tok/s (TPOT 27.92 ms) | 124.3 tok/s (32.4 tok/s/req) | — |
| 1 × PPU-ZW810E · `bf16-vllm-ppu-810e-dflash2` | 256K / 1,097,815 tok (4.19× @ 256K) | **90.8 tok/s** (2.56×, TPOT 11.09 ms, TTFT 200.8 ms) | **123.1–188.9 tok/s** (3.4×–5.3×, TPOT 5.29–8.12 ms) | **324.3 tok/s** (2.61×, 98.3 tok/s/req) | TTFT 3,082.7 ms → **149.4 ms** (20.6×) |
| 2 × PPU-ZW810E (TP=2) · `bf16-vllm-ppu-810e` (baseline) | 1M / 7,247,154 tok (6.91× @ 1M) | 59.5 tok/s (TPOT 16.81 ms, TTFT 109.1 ms) | 59.2 tok/s (TPOT 16.90 ms) | 200.6 tok/s (52.2 tok/s/req) | — |
| 2 × PPU-ZW810E (TP=2) · `bf16-vllm-ppu-810e-dflash2` | 256K default; verified up to 1M / 6,806,462 tok (6.49× @ 1M) | **147.4 tok/s** (2.48×, peak 164.3 tok/s, TPOT 6.84 ms, TTFT 120.3 ms) | **195.3–306.5 tok/s** (3.3×–5.2×, TPOT 3.26–5.12 ms) | **482.0 tok/s** (2.40×, 151.0 tok/s/req) | TTFT 1,720.1 ms → **104.0 ms** (16.5×) |

> Notes: The C=1 coding 3-run averages use default reasoning effort (mean DFlash-2 acceptance length 3.2–7.2 tokens/step). The code refactor range reflects two 1024-token Python refactoring prompts at `reasoning_effort=low`. Disabling video encoder warmup (`video:0`) frees 5.21 GiB of KV memory on 1 card (14.96 → 20.17 GiB) and 7.03 GiB on 2 cards (45.11 → 52.14 GiB).

### Functional checks

- **Tool calling & `to=commentary` surfacing**: both streaming and non-streaming requests return structured `tool_calls`, separated `reasoning`, user-facing commentary in `content`, and populated `completion_tokens_details.reasoning_tokens`.
- **1.5 multimodal vision**: with `use_ij_pos_encoding` backported, both 1-card and 2-card deployments accurately identify image content.
- **Long-context retrieval**: 32K (33,192-token) needle-in-a-haystack retrieval passes on both 1-card and 2-card deployments.

## Benchmark results (Radeon PRO W7900D 48 GB)

Recorded on 2026-12-21 through GPUWorks on one Radeon PRO W7900D 48 GB (RDNA3, `gfx1100`) with `rocm10.0-vllm0.33.0-r2` (ROCm 10, vLLM 0.33.0), spec `int4-vllm-amd-gfx1100-w7900`: `stelterlab/Muse-Glimmer-1.5-30B-W4A16-AWQ` (20.8 GiB), `--max-model-len 32768`, dense layers on the RDNA3 W4A16 kernel. Playground, single request: TTFT 0.82 s, TPOT 40 ms (25.1 tok/s). Platform benchmark sweep with random fixed-length text (input 2048 / output 512 tokens, 3 rounds per concurrency, load generated from the target node):

| Concurrency | Output (tok/s) | Total (tok/s) | TTFT P50 / P99 | TPOT P50 / P99 |
| ---: | ---: | ---: | ---: | ---: |
| 1 | 21.2 | 115.0 | 2.75 / 2.82 s | 41.9 / 42.0 ms |
| 4 | 50.2 | 272.5 | 10.53 / 10.57 s | 59.2 / 63.8 ms |
| 8 | 55.1 | 298.8 | 15.23 / 21.08 s | 114.1 / 128.4 ms |
| 16 | 86.1 | 466.7 | 17.45 / 41.77 s | 151.0 / 167.2 ms |

## Benchmark results (Radeon AI PRO R9700 32 GB)

Recorded on 2026-12-22 through GPUWorks on one Radeon AI PRO R9700 32 GB (RDNA4, `gfx1201`, 29.9 GiB usable with ECC on) with `rocm10.0-vllm0.33.0-r2`, spec `int4-vllm-amd-gfx1201-r9700`, same weights as the W7900 spec. The weights take 21.3 GiB and leave a 3.2 GiB KV cache (about 167K tokens). 32 GB has no room for the video reservation (vLLM reserves encoder memory for one full-size video), so the spec turns video off; image input is unaffected. Single chat request: TTFT 0.25 s, about 31 tok/s. Same benchmark load as the previous section:

| Concurrency | Output (tok/s) | Total (tok/s) | TTFT P50 / P99 | TPOT P50 / P99 |
| ---: | ---: | ---: | ---: | ---: |
| 1 | 24.8 | 134.7 | 1.61 / 1.61 s | 37.3 / 37.3 ms |
| 4 | 66.8 | 362.7 | 6.09 / 6.29 s | 47.9 / 50.5 ms |
| 8 | 86.1 | 468.4 | 8.63 / 12.27 s | 75.1 / 83.2 ms |
| 16 | 135.5 | 736.4 | 9.67 / 23.48 s | 98.7 / 107.4 ms |

## Known limitations

- **No NVFP4 profile on PPU-ZW810E**: `vllm-sail` in `hggc13.0-vllm0.34.0-r1` does not implement `_C::marlin_gemm` on PPU (SM 8.0), which `W4A16_NVFP4` relies on. Because PPU-ZW810E provides 96 GiB HBM3 per card, lossless BF16 + DFlash-2 already fits on a single card with 1.10M KV cache tokens.
- **TP degrees restricted to 1 or 2**: the model has 2 KV heads (`num_key_value_heads: 2`), so TP=1 and TP=2 avoid KV head replication overhead.
- **Video disabled by default**: `--limit-mm-per-prompt '{"image":4,"video":0}'` skips the 76,800-token video encoder warmup budget to maximize KV cache capacity; remove or override it if video input is needed.
- **DFlash-2 concurrency cap**: `--max-num-seqs 64` on the PPU profile avoids a vLLM 0.34 DFlash-2 warmup bug at higher default sequence caps.
- **Mac hardware and OS requirements**: Splash supports Apple M3 or newer on macOS 26.4 or later; the profile only matches M3 and newer chips, and Splash refuses to start on a node below macOS 26.4, so update macOS first. Splash also refuses to start while macOS reports critical memory pressure: when other large models run on the same Mac, keep at least 32 GiB free.
- **Macs with M1/M2 or macOS below 26.4**: use `q4k-llamacpp-apple`. Measured on 2026-12-27 on the same M4 Max with 4 × 64K context through a GPUWorks deployment and its gateway: 28.5 tok/s single stream, 58 tok/s in total at 4 concurrent requests, 242 tok/s cold prefill on 6.9K tokens, 97/100 on the first 100 GSM8K questions, about 19 GiB resident (about 18 GiB with 4 × 32K); image input and tool calls passed. Decode speed follows memory bandwidth, which is lower on an M1 Max (400 GB/s) than on an M4 Max (546 GB/s): scaled by bandwidth, expect about 21 tok/s, and about half of that on an M1 Pro. The profile has no drafter: with DFlash-2, llama.cpp's Metal backend gains little on one stream and loses over 40% of its throughput at 4 or more concurrent requests.
- **Ascend 910B profile selection**: `bf16-vllm-ascend-910b-dflash2` targets single-stream and low-to-moderate concurrency latency (minimum 4 × 32 GiB or 2 × 64 GiB HBM); for higher concurrency (C ≥ 8) where aggregate throughput and low TTFT are prioritized, use the non-speculative `bf16-vllm-ascend-910b` profile.
- **RTX 4090 / Ada profile selection**: on a single 24 GiB card, use `nvfp4-vllm-nvidia-ada-dflash2` for interactive coding and low-to-moderate concurrency (C ≤ 4, 91–207 tok/s single stream, 128K context), and `nvfp4-vllm-nvidia-ada` for higher concurrency (C ≥ 8) or maximum 128K KV capacity (542K tokens, 4.14× @ 128K). For the full native **1M context**, use `nvfp4-vllm-nvidia-ada-1m` on 2 × 24 GiB (TP=2) or 1 × 48 GiB (TP=1) Ada GPUs (3.70M KV tokens on 2 × 24 GiB RTX 4090, verified at 943.7K tokens). On P2P-less consumer dual RTX 4090 cards under TP=2, omitting the draft model avoids cross-GPU AllReduce overhead on draft steps and outperforms DFlash-2 on standard chat/coding (81 vs 70–78 tok/s) and concurrency (C=16 613 vs 316 tok/s). All three profiles run NVFP4 weights through Marlin W4A16 on SM 8.9 and bundle a five-file pre-start patch fixing 4-bit NVFP4 embeddings and avoiding ~5 GiB of redundant BF16 draft head allocation at startup.
