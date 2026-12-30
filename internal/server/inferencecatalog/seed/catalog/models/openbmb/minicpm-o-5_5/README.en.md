# MiniCPM-o 5.5

## Choosing a two-device setup on ZW810E

Use two 96 GiB PPU ZW810E devices on one node. Prefer an ICN2 pair for TP2 or DP2. All four profiles read the same pinned BF16 checkpoint and enable graph execution and prefix caching.

| Setup | Profile | Devices per replica × replicas | Running request limit | Token budget per step | Memory fraction |
|---|---|---|---|---|---|
| W8A8 independent replicas | `int8-vllm-ppu-810e-replicas-throughput` | 1 × 2 | 384 per replica | 16896 per replica | 0.92 |
| W8A8 DP2 | `int8-vllm-ppu-810e-tp1-dp2-throughput` | 2 × 1 | 512 per DP rank | 16896 per DP rank | 0.90 |
| W8A8 TP2 | `int8-vllm-ppu-810e-tp2-throughput` | 2 × 1 | 512 | 33280 | 0.90 |
| BF16 TP2 | `bf16-vllm-ppu-810e-tp2-throughput` | 2 × 1 | 128 | 32896 | 0.90 |

- For many independent requests, try two TP1 replicas with one device per replica and automatic port selection. Each process has its own copy of the converted weights and its own cache. Warm any common prefix on both replicas.
- For a single vLLM service that distributes requests internally, choose DP2. Each attention rank uses TP1. The MoE layers still shard across both devices, so communication and memory use differ from two independent replicas.
- TP2 spreads one request over both devices. The replicas profile scales TP with the allocation per replica. It was measured with one device per replica. For two devices in a single instance, use the dedicated TP2 profile for its larger prefill budget. Use BF16 to retain the original weight precision.

## Startup and limits

- Use `swr.cn-southwest-2.myhuaweicloud.com/gpuworks/gpuworks-runner:hggc13.0-vllm0.34.0-r1` and ModelScope `OpenBMB/MiniCPM-o-5_5@384451faeb99da68c1fb375f9115c779769e4261`. An offline backport of [vLLM #76852](https://github.com/vllm-project/vllm/pull/76852) runs inside the container before startup. It uses the checkpoint's processor and chat template. Allow time for kernel compilation and graph capture on first use.
- W8A8 uses `--quantization bf16-to-int8` and the bundled `minicpmo55` recipe for language projections, MoE experts and selected vision merger projections. It quantizes activations dynamically per token and weights per output channel. The vision and audio backbones, router and output head keep their original precision. Conversion runs on every launch and leaves the checkpoint untouched. Check output quality on your own workload before deployment.
- The 262144-token window includes input, media and output. Long requests share the KV cache and may queue below the running request limit. Tests completed 262112 input plus 32 output tokens. A 262145-token prompt returned HTTP 400 and the next health check passed.
- `/v1/chat/completions` streams text responses to text, image and audio prompts. Each request accepts up to two images and one audio clip. Tests checked two-image ordering and Mandarin transcription. Keep `--chat-template-content-format string` to preserve media placeholders. The profiles disable video and do not serve speech synthesis or full-duplex audio.

## Measurements

2026-12-31, two 96 GiB ZW810E devices on one node, ICN2. The client connected directly to vLLM's `/v1/completions` inside the container. Timings exclude the GPUWorks gateway. For two replicas one client sent alternating requests to the two endpoints and timed the entire batch.

Each level submitted one concurrent burst of distinct random token IDs with 1024 input tokens and 128 output tokens per request. Temperature was zero, EOS was ignored and prefix cache hits were zero. The client had no connection cap. Each point combines two timed rounds after warmup. Throughput is the total output token count divided by the sum of both wall times in seconds, including queueing, prefill and decode. The original BF16 TP2 baseline was rerun with the same client, the previous 16384-token scheduling budget and default page size. A dash marks an unmeasured combination.

| Concurrency | Completed/submitted per profile | Original BF16 TP2 | BF16 TP2 | W8A8 TP2 | W8A8 DP2 | W8A8 2 × TP1 |
|---:|---:|---:|---:|---:|---:|---:|
| 1 | 2/2 | 134.91 | 123.22 | 125.27 | 157.46 | 167.90 |
| 8 | 16/16 | 600.10 | 685.86 | 783.89 | 792.11 | 865.08 |
| 32 | 64/64 | 1272.18 | 1400.63 | 1776.49 | 1610.23 | 1860.22 |
| 64 | 128/128 | 1712.25 | 1794.04 | 2233.01 | 2286.34 | 2580.64 |
| 128 | 256/256 | 2088.56 | 2208.96 | 2800.77 | 2995.67 | 3288.37 |
| 256 | 512/512 | 2088.68 | 2215.87 | 3130.59 | 3518.40 | 3825.02 |
| 512 | 1024/1024 | 2126.39 | 2230.03 | 3206.23 | 3908.00 | 4082.97 |
| 768 | 1536/1536 | 2120.71 | — | — | 4030.06 | 4324.72 |
| 1024 | 2048/2048 | 2124.27 | — | — | 4129.98 | 3801.72 |

On two devices with zero cache hits, independent replicas delivered 1.57× the baseline throughput at concurrency 128 and 2.04× at 768. Concurrency counts submitted requests. Requests beyond the running limit queue. At concurrency 1024 the two replicas reached 4300.92 and 3406.35 tokens/s in the original rounds. Two additional rounds on the same service gave 4292.33 tokens/s. The table keeps the original pair.

Latency at concurrency 128. TTFT runs from request submission to the first nonempty text delta. TPOT divides the time between the first and last nonempty deltas by 127. Both are means across requests.

| Profile | Mean TTFT (ms) | Mean TPOT (ms) | Total wall time (s) |
|---|---:|---:|---:|
| Original BF16 TP2 | 3463.01 | 33.95 | 15.689 |
| BF16 TP2 | 3349.27 | 31.68 | 14.834 |
| W8A8 TP2 | 2632.73 | 24.98 | 11.700 |
| W8A8 DP2 | 2335.99 | 24.36 | 10.938 |
| W8A8 2 × TP1 | 2294.05 | 20.79 | 9.965 |

### Repeated system prompt

Each request shared a 1024-token prefix, had a distinct 32-token suffix and generated 128 tokens. Two untimed requests preceded each round, one per endpoint with independent replicas. Each request used a fresh connection for every profile. The figures below are total output tokens/s for this workload only. Cache reuse depends on page boundaries and request routing.

The baseline and the two independent replicas ran on the same pair. DP2 ran on another ICN2 pair in the same node. At concurrency 512 and 768, DP2 delivered 3.56× and 3.92× the original throughput, respectively.

| Concurrency | Original BF16 TP2 | W8A8 2 × TP1 | Speedup for two replicas | W8A8 DP2 |
|---:|---:|---:|---:|---:|
| 128 | 3215.45 | 6493.14 | 2.02× | 6697.13 |
| 512 | 3229.06 | 11530.80 | 3.57× | 11489.01 |
| 768 | 3244.17 | 12533.96 | 3.86× | 12714.67 |

At all three levels the baseline reused 576 prefix tokens per request and the two replicas reused 1024. At concurrency 768 mean TTFT fell from 14683.64 to 1463.76 ms and mean TPOT changed from 28.69 to 48.93 ms. Higher aggregate throughput can coincide with longer per-request token intervals.
