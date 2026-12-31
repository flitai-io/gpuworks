# MiniCPM-o 5.5 on PPU ZW810E

The ZW810E profiles share a container-local backport of
[vLLM PR #76852](https://github.com/vllm-project/vllm/pull/76852)
(merge d3e0270018e5f77054b3de951855007238176cd9, Apache-2.0).
The patch adapts the MiniCPM-o processing, model registry, vision and Qwen3.5
MoE paths to the PPU fork. Every profile passes `--chat-template-content-format string`
to preserve media placeholders without a separate renderer. It uses the
checkpoint's tokenizer and chat template. No network access or weight edits
are needed for the patch.

All profiles mount the same BF16 checkpoint. `apply.py` by itself only
installs the backport. `apply.py --w8a8` also installs the bundled
`minicpmo55.json` under the runner's SAIL online conversion recipes. It
accepts an identical recipe and refuses to replace a different file. Only
these profiles pass `--quantization bf16-to-int8` and select the recipe in
`--hf-overrides`. The conversion uses dynamic per-token activations and
per-channel weights for selected linear layers and MoE experts. These
include projections in the vision merger. The vision and audio backbones,
token embedding, router and output head keep their original precision.
The runner reads the original weights on every launch.

During BF16 to INT8 conversion the fork normally keeps the old storage for
weight reload. `release-int8-source.patch` marks the converted expert source
for release before vLLM replaces the parameter. The original BF16 allocation
is twice the size of its INT8 replacement. Direct reload keeps the original
path because it needs stable storage. BF16 launches skip this patch.

Run `python3 build/inference-templates/minicpmo55-ppu-810e/build.py` from the
repository root. The output is
`internal/server/inferencecatalog/seed/catalog/models/openbmb/minicpm-o-5_5/assets/minicpmo55.tar.gz`.
Check the printed size and SHA-256 against the spec after rebuilding.

On December 30–31, 2026, the offline check covered reapplying the backport,
repeating W8A8 setup and rejecting a conflicting recipe. Inference ran on
two 96 GiB PPU ZW810E devices using
`swr.cn-southwest-2.myhuaweicloud.com/gpuworks/gpuworks-runner:hggc13.0-vllm0.34.0-r1`.
The pre-start check requires GNU patch and rejects incompatible source trees.
Revalidate the patch and media prompts before switching runners.
