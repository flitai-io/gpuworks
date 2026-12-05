# Inference image recipes and upstream sources

This guide describes how GPUWorks prepares runner images and host packages from upstream inputs, and how to distinguish revisions of the same engine. The matrix defines each tier's inputs, architectures, component assertions and catalog visibility. Deployments obtain model weights separately.

[matrix.yaml](../../build/runner-images/matrix.yaml) · [Runner README](../../build/runner-images/README.md) · [verify.sh](../../build/runner-images/verify.sh) · [catalog-seed.json](../../internal/server/imagecatalog/catalog-seed.json)

## Reading the sources

- **Matrix builds** use `base` and `backend/Dockerfile.<engine>`. Without an override, the matrix defaults to `linux/amd64` and `linux/arm64`. An upstream tag is a recipe input. Reproducing an existing artifact requires the original platform digest.
- **Prebuilt artifacts** are distributed unchanged from the index or platform digest pinned in `artifact`. The upstream input column describes the original parent. The matrix holds the complete finished-artifact reference. The table calls out parents that cannot be verified from the public recipe.
- **Host environments** use `build/host-envs/build.sh`. `catalog: false` excludes a release. The generator selects current versions by engine, framework tier, chip variant and architecture, while retaining older versions referenced by built-in templates. Entries marked `manual_only: true` appear as manual choices. Catalog entries, registry tags, component checks, hardware inference and Web acceptance each have their own evidence.

Release labels use the current tags in `swr.cn-southwest-2.myhuaweicloud.com/gpuworks/gpuworks-runner`. Matrix-only build names and historical test candidates are marked where applicable. Use the matrix ID with `build.sh --only`.

The tables cover all 62 matrix entries. `amd64` and `arm64` mean Linux unless marked macOS.

## NVIDIA CUDA

Standard CUDA vLLM keeps the upstream driver ABI. CUDA SGLang inherits Diffusion from the upstream base and asserts its availability at the end of the build. V100 has its own SM70 engine.

| Runner tag | Platforms | Upstream input | GPUWorks changes |
|---|---|---|---|
| `cuda13.0-vllm0.30.0-r4` | amd64, arm64 | `vllm/vllm-openai:v0.30.0` | Preserves upstream CUDA, Torch and Mooncake. Adds diagnostics, DP/Ray port and Mooncake metrics patches, plus `decord2==3.4.0` and `moviepy==2.2.1` for ERNIE video input. |
| `cuda13.0-vllm0.33.0-r1` | amd64 | `vllm/vllm-openai:v0.33.0` | Prebuilt amd64. Preserves base Mooncake and adds decord2 and MoviePy. |
| `cuda13.0-vllm0.34.0-r1` | amd64 | `vllm/vllm-openai:v0.34.0` | Prebuilt amd64. Preserves base Mooncake CUDA 13 and adds decord2 and MoviePy. See the separately published arm64 artifact below. |
| `cuda13.0-vllm-omni0.30.0-r4` | amd64, arm64 | `vllm/vllm-openai:v0.30.0` | Installs Omni 0.30.0, constrains Transformers `<5.15` and Accelerate `1.12.0`, adds the IndexTTS frontend and VoxCPM, and fixes reference-audio device placement. The ARM frontend omits `tn`. |
| `cuda13.0-vllm-omni0.32.0-r2` | amd64, arm64 | `vllm/vllm-omni:v0.32.0` | Prebuilt for both architectures. Starts from the complete upstream Omni image, adds the runner contract, IndexTTS frontend and VoxCPM, and sanitizes historical build files in r2. |
| `cuda13.0-vllm-omni0.34.0-r1` | amd64 | `vllm/vllm-openai:v0.34.0` | Matrix builds amd64. Installs Omni 0.34 with Accelerate, Transformers and Diffusers constraints, aligns OpenTelemetry at 1.45.2 and the two OpenCV distributions, and applies the compatible patches. The separate two-platform artifact uses a different recipe. |
| `cuda13.0-sglang0.5.21-r2` | amd64, arm64 | `lmsysorg/sglang:v0.5.21-cu130` | Inherits Diffusion and the CUDA/PyTorch ABI from the base, adds audits and diagnostic tools, and asserts Diffusion requirements at the end of the build. |
| `cuda13.0-sglang0.5.23-r2` | amd64, arm64 | `lmsysorg/sglang` | Prebuilt for both architectures. Preserves native Diffusion and upstream acceleration dependencies. r2 rewrites the historical layers containing SSH host keys. Outside the default catalog (GWKS-505). |
| `cuda12.9-vllm0.31.0-r2` | amd64, arm64 | `vllm/vllm-openai:v0.31.0-cu129` | Preserves official cu129 Torch/NCCL and replaces torchcodec with `torchcodec==0.16.0+cu129` from the official wheel index. Applies Mooncake metrics and declares the DP/Ray port patch inapplicable. |
| `cuda12.9-sglang0.5.18-r2` | amd64, arm64 | `lmsysorg/sglang:v0.5.18-cu129` | Inherits Diffusion and the cu129 dependencies from the base, with a final Diffusion requirements check. |
| `cuda12.8-v100-vllm1cat1.5.1-r1` | amd64 | `nvidia/cuda:12.8.1-devel-ubuntu24.04` | Installs pinned 1Cat 1.5.1 and Torch `2.10.0+cu128` on the NVIDIA devel base and retains nvcc for SM70 inference JIT. (manual selection only) |
| `cuda12.8-v100-vllm1cat1.5.3-r1-linux-amd64` | amd64 | `nvidia/cuda:12.8.1-devel-ubuntu24.04` | Uses the SM70 recipe with a separately pinned 1Cat `1.5.3+cu128` wheel. Kept as a compatibility candidate in the matrix. (outside default catalog) |
| `cuda12.8-systemone1.0-r1` | amd64 | `docker.io/library/ubuntu:24.04` | Uses cu128 wheels on Ubuntu 24.04 for CUDA userspace, pins Torch 2.9.1, Transformers 5.14.1 and Laya 0.4.31, and serves through a callable adapter. (manual selection only) |
| `cuda13.0-strata0.1.38-r5` | amd64 | `swr.cn-southwest-2.myhuaweicloud.com/gpuworks/strata@sha256:91e52d2b90644025682f5c35d45f7c13d1471c31ad32274f32af7646f37f354e` | Uses the upstream Strata artifact and adds PLE GGUF path handling, `direct`/`mmap`/`ram` selection and model linking. Prebuilt release, manual selection only. |
| `cuda12.8-sglang0.5.9-r1` | amd64, arm64 | Historical artifact, parent unverified | The matrix pins the two-platform SWR artifact and preserves its published layers. |
| `cuda12.8-vllm0.17.1-r1` | amd64, arm64 | Historical artifact, parent unverified | The matrix pins the two-platform SWR artifact and preserves its published layers. |
| `cuda12.9-sglang0.5.19-r1` | amd64, arm64 | Historical artifact, parent unverified | The matrix pins the two-platform SWR artifact and preserves its published layers. |

## Huawei Ascend CANN

910B, A3, 310P and 950 select distinct upstream flavors. The CANN wrappers source the environment even when the engine CLI is invoked directly. Tiers with `ASCEND_VLLM_RELOAD_CONFIG_PATCH=1` also fix quantized L2 wake-up; check the matrix for applicability.

| Runner tag | Platforms | Upstream input | GPUWorks changes |
|---|---|---|---|
| `cann9.1-910b-vllm0.26.0rc1-r2` | amd64, arm64 | `quay.io/ascend/vllm-ascend:v0.26.0rc1` | Keeps native CANN, Torch NPU and the matching chip adaptation. Adds the CANN CLI environment, audio dependencies and NPU Mooncake. |
| `cann9.1-a3-vllm0.26.0rc1-r2` | amd64, arm64 | `quay.io/ascend/vllm-ascend:v0.26.0rc1-a3` | Keeps native CANN, Torch NPU and the matching chip adaptation. Adds the CANN CLI environment, audio dependencies and NPU Mooncake. |
| `cann9.1-910b-vllm0.27.1rc1-r2` | amd64, arm64 | `quay.io/ascend/vllm-ascend:v0.27.1rc1` | Keeps native CANN, Torch NPU and the matching chip adaptation. Adds the CANN CLI environment, audio dependencies and NPU Mooncake. |
| `cann9.1-a3-vllm0.27.1rc1-r2` | amd64, arm64 | `quay.io/ascend/vllm-ascend:v0.27.1rc1-a3` | Keeps native CANN, Torch NPU and the matching chip adaptation. Adds the CANN CLI environment, audio dependencies and NPU Mooncake. |
| `cann9.1-310p-vllm0.27.1rc1-r3` | amd64, arm64 | `quay.io/ascend/vllm-ascend:v0.27.1rc1-310p` | Adds the CANN CLI environment and audio dependencies to the native Ascend stack. Declares Triton stub cleanup, uses FP16 at deployment and skips Mooncake. |
| `cann9.1-950-vllm0.27.1rc1-r2` | amd64, arm64 | `quay.io/ascend/vllm-ascend:v0.27.1rc1-a5` | Keeps native CANN, Torch NPU and the A5 adaptation. Adds the CANN CLI environment, audio dependencies and NPU Mooncake. |
| `cann9.2-910b-vllm0.30.0rc2-r1` | amd64, arm64 | `quay.io/ascend/vllm-ascend:v0.30.0rc2` | Keeps native CANN, Torch NPU and the matching chip adaptation. Adds the CANN CLI environment, audio dependencies and NPU Mooncake. |
| `cann9.2-a3-vllm0.30.0rc2-r1` | amd64, arm64 | `quay.io/ascend/vllm-ascend:v0.30.0rc2-a3` | Keeps native CANN, Torch NPU and the matching chip adaptation. Adds the CANN CLI environment, audio dependencies and NPU Mooncake. |
| `cann9.2-910b-vllm0.30.0-r1` | amd64, arm64 | `quay.io/ascend/vllm-ascend:v0.30.0` | Prebuilt on both architectures. Keeps CANN 9.2.1, vLLM/Ascend 0.30.0 and vendor Mooncake. Adds the CANN CLI environment, audio dependencies and component checks. |
| `cann9.2-a3-vllm0.30.0-r1` | amd64, arm64 | `quay.io/ascend/vllm-ascend:v0.30.0-a3` | Prebuilt on both architectures. Keeps CANN 9.2.1, vLLM/Ascend 0.30.0 and vendor Mooncake. Adds the CANN CLI environment, audio dependencies and component checks. |
| `cann9.2-910b-vllm0.32.0rc1-r1` | amd64, arm64 | `quay.io/ascend/vllm-ascend:v0.32.0rc1` | Prebuilt on both architectures. CANN 9.2.1, vLLM core 0.32.0 and Ascend plugin 0.32.0rc1. Preserves vendor Mooncake and adds the CANN CLI environment and dependency audit. |
| `cann9.2-a3-vllm0.32.0rc1-r1` | amd64, arm64 | `quay.io/ascend/vllm-ascend:v0.32.0rc1-a3` | Prebuilt on both architectures. CANN 9.2.1, vLLM core 0.32.0 and Ascend plugin 0.32.0rc1. Preserves vendor Mooncake and adds the CANN CLI environment and dependency audit. |
| `cann9.2-950-vllm0.30.0rc2-r1` | amd64, arm64 | `quay.io/ascend/vllm-ascend:v0.30.0rc2-a5` | Keeps native CANN, Torch NPU and the A5 adaptation. Adds the CANN CLI environment, audio dependencies and NPU Mooncake. |
| `cann9.2-310p-vllm0.30.0rc2-r1` | amd64, arm64 | `quay.io/ascend/vllm-ascend:v0.30.0rc2-310p` | Adds the CANN CLI environment and audio dependencies to the native Ascend stack. Declares Triton stub cleanup, uses FP16 at deployment and skips Mooncake. |
| `cann9.1-910b-vllm-omni0.30.0-r3` | amd64, arm64 | `quay.io/ascend/vllm-omni:v0.30.0` | Uses upstream NPU Omni (0.30.0). Adds the CANN startup environment, audio dependencies and applicable Omni patches. Uninstalls NPU Mooncake for Qwen3-TTS compatibility. |
| `cann9.1-a3-vllm-omni0.30.0-r3` | amd64, arm64 | `quay.io/ascend/vllm-omni:v0.30.0-a3` | Uses upstream NPU Omni (0.30.0). Adds the CANN startup environment, audio dependencies and applicable Omni patches. Uninstalls NPU Mooncake for Qwen3-TTS compatibility. |
| `cann9.1-950-vllm-omni0.30.0-r3` | amd64, arm64 | `quay.io/ascend/vllm-omni:v0.30.0-a5` | Uses upstream NPU Omni (0.30.0). Adds the CANN startup environment, audio dependencies and applicable Omni patches. Uninstalls NPU Mooncake for Qwen3-TTS compatibility. |
| `cann9.0-910b-vllm-omni0.23.0rc1-r1` | amd64, arm64 | `quay.io/ascend/vllm-omni:v0.23.0rc1` | Uses upstream NPU Omni (installed version 0.23.0rc2.dev147). Adds the CANN startup environment, audio dependencies and applicable Omni patches. Uninstalls NPU Mooncake for Qwen3-TTS compatibility. |
| `cann9.0-a3-vllm-omni0.23.0rc1-r1` | amd64, arm64 | `quay.io/ascend/vllm-omni:v0.23.0rc1-a3` | Uses upstream NPU Omni (installed version 0.23.0rc2.dev147). Adds the CANN startup environment, audio dependencies and applicable Omni patches. Uninstalls NPU Mooncake for Qwen3-TTS compatibility. |
| `cann9.0-910b-sglang0.5.18-r2` | amd64, arm64 | `quay.io/ascend/sglang:v0.5.18-cann9.0.0-910b` | Keeps CANN, Torch NPU and vendor operators and sets up the CANN CLI environment. Checks `diffusers`, `cv2`, `soundfile` and `librosa` individually, installs missing packages with pip, then verifies imports. |
| `cann9.0-a3-sglang0.5.18-r2` | amd64, arm64 | `quay.io/ascend/sglang:v0.5.18-cann9.0.0-a3` | Keeps CANN, Torch NPU and vendor operators and sets up the CANN CLI environment. Checks `diffusers`, `cv2`, `soundfile` and `librosa` individually, installs missing packages with pip, then verifies imports. |
| `cann9.1-a3-sglang0.5.23-r1` | amd64, arm64 | `quay.io/ascend/sglang:v0.5.23-cann9.1.0-a3` | Retains CANN, Torch NPU and vendor operators, adds the CANN CLI environment and checks Diffusion dependencies. Promotes a two-platform artifact. |
| `cann8.5-910b-vllm0.18.0-r2` | amd64, arm64 | `quay.io/ascend/vllm-ascend:v0.18.0` | Keeps the CANN 8.5 compatibility stack and adds the startup environment, audio dependencies and checks. Mooncake is optional at verification. |
| `cann8.5-910b-sglang0.5.12.post1-r2` | amd64, arm64 | `quay.io/ascend/sglang:v0.5.12.post1-cann8.5.0-910b` | Keeps CANN, Torch NPU and vendor operators and sets up the CANN CLI environment. Checks `diffusers`, `cv2`, `soundfile` and `librosa` individually, installs missing packages with pip, then verifies imports. |
| `cann8.5-a3-sglang0.5.12.post1-r2` | amd64, arm64 | `quay.io/ascend/sglang:v0.5.12.post1-cann8.5.0-a3` | Keeps CANN, Torch NPU and vendor operators and sets up the CANN CLI environment. Checks `diffusers`, `cv2`, `soundfile` and `librosa` individually, installs missing packages with pip, then verifies imports. |
| `cann8.5-vllm0.18.0-r1` | amd64, arm64 | Historical artifact, parent unverified | The matrix pins the two-platform SWR artifact and preserves its published layers. |
| `cann9.0-sglang0.5.18-r1` | amd64, arm64 | Historical artifact, parent unverified | The matrix pins the two-platform SWR artifact and preserves its published layers. |
| `cann9.1-vllm0.23.0-r1` | amd64, arm64 | Historical artifact, parent unverified | The matrix pins the two-platform SWR artifact and preserves its published layers. |

## Hygon DTK

SourceFind provides the Hygon inputs for these recipes. They keep native HCU operators, prepare the base history first, then add the runner and checking layers.

| Runner tag | Platforms | Upstream input | GPUWorks changes |
|---|---|---|---|
| `dtk26.04-vllm0.18.1-r2` | amd64 | `harbor.sourcefind.cn:5443/dcu/admin/base/vllm:0.18.1-ubuntu22.04-dtk26.04-py3.10` | Keeps Hygon vLLM/HCU, sanitizes upstream build history and adds the vendor pre-start patch tool, audio dependencies and constrained Diffusers 0.38.0. |
| `dtk26.04-vllm0.21.0-r4` | amd64 | `harbor.sourcefind.cn:5443/dcu/admin/base/vllm:0.21.0-ubuntu22.04-dtk2604-py3.10` | Keeps HCU and vendor Mooncake. Four GPUWorks patches cover failed PD pulls, hybrid GDN KV, recomputation after failed loads and the zeroing race. |
| `dtk26.04-sglang0.5.12-r2` | amd64 | `harbor.sourcefind.cn:5443/dcu/admin/base/sglang:0.5.12-ubuntu22.04-dtk2604-py3.10` | Preserves native Hygon SGLang operators and adds matching Diffusion and auditing. Deployment sets `--page-size 64` for FA3. |

## T-Head HGGC

`asllm:2.0.0-vanilla` is the build-local label for the vendor ASLLM tar. Both engines share the prepared base.

| Runner tag | Platforms | Upstream input | GPUWorks changes |
|---|---|---|---|
| `hggc13.0-vllm0.23.0-r2` | amd64 | `asllm:2.0.0-vanilla` | Reuses ASLLM's engines, HGGC, Omni and Mooncake. Sanitizes base history, adds tools and tini, and removes `BASH_ENV` auto-start and internal package indexes. |
| `hggc13.0-sglang0.5.13-r3` | amd64 | `asllm:2.0.0-vanilla` | Shares ASLLM userspace and history handling with the vLLM tier. r3 adds same-host IPC PD patches activated by deployment environment variables. |
| `hggc13.0-vllm0.34.0-r1` | amd64 | `flytiger-eco/vllm-for-sail` | SAIL HGGC/SAIL 2.2.1 nightly built from vLLM 0.34.0 source. Preserves the wheel's SAIL development version and adds runtime contract, dependency and history checks. |
| `hggc13.0-sglang0.5.23-r1` | amd64 | `flytiger-eco/sglang-for-sail` | SAIL project's 0.5.23 PPU build. Retains HGGC/SAIL, target-specific wheels and the engine entrypoint, adding the runner contract and audits. |

## AMD ROCm

ROCm gfx targets and wheel ABIs are properties of each base and cannot be inherited from another chip's build.

| Runner tag | Platforms | Upstream input | GPUWorks changes |
|---|---|---|---|
| `rocm7.2.3-vllm0.30.0-r1` | amd64 | `vllm/vllm-openai-rocm@sha256:2e7da1ad1c66836802072588adea75f9f4991da5f9545b4318e91d422c22ce6a` | Preserves upstream ROCm, Torch and compiled targets. Uses APT to remove system GI packages and their dependents with an incompatible Python 3.12 ABI, records the removals, and checks retained components. [vLLM preparation script](../../build/runner-images/rocm/prepare.py) |
| `rocm7.2.0-sglang0.5.21-r1` (matrix recipe only) | amd64 | `lmsysorg/sglang@sha256:0534eb382626ef55ace8be24f7d81cc6eb7451acac8a5727848397a5e9309d91` | Pinned MI300X/gfx942 candidate. Preserves ROCm and upstream kernels, replaces the pinned `apache-tvm-ffi` wheel, and builds separate CPU and ROCm DLPack addons for the base Torch. (outside default catalog) [SGLang preparation script](../../build/runner-images/rocm/prepare_sglang.py) |

## Kunlun XRE

The matrix promotes a vendor-native XRE vLLM artifact and the separate FlagOS-based SGLang r2. The earlier SGLang r1 is listed below.

| Runner tag | Platforms | Upstream input | GPUWorks changes |
|---|---|---|---|
| `xre5.0.21.46-vllm0.25.1-r1` | amd64 | Public recipe pins the artifact OCI digest; parent is not pinned publicly | Promotes the verified runner unchanged, with `/opt/vllm025-venv/bin/vllm`, native XRE/BKCL, RDMA userspace and PP/DP fixes. The public matrix pins the finished artifact. |
| `xre5.37.1.0-sglang0.5.18-r2` | amd64 | `harbor.baai.ac.cn/flagos-base/flagos-base-kunlunxin-xre5.37.1:2.1.2` | Same FlagOS base and components, separate artifact `566e916cfe99…`. The matrix promotes this exact r2 artifact. |

## Apple Metal host packages

Metal entries distribute Apple silicon host environments built from Python packages, source commits or macOS binaries.

| Runner tag | Platforms | Upstream input | GPUWorks changes |
|---|---|---|---|
| `metal15.0-vllm0.31.0-r2` | macOS arm64 | `vllm-metal==0.31.0` | Host package with vLLM-Metal 0.31.0, matching CPU core and MLX. r2 includes upstream Jinja templates and the `/vllm-workspace` convention. |
| `metal15.0-mlx-vlm0.7.8-r2` | macOS arm64 | `mlx-vlm==0.7.8` | MLX-VLM Python package plus a host adapter. r2 fixes streaming truncation. |
| `metal15.0-mlx-vlm0.8.1.dev20261121-r1` | macOS arm64 | `Blaizzy/mlx-vlm@f1618d6d52be4ef25d3fe65270f7528a59c55df3` | Pins upstream `f1618d6` for Inkling 2 Mini. The host adapter restores the requested model name. |
| `metal15.0-mlx-audio0.5.9-r1` | macOS arm64 | `mlx-audio==0.5.9` | Adds `webrtcvad-wheels`, English frontend resources and a `/health` entry point that preloads the model. |
| `metal15.0-llama.cpp-b11617-r1` | macOS arm64 | `ggml-org/llama.cpp@b11617` | Packages upstream macOS arm64 `llama-server` and dylibs with the Metal shaders, for Qwen3.8-Flash-Next. |
| `metal15.0-llama.cpp-b12631-r1` | macOS arm64 | `ggml-org/llama.cpp@b12631` | Packages the distinct upstream b12631 binaries for Inkling 2 Mini, including the recurrent-layer expert-scale fix. |

## Known artifacts outside the matrix

These artifacts have separate origin and recipe evidence. Registries can also contain aliases migrated from older tags. A matching tag stem does not establish a shared upstream base.

| Artifact tag or platform family | Upstream input | Build differences |
|---|---|---|
| `cuda13.0-vllm0.34.0-r1-arm64` | `vllm/vllm-openai:v0.34.0` | Independent upstream ARM input and runner build with decord2 and MoviePy, retaining CUDA 13 Mooncake. Platform artifact digest starts with `c9f2bd41d5ca`. |
| `cuda13.0-vllm-omni0.34.0-r2` | `vllm/vllm-omni:v0.34.0` | Separate two-platform distribution. Preserves upstream LMCache and cuDNN runtime configuration, sanitizes upstream source layers and adds the runner contract. Index `sha256:dbd6522998b49fb35d5813200734a6c1fcb4a4992cb5bf098c195dccff202373`. |
| `cann9.1-910b-vllm-omni0.32.0-r2-linux-amd64` / `cann9.1-a3-vllm-omni0.32.0-r2-linux-amd64` | `quay.io/ascend/vllm-omni` | SWR provides both amd64 variants. The arm64 artifacts remain in the historical records below. This recipe preserves CANN 9.1, upstream NPU Omni and Mooncake NPU 0.3.11.post1 for this revision, adds a runner contract and sanitizes historical files. The matrix's 0.30.0 Omni recipe has its own Mooncake policy. |
| `rocm10.0-vllm0.33.0-r2-linux-amd64` | `vllm/vllm-openai-rocm:v0.33.0` | TheRock line. Preserves ROCm/Torch and removes system GI packages conflicting with the Python 3.12 environment. |
| `rocm7.2-vllm0.33.0-r2-linux-amd64` | `vllm/vllm-openai-rocm:v0.33.0-rocm72` | Independent ROCm 7.2 base with the same GI cleanup. Torch and AITER build targets are checked separately. |
| `rocm10.0-sglang0.5.23-mi30x-r3-linux-amd64` | `lmsysorg/sglang:v0.5.23-rocm10-mi30x` | Adds a gfx942 Torch ABI addon, TVM FFI and DLPack, retains upstream Triton, TileLang and SGLang kernels, and sanitizes historical layers. |
| `rocm10.0-sglang0.5.23-mi35x-r3-linux-amd64` | `lmsysorg/sglang:v0.5.23-rocm10-mi35x` | Builds the corresponding Torch addon separately for gfx950, adds TVM FFI/DLPack and sanitizes historical layers. |
| `xre5.37.1.0-sglang0.5.18-r1` | `harbor.baai.ac.cn/flagos-base/flagos-base-kunlunxin-xre5.37.1:2.1.2` | FlagOS XRE base with a `/flagos` environment, FlagGems 5.3.5, FlagTree and FlagOS plugin. Artifact `70bc64dbbcb0…`. |

[vLLM Omni CUDA Dockerfile](https://github.com/vllm-project/vllm-omni/blob/06a28821a7f72bdb436c3df656b10f67fded0846/docker/Dockerfile.cuda) · [Ascend 0.32.0rc1](https://github.com/vllm-project/vllm-ascend/releases/tag/v0.32.0rc1) · [vLLM for SAIL](https://github.com/flytiger-eco/vllm-for-sail) · [SGLang for SAIL](https://github.com/flytiger-eco/sglang-for-sail) · [FlagOS build-infra](https://github.com/flagos-ai/build-infra)

### Historical tags and FlagOS

The matrix's `legacy_tags` records historical publication names and naming exceptions. It does not assign a Dockerfile or official parent to each one. To trace a legacy tag, read the registry manifest, match the platform artifact digest, and then recover build inputs and patches. If the only evidence is a candidate tag, an old catalog entry or an adjacent recipe, leave the parent unverified. The Kunlun SGLang r1 and r2 configurations explicitly record a FlagOS base and environment. Older PPU image history uses `USE_FLAGOS=0` to leave that switch disabled. Triton, a vendor Triton fork or a FlagOS documentation reference does not establish activation.

## Verifying recipe differences

1. Lock the build commit, inputs, platform child and finished manifest from the matrix or publish record. An index, a platform manifest and a config are separate digests. An archive name derived from a tag cannot substitute for a digest.
2. Compare ordered layers, DiffIDs, configuration, package versions and the actual entrypoint. Adding a runtime layer and sanitizing historical layers produce different changes. Secret checks cover historical layers because a top-layer deletion leaves the original layer intact.
3. Check Dockerfile conditions, recorded patches, `/opt/gpuworks/components.json` and `verify.sh`. A recorded upstream pip failure only permits the exact baseline entries. Recheck evidence when base or dependencies change.
4. Verify inference with matching hardware, architecture and deployment arguments. Record plain text, Omni, Diffusion, PD and multi-card results individually. CPU checks, registry availability and catalog inclusion each cover a separate stage.

[Build and publish workflow](../../build/runner-images/README.md) · [Kunlun prebuilt artifact](../../build/runner-images/xre/README.md) · [ROCm recipes](../../build/runner-images/rocm/README.md)

## Rebuilding and validating a runner

1. **Identify the content to restore.** Look up the matrix ID or release receipt by tag and platform. Reuse collected OCI content by platform manifest digest and verify its blobs. Verify the archive checksum before loading a Docker archive. Record index, child manifest, config and archive hashes individually. Compare digests even if the node already has an image with the same tag.
2. **Build from frozen inputs.** Check out the recipe commit on the build host and recover the matrix and Dockerfile arguments. For a single-platform build, map the upstream tag to that platform’s child manifest digest in `base-mirrors.local` and select the architecture with `--platform`. Obtain authorized vendor archives, SDKs, wheels and registry access through local configuration and verify versions and SHA-256 checksums. Follow the Runner README for recipes that require history cleanup and record the before and after digests. Save effective inputs and the build log. Use a new revision when inputs, patches or image content change.
   - For one amd64 and arm64 build, map the base to the pinned upstream **index digest**. Check the child manifest digest for each platform in that index. The last line for an upstream reference in `base-mirrors.local` wins, so both platforms receive one `BASE_IMAGE`.
   - If only the child digests are pinned, configure a separate mapping in each build directory and build once with `--platform linux/amd64` and once with `--platform linux/arm64`. Stage the outputs under distinct references and verify each platform. Assemble the release index from the two verified **output manifest digests**, then read it back to check the platform mapping.
3. **Restore prebuilts by digest.** For `builder: prebuilt`, use the matrix `artifact` and prefer a collected copy matching its digest. Historical candidates outside the matrix require their original recipe and frozen receipts. Leave unavailable inputs unknown. Use the host environment script for Apple and validate on the target macOS arm64 version.
4. **Validate the same candidate on matching hardware.** After component checks, pin the model and weight hash. Record GPU type, driver, runtime, device and library mounts, startup command and runtime image identity. For text, Qwen3-0.6B is suitable. Check model loading, a nonempty HTTP 200 response, and nonempty SSE ending with `[DONE]`. Record Omni image input, valid image or audio output, diffusion, PD/KV, multi-GPU and GPUWorks Web separately. Clean up resources owned by the test.
5. **Keep a receipt someone else can check.** For each tag and platform record source commit, recipe and patch hashes, original and effective base digests, dependency lock, executed commands, final manifest/config, archive checksum, build and collection status, test model and result. Use the internal collection ledger to locate logs and artifacts. Keep private source access, node addresses and credentials in local configuration.

Example for a regular matrix build. Use an authorized build runtime. `verify.sh` uses the image already in the daemon when present.

```bash
cd build/runner-images
export REGISTRY=gpuworks-local/runner-rebuild
./build.sh --only cuda13.0-sglang0.5.21 --platform linux/amd64 --dry-run
./build.sh --only cuda13.0-sglang0.5.21 --platform linux/amd64 --no-push
docker image inspect "${REGISTRY}:cuda13.0-sglang0.5.21-r2" --format "{{.Id}} {{.Architecture}}"
./verify.sh "${REGISTRY}:cuda13.0-sglang0.5.21-r2"
```

- SGLang on CUDA can still be compiling FlashInfer on the first request. Check the compile log and device processes when a client times out. On RTX 8000 the same digest passed after setting a bounded 480-second request timeout and three compiler workers.
- On Ascend, check the 910B/A3 variant, driver and device mapping. Use the container-visible index after granting a single device. Keep the CANN CLI wrapper's environment setup.
- Fix upstream ABI mismatches for the actual platform. CUDA 12.9 needs cu129 torchcodec. ROCm DLPack addons must match the actual Torch and gfx target. PPU vendor images and wheels need a matching set. Rewriting history changes platform digests, so validate the published content under its new identity.

### Recorded frozen inputs

These are examples with complete child digests in the available receipts. The two Omni 0.34 entries are for the official Omni-based candidates below. The matrix's amd64 r1 follows a separate recipe.

| Engine | Platform | Upstream platform reference |
|---|---|---|
| vLLM 0.34.0 | amd64 | `docker.io/vllm/vllm-openai@sha256:cf5b2fdd087eb4f6d261736967cc5cde974bd22ff4df50365f8fa419b6b4c484` |
| vLLM 0.34.0 | arm64 | `docker.io/vllm/vllm-openai@sha256:e40eb98263fa13418dda684147d73e8ec4a2b0e056a37e955dc189cd1b11dd16` |
| vLLM-Ascend 0.32.0rc1 / 910B/A2 | amd64 | `quay.io/ascend/vllm-ascend@sha256:caeb46a20463765e8d5fd9a37c865afed445277154609d0045a43819f627ee07` |
| vLLM-Ascend 0.32.0rc1 / 910B/A2 | arm64 | `quay.io/ascend/vllm-ascend@sha256:2bb711fb505c388b03107fa032d2964389229f3701dd3ea02ae7e2257db77d75` |
| vLLM-Ascend 0.32.0rc1 / A3 | amd64 | `quay.io/ascend/vllm-ascend@sha256:073a45d9c7b0388deb5b85a31da894b29f6565644fcf50e63695ddcdd77dc56a` |
| vLLM-Ascend 0.32.0rc1 / A3 | arm64 | `quay.io/ascend/vllm-ascend@sha256:ceeb43a7cc175e24e30d3c74e269b85e7efaf68b1ee55e5661db6e3e7d025517` |
| CUDA Omni 0.34.0 | amd64 | `docker.io/vllm/vllm-omni@sha256:29d77930a3664fd626c3def37ed2f296be71a1d2b8676ac5421e2f78a3f4805a` |
| CUDA Omni 0.34.0 | arm64 | `docker.io/vllm/vllm-omni@sha256:170d323159f5992ec11822b36fd9157b7299c7f4e4dc718c747e24fcd13758cc` |

## Hardware validation snapshot

This snapshot is from the November 2026 delivery batch and attributes evidence by platform manifest. SWR tags were resolved on 2026-11-28 and matched by platform manifest. Historical artifacts are marked where the current SWR inventory has no matching platform manifest. Unmatched test results remain open. Component checks, Web, publication and model capabilities are tracked separately. For entries outside the table, consult their own receipts.

| SWR tag or historical candidate | Platform | OCI platform manifest | Hardware result |
|---|---|---|---|
| `cuda13.0-vllm0.34.0-r1` | amd64 | `sha256:3373f128fe0c52ef43e2056942636cd6ba40756d873d8fbff1205cc5403fa857` | RTX 8000. Qwen3-0.6B HTTP/SSE passed. |
| `cuda13.0-vllm0.34.0-r1-arm64` | arm64 | `sha256:c9f2bd41d5cad03c3780862f809d5c6156f775ff6a893df4cc7b6bfeaff0c620` | No matching native NVIDIA arm64 run in the records. |
| `cann9.2-910b-vllm0.30.0-r1` | amd64 | `sha256:a0698d3b56f978d600a88bd262ffb0ad1e65d5181f132df124d79be7f9a75b7b` | No passing hardware run matched to this digest. |
| `cann9.2-910b-vllm0.30.0-r1` | arm64 | `sha256:e6eb6c95b81a84d8035065204037b79758cccc4be81d2f6eb2103d07bd4ab94e` | 910B4. Qwen3-0.6B HTTP/SSE passed with BF16, TP1, eager mode, max length 1024 and memory fraction 0.25. Archive and runtime conversion have separate identities. |
| `cann9.2-a3-vllm0.30.0-r1` | amd64 | `sha256:3a1ca58899617f95f45529636968e99becb95c85c6b919efe4fb802b1e66b976` | No passing hardware run matched to this digest. |
| `cann9.2-a3-vllm0.30.0-r1` | arm64 | `sha256:3ec1380ee90246c72bd3c735cc2db802410afa8bf2e4176a41ac7ef30c6e1b27` | No passing hardware run matched to this digest. |
| `cann9.1-a3-sglang0.5.23-r1` | amd64 | `sha256:729661d8499b3cef22606f8c53b95debda78352ed2bae3a885797d178a5fcb5a` | No passing hardware run matched to this digest. |
| `cann9.1-a3-sglang0.5.23-r1` | arm64 | `sha256:763cddaa53e86024022b02f54aa6da703689cce1aef4d4e9c2ccf1c86cd5c805` | No passing hardware run matched to this digest. |
| `cuda13.0-sglang0.5.23-r2` | amd64 | `sha256:00e2fbafa10ef681fc9a763b11d2f91135b0fb2a99fde7cdcf6c7425d4b41273` | RTX 8000. Qwen3-0.6B HTTP/SSE passed on this digest after the history cleanup. Diffusion untested. |
| `cuda13.0-sglang0.5.23-r2` | arm64 | `sha256:a543099c0a8946bb76d45c5f4bed979ebe5c02ab8487d656d63a5e96d48b1274` | No matching native NVIDIA arm64 run in the records. |
| `rocm10.0-vllm0.33.0-r2-linux-amd64` | amd64 | `sha256:6445d0621ea84a3a3c205b2ded4cecf83f3cb68f320af35716326f16c03cdc11` | No passing hardware run matched to this digest. |
| `rocm7.2-vllm0.33.0-r2-linux-amd64` | amd64 | `sha256:8ef19ae9fd8703468392ac5d12947bb1d1173b8e0189148751c2beffd4aa4651` | No passing hardware run matched to this digest. |
| `cuda12.8-v100-vllm1cat1.5.3-r1-linux-amd64` | amd64 | `sha256:b3be6d72c55d04d0f2a851544c2d1ff66cd6f85d09b8f81deaea5df114a45647` | No passing hardware run matched to this digest. |
| `rocm10.0-sglang0.5.23-mi30x-r3-linux-amd64` | amd64 | `sha256:92eb110bd4c8ceb813335c7639ef04bdb5d2e7d1221b138354ae640479044c1a` | No passing hardware run matched to this digest. |
| `rocm10.0-sglang0.5.23-mi35x-r3-linux-amd64` | amd64 | `sha256:3d89f55f42ff16d742d0c69004bb37ceb191a382f528fdc7654635f3f3e98845` | No passing hardware run matched to this digest. |
| `cuda13.0-vllm-omni0.32.0-r2` | amd64 | `sha256:31fc6fc36ff8b8310edf8d19dd13713bcd5bd162d9ae0b2f077a844cd3738c0c` | On RTX 3080, Qwen returned a nonempty HTTP 200 response and a nonempty SSE stream ending in `[DONE]`. The Omni image request returned HTTP 200 and identified red. |
| `cuda13.0-vllm-omni0.32.0-r2` | arm64 | `sha256:8a611732e312fae0e70eeb444343767d8b81bd197961894f193a212b34689e94` | No matching native NVIDIA arm64 run in the records. |
| `hggc13.0-vllm0.23.0-legacy-clean-r1-linux-amd64` | amd64 | `sha256:ae39c5ffbcd65b959b112f6042d7c98d138e759bb5334ba2cbcdd1ae9c52d984` | No passing hardware run matched to this digest. |
| `cann9.1-a3-vllm-omni0.32.0-r2-linux-amd64` | amd64 | `sha256:40c51885e09329a39d65bfab1b1f734f099672c33cbf0a862244b18b78943d43` | No passing hardware run matched to this digest. |
| `cann9.1-910b-vllm-omni0.32.0-r2-linux-amd64` | amd64 | `sha256:68ce78b90045927e094250f8951780fb928df8193bbbb58e5b325b01881ce180` | No passing hardware run matched to this digest. |
| `cann9.1-910b-vllm-omni0.32.0-r2-linux-arm64` (historical) | arm64 | `sha256:287e941d85f46448409594617ec856bba6c665e06134fee1a2d9c9de0ee69e8c` | On 910B, Qwen3-0.6B returned a nonempty HTTP 200 response. SSE returned HTTP 200 with 64 events and ended in `[DONE]`. The image request returned HTTP 200 and identified red. |
| `cann9.1-a3-vllm-omni0.32.0-r2-linux-arm64` (historical) | arm64 | `sha256:c180d5f4b04bc09d61510dd20b3fb715f54e2d97224af174321d0956ad9be292` | No passing hardware run matched to this digest. |
| `cann9.2-910b-vllm0.32.0rc1-r1` | amd64 | `sha256:3b45addbffb8884babb45994ff722685bb1ad0a161541106bb5e72b961147794` | No passing hardware run matched to this digest. |
| `cann9.2-a3-vllm0.32.0rc1-r1` | amd64 | `sha256:39c9d2a0e6ce744d4ad86776b5beb9e1f853734d3c03dabff174bac7636231b7` | No passing hardware run matched to this digest. |
| `cann9.2-910b-vllm0.32.0rc1-r1` | arm64 | `sha256:69597ae3422ac3925e2b4859b11570ac1d1fbb4359d89c875caf905f7254192f` | No passing hardware run matched to this digest. |
| `cann9.2-a3-vllm0.32.0rc1-r1` | arm64 | `sha256:09488e2022ec467c829f3908c0e948a1da8bffe7fcd7e2d5d28c14cd338fbc76` | No passing hardware run matched to this digest. |
| `CUDA Omni 0.32.0` (historical) | amd64 | `sha256:e013b7ca5ce58905a4e1b96d161075e76c51255018fa78ca3a1531beec6bd7ed` | RTX 3080 and RTX 8000. Qwen3-0.6B HTTP/SSE passed on the earlier candidate. The published r2 child differs. |
| `CUDA Omni 0.34.0` (historical) | amd64 | `sha256:8bb4a8f42bffb9f8adf93738a0201e6636082dc421ac34160b49fe54764333a2` | RTX 3080, driver 580.178.04. Qwen3-0.6B HTTP/SSE passed. Qwen2.5-Omni-3B returned HTTP 200 and identified a red PNG. |
| `CUDA Omni 0.34.0` (historical) | arm64 | `sha256:31cc64fd45d457bd195b5ac678ff1b04541d396f8eeac8dd6fe7f179d0ab4775` | Earlier candidate. QEMU hit a subprocess execution failure. Native GPU inference untested. |
| `DTK SGLang 0.5.18` (historical) | amd64 | `sha256:38321f94987bdb3cf158ef381d25eff12211f1f83e5441f2578fa1594b130844` | Hygon DCU. Qwen3-0.6B ordinary and SSE requests both returned 200. Scope is this candidate and its text path. |
| `cuda13.0-vllm-omni0.34.0-r1` | amd64 | `sha256:7d3f16b665c76c1eb9e5f9cc6edf9feef7a08ac92dad9fe3e188049d5245ea3b` | Public amd64 release. No matching hardware run in the records. |
| `cuda13.0-vllm-omni0.34.0-r2` | amd64 | `sha256:fbf0a7f53fa7a3e72b744bfabe7252130d8b3eb98808e47a960f64e959e88aa3` | Public release. No matching hardware run in the records. |
| `cuda13.0-vllm-omni0.34.0-r2` | arm64 | `sha256:679ec792770adb4e24777d6f0b901c917181aa61fdd43aa33a3a71630ca3c79d` | Public release. No matching hardware run in the records. |

The public dual-platform CUDA Omni 0.34 release `cuda13.0-vllm-omni0.34.0-r2` had upstream CI history files removed. Its index is `sha256:dbd6522998b49fb35d5813200734a6c1fcb4a4992cb5bf098c195dccff202373`, and both child manifests changed. The RTX 3080 evidence belongs to the earlier candidate above. The image-input case used per-stage `max_model_len: 1024` and 256 MiB of KV cache for each autoregressive stage. SWR `cuda13.0-vllm-omni0.34.0-r1` currently resolves to a separate amd64 artifact. Web and multimodal inference on both SWR revisions still need a rerun.

### Runtime settings from earlier hardware tests

These observations are from October 2026 revisions. If only the tag or a digest prefix is available, resolve the full child manifest before reusing a result.

| Historical artifact | Hardware | Observed behavior and limits |
|---|---|---|
| `cuda13.0-sglang0.5.21-r2` | GB10 Spark, arm64, SM 12.1 | Child prefix `1a024f3e`. Text inference passed with the default entrypoint and `python -m sglang.launch_server`. Only the Diffusion CLI was checked. |
| `cuda12.9-vllm0.31.0-r2` | RTX 3090, amd64 | After installing cu129 torchcodec, the default entrypoint, CLI override and TP2 passed. Audio decoding passed. End-to-end audio model requests were untested. |
| `cann9.1-a3-vllm0.26.0rc1-r2`, `cann9.1-a3-vllm0.27.1rc1-r2` | 910C A3, HDK 26.1.1 | Text and same-host Mooncake PD passed. Decode output matched local decoding. Cross-host PD was untested, and stopping a PD instance produced a core file. |
| `dtk26.04-sglang0.5.12-r2` | K100 | Text inference passed with matching host hyhal libraries mounted and `--page-size 64`. The run without that flag failed. |
| `hggc13.0-vllm0.23.0-r2` | PPU-ZW810E, amd64 | Qwen3-0.6B startup and chat passed. Grant both shared device nodes and the chosen device. Its node minor may differ from the `ppu-smi` index. |

<!-- translation-source-sha256: ab4f7c1305bf0450ea3969f910a2561c40ad75e3f4570637520624e390654eb9 # Inference image recipes and upstream sources -->
<!-- translation-source-sha256: 9851cbbf98a6e4e9cc8cef65bae3413a6b3da8a54efd3f1a6f3d1f3c5e22cb8d ## Reading the sources -->
<!-- translation-source-sha256: 205c5b8f0e0f90fedd3dd72342a5fe0f169b3bc82d82144527b25d41518c6bab ## NVIDIA CUDA -->
<!-- translation-source-sha256: ce5feea073bb7b1709abddaca7852468053a51fbd9592d9cb4b882184e3fbcfa ## Huawei Ascend CANN -->
<!-- translation-source-sha256: 459846e1a906d11985b9e552fa912f29c015333eda67782b0287041e2d5593e4 ## Hygon DTK -->
<!-- translation-source-sha256: 9fd1589f26bcf650ca111cb837ee3511e318c629015d5c1f6cc68240ec65806a ## T-Head HGGC -->
<!-- translation-source-sha256: 248c915753d9e85976b5c7cdca47480e8ddb03fe1ec0ba554d5b468fd53a6c39 ## AMD ROCm -->
<!-- translation-source-sha256: 72a10cff5a7eb7a3c009931c969263bd4d4217fb12a56b3e4755b52eba6d536e ## Kunlun XRE -->
<!-- translation-source-sha256: d50579c435b4ac55dfae1918016ad50924698b7be142cf258207c9748462df19 ## Apple Metal host packages -->
<!-- translation-source-sha256: 6a19770e8866ccfc5afefcb79808e952c5553101010caf8404df5b6a692f1c1c ## Known artifacts outside the matrix -->
<!-- translation-source-sha256: a6ad57a074c659fc44e5117e87ba578e41f4e072a640a35df98d81d8c2b5bde0 ### Historical tags and FlagOS -->
<!-- translation-source-sha256: bed41fa22b0900c4d12a7bc5ccddae8d8cf9e39031169c7cc778e7af7ead4027 ## Verifying recipe differences -->
<!-- translation-source-sha256: c54f5e722b8cb334ebd06742ec6af39ebee82f62d75a3a9f9564d6b191565d55 ## Rebuilding and validating a runner -->
<!-- translation-source-sha256: fc6f699c29a486a88364338295992ba5f5e2620b8c2ebf7fd4a8d71910f94e62 ### Recorded frozen inputs -->
<!-- translation-source-sha256: caba71e1c7fda2a89aca2ddb39a2bd03aa1321469b52a092d6a1592bf9ab276f ## Hardware validation snapshot -->
<!-- translation-source-sha256: d9f66993ca20729b1f522570dfa46343474fbae8996f30e2d632b7ce5898cd61 ### Runtime settings from earlier hardware tests -->
