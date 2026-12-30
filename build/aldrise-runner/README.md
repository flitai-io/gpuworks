# gpuworks-runner: ALDRISE Engine

`gpuworks/gpuworks-runner:cuda13.0-aldrise<version>-rN` (linux/arm64) is
[ALDRISE Engine](https://github.com/Aldrise/aldrise-qwen4-spark) (Apache-2.0),
compiled from the unmodified release source for the GB10 of a DGX Spark
(`sm_121a`), on `nvidia/cuda:13.0.3-runtime-ubuntu24.04`. The matrix entry is
`cuda13.0-aldrise8.3.2` in
[../runner-images/matrix.yaml](../runner-images/matrix.yaml). It serves one
model, Qwen4-35B-A3B, so it is not in the system image catalog; the
`nvfp4-aldrise-nvidia-gb10` profile of `qwen/qwen4-35b-a3b` references it by
digest.

The image adds three layers to the CUDA runtime:

- the packages the HTTP front end calls: ffmpeg for video, libwebp for WebP
  images, curl for media URLs, and python3 for `release_cache.py`;
- `/opt/aldrise`: the engine (`q4_engine`), its native HTTP front end
  (`q4_http`), the proposal library and the release's decode environment;
- the launcher, `serve.sh`, and `release_cache.py`, which drops the page cache of
  the weight files once they are loaded.

`serve.sh MODEL_DIR CAL_DIR HOST PORT SERVED_NAME [engine flags]` starts both
processes with the flags of the release's `start_aldrise_v82_native.sh` and exits
when either of them does, so the platform sees a crash as a stopped container.
`MODEL_DIR` is `RadixArk/Qwen4-35B-A3B-NVFP4`; `CAL_DIR` holds the sidecar files
of the release. `Q4_*` variables set on the container override the release's
defaults.

Set `BATCH_ECAP=0` on the container. The release's default of 36 limits the
experts of a decode step as soon as two requests run together, and the answers go
wrong without an error: GSM8K at 8 concurrent requests scores 48.4%, against 96.4%
with the cap off ([upstream issue](https://github.com/Aldrise/aldrise-qwen4-spark/issues/48)).
The profile sets it. Check every new version with graded questions under
concurrency, not only with a single request.

Do not package 8.3.1 or older for sampled traffic: when a request is admitted
while others are decoding with a temperature above 0, the engine can abort. 8.3.2
fixes it.

## Build and publish

Build on a GB10 (or another arm64 host):

```sh
TAG=cuda13.0-aldrise8.3.2-r1
git clone --depth 1 -b v8.3.2 https://github.com/Aldrise/aldrise-qwen4-spark build/aldrise-runner/src
docker build -t gpuworks/gpuworks-runner:$TAG build/aldrise-runner
for ref in docker.io quay.io swr.cn-southwest-2.myhuaweicloud.com; do
  docker tag gpuworks/gpuworks-runner:$TAG $ref/gpuworks/gpuworks-runner:$TAG
  docker push $ref/gpuworks/gpuworks-runner:$TAG
done
```

`--build-arg CUDA_REPO=…` and `APT_MIRROR=…` select a mirror of the CUDA images and
of the Ubuntu packages. After publishing, pin the digest in the matrix entry's
`artifact` and run `make image-manifest`.
