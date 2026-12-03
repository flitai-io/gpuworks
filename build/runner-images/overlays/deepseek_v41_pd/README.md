# DeepSeek V4.1 H20 P/D bundle

This profile runs two SGLang servers and the OpenAI-compatible router inside
one eight-GPU Docker workload. GPUWorks manages it with the existing callable
engine. Prefill uses TP4/CP4; decode uses TP4 with attention DP4 and LM-head DP4.
Both use DSPARK block size 5 and a 1,000,000-token context. Prefill uses 32,768-token chunks
and admits eight requests per batch. The router admits eight active requests and one active image request.

The matrix pins the base image by digest. The engine build downloads the
SGLang organization archive at `a776851c97253bf6bb43e9de9dc543cd22d8de73`,
checks its SHA-256 and applies the Apache-2.0 H20 backports in
`engine-backports/`. Each patch mirrors the path of one upstream Python file.
Their reference is the [authors' H20 implementation](https://github.com/SYChen123/sglang/commit/b07c70112c175eb7ca3c157c7bbc7847cc398d7d).
The installer verifies the complete reconstructed Python source tree before building the wheel.
For offline builds, place the upstream archive at `source-cache/<archive-sha256>.tar.gz`
under this overlay. The wheel builder applies the same archive and source-tree checks
to both cached and downloaded input. The runtime image receives the resulting wheel.

`runtime-manifest.json` owns the original and patched hashes. The prefill copy
is installed separately from the decoder's package. The Gluon kernel was split
at top-level definitions; its function ASTs match the measured source. Weights
are supplied by the deployment and remain read-only. Experimental masked-MoE
and Stream-K changes are excluded.

To build the template image through the repository's matrix, run:

```sh
cd build/runner-images
./build.sh --only cuda13.0-h20-sglang0.5.23 --no-push --platform linux/amd64
```

## Deployment

The catalog mounts its launcher archive read-only at `/opt/gpuworks/h20-pd-launcher`.
It supplies the role profile, supervisor and HTTP router to the existing H20 r1 engine image.
The prefill kernels and installed SGLang packages come from the image.
After a launcher change, run `python3 pack_launcher.py` from this directory and update
the asset SHA-256 in the model YAML. The 1M launcher with archive SHA-256
`bdd0de3bfb248370be712f84c1d4578b1a8d6a5d6025bf9aa71d49bbda5e1fce` was tested on eight H20-3e GPUs
with the locally built r1 image (config digest
`sha256:0c2428e6dda8c4f65d0834c7b0229e7e391e595255e9888186c7828511635042`).

- Use one node with eight H20-3e GPUs, at least 140 GiB per GPU, and the measured
  2 TiB host-memory configuration. The catalog admits 124 GiB per GPU to account
  for two model processes rather than treating the bundle as TP8.
- The variant declares host IPC, `SYS_NICE`, `IPC_LOCK`, and unlimited memlock. NUMA binding is
  strict: a failed `numactl` command fails startup instead of silently running
  with a different memory policy.
- The variant sets a 10800-second startup timeout for both the platform and the supervisor. Reloading the two workers from shared storage can take longer than an hour. The launcher accepts the
  model path, served name, bind address and API port from platform variables.
  The launcher checks internal ports including the decoder's DP rank sockets.
- The first four assigned GPUs are prefill and the last four are decode. GPU
  UUIDs keep that selection correct after Docker's device-index remapping.
  On multi-NUMA hosts, select each group on its nearest NUMA node. On single-NUMA
  guests where PCI affinity is unavailable, both roles bind to the sole online node.
- P and D have separate homes, caches and environments. Only P receives the
  override package through `PYTHONPATH`. The variant declares a writable per-instance
  directory at `/root/.cache/gpuworks-deepseek-pd` for compiler artifacts.

## Health, logs and lifecycle

The router starts only after both engines become healthy. Its `/health` checks
both roles. Each health or metrics probe has a three-second deadline for the pair.
Logs carry `[prefill]`, `[decode]` and `[router]` prefixes. The router serves
`sglang:token_usage` (KV occupancy) and `sglang:cache_hit_rate` (prefix hits)
from the prefill worker. Other native metric families come from the decoder.
Both upstream metric endpoints must respond. Request-level prefix-cache hits
come from prefill usage and are independent of KV-pool occupancy.

The foreground supervisor owns all three process groups. Any role exit fails
the whole workload and terminates the remaining workers. SIGTERM shuts them
down together; Tini reaps orphaned children. GPUWorks can then recreate the
single instance according to its existing policy.

## Validation

Install `requirements-test.txt` and run `python3 -m unittest -v test_configuration test_supervisor test_router` in this directory
on Linux. These checks exercise actual process-group failure and shutdown using
small HTTP children without opening a GPU context. Hardware acceptance must
also verify loaded source hashes, functional streaming, recovery, and the
140000-input/220-output C32/C64 benchmark with one warm-up and two measured
rounds. A successful import or health check alone is not performance acceptance.

`@@` also identifies the pinned `router.py` FastAPI route registration and
the hash-checked AST/exec reference loader. These immutable sources retain
their measured bytes. Dynamic package selection and JIT integration must be checked
against the installed manifest and the code actually loaded in the container.

Hardware acceptance on 2026-11-15 used the management-built r2 image. The
140000/220 C32/C64 protocol above passed with zero native cached tokens;
TTFT/TPOT regressions were at most 3.2%. A Router failure cleared the old GPU
processes in 14.7 seconds and the managed replacement became ready in about
600 seconds. These measurements cover the earlier H20-3e configuration.

On 2026-12-03 the 1M launcher served ordinary SSE, an image and a 995,008-token
input. The engine rejected a 1,001,028-token chat input with HTTP 400 and served
the next short request. At 140K input and 220 output tokens, mean TTFT was
67.29 s at C32 and 130.84 s at C64. This was 13.65% and 12.48% slower than the
earlier 262K-chunk profile on the same node. TPOT was 8.07 and 7.97 ms/token.
One hundred shared-prefix requests through the gateway reported 99.93% token
hits excluding warm-up. The launcher used in that run read the decoder's native
`cache_hit_rate`, so the deployment monitor showed 0% during that workload.
