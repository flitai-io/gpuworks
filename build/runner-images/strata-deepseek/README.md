# Strata DeepSeek CUDA runner

This recipe preserves DeepSeek support on **Strata v0.2.13**, source commit `d2f096475817d4666c364c820b0ca830f751cfc5`.
It rebuilds the **0.1.59 native engine**; 0.2.13 is the application release, not the engine version.
Source and dependency pins are recorded in [source-manifest.json](source-manifest.json).
Later upstream application/setup versions no longer start DeepSeek; this runner prepares and serves the pinned model independently.
It is separate from the Qwen runner: the Qwen MTP/vision assets and old queue patch do not apply.
The image serves ISTA-DAS 2.00 bpw text requests with the upstream OpenAI-compatible API.
The six external GGUF files and one metadata GGUF bundled in the image are pinned, including sizes and SHA-256, in
[model-manifest.json](model-manifest.json). Their total is 256,816,878,701 bytes.
The metadata file contains no weight tensors and is not registered as an independent model.
The runtime never calls setup or launch and never downloads missing components.

## Build

Run large downloads and builds on the authorized build machine, in its task directory.
Use an existing authorized container runtime with an explicit endpoint. This recipe needs no additional Docker daemon.
Check free memory, storage and existing tasks first; limit the build's total memory, swap, runtime and compiler jobs.

Prepare this directory as the build context with the pinned release archive:

- `metadata/DeepSeek-V4.1-Flash-1017-UD-Q8_K_XL-00001-of-00009.gguf`: the 5,780,589-byte metadata file from
  `unsloth/DeepSeek-V4.1-Flash-1017-GGUF`, revision `8a6ec9cf118e785a362ea94ee123c61c70553be6`,
  path `UD-Q8_K_XL/DeepSeek-V4.1-Flash-1017-UD-Q8_K_XL-00001-of-00009.gguf`.
  SHA-256: `cc15d470afcb030558bbc4d8e2ccd840182e2e95de1a95198138efe63a5fd99f`.
- `source/strata-archive` from the archive URL and SHA-256 in `source-manifest.json`. Both native build recipes verify it before extraction.

The verified source archive contains only files from the pinned revision.
GGML is already vendored in `third_party/strata-ggml`, frozen at llama.cpp commit
`3cf03257f219afbe7334045ff7c6a06ac68c627d`. The pin marker is `third_party/ggml/VERSION.txt`. Both recipes verify that marker and run upstream's
`tools/check_vendored.py` to check every file against its manifest. They use this default CMake source;
no external llama.cpp checkout or `STRATA_GGML_DIR` override is needed.
The vendored tree includes DeepSeek's CPU lane and the CUDA MMQ headers and quantization instances.
The text-only pack tool uses the Python standard library; the separate vision reader and setup's
gguf-py path, which would need the full llama.cpp repository, are not used here.
Do not put the six external weight files in the build context. The small metadata file is the only model input bundled in the image; both recipes check its size and hash. The CUDA build/runtime bases can be overridden with digest-pinned mirrors through
`CUDA_BUILD_IMAGE` and `CUDA_RUNTIME_IMAGE`; their defaults pin the NVIDIA CUDA 13.0.0 Ubuntu 24.04 manifests. The clean build installs apt packages from the base distribution repositories and Python packages from upstream's version-pinned requirements. Those package inputs are not a hash lock.

```sh
docker --host unix:///var/run/docker.sock build \
  --build-arg BUILD_JOBS=4 \
  --tag quay.io/gpuworks/gpuworks-runner:cuda13.0-strata0.1.59-r5 \
  --file Dockerfile .
```

The build targets only `strata-dsv41`, with portable AVX2 CPU code and CUDA SASS for sm75, sm86 and sm89,
plus compute89 PTX. The upstream release DeepSeek package only includes sm86/sm89/sm120;
sm75 here is a source build, whose kernels include the pre-sm80 fallback. Compilation alone does not establish
successful inference on Turing or mixed GPUs. CUDA 13 requires NVIDIA driver 580.65 or newer.

For an offline reproduction where the CUDA development image cannot be fetched,
[Dockerfile.cached](Dockerfile.cached) requires an explicit `--build-arg BASE_IMAGE=<compatible-toolchain-image>`; no local image ID is assumed. Docker rejects an omitted/empty base before running build steps. The recorded build used the r3 runner's cached compiler and Python environment.
It replaces its source tree and rebuilds the native engine and libraries from v0.2.13.
It verifies `source/strata-archive` against the required
`STRATA_ARCHIVE_SHA256` build argument before extracting it. The argument must also equal the pinned archive hash; a different archive cannot acquire the fixed source identity.
Obtain the archive from the exact Strata commit in `source-manifest.json` and retain its download/hash evidence.
The recipe records `BUILD_ID`/`SOURCE_REVISION` for archive source; it does not invent Git metadata.
It replaces all old source and the launch entrypoint, retains the existing virtual environment,
and checks its imports and package consistency without downloading dependencies.
This recipe retains the r3 image's original layers and a compiler-output layer, and must be identified separately in build evidence.
Compilation and packaging are separate steps so a packaging failure can reuse the compiled output.
For the published r4 image, a bounded container replayed the cached recipe's source checks,
native compilation and packaging, then committed its completed filesystem once.
The resulting image passed offline qualification; the classic Docker builder attempt did not complete.
The clean multi-stage recipe has not been built in this validation.
Both recipes explicitly bundle `libstrata_kq.so`, as upstream's CUDA package does:
the optional K-quant prompt path loads it with `dlopen`, so an ordinary linked-library dependency scan does not find it.

The r5 adapter update is built with `Dockerfile.r5`. It takes the published r4 runtime by manifest digest and updates the GPUWorks entrypoint and image metadata. The native engine and bundled Engram metadata come from that base. The runner matrix lists the prebuilt image as manual-only because the adapter requires the six inputs supplied by the DeepSeek template. The image catalog supplies the Quay and Docker Hub pull sources. The DeepSeek entrypoint suite and runtime checks validate the adapter recipe. Third-party attribution is recorded in the runner NOTICE.

## Mount and launch contract

GPUWorks supplies `--model PATH --host 127.0.0.1 --port PORT --served-model-name NAME` for host-network deployments. Strata uses the deployment name in OpenAI responses and `/v1/models`.
`--model` identifies the directory containing the first IQ2_XXS shard. The other five external component directories are named by:

| Environment variable | Component |
| --- | --- |
| `STRATA_DSV41_SHARD2_DIR` | IQ2_XXS shard 2 |
| `STRATA_DSV41_SHARD3_DIR` | IQ2_XXS shard 3 |
| `STRATA_DSV41_SHARD4_DIR` | IQ2_XXS shard 4 |
| `STRATA_DSV41_ENGRAM_DIR` | IQ4_NL Engram |
| `STRATA_DSV41_DSPARK_DIR` | Q8_0 DSpark |

The pinned metadata is read from `/opt/gpuworks/strata-deepseek/metadata/` by default and its full SHA-256 is checked at each start.
An explicit `STRATA_DSV41_ENGRAM_META_DIR` directory override remains supported and must contain that same pinned file.
It requires no platform model record or auxiliary mount. Each of the six external mounts can be read-only. The entrypoint finds exactly one file with the manifest's filename beneath each directory,
checks its size and GGUF magic, and rejects missing, ambiguous or incomplete inputs before preparing state.
Hugging Face snapshot symlinks must resolve inside the container. If their blob directory lies outside the mounted path, register a directory with materialized GGUF files.
The manifest records the expected SHA-256 for each external file for independent verification. GPUWorks downloads check file sizes against the repository listing. Startup checks sizes and GGUF headers for the six external files and verifies the SHA-256 of the bundled metadata.

The entrypoint creates a small symlink farm and fresh pack under `/strata-data` (override `--data-dir`).
It exports indexes and tokenizer data using upstream's plain ISTA-DAS recipe and shipped hot-expert profile,
then checks the result with `strata-dsv41 --pack-info`. It does not rewrite or copy weights.
Preparing the pack inside the container records its actual mounted paths. Do not reuse a host-generated pack with other paths.
Preparation failure removes only that attempt's newly created state; a completed start retains its pack and logs for diagnosis.

The server runs with `--offline` and vision off. Defaults: 8K context, one request at a time, DSpark auto.
Options: `--context 8192..1048576`, `--parallel 1..8`, `--mmap-experts auto|on|off`, `--cpu-threads N`, `--ssd-cache GB`,
`--max-queue 0..4096` and `--queue-timeout 0.1..600`. Set `--max-queue` when using `--queue-timeout`. `--ssd-cache` names upstream's RAM expert-store budget.
`--mmap-experts` is omitted from the native command by default, preserving upstream's automatic placement.
Explicit modes pass through unchanged: `on` keeps CPU experts backed by the model files, with caching still managed
by the engine; `off` copies as many as fit in the RAM available after GPU loading, retaining upstream's 8 GiB margin.
If they do not all fit, upstream copies the hottest subset, leaves the rest in place and reports that fallback.
`auto` explicitly requests upstream's automatic placement. The native engine may also adjust its prompt chunk,
buffers and expert placement for the selected mode.
The assigned `CUDA_VISIBLE_DEVICES` passes through unchanged; no config GPU list overwrites it.
Mixed-card tensor parallelism may be reduced by the quantization's block alignment; the engine can still split layers.

For a directly exposed backend, `--api-key-env NAME` reads its key from the named environment variable and writes
one literal key to the runtime config with mode 0600. GPUWorks uses its existing authenticated gateway and internal agent access;
this adapter adds no new authentication protocol. Publish test ports on host loopback.
The built-in template targets Linux host networking and binds to `127.0.0.1`.
For a standalone bridged Docker deployment, use `--host 0.0.0.0` inside the container and publish the API port on host loopback.

The entrypoint replaces itself with the server. The API binds only after the engine reports `READY`;
the engine READY timeout is 3600 seconds. Index preparation defaults to 600 seconds. Set `--pack-timeout SECONDS` with a larger deployment startup timeout for slow storage. Pack inspection has a separate 60-second limit. `/health` and `/v1/models` are available once serving.
The server provides streaming chat, reasoning, DSML tool calls and native metrics without the old queue asset.

## Small offline checks

```sh
make test-runner-image-scripts
```

This target is a prerequisite of `test-unit-checked` and runs in `make test` and CI.
Run new cases serially under an OS memory/swap/runtime limit. These fixtures use tiny files and real short child processes,
cover bundled metadata defaults/hash failures and missing/ambiguous/truncated external components, preserve GPU assignment and read-only weight contents,
inspect the generated offline text configuration, and verify SIGTERM reaps a running pack child and removes partial state.
They do not validate GPU kernels or model output.
