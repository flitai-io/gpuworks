# Qwen3-0.6B parallel profiles for P800 OAM

This catalog contains the single-card, single-host multi-card and two-host BF16 trial profiles.
They use FP16 compute with the public XRE 5.0.21.46 vLLM 0.25.1 r1 image,
Docker, and 96 GiB P800 OAM cards. Cross-host runs require XDR and host RDMA.

From the GPUWorks source root, pack the catalog and upload it under
**Inference templates → Import** on a server that reads schema 4.

```sh
go run ./cmd/gpuworks-pack-catalog --catalog build/inference-templates/kunlun-oam-qwen06/catalog --output qwen06-oam.tgz
```

The deployment tests exercise these layouts on simulated OAM nodes.
Validate each whole-card topology with the actual image and weights on site.
