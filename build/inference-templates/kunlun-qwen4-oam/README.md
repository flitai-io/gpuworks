# Qwen4-35B-A3B FP8 on one P800 OAM

This recipe packages an optional schema 3 catalog archive (`qwen4-oam.tgz`,
`source: user`) for model `qwen/qwen4-35b-a3b` and spec
`fp8-vllm-kunlun-oam-qwen4-single-card`. It requires one 96 GiB P800 OAM
running Docker with the SWR XRE 5.0.21.46 vLLM 0.25.1 `r2` image.
The profile uses FP16 compute, TP1, PP1 and MTP3 with one active sequence.

## Image and digest verification

- **Image**: `swr.cn-southwest-2.myhuaweicloud.com/gpuworks/gpuworks-runner:xre5.0.21.46-vllm0.25.1-r2`
- **OCI manifest digest**: `sha256:9a4bc028df50a8e65ab74f6bc58cc77b69c32ec5537a052e4217d91d9b528aa0`
- **OCI config digest**: `sha256:a39a71380f695545ce61797b548de2a3758158ef9cb4b6df9f56fad2ecb03545`
- **Anonymous pull check**: verified on 2026-12-28 via unauthenticated OCI v2
  manifest `GET` and config/layer blob `HEAD` against Huawei SWR (`HTTP 200`).
  See the [xre runner image notes](../../runner-images/xre/README.md).

## Build and import

From the GPUWorks source root, pack the catalog and upload `qwen4-oam.tgz`
under **Inference templates → Import** (schema 3).

```sh
go run ./cmd/gpuworks-pack-catalog --catalog build/inference-templates/kunlun-qwen4-oam/catalog --output qwen4-oam.tgz
```

## Verification status

**Schema- and placement-verified only (simulated OAM nodes); live P800 OAM
hardware verification is pending.** Confirm startup, MTP3 graph capture, and
correct streaming output with the pinned `r2` image and checkpoint on a target
96 GiB P800 OAM host before production use.
