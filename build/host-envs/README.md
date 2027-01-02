# Environment packages

Engines on macOS nodes run as host processes (the agent's `host` runtime driver), because a Linux
container on macOS runs in a VM without the Metal GPU. What a deployment names as its image is an
**environment package**: an OCI image, built for `darwin/arm64`, whose files are a relocatable
root the agent unpacks once per manifest and starts the engine from.

`build.sh` builds one on Linux; no Mac or container daemon is needed:

```bash
build/host-envs/build.sh vllm-metal 0.31.0 r2 vllm-metal.tar
crane push vllm-metal.tar <registry>/gpuworks/gpuworks-runner:metal15.0-vllm0.31.0-r2
```

The revision is the one the runner matrix records for the package
(`build/runner-images/matrix.yaml`, `builder: host-env`); it is given on every
build so a changed recipe never reuses a published tag.

Engines: `vllm-metal` (version = its GitHub release), `mlx-vlm` and `mlx-audio` (PyPI versions),
`llama.cpp` (its `bNNNNN` build; upstream's macOS release, native code with no Python), `llama-omni`
(OpenBMB's `llama.cpp-omni` macOS 15+ arm64 Metal build + our native Go OpenAI Realtime/Chat bridge,
no Python), and `splash` (its GitHub release; incoai/splash's macOS runtime archive, checked against
the SHA-256 `build.sh` pins).
When a model needs mlx-vlm code merged after its latest PyPI release, `GPUWORKS_HOSTENV_COMMIT=<40-hex sha>`
builds the wheel from that upstream commit instead; the version is then the PEP 440 development version the
matrix names the package by (`0.8.1.dev20261121`), and `/gpuworks-env.json` records the commit.
When a vllm-metal release pins mlx-lm to an upstream commit instead of a PyPI release, `build.sh` builds
that commit's wheel itself; its version is `MLX_LM_DEV_VERSION` plus the commit.
Splash's runtime is built for macOS 26.4 and M3 or newer GPUs, so its package is tagged `metal26.4-…`
(`SPLASH_MACOS_TARGET`); every other package runs on the platform's minimum, macOS 15.
Packages the inference templates use are published as `gpuworks/gpuworks-runner:metal<minimum macOS>-<engine><version>-rN`
in every registry the catalog lists (Docker Hub, quay.io, SWR, registry.zstack.ai), like the Linux runners.

## Layout

| Path | Content |
|---|---|
| `/python` | python-build-standalone CPython for `aarch64-apple-darwin`; the engine and its dependencies are installed into its own `site-packages`, so there is no venv. Absent from the llama.cpp package; in the Splash package it is the CPython 3.13 Splash's release ships |
| `/bin/<launcher>` | `exec python3 -m <module> "$@"`: `vllm`, `mlx_vlm.server` and `gpuworks-mlx-vlm`, `mlx_audio.server` and `gpuworks-mlx-audio` (the serve adapters in `adapters/`, which pin the instance to its `--model`). The llama.cpp package has upstream's `llama-server` and its dylibs here instead; the `llama-omni` package has `llama-omni-server`, its relocatable dylibs (embedded Metal 3/4 shaders), and the native Go OpenAI bridge `gpuworks-llama-omni` (from `llama-omni-bridge/`); the Splash package has `splash`, which runs the release's launcher (`/install/launcher.py`) beside its `/engine`, `/server` and `release.json` |
| `/vllm-workspace/examples` | vllm-metal only: vLLM's bundled chat templates, in the working directory the Linux runners use |
| `/gpuworks-env.json` | what was built: engine, version, upstream commit (when built from one), Python, minimum macOS |

The image config sets `PATH=/bin:/python/bin:/usr/bin:/bin` and `PYTHONNOUSERSITE=1` (`PATH=/bin:/usr/bin:/bin`
for llama.cpp and llama-omni), and the labels `ai.gpuworks.host-env.engine` / `ai.gpuworks.host-env.version`.

The adapters' tests run with `make test-unit` (`python3 -m unittest` in `adapters/`).

## Contract with the agent

- Absolute paths in the package mean paths inside it, as in a container. The agent re-roots absolute
  symlinks and a venv's `pyvenv.cfg` on unpack, and translates the package paths a launch names (argv,
  environment, `PATH`, working directory) to the unpacked root. Mount targets (`/model`) become their
  host sources.
- A package must not need the network at run time. Optional dependencies a model imports on first use
  are installed at build time (mlx-audio's `misaki[en]` and spaCy model); undeclared ones are added
  (vllm-metal's `gguf`).
- The agent gives each instance its own `HOME` and `TMPDIR`, a per-package cache (`XDG_CACHE_HOME`,
  `TORCHINDUCTOR_CACHE_DIR`), and none of the agent's `PATH`, `DYLD_*` or Python variables.
- Inputs are pinned in `build.sh` (Python build, uv, minimum macOS); the layer is built with sorted
  entries, root ownership and a fixed mtime so equal inputs give an equal layer.

The design and the measurements behind it: `artifacts/work/2026-10-13-apple-silicon-nodes/`.
