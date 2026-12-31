<!-- gpuworks:guides -->
# Qwen3.8-27B

<!-- gpuworks:spec upstream:bf16-vllm-ppu-1d4bf0f2 -->
## GPUWorks benchmark results

### PPU · BF16 (`bf16-vllm-ppu-1d4bf0f2`) · PPU-ZW810E × 1 (96.0 GiB per device)

Measurement recorded on 2026-12-08 (UTC+8). Engine `vllm` (image version label `0.23.0`), image `gpuworks/gpuworks-runner:hggc13.0-vllm0.23.0-r2`, runtime image ID `sha256:50452109e67a5d12439d52fab90083d9d9c0c867f6239d8d4601070ac84fd7c7`. Deployment parallelism was `TP=1`. Profile launch options include `--reasoning-parser qwen3`, `--max-num-seqs 256`.

Weights came from `Qwen/Qwen3.8-27B` on ModelScope. The recorded weight revision was `e823e888ae17`. Requests went through the GPUWorks gateway. One warm-up request preceded measurement.

| Client concurrency | Valid requests | Input tokens/request | Output tokens/request | TTFT p50 | TPOT p50 | End-to-end output throughput | TTFT max | Mean end-to-end latency | Max end-to-end latency | Batch wall time |
| ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| 1 | 5 | 555–566 | 128 | 301.05 ms | 26.316 ms | 35.07 token/s | 322.74 ms | 3.649 s | 3.669 s | 18.249 s |
| 4 | 8 | 546–564 | 128 | 999.88 ms | 35.696 ms | 90.62 token/s | 1225.25 ms | 5.640 s | 5.759 s | 11.299 s |

The test used randomized fixed-length text and streaming responses with a 128-token output cap. Output throughput uses the full batch elapsed time.

In the measurement, concurrency 1 submitted 5 and kept 5, concurrency 4 submitted 8 and kept 8. No requests failed or were excluded at these points. Warm-up ran separately. C1 ran first; C4 reused the runtime state left by C1 and had no separate warm-up. P50 summarizes the small samples shown in the table.

Input and output token counts are from server `usage`, with an output budget of 128 tokens per request. TTFT measures request submission to the first stream event containing reasoning or answer content. concurrency 1 `ignore_eos=true`, finish reasons length × 5. concurrency 4 `ignore_eos=true`, finish reasons length × 8.

TPOT is calculated per request as (last output-bearing stream event time - first output-bearing stream event time) / (server-reported completion_tokens - 1). The table reports the median of observable per-request TPOT values. Samples with fewer than 2 completion tokens or no positive interval between the first and last output-bearing events are excluded from TPOT. None were excluded at these points: 0/5 at concurrency 1 and 0/8 at concurrency 4.
<!-- gpuworks:end -->

<!-- gpuworks:spec upstream:nvfp4-onecat-v100 -->
## V100 (1CatRT 2.0)

Measured on 2026-12-21 through GPUWorks on 4 × Tesla V100-SXM2-32GB (full NVLink mesh, driver 580.178.04) with `cuda12.8-v100-onecat2.0.0-r1` (1CatRT 2.0.0, formerly 1Cat-vLLM). Single-stream decode is the range over chat / code / math prompts with 512 output tokens at temperature 0; 32 requests is the aggregate output at 256 tokens each; cold prefill is input tok/s (prompt tokens / time to first token) for ~6.6K / 26K-token prompts; GSM8K is the first 100 test questions with thinking off.

| Cards | Single-stream decode (tok/s) | 32 requests (tok/s) | Cold prefill 8K / 32K (tok/s) | GSM8K | Notes |
| ---: | ---: | ---: | ---: | ---: | --- |
| 4 | 256–432 | 1,309 | 5,411 / 5,083 | 95/100 | `nvfp4-onecat-v100`; QUASAR QAT NVFP4, 256K context, KV of about 1.59M tokens |
| 1 | 93–153 | 219 | 1,467 / 1,392 | 95/100 | `nvfp4-onecat-v100`; same, one card; aggregate output levels off at about 220 tok/s from 4 requests |
<!-- gpuworks:end -->

<!-- gpuworks:spec upstream:int4-vllm-amd-gfx1100-w7900 -->
## Radeon PRO W7900 / W7900D (gfx1100, 48 GB)

Measured on 2026-12-21 through GPUWorks on one Radeon PRO W7900D 48 GB (RDNA3, `gfx1100`) with `gpuworks/gpuworks-runner:rocm10.0-vllm0.33.0-r2` (ROCm 10, vLLM 0.33.0), spec `int4-vllm-amd-gfx1100-w7900`. RDNA3 has no FP8 or FP4 matrix units, so the spec runs `RedHatAI/Qwen3.8-27B-INT4` (W4A16, 18.1 GiB) on the `RDNA3W4A16LinearKernel` with a 32K context. Playground, single request: TTFT 0.99 s, TPOT 54-55 ms (18.3 tok/s). The platform benchmark sweep used random fixed-length text (input 2048 / output 512 tokens, 3 rounds per concurrency, load generated from the target node); all 87 requests succeeded.

| Concurrency | Output (tok/s) | Total (tok/s) | Per user (tok/s) | TTFT P99 | TPOT P99 |
| ---: | ---: | ---: | ---: | ---: | ---: |
| 1 | 12.2 | 63.8 | 12.9 | 2.23 s | 77.9 ms |
| 4 | 36.7 | 191 | 10.0 | 9.21 s | 104.3 ms |
| 8 | 50.1 | 261.4 | 6.7 | 18.8 s | 154.3 ms |
| 16 | 75.7 | 394.9 | 5.0 | 38.38 s | 204.8 ms |
<!-- gpuworks:end -->

<!-- gpuworks:spec upstream:int4-vllm-amd-gfx1201-r9700 -->
## Radeon AI PRO R9700 (gfx1201, 32 GB)

Measured on 2026-12-22 through GPUWorks on one Radeon AI PRO R9700 32 GB (RDNA4, `gfx1201`, 29.9 GiB usable with ECC on) with `gpuworks/gpuworks-runner:rocm10.0-vllm0.33.0-r2`, spec `int4-vllm-amd-gfx1201-r9700`. The weights are the W7900 spec's; on this card they run on `RDNAHybridW4A16LinearKernel`. The spec caps concurrent requests at 16: vLLM allocates a KV cache sized by that limit to profile graph memory, and the default of 256 needs 12.25 GiB, which does not fit on 32 GB and stops the engine from starting. The KV cache is 5.5 GiB (about 138K tokens) at a 32K context. Single chat request: 27–30 tok/s. The benchmark used the same workload as the W7900 test, with random fixed-length text, 2048 input and 512 output tokens, and 3 rounds per concurrency level from the target node.

| Concurrency | Output (tok/s) | Total (tok/s) | TTFT P99 | TPOT P99 |
| ---: | ---: | ---: | ---: | ---: |
| 1 | 16.6 | 85.8 | 1.59 s | 57.5 ms |
| 4 | 50.8 | 264.6 | 6.50 s | 75.3 ms |
| 8 | 69.2 | 360.1 | 13.17 s | 111.7 ms |
| 16 | 100.0 | 520.7 | 26.36 s | 154.1 ms |
<!-- gpuworks:end -->

<!-- gpuworks:spec upstream:w8a8-vllm-metax-n260 upstream:w8a8-vllm-metax-n260-latency -->
## MetaX N260 (64 GiB HBM, 2 cards, TP=2)

Measured on 2026-12-28 on 2 × MetaX N260 64 GiB over PCIe PHB (MACA 3.9.0.31, KMD 3.9.25, `torch 2.10.0+metax3.9.0.8`, `mcoplib 0.4.15`) with `gpuworks/gpuworks-runner:maca3.9.0-vllm0.32.0-r1` (`sha256:ea44dc5a0b5f68e448b875ec1d2ddf5b15f2ea8b1e474b17e16b3917d5dbc38c`) and ModelScope weights `metax-tech/Qwen3.8-27B-W8A8` (`9545cb00a1e1`). Benchmark rows below targeted the standalone container's direct `/v1/chat/completions` endpoint (streaming with `stream_options.include_usage=true`, `temperature=0`, `max_tokens=256`, preceded by one 64-token warm-up request). Both specs disable the vision tower (`--language-model-only`) and enable native MTP speculative decoding, ModelRunner V2 with async output and MetaX HWQ balancing (`VLLM_USE_V2_MODEL_RUNNER=1`, `VLLM_METAX_DISABLE_ASYNC_OUTPUT=0`, `VLLM_METAX_ENABLE_MRV2_HWQ_BALANCING=1`), Inductor `fuse_norm_quant` / `fuse_act_quant` / `enable_qk_norm_rope_fusion`, opt-in `METAX_W8A8_LMHEAD=1`, `MCCL_P2P_LL_THRESHOLD=524288`, `OMP_NUM_THREADS=4`, and prefix caching (`16.76 GiB` weights/card, `31.46–31.48 GiB` KV cache/card ≈ `871K–887K` tokens, `6.64×–6.77×` @ 128K).

Sample structure and definitions: `C=1` short averages 2 requests (~72 input tokens, 256 output); `C=1` 4K (~4,939 input), 16K (~15,380 input), ~20K (~19,355 input), and ~39K (~38,605 input) run 1 cold request (unique salted prefix) followed immediately by 1 warm request (same prefix plus a short suffix); `C=4` / `C=8` (~1,282 input) and `C=2` / `C=16` (~805 input) each run 1 concurrent batch of `N` cold requests with 0 failures. Per-request decode is `(completion_tokens - 1) / (t_end - t_first)`; aggregate concurrency output is `sum(completion_tokens) / batch_wall_s`.

| Profile | `C=1` Short (2 req avg) | `C=1` 4K Cold (TTFT) | `C=1` 16K Cold / Warm (TTFT) | `C=1` ~20K / ~39K Warm (TTFT) | `C=4` 1K Agg | `C=8` 1K Agg | `C=16` 1K Agg | Parity & Checks |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | --- |
| `w8a8-vllm-metax-n260` (`MTP=3`, `seqs=32`) | 86.4 tok/s (11.6 ms) | 92.0 tok/s (1.41 s) | 97.8 / 91.6 tok/s (4.48 s / 0.42 s) | 96.8 (0.46 s) / 82.1 tok/s (0.63 s) | **195.3 tok/s** | **248.1 tok/s** | **389.2 tok/s** | 2/2 4K/16K needle, tool-call ✓, `KL=0.00000` |
| `w8a8-vllm-metax-n260-latency` (`MTP=4`, `seqs=16`) | **89.0 tok/s** (11.3 ms) | **100.9 tok/s** (1.43 s) | **93.9–105.6** / **96.7 tok/s** (4.47 s / 0.58 s) | **110.5** (0.57 s) / **95.9 tok/s** (0.63 s) | 181.6 tok/s | 238.3 tok/s | 385.6 tok/s | 2/2 4K/16K needle, tool-call ✓, `256/256` exact (`KL=0.00000`) |

Compared against the untuned `TP=2` vLLM 0.32.0 baseline (`39.7 tok/s` `C=1` short, `39.1 tok/s` 16K cold, `115.7 tok/s` `C=4`, `190.2 tok/s` `C=8`) measured with the same harness, these profiles deliver `2.18×–2.70×` single-stream decode speedup and `1.30×–1.69×` multi-concurrency throughput with zero precision loss.

On 2026-12-29, both profiles were additionally deployed end-to-end through GPUWorks (`gpuworks` server + `gpuworks-agent` with selective multi-card `/dev/mxcd` + `/dev/dri/renderD*` device grants under `runc`) and verified through the GPUWorks OpenAI gateway (2 streaming requests + 1 tool-call request per profile, 0 failures): evaluation passed with zero warnings (`~1.02M` estimated KV tokens; `887K` / `871K` actual KV tokens allocated), `GET /v1/models` listed each served name, streaming chat separated `reasoning_content` from `content` (2nd-request 256-token stream: `87.5 tok/s` / `159 ms` TTFT on `w8a8-vllm-metax-n260`, `80.2 tok/s` / `168 ms` TTFT on `w8a8-vllm-metax-n260-latency`), and `qwen3_coder` structured tool calls passed on both profiles.
<!-- gpuworks:end -->

<!-- gpuworks:spec upstream:mlx4-splash-apple-dflash2 -->
## Apple silicon (Splash 1.9.2)

Measured on 2026-12-27 on a Mac Studio (M4 Max, 16-core CPU / 40-core GPU, 128 GB, macOS 26.5) through a GPUWorks deployment and its gateway, with the environment package `metal26.4-splash1.9.2-r1` and the profile `mlx4-splash-apple-dflash2`. Single-stream and concurrent requests output at most 512 tokens each with default sampling; prefill is cold (no prefix-cache reuse); GSM8K is one attempt per question.

| Metric | Result |
| --- | --- |
| Single-stream decode (code / math / JSON / Chinese chat) | 75–76 / 101–104 / 119–126 / 61–62 tok/s |
| Aggregate at 4 / 8 / 16 concurrent | 123 / 150 / 167 tok/s |
| TTFT P50 at 16 concurrent | 1.39 s |
| Cold prefill at 6.9K / 27.5K tokens | 552 / 488 tok/s |
| GSM8K, first 100 questions | 96/100 |

- Needs an M3 or newer chip, macOS 26.4 or later and at least 34 GiB (a 48 GB Mac) of Metal working set. Tool calls and reasoning were checked through the gateway; with the weights already on the node, ready about 69 seconds after Deploy.
- M1/M2 Macs match the `mlx4-vllm-apple` profile.
<!-- gpuworks:end -->
