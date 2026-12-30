# Qwen3-0.6B parallel profiles for P800 OAM

This directory provides an optional schema 3 catalog archive (`qwen06-oam.tgz`,
`source: user`) for model `qwen/qwen3-0.6b` with three BF16 trial specs:

- `bf16-vllm-kunlun-oam-qwen06-single-card` (single-node, 1 GPU)
- `bf16-vllm-kunlun-oam-qwen06-single-host` (single-node, 2 / 4 / 8 GPUs)
- `bf16-vllm-kunlun-oam-qwen06-two-host` (two-node, 1 / 2 / 4 / 8 GPUs per host)

They use FP16 compute with the XRE 5.0.21.46 vLLM 0.25.1 `r4` image,
Docker, and 96 GiB P800 OAM cards. Cross-host runs require XDR and host RDMA.

## Image and digest verification

The default image is
`swr.cn-southwest-2.myhuaweicloud.com/gpuworks/gpuworks-runner:xre5.0.21.46-vllm0.25.1-r4`
(`r3` base plus a `0.02 MiB` opt-in `vllm-kunlun-fixes` hook layer that stays
inert unless `ENABLE_KUNLUN_PERF_PATCHES=1` is explicitly set).

- **OCI manifest digest**: `sha256:4e0e0e9d14272f0a47f70a2cb012d36c7c57c8c96aef2cd92dc6c90d4c9d994a`
- **OCI config digest**: `sha256:d6e87f89ee6545626cb8b7cf89946d4334b867d8739edfb09b6a011633fc8193`
- **Anonymous pull check**: verified on 2026-12-29 via unauthenticated OCI v2
  manifest `GET` and config/layer blob `HEAD` against Huawei SWR (`HTTP 200`).

Confirm the pulled digest matches before deployment. For offline nodes, load
the verified image and tag it with the same SWR reference. See the
[xre runner image notes](../../runner-images/xre/README.md). Existing site
profiles retain their saved image; select `r4` explicitly when using a saved
profile.

## Build and import

From the GPUWorks source root, pack the catalog and upload `qwen06-oam.tgz`
under **Inference templates → Import** (schema 3).

```sh
go run ./cmd/gpuworks-pack-catalog --catalog build/inference-templates/kunlun-oam-qwen06/catalog --output qwen06-oam.tgz
```

## Verification status

The deployment tests exercise all three layouts on simulated OAM nodes.
Validate each whole-card topology with the actual image and weights on site.

- **2026-12-30 (`xre5.0.21.46-vllm0.25.1-r4`, 96 GiB P800 OAM, driver `5.42.0.0`, kernel `5.4.241-24.0017.32.2`, direct container `/v1/chat/completions`, `ENABLE_KUNLUN_PERF_PATCHES` unset / `0` hook lines)**:
  - `bf16-vllm-kunlun-oam-qwen06-single-card` (TP1): `/health` ready in `76 s`; non-stream (`0.933 s`, `prompt=23`, `completion=128`) and SSE stream (`0.515 s`, `TTFT 90.1 ms`, `64` chunks, `[DONE]`) both passed.
  - `bf16-vllm-kunlun-oam-qwen06-single-host` (TP2): `/health` ready in `94 s`; non-stream (`1.198 s`, `prompt=23`, `completion=128`) and SSE stream (`0.653 s`, `TTFT 99.7 ms`, `64` chunks, `[DONE]`) both passed.
  - Two-host (`bf16-vllm-kunlun-oam-qwen06-two-host`) and 4/8-card single-host topologies still need live `r4` hardware validation on site.
- **2026-12-17 (`r3` history)**: `qwen/qwen3-0.6b` BF16 weights with FP16 compute on one 96 GiB P800 OAM returned correct streamed answers with and without seed 0, and passed both prompts on one 24 GiB VF.
