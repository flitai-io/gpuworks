# DeepSeek-V4.1-Flash-1214 on a single eight-GPU H200 node

`fp4-callable-h200-1p1d` runs one prefill worker group, one decode worker
group and one router in a single instance. Four GPUs are assigned to each
group in the order selected by the scheduler. The router uses prefill for
KV usage and exposes the shared OpenAI endpoints.

Build the asset from the repository root with Python 3.10 or newer.

```sh
python3 -B build/inference-templates/deepseek-v41-h200-1p1d/pack_launcher.py
python3 -B build/inference-templates/deepseek-v41-h200-1p1d/pack_launcher.py --check
python3 -B -m unittest discover -s build/inference-templates/deepseek-v41-h200-1p1d
```

Output is `internal/server/inferencecatalog/seed/catalog/models/deepseek-ai/deepseek-v4.1-flash-1214/assets/h200-1p1d-launcher.tar.gz`.
The packer reuses the H20 router, supervisor, admission, protocol and
command builder. The H200 adapter maps the eight selected UUIDs to PCI
bus order for SGLang custom all-reduce. In the pinned runner, the TP4
prefill W13 projection has 1,152 output columns. A 256-column tile would
overrun the final block. Only this shape uses the 128-column fallback.
The adapter verifies the original SM90 source and prepares a private
Humming copy for the lifetime of the instance. The model and installed
packages stay read-only.

Tested on 2026-12-21 with 8 × H200 SXM, NVSwitch, two NUMA nodes and
2 TiB of RAM. Both groups put Engram tables in host RAM. Keep all eight
cards free and expose only those cards to the container. The image is
`gpuworks/gpuworks-runner:cuda13.0-sglang0.5.23.dsv41.h20-r2@sha256:4f3a3ab324f7be989d2a111c29f061ea0385dc9b67367df541760e3a4ee8cad6`.
The 1214 weights and the H200 profile are selected by the template.
