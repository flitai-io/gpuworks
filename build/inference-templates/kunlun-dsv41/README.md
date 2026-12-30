# DeepSeek V4.1 Flash 1017 on P800 OAM

This directory provides an optional schema 3 catalog package (`source: user`)
for model `baidu-aicapx/deepseek-v4.1-flash-1017-w4a8-int4-dynamic` and spec
`w4a8-sglang-kunlun-oam-tp8-dspark-512k`, uploaded manually under
**Inference templates → Import**. Importing preserves unrelated site edits
and leaves the official catalog unchanged.

## Image and digest verification

Use the SWR image
`swr.cn-southwest-2.myhuaweicloud.com/gpuworks/gpuworks-runner:xre5.49.0.0-sglang0.5.22-r2`
(SGLang 0.5.22, Kunlun plugin `9c8b5d82`, XRE 5.49.0.0, plus the `0.01 MiB`
single-layer opt-in `sglang-kunlun-fixes` runtime hooks from PR #1459). It
supplies the Kunlun serve entry point and hooks for serialized device
initialization, synchronous weight copies, vision, and guarded low-ratio
prefill/decode paths. The installer does not distribute the image.

- **OCI manifest digest**: `sha256:9e8cec0996fe94ddfa4708fb66be188a560c1a1fc2de5e1340ac69196b718f02`
- **OCI config digest**: `sha256:b7a6c521ad9f479fafc8da4d61802e1e60d0d25ae2063506f17ea31604c59459`
- **Publication status**: published to Huawei SWR (`0.01 MiB` delta over `r1`);
  verified on 2026-12-29 via unauthenticated OCI v2 manifest `GET` (HTTP 200)
  and config/layer blob `HEAD` (HTTP 200) matching the manifest digest above.
  Tracked as a `catalog: false` prebuilt entry in `build/runner-images/matrix.yaml`.
  On a site with an existing profile, select the SWR `r2` image explicitly.

Register the `baidu-aicapx` W4A8 INT4 Dynamic directory as local model
`DeepSeek-V4.1-Flash-1017-W4A8-INT4-Dynamic`. Select that local copy and one
node with eight free 96 GiB P800 OAM cards. Check the selected non-loopback
collective interface in preview.

## Preset configuration

The unified long-context preset configures:

- **CLI flags**: `--context-length 524288`, `--kv-cache-dtype int8`,
  `--chunked-prefill-size 8192`, `--mem-fraction-static 0.72` (avoiding
  transient 1,024 MiB attention output OOMs observed at `0.78 / 16384` above
  100K tokens), `--cuda-graph-max-bs-decode 64`, `--max-running-requests 128`,
  `--stream-interval 4`, 64-thread loading, and 64 SWA prefix tails.
- **Native `r2` runtime perf hooks**: `ENABLE_KUNLUN_SGLANG_PERF_PATCHES=1`,
  `KL_SGL_FUSED_LOW_RATIO_DECODE_ONLY=1`, `KL_SGL_LOW_RATIO_MULTI_STREAM=1`,
  `SGLANG_OPT_USE_MULTI_STREAM_OVERLAP=1`,
  `SGLANG_OPT_USE_FUSED_LOW_RATIO_COMPRESS=1`,
  `SGLANG_DISABLE_CONSECUTIVE_PREFILL_OVERLAP=1`,
  `SGLANG_KUNLUN_SPLIT_NUMA_AFFINITY=1`, and `BKCL_SKIP_STREAM_SYNC=1`.

## Verification record (8× 96 GiB P800 OAM, 2026-12-28)

Verified natively on `2026-12-28T16:20:45Z` on a single-node 8× 96 GiB P800 OAM
host running `xre5.49.0.0-sglang0.5.22-r2` with zero bind-mounts and launch
flags matching `model.yaml` verbatim.

### Environment snapshot and measurement protocol

- **Hardware & runtime**: single-node 8× Kunlunxin P800 OAM (96 GiB HBM3/card,
  768 GiB total, XLink); host Kunlun driver `5.42.0.0`, XPU-RT `5.42.0`;
  container XRE SDK `5.49.0.0`, SGLang `0.5.22`, `sglang-kunlun` `9c8b5d82`.
  Host Linux kernel version was **not recorded (unknown)** in the archived
  verification snapshot.
- **Endpoint path**: measured **directly** against the container's local
  OpenAI-compatible engine HTTP endpoint (`/v1/chat/completions` SSE stream +
  `/metrics` Prometheus scrape), **not** routed through the GPUWorks API
  gateway.
- **Part 1 workload & token source**: synthetic random prompts targeting
  `ISL=1024 / OSL=256`, `ignore_eos=true` (fixed-length diagnostic workload;
  not directly comparable to natural-stop workloads), `temperature=0.0`
  (greedy), no retries. All token counts come from **server `usage`**
  (`prompt_tokens`, `completion_tokens`): observed per-request input spanned
  `1,032–1,119` tokens (median `1,067.5–1,068.5`), observed output was `256`
  tokens (`finish_reason="length"` for `100/100` requests), and peak
  single-request context (`input + output`) was `1,375` tokens.
- **Latency & throughput definitions**: `TTFT` and `TPOT` below are **P50
  (median)** and **P99** over valid samples (`ttft_valid_n = tpot_valid_n = N`,
  `tpot_excluded_n = 0`), **not arithmetic mean** (mean was not exported by the
  harness JSON and is unknown). `first_content_p50_ms` equaled `ttft_p50_ms` at
  every concurrency point. Derived single-user decode interactivity (`tok/s/u`)
  is `1000 / TPOT_P50(ms)` (excludes TTFT; distinct from wall-clock aggregate
  throughput divided by concurrency). `agg tok/s` is wall-clock window
  aggregate output throughput (`out_toks_sum / wall_s`). `accept_len`
  (`sglang:spec_accept_length`) and `accept_rate` (`sglang:spec_accept_rate`)
  are engine-reported Prometheus counters, not chunk-derived ratios. Caveat:
  `N=4` at `C=1` means P99 equals the maximum of 4 samples; single-run sweep
  without multi-run variance.
- **Prefix-cache verification**: Part 1 server `usage` cache reporting coverage
  was `100%` (`usage_cache_reported = N`, `usage_cache_unknown = 0`), weighted
  `usage_cache_ratio = 0.00%`, and Prometheus `sglang:cache_hit_rate = 0.00%`
  at every point.

### Native `r2` results (zero bind-mount, unified `model.yaml` preset)

- **Part 1 — Concurrency throughput sweep** (`100/100` OK, `0` errors):
  - `C=1` (`N=4/4`, `0` errors, `wall=11.324 s`): `90.43 agg tok/s`; derived
    `102.18 tok/s/u` from `TPOT P50/P99 = 9.79 / 10.59 ms`;
    `TTFT P50/P99 = 300.2 / 335.6 ms` (`first_content P50 = 300.2 ms`);
    `accept_len = 2.575` (`accept_rate = 0.315`); `cache_hit_rate = 0.00%`.
  - `C=32` (`N=32/32`, `0` errors, `wall=19.777 s`): `414.22 agg tok/s`;
    derived `19.44 tok/s/u` from `TPOT P50/P99 = 51.45 / 69.54 ms`;
    `TTFT P50/P99 = 5,983.1 / 10,896.8 ms` (`first_content P50 = 5,983.1 ms`);
    `accept_len = 2.955` (`accept_rate = 0.3911`); `cache_hit_rate = 0.00%`.
  - `C=64` (`N=64/64`, `0` errors, `wall=24.495 s`): `668.88 agg tok/s`;
    derived `13.04 tok/s/u` from `TPOT P50/P99 = 76.68 / 89.21 ms`;
    `TTFT P50/P99 = 4,374.3 / 11,440.5 ms` (`first_content P50 = 4,374.3 ms`);
    `accept_len = 2.976` (`accept_rate = 0.3952`); `cache_hit_rate = 0.00%`.
- **Part 2 — Long-context & prefix-cache sweep** (`N=1` cold + `N=1` warm per
  length, server `usage` token counts, `0` OOM, `4/4` needle recall PASS):
  - `100,942` prompt tok (`184` out, `finish_reason="stop"`): cold TTFT
    `29.27 s` (`3,448.6 tok/s`), post-prefill decode `93.57 tok/s`
    (`TPOT 10.69 ms`), warm TTFT `0.628 s` (`46.61×`, `100,864` cached tok).
  - `201,722` prompt tok (`186` out, `finish_reason="stop"`): cold TTFT
    `64.86 s` (`3,110.1 tok/s`), post-prefill decode `69.80 tok/s`
    (`TPOT 14.33 ms`), warm TTFT `1.146 s` (`56.61×`, `201,472` cached tok).
  - `403,197` prompt tok (`155` out, `finish_reason="stop"`): cold TTFT
    `215.96 s` (`1,867.0 tok/s`), post-prefill decode `64.82 tok/s`
    (`TPOT 15.43 ms`), warm TTFT `2.370 s` (`91.11×`, `402,944` cached tok).
  - `488,184` prompt tok (`256` out, `finish_reason="length"`): cold TTFT
    `324.66 s` (`1,503.7 tok/s`), post-prefill decode `55.60 tok/s`
    (`TPOT 17.99 ms`), warm TTFT `2.807 s` (`115.68×`, `487,936` cached tok).
- **Part 3 — Functional & stability gates (`4/4` PASS)**:
  1. **Gate 3A (`tool_call`)**: single structured tool-calling request returned
     valid JSON arguments for `get_cluster_telemetry` with
     `finish_reason="tool_calls"` and `err=null`.
  2. **Gate 3B (`race_16x`)**: 16-way concurrent identical-prefix greedy
     (`temperature=0.0`) requests completed `16/16` with bit-identical output
     (`unique=1`, `"1591"`).
  3. **Gate 3C (`cancel_8x_math_16x`)**: 8-way mid-stream client cancellations
     (`cancelled=8`) isolated concurrently from 16-way exact arithmetic checks
     (`16/16` exact).
  4. **Gate 3D (`zero_leak`)**: post-drain Prometheus gauges confirmed
     `num_running=0.0`, `num_waiting=0.0`, and `kv_usage_gauge=0.0`.

### Comparison with earlier 2026-12-28 overlay runs (non-apples-to-apples note)

Earlier 2026-12-28 overlay records reported `784.73 agg tok/s` at `C=64` and
`66.88 tok/s` post-prefill decode at `488,184` tokens, compared with
`668.88 agg tok/s` (`C=64`) and `55.60 tok/s` (`488,184` tokens) in the native
`r2` verification above. Those two sets of numbers come from different launch
configurations and are **not** apples-to-apples:

- In the earlier campaign, the OOM-safe `0.72 / 8192 / int8` overlay run that
  measured `66.88 tok/s` at `488,184` tokens used `--cuda-graph-max-bs-decode 16`
  (where `C=32/64` fell back to eager above `bs=16` and scored `248.73 /
  436.06 agg tok/s`), whereas the `784.73 agg tok/s` `C=64` figure came from a
  separate overlay `max-bs-decode=64` sweep before consolidating both workloads
  into one unified native `r2` instance.
- In the unified native `r2` run (`0.72 / 8192 / int8` with
  `--cuda-graph-max-bs-decode 64` in one container instance), capturing decode
  graphs up to `bs=64` consumes additional static HBM compared with `bs=16`,
  tightening KV headroom under `--mem-fraction-static 0.72`.
- At `488,184` tokens (`N=1` single sample), the earlier `max-bs-decode=16` run
  also stopped naturally at `163` output tokens (`finish_reason="stop"`,
  `TPOT 14.95 ms`, warm `105.00×`), whereas the native `r2` `max-bs-decode=64`
  run generated the full `256`-token budget (`finish_reason="length"`,
  `TPOT 17.99 ms`, warm `115.68×`).
- At `C=1`, both runs match (`90.43 agg / 102.18 tok/s/u / TPOT P50 9.79 ms` on
  native `r2` vs `90.24 agg / 101.85 tok/s/u / TPOT P50 9.82 ms` earlier), and
  native `r2` retains `+53.4%` higher `C=64` throughput than `max-bs-decode=16`
  (`668.88` vs `436.06 agg tok/s`) while passing `488,184` tokens with zero OOM
  in the single unified preset.

### KV cache precision trade-off (speculative acceptance length)

On the earlier 320-word prompt / 256-token output sampled (`temperature=0.6`)
sweep, the engine Prometheus counter `sglang:spec_accept_length` measured
`2.815` on BF16 KV cache versus `2.443` on INT8 KV cache. For short/medium-context
workloads prioritizing maximum sampled speculative acceptance length,
`--kv-cache-dtype bfloat16` can be selected instead of `int8`.

## Build and import

To build an importable schema 3 catalog package, run from the repository root
and import the resulting package under **Inference templates → Import**.

```sh
go run ./cmd/gpuworks-pack-catalog --catalog build/inference-templates/kunlun-dsv41/catalog --output /tmp/deepseek-v41-oam-web.tgz
```
