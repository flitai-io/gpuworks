# HAMi-core libvgpu assets

The NVIDIA dGPU backend embeds one HAMi-core `libvgpu.so` per agent
architecture. Each agent binary carries only the build for its own `GOOS` and
`GOARCH`; the files below live on disk as the full set.

| File | Architecture | sha256 |
|---|---|---|
| `internal/assets/bin/libvgpu.so` | linux/amd64 (x86-64 ELF) | `f9deed220ccb089ba8bd30cc867ecfe79fba149fd621daa0d4cc1579f3837371` |
| `internal/assets/bin/libvgpu-arm64.so` | linux/arm64 (AArch64 ELF) | `2460a8ff841d22e95e25fa08ec1ea0b275512f400fa6135efe38b018da8b6236` |

Both are checked by `make check-libvgpu`, which runs
`scripts/check_libvgpu_compat.sh` once per file (GLIBC symbol baseline,
required dynamic dependencies, and the sha256 in
`internal/assets/bin/manifest.sha256`). CI runs the same target.

## amd64

The amd64 library is built from [HAMi-core 5496322](https://github.com/Project-HAMi/HAMi-core/commit/5496322f2fb3e71bf1eca014fba3c9bc59ab8ffd)
with [online-limits.patch](online-limits.patch) (GWKS-1006). The agent sets
`GPUWORKS_DGPU_LIVE_LIMITS=1` on amd64 NVIDIA slices. A process starting
after a live resize can see a nonzero shared limit different from its nonzero
startup value. In that case only, the library logs the two values at INFO.
The shared cache format, allocation checks and SM-limit errors are unchanged.
Recreate existing containers to pick up both the new library and the marker.

Rebuild in an empty directory with GCC 8.5.0, CMake 3.31.8 and CUDA 13.0
on x86-64. Set `patch_file` to the absolute path of the patch above.
The tarball has no Git metadata. Pin the revision string and skip configuring
the upstream test executables that require nvcc.

```sh
set -eu
rev=5496322f2fb3e71bf1eca014fba3c9bc59ab8ffd
curl -fLsS "https://codeload.github.com/Project-HAMi/HAMi-core/tar.gz/$rev" -o hami.tgz
echo '243c9360260cb5f6ef0eb850604cd4626f985b9f0da1e1ec832186fb271dba72  hami.tgz' | sha256sum -c -
mkdir source
tar xzf hami.tgz --strip-components=1 -C source
(cd source && git apply "$patch_file")
sed -i -e 's/^get_git_hash(GIT_HASH)$/set(GIT_HASH 5496322)/' \
  -e '/^add_subdirectory(test)$/d' source/CMakeLists.txt
export LC_ALL=C CI_COMMIT_REF_NAME=gpuworks SOURCE_DATE_EPOCH=1704067200
export LIBRARY_PATH=/usr/local/cuda/targets/x86_64-linux/lib/stubs
cmake -S source -B build -DCMAKE_DISABLE_FIND_PACKAGE_Git=ON \
  -DDLSYM_HOOK_ENABLE=1 -DMULTIPROCESS_LIMIT_ENABLE=1 \
  -DHOOK_MEMINFO_ENABLE=1 -DHOOK_NVML_ENABLE=1 -DTEST_DEVICE_ID=0 \
  -DCMAKE_BUILD_TYPE=Debug -DCMAKE_C_FLAGS="-ffile-prefix-map=$PWD=/usr/src/hami-core"
cmake --build build --target vgpu -j2
sha256sum build/libvgpu.so
```

## arm64

Taken from the official HAMi image:

- image: `projecthami/hami:v2.11.0`
- OCI index digest: `sha256:caab978ed50e53163c31ed7c4650c4e6e5d8facf157f377c26e021ff5fa3e5ce`
- linux/arm64 manifest digest: `sha256:8efcf26c2964896bdb81066a71bfe408341269388e86c1b773262b5431c948e8`
- image config digest: `sha256:0bdab29026eef477934de4c3c7c72eb9d260d3f4cb1777e8adc8d69a04fa3bc9`
- HAMi revision (image label `org.opencontainers.image.revision`): `de6be6a042a2fd1f4e46ad71cdf87270db3c382a`
- HAMi-core submodule `libvgpu` at that revision: `17212525d27ac156955ab940c5d51df33d9e0d09`
- path in the image: `/k8s-vgpu/lib/nvidia/libvgpu.so.v2.11.0`

Extraction (the digests make the artifact retrievable byte-for-byte; this is
not a source build):

```sh
docker pull --platform linux/arm64 \
  projecthami/hami@sha256:8efcf26c2964896bdb81066a71bfe408341269388e86c1b773262b5431c948e8
cid=$(docker create --platform linux/arm64 \
  projecthami/hami@sha256:8efcf26c2964896bdb81066a71bfe408341269388e86c1b773262b5431c948e8)
docker cp "$cid:/k8s-vgpu/lib/nvidia/libvgpu.so.v2.11.0" libvgpu-arm64.so
docker rm "$cid"
sha256sum libvgpu-arm64.so  # 2460a8ff841d22e95e25fa08ec1ea0b275512f400fa6135efe38b018da8b6236
```

Measured properties of the extracted file:

- ELF 64-bit LSB, AArch64.
- Highest required GLIBC symbol version: `GLIBC_2.17` (`objdump -T`).
- `NEEDED`: `libcuda.so.1`, `libnvidia-ml.so.1`, `libpthread.so.0`, `libc.so.6`.
- The HAMi shared-region ABI is unchanged from the amd64 asset's commit:
  magic `19920718`, major/minor `1`/`2`, and
  `shared_region_t`/`shrreg_proc_slot_t` have the same fields in the same
  order, so `internal/agent/dgpucache` reads both builds with the same offsets.

Rebuilding from source instead of extracting would additionally pin the
HAMi-core commit above, the build image digest, the toolchain, and the build
flags, and must re-run the checks below on the new artifact.

## License

Both builds come from the Apache-2.0 Project-HAMi/HAMi project (HAMi-core);
`LICENSES/HAMi-core-NOTICE.txt` carries the upstream NOTICE, and the top-level
`LICENSE` is the Apache-2.0 text. The arm64 build needs no further license
text.

## Verification performed for the arm64 asset

- `scripts/check_libvgpu_compat.sh` on both files: GLIBC_2.17, required
  dependencies and manifest sha256 pass.
- `internal/assets` tests with `GOARCH=arm64` on a GB10 (NVIDIA RTX Spark N1X,
  aarch64): `TestExtractLibvgpuConcurrent`, `TestEmbedKeepsOnlyThisArchitecture`
  and `TestVerifyMatchesThisBinary` pass, extracting the 851,936-byte asset.
- Container-level limit enforcement on the same node: with
  `LD_PRELOAD=libvgpu-arm64.so` and `CUDA_DEVICE_MEMORY_LIMIT_0`, CUDA driver
  API, libcudart, `cuGetProcAddress`/`cudaGetDriverEntryPoint` and torch
  allocations all stop at the limit; the dGPU partition then reports `ready`
  and a 20 GiB-limited sglang deployment serves `/health`,
  `/v1/models` and `/v1/chat/completions` at 200.
