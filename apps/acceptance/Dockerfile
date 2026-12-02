# Acceptance test app image: gpu-burn and nccl-tests (without MPI) built
# from pinned upstream source, and the app binary (web viewer + one job
# wrapper per check). Build from the repository root:
#   docker build -f apps/acceptance/Dockerfile -t gpuworks/app-acceptance:0.3.0 .
# or `docker compose build` in apps/acceptance.

ARG CUDA_VERSION=12.8.1
ARG UBUNTU=ubuntu24.04
ARG GO_IMAGE=golang:1.26.11-bookworm

FROM nvidia/cuda:${CUDA_VERSION}-devel-${UBUNTU} AS tools-base
RUN apt-get update \
 && apt-get install -y --no-install-recommends ca-certificates git \
 && rm -rf /var/lib/apt/lists/*

FROM tools-base AS gpu-burn
# wilicc/gpu-burn, BSD-2-Clause. The burn job's output parser targets this
# commit (apps/acceptance/internal/burn/parse.go).
ARG GPU_BURN_COMMIT=0d19c94dcb2e9b6858b7586a4c327674cd67113b
# Machine code for Volta through Blackwell plus PTX for newer GPUs, so the
# compare kernel needs no JIT (which would need a driver at least as new as
# this CUDA) on the GPUs it was compiled for.
ARG GENCODE="-gencode=arch=compute_70,code=sm_70 -gencode=arch=compute_75,code=sm_75 -gencode=arch=compute_80,code=sm_80 -gencode=arch=compute_86,code=sm_86 -gencode=arch=compute_89,code=sm_89 -gencode=arch=compute_90,code=sm_90 -gencode=arch=compute_100,code=sm_100 -gencode=arch=compute_120,code=sm_120 -gencode=arch=compute_120,code=compute_120"
RUN git clone https://github.com/wilicc/gpu-burn.git /src/gpu-burn \
 && cd /src/gpu-burn \
 && git checkout --detach "${GPU_BURN_COMMIT}" \
 && make COMPUTE= NVCCFLAGS="${GENCODE}" \
 && install -D -m 0755 gpu_burn /opt/gpu-burn/gpu_burn \
 && install -m 0644 compare.fatbin /opt/gpu-burn/compare.fatbin \
 && install -m 0644 LICENSE /opt/gpu-burn/LICENSE

FROM tools-base AS nccl-tests
# NVIDIA/nccl-tests v2.22.0, BSD-3-Clause. The all-reduce job's output
# parser and its rank translation target this release
# (apps/acceptance/internal/allreduce/parse.go and world.go). The CUDA
# devel image carries the NCCL headers.
ARG NCCL_TESTS_COMMIT=826b3e67e00e479cba37196806a5e310bf1adb20
ARG GENCODE="-gencode=arch=compute_70,code=sm_70 -gencode=arch=compute_80,code=sm_80 -gencode=arch=compute_86,code=sm_86 -gencode=arch=compute_89,code=sm_89 -gencode=arch=compute_90,code=sm_90 -gencode=arch=compute_100,code=sm_100 -gencode=arch=compute_120,code=sm_120 -gencode=arch=compute_120,code=compute_120"
RUN git clone https://github.com/NVIDIA/nccl-tests.git /src/nccl-tests \
 && cd /src/nccl-tests \
 && git checkout --detach "${NCCL_TESTS_COMMIT}" \
 && make -j"$(nproc)" MPI=0 NVCC_GENCODE="${GENCODE}" \
 && mkdir -p /opt/nccl-tests/bin \
 && for t in all_reduce all_gather reduce_scatter broadcast reduce alltoall sendrecv; do \
      install -m 0755 "build/${t}_perf" /opt/nccl-tests/bin/; \
    done \
 && install -m 0644 LICENSE.txt /opt/nccl-tests/LICENSE.txt

FROM ${GO_IMAGE} AS app
WORKDIR /src
# The app imports nothing outside the standard library; the module files are
# what `go build` needs to resolve the module.
COPY go.mod go.sum ./
COPY pkg/extapi/go.mod pkg/extapi/go.mod
COPY pkg/pluginsdk/go.mod pkg/pluginsdk/go.mod
COPY apps/internal/runkit apps/internal/runkit
COPY apps/acceptance apps/acceptance
RUN CGO_ENABLED=0 GOPROXY=off go build -trimpath -ldflags="-s -w" -o /out/acceptance-app ./apps/acceptance

# The CUDA runtime image carries NCCL, which nccl-tests loads.
FROM nvidia/cuda:${CUDA_VERSION}-runtime-${UBUNTU}
COPY --from=gpu-burn /opt/gpu-burn /opt/gpu-burn
COPY --from=nccl-tests /opt/nccl-tests /opt/nccl-tests
COPY --from=app /out/acceptance-app /usr/local/bin/acceptance-app
LABEL org.opencontainers.image.title="gpuworks app: acceptance tests" \
      org.opencontainers.image.licenses="Apache-2.0 AND BSD-2-Clause AND BSD-3-Clause"
ENV NVIDIA_DRIVER_CAPABILITIES=compute,utility
WORKDIR /data
ENTRYPOINT []
CMD ["acceptance-app", "serve", "--data", "/data"]
