# Voxtral-Mini-4B-Realtime-2602 pre-start patch asset

This recipe builds the digest-pinned pre-start patch archive shipped by the
built-in `mistralai/voxtral-mini-4b-realtime-2602` inference template.

## Output and target spec

- **Asset path**: `internal/server/inferencecatalog/seed/catalog/models/mistralai/voxtral-mini-4b-realtime-2602/assets/voxtral-realtime-patch.tar.gz`
- **Target spec**: `bf16-vllm-nvidia-general` (Ampere+, `gpuworks/gpuworks-runner:cuda13.0-vllm0.34.0-r1`), unpacked to `/opt/gpuworks/voxtral-realtime-patch` and executed via `pre_start_script`.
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

- **vLLM 0.30.0 (`cuda13.0-vllm0.30.0-r4`)**: verified on 2026-12-07 on GeForce
  RTX 3090 × 1 with realtime WebSocket transcription benchmarks (16 kHz mono
  PCM16, 9.270 s audio, concurrency 1 and 4).
- **vLLM 0.34.0 (`cuda13.0-vllm0.34.0-r1`)**: patch digests and behavioral
  harness verified against the pinned upstream `v0.34.0` sources.
