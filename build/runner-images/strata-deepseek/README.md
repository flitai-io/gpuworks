# Strata DeepSeek CUDA runner

This recipe preserves DeepSeek support on **Strata v0.2.13**, source commit `d2f096475817d4666c364c820b0ca830f751cfc5`.
It rebuilds the **0.1.59 native engine**; 0.2.13 is the application release, not the engine version.
Source and dependency pins are recorded in [source-manifest.json](source-manifest.json).
Later upstream application/setup versions no longer start DeepSeek; this runner prepares and serves the pinned model independently.
It is separate from the Qwen runner: the Qwen MTP/vision assets and old queue patch do not apply.
The image serves ISTA-DAS 2.00 bpw text requests with the upstream OpenAI-compatible API.
The seven external GGUF files are pinned, including sizes and SHA-256, in
[model-manifest.json](model-manifest.json). Their total is 256,811,172,160 bytes.
The backbone is ISTA-DASLab's six-shard set in llama.cpp's own layout: shard 1 holds metadata only, shards 2 to 5 the weights,
and the Engram file is shard 6. The earlier four-shard files are no longer in the repository, and r5 and older only read those.
The runtime never calls setup or launch and never downloads missing components.

## Build

The published `cuda13.0-strata0.1.59-r6` is a Linux amd64 prebuilt runner.
Quay and Docker Hub carry manifest digest `sha256:2de9b7d2d60c4b9873c896c76c260ef95288281d4f8dbf0ce03c9e66c02b4715`.
The template provides both pull references. The matrix keeps the runner out of the system image catalog because it requires the template's seven mounts.
The prebuilt release checks use the registry manifest. The image metadata retains its original DeepSeek-specific build identifier.
Third-party attribution is recorded in the runner [NOTICE](../NOTICE).

Use [Dockerfile.r6](Dockerfile.r6) to reproduce the adapter on the published r5 runtime
(`sha256:d4b3454c31294edd3db35883ac77d380915c43173557bce084442afde6fac1e9`).
The pinned base supplies the native engine, while `Dockerfile.r6`
copies `entrypoint.py`, [model-manifest.json](model-manifest.json) and `source-manifest.json` explicitly.
Build from this directory:

```sh
docker build --file Dockerfile.r6 --tag strata-deepseek:r6-local .
```

Use a new revision for any changed release.

For a source rebuild, [Dockerfile.cached](Dockerfile.cached) requires an explicit
`--build-arg BASE_IMAGE=<compatible-toolchain-image>` with the CUDA 13 compiler
and the pinned Strata Python environment. Prepare `source/strata-archive` in this directory, from the pinned URL and SHA-256 in [source-manifest.json](source-manifest.json).
Pass the same archive SHA-256 via `--build-arg STRATA_ARCHIVE_SHA256`.

The source rebuild verifies the archive. Keep the external weights outside the build context.
The archive supplies GGML under `third_party/strata-ggml`, pinned to llama.cpp
`3cf03257f219afbe7334045ff7c6a06ac68c627d`. The recipe verifies the separate marker at
`third_party/ggml/VERSION.txt` and runs upstream's `tools/check_vendored.py`.
It builds `strata-dsv41` with portable AVX2 CPU code, CUDA SASS for sm75, sm86, and sm89,
and compute89 PTX, and includes the optional `libstrata_kq.so` runtime library.
CUDA 13 requires NVIDIA driver 580.65 or newer.
Use the published r5 digest for r6 reproduction. A source rebuild depends on the supplied
toolchain image and needs separate qualification.

## Mount and launch contract

GPUWorks supplies `--model PATH --host ${API_HOST} --port PORT --served-model-name NAME`, expanding `${API_HOST}` for the node's runtime (`0.0.0.0` by default for container runtimes, or `127.0.0.1` for the host non-container runtime). Strata uses the deployment name in OpenAI responses and `/v1/models`.
`--model` identifies the directory containing the first IQ2_XXS shard. The other six external component directories are named by:

| Environment variable | Component |
| --- | --- |
| `STRATA_DSV41_SHARD2_DIR` | IQ2_XXS shard 2 |
| `STRATA_DSV41_SHARD3_DIR` | IQ2_XXS shard 3 |
| `STRATA_DSV41_SHARD4_DIR` | IQ2_XXS shard 4 |
| `STRATA_DSV41_SHARD5_DIR` | IQ2_XXS shard 5 |
| `STRATA_DSV41_ENGRAM_DIR` | IQ4_NL Engram |
| `STRATA_DSV41_DSPARK_DIR` | Q8_0 DSpark |

The Engram hash parameters come from shard 1; r5 and older bundled them in the image. Each of the seven mounts can be read-only. The entrypoint finds exactly one file with the manifest's filename beneath each directory,
checks its size and GGUF magic, and rejects missing, ambiguous or incomplete inputs before preparing state.
Hugging Face snapshot symlinks must resolve inside the container. If their blob directory lies outside the mounted path, register a directory with materialized GGUF files.
The manifest records the expected SHA-256 for each external file for independent verification. GPUWorks downloads check file sizes against the repository listing. Startup checks the size and GGUF header of each.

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
The built-in template passes `--host ${API_HOST}` so the runtime selects the appropriate bind address (including Kubernetes and bridged Docker). For a standalone bridged Docker deployment, use `--host 0.0.0.0` inside the container and publish the API port on host loopback.

The entrypoint replaces itself with the server. The API binds only after the engine reports `READY`;
the engine READY timeout is 3600 seconds. Index preparation defaults to 600 seconds. Set `--pack-timeout SECONDS` with a larger deployment startup timeout for slow storage. Pack inspection has a separate 60-second limit. `/health` and `/v1/models` are available once serving.
The server provides streaming chat, reasoning, DSML tool calls and native metrics without the old queue asset.

## Small offline checks

```sh
make test-runner-image-scripts
```

This target is a prerequisite of `test-unit-checked` and runs in `make test` and CI.
These fixtures use tiny files and real short child processes,
cover missing/ambiguous/truncated components, preserve GPU assignment and read-only weight contents,
inspect the generated offline text configuration, and verify SIGTERM reaps a running pack child and removes partial state.
They do not validate GPU kernels or model output.
