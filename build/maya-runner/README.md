# gpuworks-runner: Project Maya

These images are [Project Maya](https://github.com/mw00/project-maya) (MIT) at a release commit with one model
family's engine compiled for CUDA, the server's Python environment and a GPUWorks callable adapter as the entrypoint:

| Image | Engine | Model | CUDA, compiled architectures |
| --- | --- | --- | --- |
| `gpuworks/gpuworks-runner:cuda13.0-maya1.2.19-rN` | `maya-ds4` | DeepSeek-V4.1-Flash (vision tower and DSpark drafter included) | 13.0; `75;80;86;89;120` |
| `gpuworks/gpuworks-runner:cuda12.8-maya1.2.45-rN` | `maya-hy4` | Hy4.1-Flash (vision tower and DFly2.1 drafter included) | 12.8; `70;75;80;86;89;90;120` |

The matrix entries are `cuda13.0-maya1.2.19` and `cuda12.8-maya1.2.45` in
[../runner-images/matrix.yaml](../runner-images/matrix.yaml) (`catalog: false`: an image holds one model family's
engine, so inference templates reference it by `image` instead of the system image catalog).

The compile follows upstream's `docker/Dockerfile` (`docs/DOCKER.md`): `-DMAYA_ENABLE_CUDA=ON`,
`CMAKE_CUDA_ARCHITECTURES` as listed above (70 V100, 75 RTX 20 and T4, 80 A100, 86 RTX 30 and A-series, 89 RTX 40,
90 H100, 120 RTX 50 and PRO 6000),
`-DMAYA_NATIVE_EXPERTS=ON -DMAYA_PORTABLE=ON` (an AVX2 CPU baseline), llama.cpp at the commit `setup.py` pins. The
host needs an x86-64 CPU with AVX2 and, for the CUDA 13.0 image, an R580 driver or newer. `maya.py` setup does not run in the image (it needs
nvcc and calibrates); the adapter does the two steps the setup does non-interactively.

## Adapter

`/opt/maya/gpuworks-entrypoint.sh` (`gpuworks_adapter.py`) is started as

```
gpuworks-entrypoint.sh --model <model mount> --host <bind> --port <api port> --served-model-name <name> [options]
```

- The model mount is the repository `peasantsmith/DeepSeek-V4.1-Flash-1214-Maya-GGUF`: `Maya-XS/*.gguf`,
  `dspark/`, `vision/`.
- `--max-context N` (default 16384; aliases `--context`, `--context-length`, `--max-model-len`), `--parallel N`
  (1..8, default 1), `--dspark on|off|none` (default none; off and none do not load the drafter), `--vision on|off`
  (default on when `vision/` is there), `--api-key K`, `--state-dir D`.
- Any other `--flag [value]` goes to `maya-ds4` (`--vram-experts`, `--reserve-mib`, `--cpu-threads`, `--ssd-cache`,
  `--mmap-experts`, `--prefill-chunk`, ...) and replaces the adapter's own value of the same flag (`--tp`,
  `--threads`, `--cpu-threads`).
- CPU threads: when the container's cgroup CPU quota is below half the CPUs it can see, the adapter passes
  `--cpu-threads <quota>`; the engine would otherwise size its CPU lane from the visible CPUs and be throttled
  (single-stream decode on a 96 GB RTX 5090 with a 24-CPU quota and 208 visible CPUs: ~45 tok/s instead of ~146).
  With such a quota it also sets `MAYA_DS4_STREAM=0` (unless the container sets it), so no expert streams from RAM
  over PCIe: on a fresh state directory the engine otherwise kept streaming on and decoded 57–124 tok/s instead of
  93–172 on the same prompts.
- `--served-model-name` becomes the server's model name. The DeepSeek 1214 prompt encoder is selected by "1214" in
  that name (or the model folder, or the GGUF's `general.name`), so a name without it gets
  `deepseek-v4.1-flash-1214`.
- Steps: (1) `tools/ds4/pack_gguf.py` writes the pack (the engine's index of the model files; about a minute) under
  `$GPUWORKS_MAYA_STATE` (default `/var/cache/maya`), reused when the model files, the drafter/vision parts and the
  pack tool are unchanged; (2) the server's config JSON is written (no `gpu` key, which would override
  `CUDA_VISIBLE_DEVICES`); (3) `serve/server.py --engine maya --config ...` runs in the foreground. The server
  listens only after the engine prints READY, so `/health` answers once the model is loaded: give the template a long
  `start_timeout_sec`. The engine's log is followed to the container output.
- Memory: the engine pins the experts it keeps in RAM, so run with an unlimited memlock (`memlock_unlimited`).
  Mount a managed directory at `/var/cache/maya` to keep the pack and what the engine learns (expert profile, lane
  times) across container re-creation.
- Prometheus text is at `/metrics/prometheus` (`llamacpp:*` and `maya:*` names).

### Hy4.1-Flash

`gpuworks_hy4.py` holds what differs when the model mount has a `*-00001-of-00002.gguf` trunk of Hy4.1-Flash:

- The model is `peasantsmith/Hy4.1-Flash-Maya-GGUF`: one folder per size (`Maya-XS`, `Maya-XS-8GB`, ...) next to
  `Engram/`, `drafter/` and `vision/`. The repository is about 619 GB with every size, so a template mounts only the
  parts it needs, each at its own path: `--model` is one, and every `--part DIR` adds another. `--quant SIZE` picks the
  size folder when several are there.
- The adapter links the parts into one folder in the state directory under the names the engine expects and runs
  `tools/hy4/pack_gguf.py` on it; the mounts are only read.
- `--drafting auto|on|off|dfly2` (default off) replaces `--dspark`. With `auto` the engine measures at its first start
  whether the drafter pays on this machine.
- `Maya-XS-8GB` is the layout for cards of 8 to 12 GB; the adapter then adds upstream's small-card arguments unless the
  command line sets them.

`python3 -B build/maya-runner/test_adapter.py` and `python3 -B build/maya-runner/test_hy4.py` test the argument
handling, the config, the folder of links and the pack reuse offline.

## Build and publish

```sh
TAG=cuda13.0-maya1.2.19-r4
docker build -t gpuworks/gpuworks-runner:$TAG build/maya-runner

# or, for Hy4.1-Flash:
TAG=cuda12.8-maya1.2.45-r1
docker build -t gpuworks/gpuworks-runner:$TAG \
  --build-arg CUDA_DEVEL_VERSION=12.8.1 \
  --build-arg CUDA_RUNTIME_IMAGE=nvidia/cuda:12.8.1-base-ubuntu24.04 \
  --build-arg CUDA_LIBRARY_PACKAGES=libcublas-12-8 \
  --build-arg CUDA_ARCHITECTURES="70;75;80;86;89;90;120" \
  --build-arg RUNNER_BACKEND=cuda12.8 \
  --build-arg MAYA_VERSION=1.2.45 \
  --build-arg MAYA_COMMIT=db0d0a23bd89298e04249e95fef00c9a44aa09bc \
  --build-arg MAYA_ENGINES=maya-hy4 build/maya-runner

for ref in docker.io quay.io swr.cn-southwest-2.myhuaweicloud.com; do
  docker tag gpuworks/gpuworks-runner:$TAG $ref/gpuworks/gpuworks-runner:$TAG
  docker push $ref/gpuworks/gpuworks-runner:$TAG
done
```

The build compiles one engine for five to seven architectures (`--build-arg JOBS=N` sets the compile jobs: nvcc takes 2-4 GB
a job) and caches its objects with ccache in a BuildKit cache mount, so a changed adapter or recipe revision rebuilds
in minutes. The source is fetched by commit (`--build-arg MAYA_COMMIT=...` with the matching
`LLAMA_CPP_COMMIT` from that release's `setup.py`). After publishing, pin the digest in the matrix entry's `artifact`
and run `make image-manifest`.
