# DeepSeek-V4.1-Flash-1214

DeepSeek's 2026-12-12 update of V4.1-Flash. The weights have exactly the same structure as [DeepSeek-V4.1-Flash-1017](../deepseek-v4.1-flash-1017/README.en.md) (identical `config.json`): 748B parameters (552B backbone + 196B Engram), 1M context, text and image input, MIT license. Compared with 1017, 1214 mainly improves agentic coding and long-horizon tasks and uses parallel tool calls to cut tool round trips. DeepSeek recommends `temperature=1.0` and `top_p=1.0`.

The weights are the original mixed FP8/FP4 checkpoint, 48 shards, 510.3 GB. The Hugging Face (`8108c1f`) and ModelScope (`71adb74`) copies have the same sizes; the template lists both.

## Recipes

| Recipe | Hardware | Notes |
| --- | --- | --- |
| `fp4-vllm-nvidia-b300-tp2` | B300 × 2 | vLLM 0.34 (`cuda13.0-vllm0.34.0-r1`): TP2, Engram tables in host memory (`--engram-config {"cpu_offload":true}`), FP8 KV, 1M context, up to 256 concurrent sequences; about 141 GiB of weights per GPU, and the placement script declares 166 GiB per GPU |
| `fp4-sglang-nvidia-b200-tp4` | B200 / B300 / GB300 × 4 | SGLang `dev-dsv41` (image `gpuworks/gpuworks-runner:cuda13.0-sglang0.5.19.dsv41.1214.20260911-r1`): the upstream Blackwell low-latency command, EP4, DSpark speculative decoding (block 5), 1M context |
| `fp4-vllm-nvidia-h200-tp4-engram-host` | H200 / H20 (141 GB) × 4 | vLLM 0.34: TP4, Engram tables in host memory, 1M context; about 79 GiB of weights per GPU. An 8-GPU machine can run two replicas |
| `fp4-vllm-nvidia-h200-dp8-ep` | H100 / H800 / H200 / H20 × 8 | vLLM 0.34, **throughput**: DP8 + EP8 (data-parallel attention with a KV cache per GPU, experts sharded by expert parallelism); the two Engram tables (188.8 GiB) are kept once in `/dev/shm` and shared by the eight replicas (`shm_bytes` 224 GiB); about 46 GiB of weights per GPU, up to 128 concurrent sequences per GPU. On H200 the eight GPUs hold about 260 million tokens of KV |
| `fp4-vllm-nvidia-h200-tp8-dspark` | H200 / H20 (141 GB) × 8 | vLLM 0.34, **low latency**: TP8, Engram tables on the GPUs, DSpark speculative decoding (`--speculative-config {"method":"dspark"}`), about 72 GiB of weights per GPU; fastest single stream, use the DP8 recipe above 64 concurrent requests |
| `fp4-sglang-nvidia-rtx-pro-6000-tp4-engram-host` | RTX PRO 6000 Blackwell (96 GB) × 4 | SGLang 1.0 nightly (`nightly-dev-20261214-42783e2d`, image `gpuworks/gpuworks-runner:cuda13.4-sglang1.0.0.dsv41.1214.20261214-r1`): EP4, Engram tables in host memory (`--engram-config {"placement":"cpu"}`), 128K context, up to 64 concurrent requests |
| `vq-ds4-nvidia-gb10-single` | DGX Spark (GB10, 128 GB unified memory) × 1 | ds4-dfm-rs (`b9a630f0`, image `gpuworks/ds4-dfm-rs-dsv41:b9a630f0-r1`) with Baekpica's 1214 VQ GGUF: VQ-coded routed experts, Q4_K elsewhere, native MTP head, 113.6 GB resident; Engram tables read from NVMe; vision tower included for image input. Serves one sequence at a time. About 317.6 GB of weights from Hugging Face or ModelScope (`gpuworks/DeepSeek-V4.1-Flash-1214-VQ-GGUF`) |
| `vq-ds4-nvidia-gb10-single-relaxed` | DGX Spark (GB10) × 1 | Same, image `b9a630f0-r2` with `DS41_RELAX_P=0.05`: at temperature 0 a draft token the target gives probability ≥ 5% is accepted too. About 25% faster on code, HumanEval 1–2 points lower (lossy); requests with temperature > 0 are not affected |
| `maya-xs-nvidia-rtx4090-48g` | RTX 4090 48G × 1 | Project Maya 1.2.19 (`cuda13.0-maya1.2.19-r4`) on the Maya-XS IQ1_S GGUF (about 1.6-bit experts, 283 GB with the DSpark drafter and vision tower): the experts that do not fit in VRAM are pinned in host RAM and the Engram tables are read from disk; DSpark, 4 conversations of 256K context each, image input; see below |
| `maya-xs-nvidia-rtx3090-x2` | RTX 3090 24G × 2 | Same engine and weights, layers split over both cards |
| `maya-xs-nvidia-rtx5090-32g` | RTX 5090 32G × 1 | Same engine and weights; VRAM holds only about 19% of the experts, so decode is much slower than on the 96G card; see below |
| `maya-xs-nvidia-rtx5090-96g` | RTX 5090 96G (modded) × 1 | Same engine and weights; about 79% of the experts fit in VRAM, single-stream decode about 150 tok/s; see below |
| `w4a8-sglang-ppu-810e-tp8-dspark` | T-Head PPU-ZW810E (96 GB) × 8 | SGLang 0.5.23 (`hggc13.0-sglang0.5.23-r1`): loads the official FP8/FP4 weights directly, uses the bundled SM 8.0 asset to dequantize `[32,32]` MXFP8 dense layers to BF16, convert routed experts at load time via MSE-optimal per-channel clipping to INT4 W4A8 (PPU DeepGEMM INT8×INT4), and optimize small-batch `wo_a` projections, Engram in host memory, DSpark (block 5) + graph-overlap & sparse-indexer tuning (`--chunked-prefill-size 8192`), 256K context, ~16.23M KV tokens |
| `fp4-sglang-ppu-810e-tp8-1m` | T-Head PPU-ZW810E (96 GB) × 8 | Same image and official weights, keeps native MXFP4 W4A16 routed experts without speculative decoding, full 1M context, ~15.35M KV tokens |

The recipes that keep Engram in host memory need at least ~200–256 GiB of free host memory (≥ 384 GiB recommended for 8× Hygon BW1000; PPU recipes also request 256 GiB `/dev/shm` and `memlock_unlimited`). The vLLM recipes use a CUDA 13 image and need host driver 580 or newer.

## Measurements (2026-12-14, platform benchmarks)

Container nodes (RunPod / Vast, no docker, udocker runtime), server and agent on the same node, benchmark load sent from the node straight to the instance, with the model's own tokenizer. Long inputs are single-stream with natural-length output; the conversation workload is the built-in OASST multi-turn set; the random workload is 4K random input with natural-length output. Each point ran the minimum request count the platform allows, so every number is a single observation. All requests succeeded (on RTX PRO 6000, requests above 128K exceed the recipe's context, see below).

**Long-input time to first token (single stream)**

| Recipe | 33.5K | 134K | 209.5K | TPOT |
| --- | ---: | ---: | ---: | ---: |
| B300 × 2 · vLLM 0.34 | 0.46 s | 1.87 s | **3.04 s** | 4.6 ms |
| B300 × 4 · SGLang + DSpark | 1.13 s | 4.62 s | 7.28 s | 3.1 ms |
| H200 × 4 · vLLM 0.34 | 0.93 s | 3.42 s | 5.57 s | 7.2 ms |
| RTX PRO 6000 × 4 · SGLang | 2.5 s | exceeds the 128K context | exceeds the 128K context | 10.4 ms |

**Multi-turn conversation (OASST) output throughput**

| Recipe | 1 stream | 16 streams | 64 streams | 64-stream TPOT P50 |
| --- | ---: | ---: | ---: | ---: |
| B300 × 2 · vLLM 0.34 | 210 tok/s | 1,571 tok/s | **3,360 tok/s** | 17.0 ms |
| B300 × 4 · SGLang + DSpark | **294 tok/s** | 1,570 tok/s | 2,889 tok/s | 19.8 ms |
| H200 × 4 · vLLM 0.34 | 137 tok/s | 1,174 tok/s | 2,756 tok/s | 20.7 ms |
| RTX PRO 6000 × 4 · SGLang (two PIX pairs) | 90 tok/s | 494 tok/s | 1,025 tok/s | 56.6 ms |

**4K random input, 64 streams**: total throughput 35,257 tok/s on B300 × 2 vLLM, 27,456 tok/s on B300 × 4 SGLang, 23,333 tok/s on H200 × 4 vLLM.

- KV capacity: 51.2M tokens on B300 × 2 vLLM (48.9 concurrent 1M requests); 47.7M on B300 × 4 SGLang; 13.6M on H200 × 4 vLLM.
- Start to ready: about 13 minutes for B300 × 4 SGLang, 17 minutes for B300 × 2 vLLM, 30 minutes for H200 × 4 vLLM (compilation is slower under udocker), 13 minutes for RTX PRO 6000. The vLLM recipes set `VLLM_ENGINE_READY_TIMEOUT_S` to 3600.
- Choosing: on Blackwell, two-GPU vLLM has the better prefill and high-concurrency throughput, and four-GPU SGLang with DSpark is fastest for a single stream. On Hopper, use vLLM.
- RTX PRO 6000 concurrent throughput depends on the GPU interconnect topology: the table comes from a machine whose four GPUs sit in pairs behind the same PCIe switch (`nvidia-smi topo -m` shows PIX). On machines where each GPU connects to the CPU directly (NODE) or across sockets (SYS), 16 streams reached only about 190–220 tok/s. Check the topology when choosing a machine.

## Measurements: 8 × H200 (2026-12-17)

Vast 8 × H200 SXM (all-to-all NVSwitch, 2 × Xeon Platinum 8568Y+, 2 TB memory). The same vLLM command the platform generates ran directly on the machine, and load came from `gpuworks-agent bench` (the platform's benchmark implementation): random input with `ignore_eos` fixed-length output, three times the concurrency in requests per point (twice for 1K/8K). The baseline is `fp4-vllm-nvidia-h200-tp4-engram-host` (4 GPUs) above, on the same machine and workload.

**1K input / 1K output: output throughput (tok/s) and per-user speed (tok/s/user)**

| Recipe | GPUs | 1 | 16 | 64 | 256 | 512 |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| TP4 · Engram in host memory (baseline) | 4 | 134 (136/user) | 1,390 | 3,312 | 6,430 (TPOT 38.7 ms) | — |
| `fp4-vllm-nvidia-h200-tp8-dspark` | 8 | **318 (309/user, TPOT 3.2 ms)** | **1,628** | 3,039 | 3,258 | — |
| `fp4-vllm-nvidia-h200-dp8-ep` | 8 | — | 1,233 | **3,939** | **9,926** | **15,891 (TPOT 29.6 ms)** |

**Other lengths on the DP8 recipe**

| Workload | 16 | 64 | 256 |
| --- | ---: | ---: | ---: |
| 8K input / 1K output: output / total throughput | 1,110 / 10,224 | 3,256 / 29,999 | 6,615 / **60,940** |
| 1K input / 8K output: output throughput | 1,301 | 4,298 | **10,895** (TPOT 23.3 ms) |

- Long-input time to first token on the TP8 DSpark recipe (single stream): 32K 0.77 s, 128K 3.03 s, 200K 4.85 s; DSpark accepts 1.65 extra draft tokens per step on average.
- Keeping the Engram tables on the GPUs in the DP8 recipe (`{"cpu_offload":false,"embedding_across_dp":true}`) is less than 1% faster than one shared copy in host memory (16,030 against 15,891 at 512), so the recipe uses host memory: it frees about 24 GiB per GPU, and H100 / H800 (80 GB) fit by memory as well (measured on H200 only).
- 8-GPU TP without speculation scales badly with batch size (714 tok/s at 16): the single KV head is stored on every GPU and every layer all-reduces. Use DP8 for high concurrency and TP8 + DSpark for single users.
- DSpark is faster up to 64 concurrent requests; from 256 the draft verification costs compute (DP8 + DSpark reaches only 11,155 at 512).
- The MoE kernel stays at the default (humming): `--moe-backend marlin` is about 25% slower, the triton kernel does not support this model's activation, and `--all2all-backend deepep_low_latency` overflows its buffer at startup.
- The 8-GPU recipes need Docker nodes: on docker-less udocker nodes a single PRoot tracer handles the system calls of all eight ranks and startup takes well over an hour; `embedding_across_dp` also passes file descriptors between processes, which does not work under PRoot.

## Features

- Thinking: SGLang does not think by default; send `chat_template_kwargs: {"thinking": true}` to turn it on, and the reasoning comes back in `reasoning_content`. vLLM thinks by default; `{"thinking": false}` turns it off, and the reasoning comes back in the `reasoning` field.
- Tool calls: both engines use the DeepSeek-V4.1 tool parser. "What's the weather in Beijing and Shanghai right now?" returns two parallel calls in one response, and the model summarizes both results after they are filled in.

## T-Head PPU-ZW810E measurements (2026-12-14)

Measured on 8 × PPU-ZW810E (96 GiB HBM3 each, single CPU socket ICN fabric, driver 1.6.1, official public `hggc13.0-sglang0.5.23-r1` runner) directly on the official `DeepSeek-V4.1-Flash-1214` checkpoint:

**Decode, concurrency, and hot-cache workloads**

| Workload | `fp4-sglang-ppu-810e-tp8-1m` (Native FP4, 1M) | `w4a8-sglang-ppu-810e-tp8-dspark` (Load-time W4A8 + DSpark) |
| --- | ---: | ---: |
| Cold single-stream coding (1024 out) | 61.3 tok/s (TPOT 16.3 ms) | **182.4–199.8 tok/s (peak 219.6, TPOT 5.01 ms)** |
| Single-stream coding (thinking on) | 61.3 tok/s (TPOT 16.3 ms) | **173.8 tok/s (TPOT 5.75 ms)** |
| Hot agent code edit (B=1 / B=8 / B=32) | — | **171.7 / 754.6 (TTFT 436 ms) / 1,542.8 tok/s (E2E 1,243.9 tok/s)** |
| Real-text C=16 / C=32 (512 out) | 381.4 / 600.3 tok/s | **801.9 / 1,092.5 tok/s** (TTFT 0.59 / 1.02 s) |
| Real-text C=64 (512 out) | — | **1,380–1,391 tok/s** (TTFT 1.42 s, TPOT 36.8 ms) |
| Built-in OASST1 multi-turn (C=1 / 16 / 32 / 64, natural EOS) | — | **103.6 / 419.6 / 615.3 / 822.9 tok/s** (peak 1,019.8, C=64 TPOT P50 61.9 ms, 427/427 OK) |
| Random 2048/512 · C=64 | 768.8 tok/s (3,196 total tok/s) | 731.0 tok/s (3,039 total tok/s) |
| Accuracy & feature verification | Thinking, 3-city parallel tools, `carrots.jpeg` pass | **GSM8K-20 20/20 (100%)**, **NIAH 12/12 (1K–256K)**, non-greedy `temp=1.0` 16/16, thinking, parallel tools, vision pass |

**Prefill and long-context workloads (`w4a8-sglang-ppu-810e-tp8-dspark`, 16.23M KV tokens, 0 OOM)**

| Long-context / Prefill workload | Measured |
| --- | ---: |
| 1K–256K cold prefill + NIAH (12/12 100% pass) | 8K **1.09 s (7,672 tok/s)**; 32K **3.80 s (8,827 tok/s)**; 64K **7.57 s (8,870 tok/s)** |
| 128K / 256K cold prefill & decode | 128K **16.04 s (8,413 tok/s, decode 160.1 tok/s)**; 256K **32.36 s (7,954 tok/s, cold decode 150.6 / hot decode 169.2 tok/s)** |
| Concurrent cold prefill (`8K×16` / `16K×8`) | **6,894 tok/s** / **8,377 tok/s** |
| 5×5 long-context × concurrency matrix (1K–128K × B=1–32, 25/25 pass) | 128K retention **95.4%–104.4%**; **128K B=32** stream agg **1,045.9 tok/s** (E2E **709.5 tok/s**, **99.9%** prefix cache hit) |
| `fp4-sglang-ppu-810e-tp8-1m` 29.6K / 98.7K TTFT | 7.72 s / **9.20 s (10,732 tok/s)** |

- Both PPU-ZW810E recipes set `--max-running-requests 64` to match `--cuda-graph-max-bs-decode 64`, avoiding eager-mode fallback under heavy concurrency.
- Both PPU-ZW810E recipes set `--dist-timeout` and `--watchdog-timeout` to `3600`, matching `start_timeout_sec`, so other ranks do not time out while rank 0 compiles DeepGEMM kernels during a cold start. Adjust both together with the startup limit.
- Place all 8 cards within a single CPU socket's ICN domain when deploying on 16-card hosts.

## Notes

- This template only lists recipes measured on the 1214 weights. The 1017 template's 8-GPU H200 SGLang, DeepInfer, Hyperflare, pico, and Ascend 910C/A3 recipes depend on 1017-specific converted weights or have not been verified on 1214, so they are not copied here; the DGX Spark recipes use weights re-converted from 1214, see below.
- On docker-less udocker nodes, eight ranks loading weights at once are slowed down by PRoot's system-call overhead (8-GPU TP did not finish loading within 30 minutes), so on those nodes H200 uses the 4-GPU recipe; on standard Docker nodes use the DP8 (throughput) or TP8 DSpark (low latency) recipe for eight GPUs.
- vLLM 0.31 (`cuda12.9-vllm0.31.0-r2`) lacks the B300 (SM103) `cooperative_topk` kernel and fails on B300 with `no kernel image is available`; use the 0.34 image.

## Hygon BW1000 (8 cards · W4A8 · Engram offload · DSPARK)

`w4a8-sglang-hygon-bw-dp8-dspark` targets single-node 8 × 64 GiB Hygon BW1000 (`gfx936`, full HSW interconnect, ≥ 384 GiB host RAM recommended) using the published W4A8 ModelScope weights `gpuworks/DeepSeek-V4.1-Flash-1214-Channel-INT4-w4a8` (492.60 GB / 458.77 GiB, with 189.13 GiB Engram tables offloaded to host RAM and 48.34 GiB backbone + 1.68 GiB DSPARK draft weights resident per card). Runner image `gpuworks/gpuworks-runner:dtk26.04-sglang0.5.23-r5` bundles zero-extra-VRAM Triton kernels (1-warp VL sqrtsoftplus MoE gate, non-power-of-2 `D=2304` fused SwiGLU-clamp + INT8 quant across all 43 shared-expert and draft MLP layers, unlimited-M 358–370 INT8 TOPS `wo_a` and tuned `lm_head`/`markov_head`, BF16 extra-KV fold, fused inverse RoPE + INT8 quant, and sparse MQA prefill chunk guard) together with a 48-SM DeepEP configuration and `--mem-fraction-static 0.87 --max-total-tokens 327680 --chunked-prefill-size 16384` (2.62M total HBM KV tokens, ~1.84 GiB free VRAM headroom per card).

Measured on 2026-12-15 (8 × Hygon BW1000 64 GiB, driver `6.3.31-V1.5.3.beta`, 503 GiB host RAM):

| Workload | Metric | Result |
| --- | --- | ---: |
| Single-stream chat / code / math / math-long (256 out) | Decode speed | **78.8 / 122.3 / 114.9 / 142.6 tok/s** |
| Agent code-edit hot steady-state (B=1 / B=8 / B=32) | Stream / aggregate throughput (E2E) | **184.5 / 1,189.5 / 3,750.1 tok/s** (B=32 E2E **2,924.3**) |
| 16 / 32 / 64 concurrent (256 out) | Aggregate output / TTFT P50 | **1,339.3 / 2,321.5 / 3,489.3 tok/s** (707–751 ms) |
| 32 / 64 concurrent sustained (512 out) | Aggregate output / per-user P50 / TTFT P99 | **2,529.9 / 3,546.8 tok/s** / 87.1 & 59.3 tok/s / 618 ms |
| Cold single-stream prefill (8K / 16K / 32K / 64K / 190K) | Prefill throughput | **4,352 / 4,602 / 4,768 / 4,800 / 4,364 tok/s** |
| Cold concurrent prefill (8K×8 / 8K×16 / 16K×8) | Aggregate prefill throughput | **23,645 / 26,114 / 25,118 tok/s** (0 errors) |

- Verification: GSM8K first 100 problems (32 concurrent, thinking enabled, greedy) completed with 0 errors and **98/100 (98.0%)** verified math accuracy; cold NIAH passed **100% from 4K up to 190K tokens** with 30K hot prefix cache hit at **99.52%** (TTFT 5,931 ms → **331.2 ms**, **17.9×**); parallel tool calling (3/3), executable Python generation (3/3), and reasoning parser (3/3) all passed.
- Runtime recommendation: standard Docker/containerd gives the fastest 8-rank cold weight load for the 458.8 GiB shards and 189.1 GiB Engram tables; unprivileged `runveil` is compatible with slightly longer load times due to PRoot syscall overhead.

## Ascend 910B (8 cards · W4A8 · Engram offload · DSPARK · 1M context)

`w4a8-vllm-ascend-910b-dp8-dspark` targets single-node 8 × 64 GiB Ascend 910B (Atlas A2, full HCCS interconnect, ≥ 384 GiB host RAM recommended) using the published Ascend W4A8 ModelScope weights `gpuworks/DeepSeek-V4.1-Flash-1214-w4a8-Ascend` (492.49 GiB / 528.81 GB, quantized with `msmodelslim` QuaRot + FlexAWQ-SSZ + FlexSmoothQuant, with 189.42 GiB INT8 Engram tables offloaded once to shared host RAM across all 8 DP ranks and 51.23 GiB backbone + DSpark draft weights resident per NPU). It runs the built-in multi-arch runner image `swr.cn-southwest-2.myhuaweicloud.com/gpuworks/gpuworks-runner:cann9.3-910b-vllm0.34.0rc1-r1` (bit-exact publish of upstream `quay.io/ascend/vllm-ascend:v0.34.0rc1`, CANN `9.3.0`, vLLM `0.34.0`, publicly pullable from Huawei SWR and `quay.io`) together with the reproducible `assets/dsv41-ascend-910b.tar.gz` runtime hook (`build/inference-templates/deepseek-v41-ascend-910b`): unlocking the A2 fused Triton `ENGRAM_ROTATED_GATE` kernel, phase-aware hybrid MoE (`ALLTOALL` prefill + `ALLGATHER` decode with `multistream_overlap_shared_expert`), and automatic SysV SHM fallback when container `/dev/shm` is below 256 GiB. The 8 DP ranks expose 8.43M total HBM KV tokens (1.05M per rank, full 1M context per request) with `--kv-cache-memory-bytes 4850000000`, `HCCL_BUFFSIZE=512`, `lmhead_tensor_parallel_size: 8`, `--no-swa-bounded-replay`, and DSpark `K=5` ACL Graph (`FULL_DECODE_ONLY`).

Measured on 2026-12-15 (8 × Ascend 910B3 64 GiB, aarch64, CANN `9.3.0.P257`, vLLM `0.34.0`, vLLM-Ascend `v0.34.0rc1`):

| Workload | Metric | Result |
| --- | --- | ---: |
| 64 / 128 / 192 / 256 concurrent (512 out) | Aggregate output / per-user P50 | **4,034.5 / 6,090.2 / 7,392.3 / 8,507.9 tok/s** (77.8 / 58.6 / 46.4 / 38.8 tok/s/user) |
| 64 concurrent (256 out / 512 out) | Aggregate output / TTFT P99 | **3,666.4 / 4,034.5 tok/s** (934 ms / 1,159 ms) |
| Agent code-edit hot steady-state (B=1 / B=8 / B=32 / B=64) | Stream / aggregate throughput (E2E) | **141.3 / 1,196.9 / 3,190.0 / 5,555.0 tok/s** (B=64 E2E **3,858.2**) |
| Cold single-stream prefill (4K–285K) | Prefill throughput | **4,177–4,655 tok/s** (285K TTFT 68.3 s) |
| Cold concurrent prefill (4K×8 / 16K×8) | Aggregate prefill throughput | **13,250 / 12,527 tok/s** (0 errors) |
| Prefix cache hot hit (30K / 43K) | Hit rate / TTFT | **99.96% → 538 ms (12.4×)** / **99.89% → 582 ms (16.3×)** |

- Verification: GSM8K first 100 problems (32 concurrent, thinking enabled, greedy) completed with 0 errors and **98/100 (98.0%)** audited math accuracy; cold NIAH passed **100% across 9 lengths from 4K to 285K tokens**; parallel tool calling (3/3), reasoning separation, executable Python generation (3/3), and native multimodal vision understanding all passed.

## DGX Spark single-node measurements (2026-12-15)

One DGX Spark (GB10, 128 GB unified memory, local NVMe) deployed through GPUWorks, temperature 0, one stream:

| Item | `vq-ds4-nvidia-gb10-single` | `vq-ds4-nvidia-gb10-single-relaxed` |
| --- | ---: | ---: |
| Prefill (8K–64K context) | about 1,800 tok/s; first token after about 37 s at 64K input | same |
| Decode: prose / long code | about 32 / 45.3 tok/s | prose same / 56.5–57.9 tok/s |
| Platform benchmark: first token and per-token time, random 1K / 4K input | 1.28 s, 31.8 ms / 2.57 s, 29.7 ms | — |
| GSM8K, first 200 | 98.5% | 98.0–98.5% |
| HumanEval, 164 | 94.5% | 92.1–93.3% |
| Image input (211 / 794 image tokens) | first token 1.31 / 3.58 s | — |

- The first deployment joins the 40 GGUF parts into one file in the state directory and checks the published sha256; later starts reuse it.
- ds4-dfm-rs checks free memory before it starts. Hosts whose `vm.min_free_kbytes` is raised to 1 GiB and `vm.watermark_scale_factor` to 200 have about 9 GB less available, and the engine refuses to start (`quote_overflow`); the kernel defaults (67584 / 10) fix it.
- ds4-dfm-rs ignores `ignore_eos`, so random-token prompts end early and the platform benchmark's mean output throughput reads low; compare per-token time instead.

## Consumer GPUs (Project Maya)

RTX 4090 48G, 2 × RTX 3090 24G and RTX 5090 (32G stock card and 96G modded card) run the model with [Project Maya](https://github.com/mw00/project-maya) 1.2.19 and its Maya-XS IQ1_S GGUF (about 1.6-bit routed experts) plus the DSpark drafter and the vision tower, 283.3 GB in all. The weights do not fit in VRAM by design: the engine fills the card with experts, pins the rest in host RAM and reads the 161 GB of Engram tables from disk through the page cache.

- **Host memory**: at least 128 GB of RAM (the engine itself uses about 74–93 GB on the 4090 and the 3090 pair, about 29 GB on the 96G 5090); 256 GB or more recommended, so the page cache can also hold the Engram tables. Without that, cold prefill of new text can be several times slower. The template cannot enforce this, so check it before deploying. About 290 GB of NVMe for the weights; the first start builds the engine's index of the weights (about a minute) and loading takes 30–70 s with a warm page cache and a few minutes from a cold disk.
- **Weights**: ModelScope `gpuworks/DeepSeek-V4.1-Flash-1214-Maya-GGUF` (preselected) holds exactly the nine files the recipe reads. The Hugging Face repository `peasantsmith/DeepSeek-V4.1-Flash-1214-Maya-GGUF` also holds a partial Maya-S folder; the launcher serves the Maya-XS folder (`--quant Maya-XS`) and ignores it.
- **Defaults** (measured on the 4090 and the 3090 pair): DSpark on, 4 conversations (`--parallel 4`, which also keeps 4 conversations in the prefix cache), 256K tokens of context per conversation, vision on. Managed directory `/var/cache/maya` keeps the index and what the engine learns between restarts.
- **CPU cores**: when the container's CPU quota is below half the CPUs it can see, the launcher passes `--cpu-threads <quota>` and sets `MAYA_DS4_STREAM=0` (no expert streams from RAM over PCIe). Otherwise the engine sizes its threads from the visible CPUs and is throttled: on the 96G 5090 with a 24-CPU quota and 208 visible CPUs, single-stream decode was about 45 tok/s; with the threads set but streaming kept, 57–124 tok/s; with both, 93–172 tok/s. Explicit values win.
- **Thinking is on by default.** A request turns it off with `chat_template_kwargs.enable_thinking=false` (or `reasoning_effort: "none"`); `chat_template_kwargs.thinking` has no effect on this engine.
- **Usage**: a single-user or small-team interactive setup. Prompts are prefilled one after another, so every new prompt above a few hundred tokens costs several seconds before the first token, while prefix-cache hits answer in well under a second.

### Measured (December 2026, one stream, DSpark on, 4 conversations, 256K context)

| Hardware | Decode | Cold prefill (new text, no cache hit) |
| --- | ---: | --- |
| RTX 4090 48G × 1 | 60–67 tok/s | 470 / 2,165 / 2,936 tok/s at 2K / 32K / 124K |
| RTX 3090 24G × 2 | 62–67 tok/s | ~500 / 950 / 1,300 / 1,540 tok/s at 2K / 8K / 28K / 124K |
| RTX 5090 32G × 1 (1 conversation, 128K) | about 19–26 tok/s | 2K / 8K / 32K / 127K: 1,161 / 2,760 / 3,648 / 4,172 tok/s |
| RTX 5090 96G × 1 (CPU quota 24) | 142–151 tok/s | 2K / 32K / 125K / 241K: 1,510 / 3,907 / 4,646 / 4,506 tok/s |

Accuracy (thinking off, greedy): GSM8K first 200 97.5–98.5%, HumanEval 164 97.0–98.2% (4090, 3090 pair and 96G 5090). Compared item by item with the official API (unquantized), easy sets show no loss and hard sets lose 3.5–5 points: GPQA Diamond (thinking high, 198 items) 86.9% vs 91.9%, MMLU-Pro (980 items, thinking off) 81.1% vs 85.9%, mostly because the quantized model reasons longer (GPQA mean 7,280 vs 4,029 tokens); give hard questions a larger `max_tokens`. The prefix cache works with images: a picture is reused when the next request continues the same conversation or repeats it, so append-only multi-turn chats do not re-read the picture; changing the text after the picture in the same turn re-reads the picture and the text after it.
