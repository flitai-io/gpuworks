# Qwen3-ASR-1.7B Ascend 910B template asset

The `bf16-vllm-ascend-2b6b20ba` profile uses this asset with
`gpuworks/gpuworks-runner:cann9.2-910b-vllm0.32.0rc1-r1`. On this runner the
audio encoder can fail inside Conv2D. The patch replaces the forward pass of
`conv2d1`, `conv2d2` and `conv2d3` with strided 3×3 window extraction and a
linear projection. The layers keep their checkpoint parameter names and shapes.
See the [encoder patch](patches/audio-encoder-conv2d.patch).

## Contents and startup

| Archive member | Purpose |
| --- | --- |
| `payload/qwen3_omni_moe_thinker.py` | Complete vLLM Python module with the encoder patch applied at build time. |
| `prepare.py` | Verifies the original runner module and the packaged module against their expected SHA-256 digests, then stages the patched module for this instance. |
| `LICENSE.txt` | Apache 2.0 license for the bundled vLLM source. |

The catalog mounts the extracted asset at `/opt/gpuworks/qwen3-asr`. At startup,
`prepare.py` copies the verified module into a fresh `/tmp/qwen3-asr-npu.*`
directory and writes `sitecustomize.py` there. The template adds that directory
to `PYTHONPATH` so vLLM workers import the staged copy of
`vllm.model_executor.models.qwen3_omni_moe_thinker`.

## Rebuild and verify

Run from the repository root with Python 3 and GNU `patch`. Set `RUNNER_ROOT`
to the extracted runner filesystem containing
`vllm-workspace/vllm/vllm/model_executor/models/qwen3_omni_moe_thinker.py`.
To check that a rebuild matches the catalog asset byte for byte, run:

```sh
(
  set -eu
  model=internal/server/inferencecatalog/seed/catalog/models/qwen/qwen3-asr-1.7b
  out=$(mktemp)
  trap 'rm -f "$out"' EXIT
  python3 -B build/inference-templates/qwen3-asr-910b/build.py \
    --base-root "$RUNNER_ROOT" --output "$out"
  cmp "$out" "$model/assets/runtime-910b.tar.gz"
)
```

For an intentional update, omit `--output` to write the catalog asset. Record
the printed SHA-256 and byte count in the [910B profile](../../../internal/server/inferencecatalog/seed/catalog/models/qwen/qwen3-asr-1.7b/model.yaml).
The builder checks both the original and patched module digests from `prepare.py`.

## Regression tests

`make test-inference-template-assets` checks the archive and worker import without
PyTorch. CI also runs the convolution comparison with CPU PyTorch in strict mode.

The seed package runs these checks with
`go test -v ./internal/server/inferencecatalog/seed -run TestQwen3ASR910BPatch`.
It reports a skipped numerical check when the selected Python lacks PyTorch.
Put the desired Python environment first on PATH to exercise the CPU comparison.

To run the Python harness directly from the repository root, use the following commands with Python 3.12+ and GNU
`patch`. The worker test rebuilds the shipped asset and checks module resolution
in a fresh interpreter. The convolution test requires PyTorch. It compares
three consecutive patched layers with CPU Conv2d using identical weights,
including odd dimensions, BF16 and a batch crossing the four-sample boundary.

```sh
python3 -B internal/server/inferencecatalog/seed/testdata/qwen3-asr-910b/harness.py -v
```

The CPU test bypasses the NPU placement guard in memory. To run the original
forward method on a configured 910B with PyTorch and torch_npu installed, use:

```sh
ASR_TEST_DEVICE=npu python3 -B internal/server/inferencecatalog/seed/testdata/qwen3-asr-910b/harness.py PatchTests.test_convolution -v
```

## Hardware verification

On 2026-12-30, the built-in profile at `232ae7d7c` was verified on one Ascend
910B4 using `gpuworks/gpuworks-runner:cann9.2-910b-vllm0.32.0rc1-r1`.
Both English WAV files were transcribed twice. All four responses matched the
reference transcripts, and all three patched layers logged `device=npu:0`.
Latency, throughput and dGPU memory limits were outside the scope of this check.

Keep `--enforce-eager` enabled on this profile. Transcription failed in earlier
testing when the flag was removed.

For hardware acceptance, confirm the flag in the launch preview and submit a WAV with a
known transcript to `/v1/audio/transcriptions`. Compare the returned `text`
with the recording and check the instance logs for an `[ASR-NPU]` entry from
each of the three layers with an NPU output device.
