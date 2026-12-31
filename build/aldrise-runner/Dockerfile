# gpuworks-runner:cuda13.0-aldrise<version>-rN (linux/arm64, NVIDIA GB10 / sm_121a)
#
# ALDRISE Engine (https://github.com/Aldrise/aldrise-qwen4-spark, Apache-2.0) for
# Qwen4-35B-A3B on one DGX Spark: the CUDA engine and its native HTTP front end.
# Neither needs Python. The context holds the release source tree as `src/`
# (see README.md); nothing in it is patched.
ARG CUDA_VERSION=13.0.3
ARG CUDA_REPO=nvcr.io/nvidia/cuda
FROM ${CUDA_REPO}:${CUDA_VERSION}-devel-ubuntu24.04 AS build
WORKDIR /src
COPY src/ ./
# The driver comes from the host at run time; only its link stub is needed.
ENV LIBRARY_PATH=/usr/local/cuda/lib64/stubs
RUN make -j4 SM_ARCH=sm_121a \
    && mkdir -p /out/engine \
    && cp build/q4_engine build/q4_http build/libdual_sam_v2.so /out/engine/ \
    && cp unified_decode.env LICENSE NOTICE /out/

FROM ${CUDA_REPO}:${CUDA_VERSION}-runtime-ubuntu24.04
ARG ALDRISE_VERSION=8.3.2
ARG APT_MIRROR=
# ffmpeg decodes video containers, libwebp WebP images, curl fetches media URLs.
RUN if [ -n "${APT_MIRROR}" ]; then sed -i "s#http://ports.ubuntu.com/ubuntu-ports#${APT_MIRROR}#g" /etc/apt/sources.list.d/ubuntu.sources; fi \
    && apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates curl ffmpeg libssl3t64 libwebp7 python3-minimal \
    && rm -rf /var/lib/apt/lists/*
COPY --from=build /out/ /opt/aldrise/
COPY serve.sh release_cache.py /opt/aldrise/
HEALTHCHECK NONE
LABEL ai.gpuworks.runner.engine=callable \
      ai.gpuworks.runner.framework=aldrise \
      ai.gpuworks.runner.backend=cuda13.0 \
      org.opencontainers.image.source=https://github.com/Aldrise/aldrise-qwen4-spark \
      org.opencontainers.image.version=v${ALDRISE_VERSION}
ENTRYPOINT ["bash", "/opt/aldrise/serve.sh"]
