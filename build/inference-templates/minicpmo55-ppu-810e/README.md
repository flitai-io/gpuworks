# MiniCPM-o 5.5 on PPU ZW810E

The `bf16-vllm-ppu-810e-tp2-throughput` spec uses a container-local backport of
[vLLM PR #76852](https://github.com/vllm-project/vllm/pull/76852)
(merge d3e0270018e5f77054b3de951855007238176cd9, Apache-2.0).
The patch adapts the MiniCPM-o processing, model registry, vision and Qwen3.5
MoE paths to the PPU fork. The spec passes `--chat-template-content-format string`
to preserve media placeholders without a separate renderer. It uses the
checkpoint's tokenizer and chat template. No network access or weight edits
are needed for the patch.

Run `python3 build/inference-templates/minicpmo55-ppu-810e/build.py` from the
repository root. The output is
`internal/server/inferencecatalog/seed/catalog/models/openbmb/minicpm-o-5_5/assets/minicpmo55.tar.gz`.
Check the printed size and SHA-256 against the spec after rebuilding.

On 2026-12-30 the patch was applied twice in the same container on two
96 GiB PPU ZW810E devices using
`swr.cn-southwest-2.myhuaweicloud.com/gpuworks/gpuworks-runner:hggc13.0-vllm0.34.0-r1`.
The pre-start check requires GNU patch and rejects incompatible source trees.
Revalidate the patch and media prompts before switching runners.
