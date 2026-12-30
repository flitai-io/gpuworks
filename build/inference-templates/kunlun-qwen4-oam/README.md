# Qwen4-35B-A3B FP8 on one P800 OAM

This recipe packages an optional schema 3 catalog archive (`qwen4-oam.tgz`,
`source: user`) for model `qwen/qwen4-35b-a3b` and spec
`fp8-vllm-kunlun-oam-qwen4-single-card`. It requires one 96 GiB P800 OAM
running Docker with the SWR XRE 5.0.21.46 vLLM 0.25.1 `r4` image.
The profile uses FP16 compute, TP1, PP1 and MTP3 with one active sequence.

## Image and digest verification

- **Image**: `swr.cn-southwest-2.myhuaweicloud.com/gpuworks/gpuworks-runner:xre5.0.21.46-vllm0.25.1-r4` (`r3` base plus a `0.02 MiB` opt-in `vllm-kunlun-fixes` hook layer that stays inert unless `ENABLE_KUNLUN_PERF_PATCHES=1` is set)
- **OCI manifest digest**: `sha256:4e0e0e9d14272f0a47f70a2cb012d36c7c57c8c96aef2cd92dc6c90d4c9d994a`
- **OCI config digest**: `sha256:d6e87f89ee6545626cb8b7cf89946d4334b867d8739edfb09b6a011633fc8193`
- **Anonymous pull check**: verified on 2026-12-29 via unauthenticated OCI v2
  manifest `GET` and config/layer blob `HEAD` against Huawei SWR (`HTTP 200`).
  See the [xre runner image notes](../../runner-images/xre/README.md).

## Build and import

From the GPUWorks source root, pack the catalog and upload `qwen4-oam.tgz`
under **Inference templates → Import** (schema 3).

```sh
go run ./cmd/gpuworks-pack-catalog --catalog build/inference-templates/kunlun-qwen4-oam/catalog --output qwen4-oam.tgz
```

## Verification status

- **2026-12-30 (`xre5.0.21.46-vllm0.25.1-r4`, 1× 96 GiB P800 OAM, driver `5.42.0.0`, kernel `5.4.241-24.0017.32.2`, direct container `/v1/chat/completions`, `ENABLE_KUNLUN_PERF_PATCHES` unset / `0` hook lines)**:
  - Loaded `Qwen4-35B-A3B-FP8` with `--tokenizer ${GPUWORKS_MODEL_PATH}/tokenizer-compat` and MTP3 (`num_speculative_tokens=3`); `/health` ready in `572 s`.
  - Non-stream chat (`temperature=0`, `37 * 43`): `1.760 s`, `prompt=37`, `completion=56`, exact answer `1591`.
  - SSE stream chat (`temperature=0`, `PONG`): `0.642 s`, `TTFT 309.6 ms`, `6` chunks, `[DONE]` received, coherent `PONG` output.
