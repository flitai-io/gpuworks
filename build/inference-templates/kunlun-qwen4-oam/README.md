# Qwen4-35B-A3B FP8 on one P800 OAM

This recipe packages the single-card trial profile for the original
Qwen4-35B-A3B-FP8 checkpoint. It requires one 96 GiB P800 OAM running
Docker with the XRE 5.0.21.46 vLLM 0.25.1 r2 image on SWR.
The profile uses FP16 compute, TP1, PP1 and MTP3 with one active sequence.

From the GPUWorks source root, pack the catalog and upload it under
**Inference templates → Import** on a server that reads schema 4.

```sh
go run ./cmd/gpuworks-pack-catalog --catalog build/inference-templates/kunlun-qwen4-oam/catalog --output qwen4-oam.tgz
```

The import and rank checks use simulated OAM nodes. Confirm correct
streaming with the selected r2 image and pinned checkpoint on the target host.
