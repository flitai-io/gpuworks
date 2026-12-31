# Voxtral-Mini-4B-Realtime-2602 pre-start patch asset

This recipe builds the digest-pinned pre-start patch archive shipped by the
built-in `mistralai/voxtral-mini-4b-realtime-2602` inference template.

## Output and target spec

- **Asset path**: `internal/server/inferencecatalog/seed/catalog/models/mistralai/voxtral-mini-4b-realtime-2602/assets/voxtral-realtime-patch.tar.gz`
- **Target spec**: `bf16-vllm-nvidia-general` (Ampere+, `gpuworks/gpuworks-runner:cuda13.0-vllm0.30.0-r4`), unpacked to `/opt/gpuworks/voxtral-realtime-patch` and executed via `pre_start_script`.
- **Not wired on**: `bf16-vllm-ppu-2769294d`, which runs a vendor vLLM build whose source files are not digest-verified.

## Upstream scope and defects fixed

`voxtral_realtime_patch.py` (Apache-2.0) pins exact SHA-256 digests of the
upstream vLLM `v0.23.0`, `v0.30.0`, and `v0.34.0` files
`entrypoints/speech_to_text/realtime/connection.py` and
`model_executor/models/voxtral_realtime.py` (fixtures stored under
`internal/server/inferencecatalog/seed/testdata/voxtral-realtime/`):

1. Zero-pads and flushes the final partial audio frame at EOF so utterances
   without trailing silence do not drop tail words.
2. Starts generation on a final-only `input_audio_buffer.commit` so clients
   receive `transcription.delta` and `transcription.done`.
3. Awaits cancelled audio/token feeder tasks on all three versions, and awaits
   the cancelled generation task on `v0.23.0` and `v0.30.0` (upstream `v0.34.0`
   already awaits the cancelled generation task).

The script verifies both input and patched output digests so restarts are
idempotent and any unpinned upstream drift fails container start loudly.

## Rebuild and verify

Run from the repository root with Python 3 (standard library only):

```sh
# Rebuild the archive deterministically
python3 -B build/inference-templates/voxtral-realtime/build.py

# Verify the checked-in archive matches rebuilt bytes
python3 -B build/inference-templates/voxtral-realtime/build.py --check
```

After updating the archive, update `sha256` and `size_bytes` in
`internal/server/inferencecatalog/seed/catalog/models/mistralai/voxtral-mini-4b-realtime-2602/model.yaml`.

## Regression tests

`make test-inference-template-assets` runs `build.py --check` and
`test_voxtral_realtime_patch.py` with the Python standard library. Full
behavioral harness tests against the pinned vLLM `v0.23.0`, `v0.30.0`, and
`v0.34.0` fixtures run via Go:

```sh
python3 -B build/inference-templates/voxtral-realtime/test_voxtral_realtime_patch.py -v
CGO_ENABLED=0 go test -count=1 -v -run '^TestVoxtralRealtime' ./internal/server/inferencecatalog/seed
```

## Hardware verification

### H20-3e, 2026-12-30 and 2026-12-31

We tested the NVIDIA spec and pre-start asset from `26b03a444` on one
NVIDIA H20-3e per run, with driver 580.126.09, Docker 19.03.13 and
ModelScope revision `141644289778c0004454ce25764e5e9827f6d5d5`.

| gpuworks/gpuworks-runner tag | linux/amd64 manifest digest |
| --- | --- |
| `cuda13.0-vllm0.30.0-r4` (default) | `sha256:1afe9ad55b3683524424e8faf56abcbe74d86ad6f4b2904fca6b8a0317100754` |
| `cuda13.0-vllm0.34.0-r1` (manual selection) | `sha256:3373f128fe0c52ef43e2056942636cd6ba40756d873d8fbff1205cc5403fa857` |

**GPUWorks gateway, December 31.** We deployed each image through GPUWorks
and used its `/v1/realtime` WebSocket endpoint. Each run covered streaming,
sending only a final commit, and reconnecting after a mid-utterance disconnect.

| vLLM | Deployment to ready | Completed transcriptions | Peak sampled GPU memory |
| --- | --- | --- | --- |
| 0.30.0-r4 | 1,037.38 s | 3/3 | 118,293 MiB |
| 0.34.0-r1 | 933.39 s | 3/3 | 127,197 MiB |

**Direct engine checks.** We ran the template's pre-start script on each
start and repeated the three transcription checks after restarting the
same container. Times below measure each start until `/health` returned 200.

| Date | vLLM | First start | Restart | Completed transcriptions |
| --- | --- | --- | --- | --- |
| December 30 | 0.30.0-r4 | 413.2 s | 321.7 s | 6/6 |
| December 31 | 0.34.0-r1 | 852.8 s | 644.7 s | 6/6 |

On both versions the engine's in-flight request count fell from one to
zero after each mid-utterance disconnect. Both versions logged the initial
patch and then `already patched, skipping` for both `connection.py` and
`voxtral_realtime.py` on restart. For 0.34.0-r1 we captured these log
lines in a separate same-container run on December 31. We released the GPU
before the restarted engine became ready in that run.

All checks used the same 10.265 s speech sample (16 kHz mono PCM16,
no added trailing silence). Each completed transcription returned 26
non-empty deltas that joined to the `transcription.done` text, including
the final words “do for your country.”

### Earlier measurements

- **vLLM 0.30.0 (`cuda13.0-vllm0.30.0-r4`)**: verified on 2026-12-07 on GeForce
  RTX 3090 × 1 with realtime WebSocket transcription benchmarks (16 kHz mono
  PCM16, 9.270 s audio, concurrency 1 and 4).

The RTX 3090 measurement predates the updated patch.

The two unmodified [v0.34.0 source files](https://github.com/vllm-project/vllm/tree/62d4bc3c7e33b1b6c906e233e6af2d3506c482ca/vllm)
retain their SPDX notices and are covered by the fixture directory's
`LICENSE.txt`. The template still defaults to vLLM 0.30.0.
