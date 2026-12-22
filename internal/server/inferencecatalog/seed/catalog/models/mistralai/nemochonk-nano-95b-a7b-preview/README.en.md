# Mistral 5 Nano 95B A7B Preview (GGUF · llama.cpp)

Mistral's 95.2B total / 6.7B active MoE multimodal reasoning model (Mistral 5 Nano Preview / NemoChonk) jointly pretrained with NVIDIA. It combines 32 GDP linear-attention layers with 8 DSA sparse multi-query attention layers, supporting up to 1M context length, text and image inputs, tunable reasoning effort, and tool calling.

## Profiles

| Profile | Target hardware | Engine | Quantization | Memory requirement |
|---|---|---|---|---|
| `mxfp4-llamacpp-nvidia-4x24g` | Ampere+ NVIDIA GPUs (e.g. 4 × RTX 3090) | llama.cpp b13499 | MXFP4 | ≥88 GiB total VRAM |
| `mxfp4-llamacpp-apple` | Apple silicon Mac (96 GB+ memory) | llama.cpp b13584 (Metal) | MXFP4 | about 62 GB resident |

This profile uses `ggml-org/NemoChonk-Nano-95B-A7B-Preview-GGUF` (55.1 GiB MXFP4 weights + Q8_0 vision projector) with `--split-mode layer`, Q8_0 KV cache, and `-c 65536 -np 4` (16K context per slot).

## Benchmark results (Mac Studio M4 Max 128 GB) · `mxfp4-llamacpp-apple`

Measured on 2026-12-21 through GPUWorks with the environment package `metal15.0-llama.cpp-b13584-r1` (macOS 26.5), `-c 262144 -np 16` (16K per slot), Q8_0 KV and Flash Attention. Default sampling; single-stream requests produce 1,024 tokens, concurrent requests 512 each; prefill is cold.

- **Single-stream decode**: about **50 tok/s** across code, math, JSON and Chinese chat; TTFT 0.07–0.25 s
- **Aggregate output**: **100 / 130 / 158 tok/s** at 4 / 8 / 16 concurrent, TTFT P50 1.55 s at 16 (with 4 slots, 16 requests queue at a 28 s TTFT P50, hence 16 slots)
- **Cold prefill**: **545 tok/s** at 7.3K tokens; 502 tok/s at 29K tokens (measured directly)
- **GSM8K, first 100**: 98/100; tool calls and image input pass through the gateway; Deploy to ready took 35 s with the weights on the node
- The repository's MTP draft (`mtp-…-MXFP4.gguf`) raised a single stream to about 60 tok/s on the Mac but cut 4 concurrent requests from 109 to 78 tok/s and slowed Chinese chat, so the profile leaves it off

## Benchmark results

Recorded on 2026-12-19 (UTC+8) on 4 × GeForce RTX 3090 (24 GiB each) running `llama.cpp` b13499:

- **Single-stream decode**: **79.5 tok/s** (chat), **81.0 tok/s** (code), **79.6 tok/s** (math), TTFT **211–250 ms**
- **Concurrent aggregate throughput**: C=1 **81.1 tok/s** → C=4 **193.0 tok/s** (53.3 tok/s/user, TTFT p50 515 ms)
- **Long-context prefill**: 4K **1,526 tok/s**, 16K **1,831 tok/s** (decode stays at 79.8 tok/s after 16K prefill), 100% NIAH pass at 4K/16K
- **Functional checks**: tool calling passed, reasoning parsing passed

## Tuning notes

- Keep `--split-mode layer`: `--split-mode row` fails during model loading for this MXFP4 hybrid architecture in `llama.cpp` b13499.
- MTP speculative decoding (`--spec-type draft-mtp`) is intentionally disabled in this `llama.cpp` profile: recurrent GDP state rollback on rejected tokens degrades decode speed significantly below the 81 tok/s baseline. Native MXFP4 with 3-token MTP is best served on Hopper / Datacenter Blackwell GPUs.

## Known limitations

- This built-in profile targets NVIDIA Ampere+ GPUs via `llama.cpp` GGUF MXFP4. Ascend CANN 9.3 / `vllm-ascend 0.34.0rc1` does not yet include the Mistral 5 (GDP + DSA sparse MQA) architecture.
- With `-c 65536 -np 4`, each concurrent slot gets 16K context. Reduce `-np` (for example `-np 1` or `-np 2`) in custom args if longer single-request contexts are needed.
