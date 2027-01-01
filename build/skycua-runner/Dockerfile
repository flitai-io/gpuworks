# gpuworks-runner:cuda13.0-skycua<version>-rN (linux/amd64, NVIDIA CUDA 13.0)
#
# SkyCUA (https://github.com/Accio-org/SkyCUA, Apache-2.0) dual-speed real-time
# computer-use agent serving runtime with its pinned vLLM 0.36.0rc1 wheel and
# Flash Linear Attention 0.6.2.
#
# Build context expects:
#   - src_clean/      Accio-org/SkyCUA source (pyproject.toml, constraints.txt, LICENSE, src/)
#   - wheels/         pinned vllm-0.36.0rc1.dev802+g3e204248f-cp311-abi3-manylinux_2_28_x86_64.whl
#
# Package installations are split into logical layers so every newly added layer
# stays comfortably under 1 GB compressed for reliable pulls on slow networks.

ARG BASE_IMAGE=nvidia/cuda:13.0.3-devel-ubuntu24.04
FROM ${BASE_IMAGE}
SHELL ["/bin/bash", "-eo", "pipefail", "-c"]

ARG PIP_INDEX_URL=https://mirrors.aliyun.com/pypi/simple/
ARG PIP_DEFAULT_TIMEOUT=120
ARG APT_MIRROR=mirrors.aliyun.com
ARG FRAMEWORK_VERSION=13.0
ARG SKYCUA_VERSION=0.1.0
ARG SKYCUA_COMMIT=41490cd327296e3fdfae4b166487cea679f2cfa6
ARG IMAGE_REVISION=r1
ARG VLLM_WHEEL=vllm-0.36.0rc1.dev802+g3e204248f-cp311-abi3-manylinux_2_28_x86_64.whl
ARG VLLM_WHEEL_SHA256=f3e7e4f52721dbe72d3f0355acdc90f1b339f846c8f5ab2e48477785cdb16e04

ENV DEBIAN_FRONTEND=noninteractive

## 1. System Python 3.12 + build/runtime utilities (restore apt sources afterwards)
RUN <<EOF
    set -eux
    mkdir -p /tmp/apt-backup
    cp -a /etc/apt/sources.list /tmp/apt-backup/ 2>/dev/null || true
    cp -a /etc/apt/sources.list.d /tmp/apt-backup/ 2>/dev/null || true
    if [ -n "${APT_MIRROR}" ]; then
        sed -i \
            -e "s|archive.ubuntu.com/ubuntu|${APT_MIRROR}/ubuntu|g" \
            -e "s|security.ubuntu.com/ubuntu|${APT_MIRROR}/ubuntu|g" \
            /etc/apt/sources.list /etc/apt/sources.list.d/*.list /etc/apt/sources.list.d/*.sources 2>/dev/null || true
    fi
    apt-get update -y
    apt-get install -y --no-install-recommends \
        python3.12 python3.12-venv python3.12-dev \
        ninja-build tini jq curl ca-certificates procps iproute2
    rm -rf /etc/apt/sources.list /etc/apt/sources.list.d
    cp -a /tmp/apt-backup/sources.list /etc/apt/ 2>/dev/null || true
    cp -a /tmp/apt-backup/sources.list.d /etc/apt/ 2>/dev/null || true
    rm -rf /tmp/apt-backup /var/lib/apt/lists/* /var/cache/apt /var/tmp/* /tmp/*
EOF

RUN python3.12 -m venv /opt/venv
ENV PATH=/opt/venv/bin:${PATH}

COPY src_clean/constraints.txt /opt/skycua-src/constraints.txt

## 2a. CUDA 13.0 Python runtime libraries — part 1 (split to keep every layer < 1 GB)
RUN <<EOF
    set -eux
    pip install --no-cache-dir -i "${PIP_INDEX_URL}" --default-timeout "${PIP_DEFAULT_TIMEOUT}" \
        -U pip "setuptools<81,>=78.1.1" wheel
    pip install --no-cache-dir -i "${PIP_INDEX_URL}" --default-timeout "${PIP_DEFAULT_TIMEOUT}" \
        "cuda-toolkit[cublas,cudart,cufft,cufile,cupti]==13.0.3" \
        "cuda-bindings==13.0.3"
EOF

## 2b. CUDA 13.0 Python runtime libraries — part 2
RUN <<EOF
    set -eux
    pip install --no-cache-dir -i "${PIP_INDEX_URL}" --default-timeout "${PIP_DEFAULT_TIMEOUT}" \
        "cuda-toolkit[curand,cusolver,cusparse,nvjitlink,nvrtc,nvtx]==13.0.3" \
        "nvidia-nccl-cu13==2.30.7" \
        "nvidia-nvshmem-cu13==3.4.5" \
        "nvidia-cusparselt-cu13==0.8.1"
EOF

## 2c. cuDNN + Triton
RUN <<EOF
    set -eux
    pip install --no-cache-dir -i "${PIP_INDEX_URL}" --default-timeout "${PIP_DEFAULT_TIMEOUT}" \
        "nvidia-cudnn-cu13==9.24.0.43" \
        "triton~=3.8.0"
EOF

## 2d. PyTorch 2.14.0 stack
RUN <<EOF
    set -eux
    pip install --no-cache-dir -i "${PIP_INDEX_URL}" --default-timeout "${PIP_DEFAULT_TIMEOUT}" \
        -c /opt/skycua-src/constraints.txt \
        "torch==2.14.0" "torchvision==0.29.2" "torchaudio==2.11.1"
    python -c "import torch; assert torch.__version__.startswith('2.14.0'), torch.__version__; print('torch', torch.__version__, 'cuda', torch.version.cuda)"
EOF

## 3a. Heavy kernel dependencies of vLLM 0.36 (separate layer to stay < 1 GB)
RUN <<EOF
    set -eux
    pip install --no-cache-dir -i "${PIP_INDEX_URL}" --default-timeout "${PIP_DEFAULT_TIMEOUT}" \
        -c /opt/skycua-src/constraints.txt \
        "flashinfer-python==0.7.7" \
        "nvidia-cutlass-dsl[cu13]==4.8.0" \
        "apache-tvm-ffi==0.1.11" \
        "tilelang==0.1.16" \
        "humming-kernels[cu13]==0.1.21.post1" \
        "quack-kernels==0.6.5" \
        "tokenspeed-mla==2.0.3"
EOF

## 3b. Pinned vLLM 0.36.0rc1 wheel required by SkyCUA vllm_overlay (bind-mounted to avoid an extra wheel layer)
RUN --mount=type=bind,source=wheels,target=/mnt/wheels <<EOF
    set -eux
    echo "${VLLM_WHEEL_SHA256}  /mnt/wheels/${VLLM_WHEEL}" | sha256sum -c -
    pip install --no-cache-dir -i "${PIP_INDEX_URL}" --default-timeout "${PIP_DEFAULT_TIMEOUT}" \
        -c /opt/skycua-src/constraints.txt \
        "/mnt/wheels/${VLLM_WHEEL}"
EOF

## 4. Flash Linear Attention + SkyCUA serving package
COPY src_clean/pyproject.toml src_clean/LICENSE /opt/skycua-src/
COPY src_clean/src /opt/skycua-src/src
RUN <<EOF
    set -eux
    pip install --no-cache-dir -i "${PIP_INDEX_URL}" --default-timeout "${PIP_DEFAULT_TIMEOUT}" \
        -c /opt/skycua-src/constraints.txt \
        "flash-linear-attention==0.6.2"
    pip install --no-cache-dir -i "${PIP_INDEX_URL}" --default-timeout "${PIP_DEFAULT_TIMEOUT}" \
        -c /opt/skycua-src/constraints.txt \
        --no-build-isolation "/opt/skycua-src[serve]"
    rm -rf /opt/skycua-src/build /opt/skycua-src/src/*.egg-info
    TORCH_DEVICE_BACKEND_AUTOLOAD=0 python -c "
import torch, transformers, vllm, fla, skycua, starlette, uvicorn
import skycua.serving.launch, skycua.serving.server, skycua.serving.vllm_unified
print('skycua ok:', vllm.__version__, transformers.__version__)
"
EOF

## 5. Launcher wrapper + metadata
COPY serve.sh /opt/skycua/serve.sh
RUN chmod +x /opt/skycua/serve.sh \
    && ln -sf /opt/skycua/serve.sh /usr/local/bin/gpuworks-callable \
    && mkdir -p /opt/gpuworks \
    && FRAMEWORK_VERSION="${FRAMEWORK_VERSION}" SKYCUA_VERSION="${SKYCUA_VERSION}" \
       IMAGE_REVISION="${IMAGE_REVISION}" SKYCUA_COMMIT="${SKYCUA_COMMIT}" \
       python - <<'PY' > /opt/gpuworks/image.json
import json, os, vllm, torch, transformers
json.dump({
    "id": f"cuda{os.environ.get('FRAMEWORK_VERSION', '13.0')}-skycua{os.environ.get('SKYCUA_VERSION', '0.1.0')}",
    "revision": os.environ.get("IMAGE_REVISION", "r1"),
    "engine": "skycua",
    "engine_version": os.environ.get("SKYCUA_VERSION", "0.1.0"),
    "framework": "cuda",
    "framework_version": os.environ.get("FRAMEWORK_VERSION", "13.0"),
    "skycua_commit": os.environ.get("SKYCUA_COMMIT", ""),
    "vllm": vllm.__version__,
    "torch": torch.__version__,
    "transformers": transformers.__version__,
}, open("/dev/stdout", "w"), indent=2, sort_keys=True)
PY

HEALTHCHECK NONE
LABEL org.opencontainers.image.title="gpuworks-runner" \
      org.opencontainers.image.vendor="gpuworks" \
      org.opencontainers.image.source="https://github.com/Accio-org/SkyCUA" \
      org.opencontainers.image.version="${SKYCUA_VERSION}" \
      org.opencontainers.image.revision="${IMAGE_REVISION}" \
      io.gpuworks.image.id="cuda${FRAMEWORK_VERSION}-skycua${SKYCUA_VERSION}" \
      io.gpuworks.engine="skycua" \
      io.gpuworks.engine.version="${SKYCUA_VERSION}" \
      io.gpuworks.framework="cuda" \
      io.gpuworks.framework.version="${FRAMEWORK_VERSION}"

ENTRYPOINT ["tini", "--", "/opt/skycua/serve.sh"]
