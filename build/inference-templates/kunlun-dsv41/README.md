# DeepSeek V4.1 Flash 1017 on P800 OAM

This directory provides an optional schema 3 catalog package (`source: user`)
for `w4a8-sglang-kunlun-oam-tp8-dspark-512k`, uploaded manually under
**Inference templates → Import**. Importing preserves unrelated site edits
and leaves the official catalog unchanged.

Use the SWR image
`swr.cn-southwest-2.myhuaweicloud.com/gpuworks/gpuworks-runner:xre5.49.0.0-sglang0.5.22-r1` (SGLang 0.5.22,
Kunlun plugin 9c8b5d82, XRE 5.49.0.0). It supplies the Kunlun serve entry
point and hooks for serialized device initialization, synchronous weight
copies and vision. The installer does not distribute the image.
Register the baidu-aicapx W4A8 INT4 Dynamic directory as local model
`DeepSeek-V4.1-Flash-1017-W4A8-INT4-Dynamic`. Select that local copy
and one node with eight free 96 GiB P800 OAM cards. Check the selected
non-loopback collective interface in preview.

The long-context preset uses 524288 tokens, INT8 KV cache, 8192-token prefill
chunks, `--mem-fraction-static 0.72` (avoiding transient 1024 MiB attention
output OOMs observed at `0.78 / 16384` above 100K tokens), 64-stream decode
graph capture, overlap scheduling with
`SGLANG_DISABLE_CONSECUTIVE_PREFILL_OVERLAP=1`, `BKCL_SKIP_STREAM_SYNC=1`,
`SGLANG_KUNLUN_SPLIT_NUMA_AFFINITY=1`, 64-thread loading, and 64 SWA prefix
tails. Note that `SGLANG_OPT_USE_MULTI_STREAM_OVERLAP` and
`SGLANG_OPT_USE_FUSED_LOW_RATIO_COMPRESS` stay `0` on the stock `r1` image and
require the opt-in `sglang-kunlun-fixes` prefill guards before enabling.
On 2026-12-28 an 8× 96 GiB P800 OAM node passed the full 3-part benchmark and
correctness suite with zero errors: 530s cold readiness, `C=1` `90.24 agg /
101.85 tok/s/u` (TPOT 9.82ms), `C=64` `784.73 agg tok/s` (`max-bs=64`), cold
prefill + needle recall up to 488,184 real tokens (105.0× warm prefix-cache
speedup, 66.88 tok/s post-prefill decode, 0 OOM), and all four Phase-2 gates
(Tool Call, 16× concurrent race `unique=1`, 8× cancel + 16× math, zero-leak).
For short/medium-context workloads prioritizing maximum sampled speculative
acceptance length (`2.815` vs `2.443`), `--kv-cache-dtype bfloat16` can be
selected instead of `int8`. Confirm the SWR release digest before deployment.
On a site with an existing profile, select the SWR image explicitly.

To build an importable schema 3 catalog package, run from the repository root
and import the resulting package under Inference Templates.

```sh
go run ./cmd/gpuworks-pack-catalog --catalog build/inference-templates/kunlun-dsv41/catalog --output /tmp/deepseek-v41-oam-web.tgz
```
