# MiniCPM-o 5.5 vLLM Asset Recipe

- **Output**: `internal/server/inferencecatalog/seed/catalog/models/openbmb/minicpm-o-5_5/assets/minicpmo55-vllm-patch.tar.gz`
- **Target specs**: `openbmb/minicpm-o-5_5` vLLM specs across NVIDIA (`cuda13.2-vllm0.35.0-r1` / `cuda13.0-vllm0.34.0-r1`), T-Head PPU-ZW810E (`hggc13.0-vllm0.34.0-r2`), Huawei Ascend 910B (`cann9.3-910b-vllm0.35.0.dev2-r2`), and Hygon K100_AI (`dtk26.04-vllm0.21.0-r4`).
- **Rebuild & verify**:
  ```bash
  python3 build/inference-templates/minicpm-o-5_5-vllm/build.py
  python3 build/inference-templates/minicpm-o-5_5-vllm/build.py --check
  python3 -m unittest discover -s build/inference-templates/minicpm-o-5_5-vllm -p 'test_*.py'
  ```
- **Verification**: Validated live on T-Head PPU-ZW810E (1x & 2x TP2 BF16, `hggc13.0-vllm0.34.0-r1`), Huawei Ascend 910B4 (4x TP4 & TP4+EP4 BF16, `cann9.3-910b-vllm0.35.0.dev2-r2`), and Hygon K100_AI (2x TP2 BF16, `dtk26.04-vllm0.21.0-r4`) on 2026-12-30/31.

## What this asset does

1. Applies upstream vLLM PR #76852 (`MiniCPMO5_5` architecture, `MiniCPMOAudioMixin`, `MiniCPMO5_5Renderer`, `MiniCPMO5_5Config`, `MiniCPMOModelArchConfigConvertor`, and Qwen3.5-MoE backbone dispatch in `minicpmv4_6.py`) idempotently into the container's installed `vllm` package.
2. When `vllm_ascend` is installed (Ascend 910B), ensures `AscendInputBatch.make_dummy()` accepts `**extra_kwargs` (for `num_reqs_after_padding`).
3. When running on vLLM 0.21 (Hygon DTK `dtk26.04-vllm0.21.0-r4`), injects compatibility shims (`MultiModalDummyOptions`, `cached_encode`, `token_ids_to_tensor`, `minicpmv4_6`/`minicpmv4_7` transformers processors) and backports `MiniCPMO5_5` cleanly without replacing the native vLLM 0.21 `minicpmv.py`.
