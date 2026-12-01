# GPU burn-in app image: gpu-burn built from pinned upstream source, and the
# app binary (web viewer + job wrapper). Build from the repository root:
#   docker build -f apps/gpu-burn/Dockerfile -t gpuworks/app-gpu-burn:0.1.0 .
# or `docker compose build` in apps/gpu-burn.

ARG CUDA_VERSION=12.8.1
ARG UBUNTU=ubuntu24.04
ARG GO_IMAGE=golang:1.26.11-bookworm

FROM nvidia/cuda:${CUDA_VERSION}-devel-${UBUNTU} AS gpu-burn
# wilicc/gpu-burn, BSD-2-Clause. The wrapper's output parser targets this
# commit (apps/gpu-burn/parse.go).
ARG GPU_BURN_COMMIT=0d19c94dcb2e9b6858b7586a4c327674cd67113b
# Machine code for Volta through Blackwell plus PTX for newer GPUs, so the
# compare kernel needs no JIT (which would need a driver at least as new as
# this CUDA) on the GPUs it was compiled for.
ARG GENCODE="-gencode=arch=compute_70,code=sm_70 -gencode=arch=compute_75,code=sm_75 -gencode=arch=compute_80,code=sm_80 -gencode=arch=compute_86,code=sm_86 -gencode=arch=compute_89,code=sm_89 -gencode=arch=compute_90,code=sm_90 -gencode=arch=compute_100,code=sm_100 -gencode=arch=compute_120,code=sm_120 -gencode=arch=compute_120,code=compute_120"
RUN apt-get update \
 && apt-get install -y --no-install-recommends ca-certificates git \
 && rm -rf /var/lib/apt/lists/*
RUN git clone https://github.com/wilicc/gpu-burn.git /src/gpu-burn \
 && cd /src/gpu-burn \
 && git checkout --detach "${GPU_BURN_COMMIT}" \
 && make COMPUTE= NVCCFLAGS="${GENCODE}" \
 && install -D -m 0755 gpu_burn /opt/gpu-burn/gpu_burn \
 && install -m 0644 compare.fatbin /opt/gpu-burn/compare.fatbin \
 && install -m 0644 LICENSE /opt/gpu-burn/LICENSE

FROM ${GO_IMAGE} AS app
WORKDIR /src
# The app imports nothing outside the standard library; the module files are
# what `go build` needs to resolve the module.
COPY go.mod go.sum ./
COPY pkg/extapi/go.mod pkg/extapi/go.mod
COPY pkg/pluginsdk/go.mod pkg/pluginsdk/go.mod
COPY apps/internal apps/internal
COPY apps/gpu-burn apps/gpu-burn
RUN CGO_ENABLED=0 GOPROXY=off go build -trimpath -ldflags="-s -w" -o /out/gpu-burn-app ./apps/gpu-burn

FROM nvidia/cuda:${CUDA_VERSION}-runtime-${UBUNTU}
COPY --from=gpu-burn /opt/gpu-burn /opt/gpu-burn
COPY --from=app /out/gpu-burn-app /usr/local/bin/gpu-burn-app
LABEL org.opencontainers.image.title="gpuworks app: GPU burn-in" \
      org.opencontainers.image.licenses="Apache-2.0 AND BSD-2-Clause"
ENV NVIDIA_DRIVER_CAPABILITIES=compute,utility
WORKDIR /data
ENTRYPOINT []
CMD ["gpu-burn-app", "serve", "--data", "/data"]
