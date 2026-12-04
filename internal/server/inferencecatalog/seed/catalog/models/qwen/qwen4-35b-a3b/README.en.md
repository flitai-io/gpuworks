# Qwen4-35B-A3B

The first open-weight model of the Qwen4 series, released by Qwen on 2026-12-03: a 35B-parameter MoE with about 3B active per token, plus a 20B-parameter n-gram embedding table (vLLM calls it Engram, SGLang calls it PLE) and a 2B MTP layer. The 40 layers repeat "3 Gated DeltaNet linear-attention layers + 1 Qwen Sparse Attention layer (with an indexer; each token attends to 2048 positions)"; 256 routed experts pick 8 per token, plus one shared expert. Native context is 1M tokens, image and video input are supported, and the model thinks before answering by default (`reasoning_effort` takes `xhigh` / `high` / `low` / `off`). Licensed Apache-2.0.

The images are the upstream launch images `vllm/vllm-openai:qwen4` and `lmsysorg/sglang:qwen4`: no released vLLM or SGLang supports the `qwen4_moe` architecture yet.

## Why it needs little GPU memory

The n-gram table is only looked up, never multiplied. vLLM keeps it in host RAM by default (`EngramConfig(cpu_offload=True)`), and SGLang does the same on small cards with `--ple-offload-embedding`. Only the backbone goes on the GPU:

| Weights | Repository size | On the GPU (measured) | Host RAM |
| --- | ---: | ---: | ---: |
| FP8 (`Qwen/Qwen4-35B-A3B-FP8`) | 56.0 GiB | 37.5 GiB (vLLM, one card); 18.15 GiB per card (TP2) | about 19 GiB |
| NVFP4 (`RadixArk/Qwen4-35B-A3B-NVFP4`: NVFP4 routed experts, FP8 n-gram table) | 43.7 GiB | 23.4 GB (SGLang) | about 19 GiB |
| BF16 (`Qwen/Qwen4-35B-A3B`) | 105.9 GiB | — | about 38 GiB |

Only 10 layers are full attention, with 2 KV heads each, and the KV cache is natively NVFP4 (quantization-aware training), so the rest of the memory holds very long contexts: about 5.7M tokens on a 96 GB card, enough for more than five 1M-token requests at once. Leave the matching host RAM free on the node.

## Recipes

| Recipe | Hardware | Notes |
| --- | --- | --- |
| `fp8-vllm-nvidia-tp1` | One card with at least 80 GB (H100/H200, B200/B300, RTX PRO 6000, …) | The vLLM recipe as published: FP8 weights, NVFP4 KV cache, FP8 indexer cache, MTP with 3 draft tokens, the `qwen4` reasoning and tool-call parsers, prefix caching; the native 1M context |
| `fp8-vllm-nvidia-24g-tp2` | Two 24 GB cards (RTX 4090, …) on one node | The same FP8 weights, tensor parallel 2, no MTP. Each card holds 18.15 GiB of weights; at the deployment default memory utilization of 0.9 only 0.13 GiB of KV cache is left and the engine exits, so the recipe raises utilization to 0.95, drops the vision encoder (text only), caps the context at 32K and allows 16 sequences: 207,842 KV tokens, 6.3 concurrent 32K requests |
| `nvfp4-sglang-nvidia-rtx5090` | One RTX 5090 32 GB (consumer / workstation Blackwell, sm120) | The SGLang cookbook's RTX 5090 setting: RadixArk's NVFP4 weights, the n-gram table offloaded to host RAM (`--ple-offload-embedding`), a 32K token pool and context, no MTP; the Mamba state cache caps it at 6 running requests. The first start compiles FlashInfer and TileLang kernels (about 19 minutes on a udocker node), so the start timeout is one hour |
| `fp8-vllm-h20-3e-tp1-1m-mtp` | One H20-3e (140.4 GiB) | 1M context, FP8 weights and KV, three-token MTP. See the long-input comparison below. |
| `bf16-sglang-ppu-810e` | T-Head PPU 810E 96 GB × 1 or 2 (one node) | The SGLang cookbook's PPU setting with its PPU image (SGLang 0.5.23+qwen4, PPU SDK 2.2.1): BF16 weights, the FA3 attention backend, 128K context, tensor parallel over the cards given; the n-gram table goes to pinned host memory by default; the image has no `qwen4` tool-call parser, so the recipe uses `auto`; the first start takes about 9 minutes, so the start timeout is one hour |
| `bf16-sglang-ppu-810e-mtp` | Same | The same with MTP (NEXTN, 3 steps, 4 draft tokens); one card then serves at most 9 requests and the first start takes about 12 minutes |

## Measured (RTX PRO 6000 Blackwell Server 96 GB, FP8, vLLM)

2026-12-03, rented on Vast, driver 615.71, runveil container runtime. With the image and weights already local, the container is ready in about 2.5 minutes (weights load in 28 s, CUDA graphs in 10 s). Load from the platform's benchmarks, sent from the node itself straight to the instance, random input 2048 / output 512 (`ignore_eos`); every request succeeded:

| Concurrency | Output throughput | Total throughput | Per-user output | TTFT P50 | TPOT P50 |
| ---: | ---: | ---: | ---: | ---: | ---: |
| 1 | 164 tok/s | 846 tok/s | 174 tok/s | 86 ms | 5.7 ms |
| 8 | 582 tok/s | 2,991 tok/s | 80 tok/s | 139 ms | 12.5 ms |
| 32 | 1,282 tok/s | 6,592 tok/s | 43 tok/s | 240 ms | 23.2 ms |
| 64 | 1,800 tok/s | 9,255 tok/s | 30 tok/s | 398 ms | 33.0 ms |

Each point ran once (concurrency × 4 requests): single observations. Per-user output follows the platform's benchmark definition, 1000 / TPOT P50, excluding time to first token.

Long inputs (256 output tokens, one stream): TTFT 1.07 s at 33.6K input and 4.47 s at 134K (prefill about 30K tok/s); TPOT stays at 5.7–6.0 ms.

## Measured (2 × RTX 4090 24 GB, FP8, vLLM TP2)

2026-12-03, rented on Vast, driver 610.57, 62 GB of host RAM (about 39 GiB in use while serving), runveil. First start takes about 6 minutes (56 s of weight loading; the rest is kernel compilation and CUDA graphs). Same random 2048 / 512 load; every request succeeded:

| Concurrency | Output throughput | Total throughput | Per-user output | TTFT P50 | TPOT P50 |
| ---: | ---: | ---: | ---: | ---: | ---: |
| 1 | 132 tok/s | 676 tok/s | 148 tok/s | 443 ms | 6.8 ms |
| 4 | 285 tok/s | 1,463 tok/s | 93 tok/s | 847 ms | 10.8 ms |
| 8 | 426 tok/s | 2,188 tok/s | 64 tok/s | 1,056 ms | 15.6 ms |
| 16 | 705 tok/s | 3,620 tok/s | 48 tok/s | 1,065 ms | 20.7 ms |

## Measured (RTX 5090 32 GB, NVFP4, SGLang)

2026-12-03, rented on Vast, driver 610.57, runveil (udocker). 23.4 GB of weights on the card, 30.4 GB of GPU memory in use while serving. Same random 2048 / 512 load; every request succeeded:

| Concurrency | Output throughput | Total throughput | Per-user output | TTFT P50 | TPOT P50 |
| ---: | ---: | ---: | ---: | ---: | ---: |
| 1 | 160 tok/s | 824 tok/s | 183 tok/s | 130 ms | 5.5 ms |
| 6 | 689 tok/s | 3,548 tok/s | 135 tok/s | 662 ms | 7.4 ms |

## Single H20-3e with a 1M-token window

`fp8-vllm-h20-3e-tp1-1m-mtp` serves the official FP8 checkpoint with vLLM and an FP8 KV cache. It uses TP1, a 1,048,576-token context, up to eight running requests, an 8,192-token batch budget, and 0.88 GPU memory utilization. The in-checkpoint MTP head drafts three tokens with index sharing. Across six long-input workloads, the geometric mean output throughput was **25.04 tokens/s** for vLLM, 24.53 for SGLang DFlash2, and 23.54 for SGLang MTP. DFlash2 had the highest output throughput at 100K input and concurrency 4 and 8.

Measured on December 4, 2026, using node-local streaming chat and one dedicated H20-3e per engine (140.4 GiB, driver 580.126.09). All engines received identical random prompts. Each point had one warm-up and two measured rounds. Server usage confirmed the input lengths and 220 output tokens for all 52 measured requests per engine. TTFT includes reasoning and starts when the client sends the request. TPOT is averaged per request. Output throughput includes prefill. SGLang reported zero cached tokens per request, and vLLM's instance-wide prefix-hit counter stayed at zero.

| Input tokens | Output tokens | Concurrency | Engine / draft | Mean TTFT (s) | Mean TPOT (ms/token) | Output throughput (tokens/s) |
|---:|---:|---:|---|---:|---:|---:|
| 100,000 | 220 | 1 | SGLang MTP | 6.219 | 3.949 | 31.05 |
| 100,000 | 220 | 1 | SGLang DFlash2 | 6.012 | 2.688 | 33.32 |
| 100,000 | 220 | 1 | vLLM MTP | 5.585 | 2.808 | 35.48 |
| 100,000 | 220 | 4 | SGLang MTP | 15.917 | 44.494 | 34.25 |
| 100,000 | 220 | 4 | SGLang DFlash2 | 15.381 | 42.553 | 35.36 |
| 100,000 | 220 | 4 | vLLM MTP | 16.974 | 41.620 | 33.55 |
| 100,000 | 220 | 8 | SGLang MTP | 28.385 | 101.316 | 34.75 |
| 100,000 | 220 | 8 | SGLang DFlash2 | 27.392 | 97.893 | 35.88 |
| 100,000 | 220 | 8 | vLLM MTP | 30.392 | 90.434 | 34.27 |
| 200,000 | 220 | 1 | SGLang MTP | 12.835 | 3.995 | 16.05 |
| 200,000 | 220 | 1 | SGLang DFlash2 | 12.368 | 3.149 | 16.85 |
| 200,000 | 220 | 1 | vLLM MTP | 11.546 | 2.739 | 18.11 |
| 200,000 | 220 | 4 | SGLang MTP | 32.421 | 89.921 | 16.88 |
| 200,000 | 220 | 4 | SGLang DFlash2 | 31.449 | 86.706 | 17.42 |
| 200,000 | 220 | 4 | vLLM MTP | 29.732 | 82.711 | 18.26 |
| 200,000 | 220 | 8 | SGLang MTP | 58.020 | 206.851 | 17.02 |
| 200,000 | 220 | 8 | SGLang DFlash2 | 55.946 | 200.366 | 17.56 |
| 200,000 | 220 | 8 | vLLM MTP | 53.752 | 121.088 | 18.30 |

All three engines completed **1,048,000 input + 16 output tokens** in a single request and passed a post-benchmark health check. TTFT for that request was **70.99 s** with vLLM MTP, **87.44 s** with SGLang DFlash2, and **91.77 s** with SGLang MTP. The earlier SGLang MTP baseline with a 262,144-token window and BF16 KV reached a geometric mean of 23.55 output tokens/s on the six workloads. vLLM improved on that baseline by 6.37%.

Weights came from ModelScope `Qwen/Qwen4-35B-A3B-FP8@f44e3a280472df559d027095c04e95f03bdd8657`. vLLM used `vllm/vllm-openai:qwen4` (`0.1.dev26393+gf247de72b`, linux/amd64 manifest `sha256:5db74326d369be645e368454e81e0fd46e5bc0b383996254838bd776ebcd88ae`). Both SGLang runs used `lmsysorg/sglang:qwen4` (`0.5.24.dev1+gcd1dc28`) with FP8 E4M3 main KV and QSA index. MTP used NEXTN with three steps, top-k one, and four draft tokens. DFlash2 used `RadixArk/Qwen4-35B-A3B-Dflash2`, block size eight, and a BF16 draft KV cache.

## Measured (T-Head PPU 810E 96 GB, BF16, SGLang)

2026-12-04, our own 16 × PPU-ZW810E node (driver 1.6.1), Docker runtime. One card: 66.7 GB of weights, a BF16 KV pool of 394,112 tokens, up to 22 requests; two cards: 34 GB per card, 2.43M KV tokens, up to 148 requests. Random 2048 / 512; every request succeeded:

| Setup | Concurrency | Output throughput | Per-user output | TTFT P50 | TPOT P50 |
| --- | ---: | ---: | ---: | ---: | ---: |
| 1 card | 1 | 109 tok/s | 120 tok/s | 234 ms | 8.3 ms |
| 1 card | 22 | 682 tok/s | 38 tok/s | 2,918 ms | 26.1 ms |
| 1 card · MTP | 1 | 131 tok/s | 149 tok/s | 257 ms | 6.7 ms |
| 2 cards | 1 | 130 tok/s | 138 tok/s | 159 ms | 7.2 ms |
| 2 cards | 64 | 1,433 tok/s | 30 tok/s | 4,654 ms | 33.6 ms |

- Long inputs (256 output tokens, one stream): TTFT 3.2 s / 12.7 s at 33.6K / 123K input on one card, 2.2 s / 9.0 s on two.
- MTP accepts about 2.9 tokens on real text (GSM8K), about 210 tok/s single-stream against about 124 tok/s without it; about 2.0 on random tokens.
- GSM8K, all 1,319 questions (temperature 0): 97.65% thinking, 0-shot; 94.09% without thinking, 5-shot.

## Domestic accelerators

On 2026-12-03 we tried Ascend 910B2 (vLLM-Ascend 0.30.0) and MetaX C500 (vLLM-MACA 0.26.0) on Gitee AI: neither recognises the `qwen4_moe` architecture yet, so no recipe is included.
