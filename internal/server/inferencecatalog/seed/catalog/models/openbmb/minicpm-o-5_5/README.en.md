# MiniCPM-o 5.5

## Two-card throughput profile

`bf16-vllm-ppu-810e-tp2-throughput` runs on two 96 GiB PPU ZW810E devices in one host. Prefer an ICN2 pair. It uses BF16, TP2, graph execution, prefix caching and a 16384-token scheduling budget. The profile disables FlashInfer sampling with `VLLM_USE_FLASHINFER_SAMPLER=0`. Input and output share a 262144-token context per request. The limit of 128 active sequences shares a finite cache. Long requests may queue.

Use `/v1/chat/completions` for text, image and audio inputs with streamed text output. The profile accepts up to two images and one audio clip per request. Checks included ordered blue and red images and Chinese speech transcription. Video, speech synthesis and full-duplex interaction are disabled.

Keep the pinned snapshot for its processor and chat template. The pre-start step applies an offline backport of [vLLM #76852](https://github.com/vllm-project/vllm/pull/76852) in the container. Keep `--chat-template-content-format string` to preserve media placeholders. Auto-detection failed on media prompts. The first start compiles kernels and captures graphs.

## Measurements

2026-12-30, two 96 GiB PPU ZW810E devices with ICN2. Image `swr.cn-southwest-2.myhuaweicloud.com/gpuworks/gpuworks-runner:hggc13.0-vllm0.34.0-r1`, ModelScope `OpenBMB/MiniCPM-o-5_5@384451faeb99da68c1fb375f9115c779769e4261`.

The in-container client streamed from vLLM's `/v1/completions` directly. Two runs, each with warmup, submitted one simultaneous batch per concurrency level. Each text request used 1024 independent random input token IDs and 128 output tokens, temperature zero and ignored EOS. No prefix hits were observed. Mean TTFT measures time to the first nonempty text delta. Mean TPOT uses the first-to-last nonempty delta interval divided by 127 for each request. Output throughput divides all output tokens by combined batch wall time, including queueing and prefill.

| Concurrency | Success/total | Mean TTFT (ms) | Mean TPOT (ms) | Output (tokens/s) | Combined time (s) |
|---:|---:|---:|---:|---:|---:|
| 1 | 2/2 | 251.94 | 5.63 | 132.25 | 1.936 |
| 8 | 16/16 | 621.98 | 8.39 | 604.54 | 3.388 |
| 32 | 64/64 | 1442.66 | 14.16 | 1259.42 | 6.505 |
| 64 | 128/128 | 2145.77 | 20.51 | 1715.33 | 9.552 |
| 128 | 256/256 | 3934.16 | 28.66 | 1733.64 | 18.901 |
