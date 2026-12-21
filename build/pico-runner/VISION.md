# Pico image input on four DGX Sparks

The vision image combines the Pico binaries with the pinned arm64 NVIDIA
PyTorch 25.09 runtime. The encoder and video helper come from the same
upstream spark-max revision as the HTTP frontend. The Python wheels are
hash-pinned and installed during the build. See the checkpoint layout in
the [model profile](../../internal/server/inferencecatalog/seed/catalog/models/deepseek-ai/deepseek-v4.1-flash-1017/README.en.md).

Set `PICOLAUNCH_SRC` as described in the [launcher build instructions](README.md).
Build both linux/arm64 images together from this directory:

```sh
docker buildx bake --load
```

Bake supplies the locally built text image directly to the vision target.
To build the image-input fix in isolation on the original released launcher,
use `docker buildx build --platform linux/arm64 -f Dockerfile.vision .`.
The vision template selects the launcher's existing `--front-bin` interface.
Its rank-0 child starts the loopback encoder with `VISION_PRELOAD=1`, waits
for that process to report a successful bind, then starts the HTTP frontend
with the same address. During startup a failed encoder keeps the frontend
offline. Once serving, an encoder exit triggers a restart on the same port
with bounded backoff. The frontend remains running for text requests.
A frontend exit or launcher shutdown stops the encoder. Set
`PICO_VISION_PORT` to override the local port (18950).

The vision-r2 template mounts six individual files at the pinned checkpoint
revision. `PICO_VISION_COMPONENTS` lists their read-only roots in the order
of `VISION_FILES`. The wrapper creates temporary symlinks on rank 0 and
leaves the downloaded weights untouched. For an existing, complete
checkpoint directory the standalone wrapper also accepts
`PICO_VISION_MODEL_DIR` when no components are specified.

The image retains the Pico licence and upstream NOTICE, the Python wheels'
distribution notices, and the [NVIDIA PyTorch base and its terms](https://catalog.ngc.nvidia.com/orgs/nvidia/containers/pytorch?version=25.09-py3).
