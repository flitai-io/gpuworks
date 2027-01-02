# DeepSeek-V4.1-Flash-1214 on a single eight-GPU H200 node

Use `fp4-callable-h200-1p1d-optimized` for the tuned launch. Select
`fp4-callable-h200-1p1d` explicitly to run the PD A baseline. Both start
one prefill group, one decode group and one router in a single instance. Four GPUs are assigned to each
group in the order selected by the scheduler. The router uses prefill for
KV usage and exposes the shared OpenAI endpoints.

Build both assets from the repository root with Python 3.10 or newer.

```sh
python3 -B build/inference-templates/deepseek-v41-h200-1p1d/pack_launcher.py
python3 -B build/inference-templates/deepseek-v41-h200-1p1d/pack_launcher.py --check
python3 -B -m unittest discover -s build/inference-templates/deepseek-v41-h200-1p1d
```

The packer writes `h200-1p1d-launcher.tar.gz` and
`h200-1p1d-optimized-launcher.tar.gz` under the 1214 model’s `assets/`
directory. Keep both hashes in `model.yaml` in sync.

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

## Runtime and first start

Use Docker with NVIDIA Container Toolkit to reproduce the managed H200
measurements. Check the node's active runtime in GPUWorks before deployment.
The optimized template was deployed on 2026-12-22 with the pinned image,
the default template arguments and read-only weights. Check the router
and both workers before sending traffic. Inspect the `resolved` event to
confirm the device groups, role arguments and ports.

The supervisor and the GPUWorks readiness check both allow 7,200 seconds
for startup. Tokenizer workers have 180 seconds to reply to Uvicorn's health
check during initialization. CUDA graph capture and DeepGEMM compilation can
take several minutes when the engine cache is empty. Keep a separate engine
cache for each deployment. New batch shapes can trigger more compilation
after the instance is ready.

On runveil in PRoot P1 mode, the launcher defaults the CPU thread pools to
four threads and copies CPU tensors inline while the shard readers remain
parallel. It checks the source digest for each role before placing its
modified loader in a private import directory. Explicit thread settings take
precedence. Docker uses the runner's original loader and thread settings.

## Optimized launcher

Only the second archive imports `tuning.py`. The adapter checks the pinned
sources and stages the following changes in a private directory under `/tmp`
inside the container. Persistent engine caches stay separate.

* Use 128-row tiles for large indexed expert projections. A narrower
  warp tile on the up projection and regular K traversal on selected
  down projections reduce the work spent combining partial products.
* Let decode use the runner's compact prefill helper for these TP4
  expert shapes. Preserve the 1,152 and 576 dimensions without expanding
  them to 1,280 and 640.
* Write UE8M0-rounded scales directly in the column-major FP32 layout
  required by Hopper DeepGEMM. The fast path checks the input layout,
  32 × 32 weight blocks and measured matrix shapes. It handles 2 to 384
  decode rows and full-chunk prefill projections. Other shapes keep the runner path.

PD A retains DSPARK block size 5. The optimized profile uses 4 on both workers.

Prefill also sorts Engram indices for a full 32,768-token CP4 chunk,
transfers the table bytes and exponents with two reduce-scatter calls,
and reconstructs the local rows. On first use, all four ranks compare
against the original lookup. Other chunk sizes retain the native path.

Use PD A to switch back to the original worker settings. The H20
launcher, image, model files and installed packages remain unchanged.
