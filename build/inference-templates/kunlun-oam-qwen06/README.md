# Qwen3-0.6B parallel profiles for P800 OAM

This directory provides an optional schema 3 catalog archive (`qwen06-oam.tgz`,
`source: user`) for model `qwen/qwen3-0.6b` with three BF16 trial specs:

- `bf16-vllm-kunlun-oam-qwen06-single-card` (single-node, 1 GPU)
- `bf16-vllm-kunlun-oam-qwen06-single-host` (single-node, 2 / 4 / 8 GPUs)
- `bf16-vllm-kunlun-oam-qwen06-two-host` (two-node, 1 / 2 / 4 / 8 GPUs per host)

They use FP16 compute with the XRE 5.0.21.46 vLLM 0.25.1 `r3` image,
Docker, and 96 GiB P800 OAM cards. Cross-host runs require XDR and host RDMA.

## Image and digest verification

The default image is
`swr.cn-southwest-2.myhuaweicloud.com/gpuworks/gpuworks-runner:xre5.0.21.46-vllm0.25.1-r3`.

- **OCI manifest digest**: `sha256:04f52716db051578df03808f38f37a1012afbbea12579c31206777e69d9c9f3e`
- **OCI config digest**: `sha256:4b44e0318eb499db6e6f852bdcc9df1a5e7e2b039a575aac64628ae31d828308`
- **Anonymous pull check**: verified on 2026-12-28 via unauthenticated OCI v2
  manifest `GET` and config/layer blob `HEAD` against Huawei SWR (`HTTP 200`).

Confirm the pulled digest matches before deployment. For offline nodes, load
the verified image and tag it with the same SWR reference. See the
[xre runner image notes](../../runner-images/xre/README.md). Existing site
profiles retain their saved image; select `r3` explicitly when using a saved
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

On 2026-12-17, `qwen/qwen3-0.6b` BF16 weights with FP16 compute on one
96 GiB P800 OAM returned correct streamed answers with and without
seed 0. The same `r3` image passed both prompts on one 24 GiB VF.
These checks used the Web image override. Multi-card
(`bf16-vllm-kunlun-oam-qwen06-single-host`) and two-host
(`bf16-vllm-kunlun-oam-qwen06-two-host`) profiles still need `r3` hardware
validation.
