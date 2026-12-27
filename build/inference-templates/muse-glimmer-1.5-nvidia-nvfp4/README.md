# Muse Glimmer 1.5 NVIDIA NVFP4 vLLM 0.34.0 Runtime Patch

## Output

Builds the deterministic runtime asset archive:

- `internal/server/inferencecatalog/seed/catalog/models/meta-models/muse-glimmer-1.5-30b/assets/muse-glimmer-1.5-nvidia-nvfp4-vllm.tar.gz`

Unpacked to `/opt/gpuworks/muse-glimmer-1.5-nvidia-nvfp4` and applied once before engine start via:

```yaml
pre_start_argv:
- python3
- /opt/gpuworks/muse-glimmer-1.5-nvidia-nvfp4/apply.py
```

## Target model and specs

Used by the Ada Lovelace (RTX 4090 / 4090D / L40 / L40S, SM 8.9) NVFP4 vLLM 0.34.0 specs of `meta-models/muse-glimmer-1.5-30b`:

- `nvfp4-vllm-nvidia-ada-dflash2` (single 24 GiB+ SM 8.9 GPU, NVFP4 Marlin W4A16 + DFlash-2 speculative decoding)
- `nvfp4-vllm-nvidia-ada` (single 24 GiB+ SM 8.9 GPU, NVFP4 Marlin W4A16 high-throughput baseline)
- `nvfp4-vllm-nvidia-ada-1m` (2 × 24 GiB+ at TP=2 or 1 × 48 GiB+ at TP=1 SM 8.9 GPUs, full 1M context NVFP4 Marlin W4A16)

## What it patches

Base runner image `gpuworks/gpuworks-runner:cuda13.0-vllm0.34.0-r1` ships vLLM 0.34.0. This bundle applies five strict SHA-256 verified patches (idempotent on restart):

1. `vllm/model_executor/models/muse_glimmer.py` (`muse_glimmer.py.patch`): adds Muse Glimmer 1.5 `use_ij_pos_encoding` image positional encoding, `video_compression_ratio`, chunked vision encoding, and the vLLM 0.34 `_get_effective_mm_processor_kwargs` shim.
2. `vllm/reasoning/muse_reasoning_parser.py` (`muse_reasoning_parser.py.patch`): surfaces `to=commentary` messages as regular assistant content and counts `to=self` reasoning tokens accurately.
3. `vllm/tool_parsers/muse_glimmer_tool_parser.py` (`muse_glimmer_tool_parser.py.patch`): preserves `to=commentary` content alongside tool calls in streaming and non-streaming responses.
4. `vllm/model_executor/layers/quantization/modelopt.py` (`modelopt.py.patch`): adds `ModelOptNvFp4EmbeddingMethod` backed by `@torch.library.custom_op("vllm::nvfp4_embedding_dequant")` (`_triton_dequantize_nvfp4`) so `ModelOptMixedPrecisionConfig` loads `W4A16_NVFP4` `embed_tokens` cleanly and preserves dynamic `torch.compile` shapes for DFlash-2.
5. `vllm/model_executor/models/qwen3_dflash.py` (`qwen3_dflash.py.patch`): skips allocating throwaway BF16 `embed_tokens` and `lm_head` tensors (~5.02 GiB peak VRAM) on DFlash draft models that share them with the target model, allowing `Muse-Glimmer-1.5-30B-NVFP4` + `Muse-Glimmer-1.5-30B-NVFP4-assistant` to fit comfortably in 24 GiB VRAM.

## Rebuild and test

Run from the repository root:

```sh
python3 build/inference-templates/muse-glimmer-1.5-nvidia-nvfp4/build.py
python3 -B -m unittest discover -s build/inference-templates/muse-glimmer-1.5-nvidia-nvfp4 -p 'test_*.py'
python3 build/inference-templates/muse-glimmer-1.5-nvidia-nvfp4/build.py --check
```

## Validation

Validated on 1 × and 2 × NVIDIA GeForce RTX 4090 (24 GiB, SM 8.9, drivers 610.57.04 / 615.71.09) with `gpuworks/gpuworks-runner:cuda13.0-vllm0.34.0-r1` on 2026-12-27, covering NVFP4 Marlin W4A16 + MXFP8 vision execution, DFlash-2 speculative decoding (mean 4.61 tokens/step on 1 GPU), TP=2 1M context (3.70M KV tokens, 943.7K-token NIAH recall), concurrency C=1..32, prefix caching, tool calling, reasoning parsing, and multimodal image recognition.
