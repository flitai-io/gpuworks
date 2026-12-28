# DeepSeek V4.1 Flash 1017 on P800 OAM

This directory provides an optional schema 3 catalog package (`source: user`)
for model `baidu-aicapx/deepseek-v4.1-flash-1017-w4a8-int4-dynamic` and spec
`w4a8-sglang-kunlun-oam-tp8-dspark-512k`, uploaded manually under
**Inference templates → Import**. Importing preserves unrelated site edits
and leaves the official catalog unchanged.

## Image and digest verification

Use the SWR image
`swr.cn-southwest-2.myhuaweicloud.com/gpuworks/gpuworks-runner:xre5.49.0.0-sglang0.5.22-r1`
(SGLang 0.5.22, Kunlun plugin `9c8b5d82`, XRE 5.49.0.0). It supplies the Kunlun
serve entry point and hooks for serialized device initialization, synchronous
weight copies, and vision. The installer does not distribute the image.

- **OCI manifest digest**: `sha256:11c387805fdd7ad3e99bdc0d2adfcfbd8aa3105941c49c1304da92b906d417b9`
- **OCI config digest**: `sha256:f4b382587dda00866a6c6609b1fdba4bd7fc9efbdd895b320da314d944354523`
- **Anonymous pull check**: verified on 2026-12-28 via unauthenticated OCI v2
  manifest `GET` and config/layer blob `HEAD` against Huawei SWR (`HTTP 200`).
  This image is not yet tracked in `build/runner-images/matrix.yaml`; confirm
  the pulled digest matches before deployment. On a site with an existing
  profile, select the SWR image explicitly.

Register the `baidu-aicapx` W4A8 INT4 Dynamic directory as local model
`DeepSeek-V4.1-Flash-1017-W4A8-INT4-Dynamic`. Select that local copy and one
node with eight free 96 GiB P800 OAM cards. Check the selected non-loopback
collective interface in preview.

## Preset configuration

The long-context preset uses 524,288-token context, INT8 KV cache, 8,192-token
prefill chunks, `--mem-fraction-static 0.72` (avoiding transient 1,024 MiB
attention output OOMs observed at `0.78 / 16384` above 100K tokens), 64-stream
decode graph capture (`--cuda-graph-max-bs-decode 64`), overlap scheduling with
`SGLANG_DISABLE_CONSECUTIVE_PREFILL_OVERLAP=1`, `BKCL_SKIP_STREAM_SYNC=1`,
`SGLANG_KUNLUN_SPLIT_NUMA_AFFINITY=1`, 64-thread loading, and 64 SWA prefix
tails.

`model.yaml` intentionally keeps `SGLANG_OPT_USE_MULTI_STREAM_OVERLAP=0` and
`SGLANG_OPT_USE_FUSED_LOW_RATIO_COMPRESS=0` on the stock `r1` image because
enabling those two flags requires the opt-in `sglang-kunlun-fixes` prefill
guards (PR #1459).

## Verification record (8× 96 GiB P800 OAM, 2026-12-28)

The stock `r1` (`0`/`0`) configuration with `mem-fraction-static 0.72` /
`chunked-prefill-size 8192` / `int8` KV / overlap scheduling
(`SGLANG_DISABLE_CONSECUTIVE_PREFILL_OVERLAP=1`) is derived from the 2026-12-28
8× 96 GiB P800 OAM verification campaign. Evidence from stock `r1` (`0`/`0`)
and from the opt-in `sglang-kunlun-fixes` overlay is kept distinct below:

- **Direct stock `r1` (`0`/`0`) observations** (8× 96 GiB P800 OAM, local image
  `sglang-v0.5.22-web1216`, fixed 320-word prompt / 256-token output budget,
  `temperature=0.0`, request counts `N=4` at `C=1` and `N=16` at `C=16`,
  server `usage` token counts):
  - Stock `r1` baseline (`0`/`0`, BF16 KV cache, overlap scheduling disabled,
    16-thread loader): `677s` cold readiness; `C=1` wall-clock aggregate output
    `70.50 tok/s` (median TPOT `13.29ms`); `C=16` wall-clock aggregate output
    `455.75 tok/s`.
  - Stock `r1` (`0`/`0`, overlap scheduling enabled only, `exp4`): `514s` cold
    readiness; `C=1` wall-clock aggregate output `76.91 tok/s` (median TPOT
    `11.96ms`).
  - Direct stock `r1` (`0`/`0`) re-verification of the full 512K
    `0.72 / 8192 / int8` preset in `model.yaml` is **pending**.
- **Overlay-measured full 3-part verification** (2026-12-28, 8× 96 GiB P800 OAM
  with the opt-in `sglang-kunlun-fixes` overlay from PR #1459 enabling
  `SGLANG_OPT_USE_MULTI_STREAM_OVERLAP=1` and
  `SGLANG_OPT_USE_FUSED_LOW_RATIO_COMPRESS=1` alongside `0.72 / 8192 / int8`
  and `--cuda-graph-max-bs-decode 64`; **overlay-measured**, not yet directly
  re-verified on stock `r1` with `0`/`0`):
  - **Cold readiness**: `530s`.
  - **Concurrency throughput sweep**: random synthetic prompts
    (`ISL=1024 / OSL=256`, `ignore_eos=true`, `temperature=0.0`; request counts
    `N=4` at `C=1`, `N=16` at `C=8/16`, `N=32` at `C=32`, `N=64` at `C=64`,
    `N=96` at `C=96`; server `usage` token counts; Prometheus
    `sglang:cache_hit_rate = 0.00%`; zero request errors):
    - `C=1`: wall-clock aggregate output `90.24 agg tok/s`; derived median
      single-user decode interactivity `1000 / TPOT_p50_ms = 101.85 tok/s/u`
      from `TPOT P50 = 9.82ms` (excludes TTFT and is distinct from wall-clock
      aggregate throughput divided by concurrency).
    - `C=64`: wall-clock aggregate output `784.73 agg tok/s` with
      `--cuda-graph-max-bs-decode 64`.
  - **Long-context & prefix-cache sweep**: cold prefill + needle recall up to
    `488,184` real tokens with zero OOM, `105.0×` warm prefix-cache speedup,
    and `66.88 tok/s` post-prefill decode.
  - **Functional & stability gates**: structured tool calling, 16-way
    concurrent identical-prefix determinism (`unique=1`), 8-way mid-stream
    cancel isolation + 16-way exact arithmetic, and post-drain zero
    running/waiting requests and zero KV usage all passed with zero errors.
- **KV cache precision trade-off (speculative acceptance length)**: on the
  320-word prompt / 256-token output sampled (`temperature=0.6`) sweep, the
  engine Prometheus counter `sglang:spec_accept_length` (SGLang mean accepted
  tokens per speculative step, engine-reported rather than chunk-derived)
  measured `2.815` on BF16 KV cache versus `2.443` on INT8 KV cache. For
  short/medium-context workloads prioritizing maximum sampled speculative
  acceptance length, `--kv-cache-dtype bfloat16` can be selected instead of
  `int8`.

## Build and import

To build an importable schema 3 catalog package, run from the repository root
and import the resulting package under **Inference templates → Import**.

```sh
go run ./cmd/gpuworks-pack-catalog --catalog build/inference-templates/kunlun-dsv41/catalog --output /tmp/deepseek-v41-oam-web.tgz
```
