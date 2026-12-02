# Acceptance test app image: the app binary (web page, suite runner and one
# job wrapper per test) and the tools its tests wrap, each built from pinned
# upstream source: gpu-burn, nccl-tests (without MPI), nvbandwidth, fio and
# stress-ng. NVIDIA DCGM is not in the image (its binary packages may not be
# redistributed); the dcgm-diag job fetches the pinned packages from NVIDIA
# on first use (see README.md). Build from the repository root:
#   docker build -f apps/acceptance/Dockerfile -t gpuworks/app-acceptance:0.4.0 .
# or `docker compose build` in apps/acceptance.

ARG CUDA_VERSION=12.8.1
ARG UBUNTU=ubuntu24.04
ARG GO_IMAGE=golang:1.26.11-bookworm

FROM nvidia/cuda:${CUDA_VERSION}-devel-${UBUNTU} AS tools-base
RUN apt-get update \
 && apt-get install -y --no-install-recommends ca-certificates git cmake libboost-program-options-dev \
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
# NVIDIA/nccl-tests v2.22.0, BSD-3-Clause. The NCCL jobs' output parser
# and their rank translation target this release
# (apps/acceptance/internal/allreduce/parse.go and world.go). The CUDA
# devel image carries the NCCL headers.
ARG NCCL_TESTS_COMMIT=826b3e67e00e479cba37196806a5e310bf1adb20
ARG GENCODE="-gencode=arch=compute_70,code=sm_70 -gencode=arch=compute_75,code=sm_75 -gencode=arch=compute_80,code=sm_80 -gencode=arch=compute_86,code=sm_86 -gencode=arch=compute_89,code=sm_89 -gencode=arch=compute_90,code=sm_90 -gencode=arch=compute_100,code=sm_100 -gencode=arch=compute_120,code=sm_120 -gencode=arch=compute_120,code=compute_120"
RUN git clone https://github.com/NVIDIA/nccl-tests.git /src/nccl-tests \
 && cd /src/nccl-tests \
 && git checkout --detach "${NCCL_TESTS_COMMIT}" \
 && make -j"$(nproc)" MPI=0 NVCC_GENCODE="${GENCODE}" \
 && mkdir -p /opt/nccl-tests/bin \
 && for t in all_reduce all_gather reduce_scatter broadcast reduce alltoall sendrecv; do \
      install -m 0755 "build/${t}_perf" /opt/nccl-tests/bin/; \
    done \
 && install -m 0644 LICENSE.txt /opt/nccl-tests/LICENSE.txt

FROM tools-base AS nvbandwidth
# NVIDIA/nvbandwidth v0.9, Apache-2.0. The nvbandwidth job's parser targets
# its JSON output (apps/acceptance/internal/nvbw/parse.go). Boost and the
# CUDA runtime are linked statically, so the image needs neither.
ARG NVBANDWIDTH_COMMIT=4a49bdae82d69e69330a88746cb12b449796ee8b
RUN git clone https://github.com/NVIDIA/nvbandwidth.git /src/nvbandwidth \
 && cd /src/nvbandwidth \
 && git checkout --detach "${NVBANDWIDTH_COMMIT}" \
 && cmake -S . -B build -DCMAKE_BUILD_TYPE=Release -DBoost_USE_STATIC_LIBS=ON \
      -DCMAKE_CUDA_ARCHITECTURES="70;75;80;86;89;90;100;120" \
 && cmake --build build -j"$(nproc)" \
 && install -D -m 0755 build/nvbandwidth /opt/nvbandwidth/nvbandwidth \
 && install -m 0644 LICENSE /opt/nvbandwidth/LICENSE \
 && install -m 0644 Licenses.txt /opt/nvbandwidth/Licenses.txt \
 && cp -L "$(find /usr/share/doc -path "*boost*program*options*/copyright" | head -1)" /opt/nvbandwidth/boost-copyright \
 && chmod 0644 /opt/nvbandwidth/boost-copyright

FROM tools-base AS fio
# axboe/fio 3.41, GPL-2.0-only, shipped as a separate program the
# storage-fio job runs (its source: https://github.com/axboe/fio at this
# commit). Static, with only the synchronous I/O engines the job uses.
ARG FIO_COMMIT=ed675d3477a70a42d2e757b713f6c7125a27cdca
RUN git clone https://github.com/axboe/fio.git /src/fio \
 && cd /src/fio \
 && git checkout --detach "${FIO_COMMIT}" \
 && ./configure --build-static --disable-native \
 && make -j"$(nproc)" \
 && strip fio \
 && install -D -m 0755 fio /opt/fio/fio \
 && install -m 0644 COPYING /opt/fio/COPYING

FROM tools-base AS stress-ng
# ColinIanKing/stress-ng V0.20.01, GPL-2.0-or-later, shipped as a separate
# program the cpu-mem job runs (its source:
# https://github.com/ColinIanKing/stress-ng at this commit).
ARG STRESS_NG_COMMIT=00559dcb1bae3ef12295a1420683094a7d1389e0
RUN git clone https://github.com/ColinIanKing/stress-ng.git /src/stress-ng \
 && cd /src/stress-ng \
 && git checkout --detach "${STRESS_NG_COMMIT}" \
 && make -j"$(nproc)" STATIC=1 \
 && strip stress-ng \
 && install -D -m 0755 stress-ng /opt/stress-ng/stress-ng \
 && install -m 0644 COPYING /opt/stress-ng/COPYING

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

# The CUDA base image with only the libraries the tools load: cuBLAS
# (gpu-burn, and DCGM's diagnostic plugins once fetched) and NCCL
# (nccl-tests), at the versions the devel image built against, and the
# RDMA user-space libraries NCCL's InfiniBand/RoCE transport opens
# (libibverbs and its providers; without them NCCL falls back to sockets).
FROM nvidia/cuda:${CUDA_VERSION}-base-${UBUNTU}
ARG CUBLAS_PACKAGE=libcublas-12-8=12.8.4.1-1
ARG NCCL_PACKAGE=libnccl2=2.25.1-1+cuda12.8
RUN apt-get update \
 && apt-get install -y --no-install-recommends ca-certificates "${CUBLAS_PACKAGE}" "${NCCL_PACKAGE}" libibverbs1 ibverbs-providers \
 && rm -rf /var/lib/apt/lists/* /usr/local/cuda/targets/x86_64-linux/lib/libnvblas*
COPY --from=gpu-burn /opt/gpu-burn /opt/gpu-burn
COPY --from=nccl-tests /opt/nccl-tests /opt/nccl-tests
COPY --from=nvbandwidth /opt/nvbandwidth /opt/nvbandwidth
COPY --from=fio /opt/fio /opt/fio
COPY --from=stress-ng /opt/stress-ng /opt/stress-ng
COPY apps/acceptance/NOTICE /usr/share/doc/acceptance-app/NOTICE
COPY --from=app /out/acceptance-app /usr/local/bin/acceptance-app
LABEL org.opencontainers.image.title="gpuworks app: acceptance tests" \
      org.opencontainers.image.licenses="Apache-2.0 AND BSD-2-Clause AND BSD-3-Clause AND GPL-2.0-only AND GPL-2.0-or-later"
ENV NVIDIA_DRIVER_CAPABILITIES=compute,utility
WORKDIR /data
ENTRYPOINT []
CMD ["acceptance-app", "serve", "--data", "/data", "--instance", "/instance"]
