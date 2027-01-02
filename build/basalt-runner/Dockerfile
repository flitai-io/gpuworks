# gpuworks-runner:cuda13.0-basalt<version>-rN
#
# The official Basalt release archive (https://github.com/jesdga95/basalt, MIT),
# unchanged, on the CUDA 13.0 runtime it is built against, with the server's
# Python environment installed where `bin/basalt serve` looks for it. Nothing of
# Basalt is rebuilt. The x64 archive is for discrete Blackwell cards (sm_120),
# the arm64 one for the GB10 of a DGX Spark (sm_121).
ARG CUDA_BASE=nvidia/cuda:13.0.3-runtime-ubuntu24.04
FROM ${CUDA_BASE}

ARG TARGETARCH
ARG BASALT_VERSION=0.12.0
ARG BASALT_SHA256_AMD64=c8366c300cf896b3bf5221b9a15a52dae27735c1429af51ae7b4712e5f948244
ARG BASALT_SHA256_ARM64=90a45fb1c242c5e9cdc1ffe568cdab10bcc05a08d92501acb020b53fe53410e4
ARG PIP_INDEX_URL=https://pypi.org/simple
ARG UV_VERSION=0.9.18

# The archive holds no CUDA libraries and no Python environment: the base
# carries cudart and cuBLAS, the only CUDA libraries the engine links, and the
# venv goes to <install root>/.venv, which `basalt serve` execs. Video input
# needs FFmpeg's libraries; images do not. The Python packages are the ones the
# archive's uv.lock pins, checked against its hashes.
RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates curl python3 python3-venv \
        libavformat60 libavcodec60 libavutil58 libswscale7 \
    && case "${TARGETARCH}" in \
        amd64) arch=x64; sum="${BASALT_SHA256_AMD64}" ;; \
        arm64) arch=arm64; sum="${BASALT_SHA256_ARM64}" ;; \
        *) echo "no Basalt archive for ${TARGETARCH}" >&2; exit 1 ;; \
       esac \
    && curl -fsSLo /tmp/basalt.tgz \
        "https://github.com/jesdga95/basalt/releases/download/v${BASALT_VERSION}/basalt-v${BASALT_VERSION}-linux-${arch}.tar.gz" \
    && echo "${sum}  /tmp/basalt.tgz" | sha256sum -c - \
    && mkdir -p /opt/basalt \
    && tar -xzf /tmp/basalt.tgz -C /opt/basalt --strip-components=1 \
    && rm /tmp/basalt.tgz \
    && python3 -m venv /opt/basalt/.venv \
    && python3 -m venv /tmp/uv \
    && /tmp/uv/bin/pip install --no-cache-dir -i "${PIP_INDEX_URL}" "uv==${UV_VERSION}" \
    && cd /opt/basalt \
    && /tmp/uv/bin/uv export --frozen --no-dev --no-emit-project -o /tmp/requirements.txt >/dev/null \
    && .venv/bin/pip install --no-cache-dir --require-hashes -i "${PIP_INDEX_URL}" -r /tmp/requirements.txt \
    && rm -rf /tmp/uv /tmp/requirements.txt /root/.cache \
    && apt-get purge -y curl && apt-get autoremove -y \
    && rm -rf /var/lib/apt/lists/*

# The platform probes /health itself and supervises the process. The server
# keeps its engine log per model under $HOME/.cache/basalt.
HEALTHCHECK NONE
ENV HOME=/root \
    PYTHONUNBUFFERED=1 \
    PATH=/opt/basalt/bin:$PATH
LABEL ai.gpuworks.runner.engine=callable \
      ai.gpuworks.runner.framework=basalt \
      ai.gpuworks.runner.backend=cuda13.0 \
      org.opencontainers.image.source=https://github.com/jesdga95/basalt \
      org.opencontainers.image.version=v${BASALT_VERSION}
ENTRYPOINT ["/opt/basalt/bin/basalt", "serve"]
