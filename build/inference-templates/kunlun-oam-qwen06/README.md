# Qwen3-0.6B parallel profiles for P800 OAM

This catalog contains the single-card, single-host multi-card and two-host BF16 trial profiles.
They use FP16 compute with the XRE 5.0.21.46 vLLM 0.25.1 r3 image,
Docker, and 96 GiB P800 OAM cards. Cross-host runs require XDR and host RDMA.

The default image is `swr.cn-southwest-2.myhuaweicloud.com/gpuworks/gpuworks-runner:xre5.0.21.46-vllm0.25.1-r3`. Confirm its release digest before pulling. For offline nodes, load the verified image and tag it with the same SWR reference. See the [shared image recipe](../kunlun-oam-docker-vf/README.md). Existing site profiles retain their saved image. Select r3 explicitly when using a saved profile.

From the GPUWorks source root, pack the catalog and upload it under
**Inference templates → Import** on a server that reads schema 4.

```sh
go run ./cmd/gpuworks-pack-catalog --catalog build/inference-templates/kunlun-oam-qwen06/catalog --output qwen06-oam.tgz
```

The deployment tests exercise these layouts on simulated OAM nodes.
Validate each whole-card topology with the actual image and weights on site.

On 2026-12-17, Qwen3-0.6B BF16 weights with FP16 compute on one
96 GiB P800 OAM returned correct streamed answers with and without
seed 0. The same r3 image passed both prompts on one 24 GiB VF.
These checks used the Web image override. Multi-card and two-host
profiles still need r3 hardware validation.
