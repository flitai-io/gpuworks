# MAGI-2 SGLang Diffusion Asset Recipe

- **Output**: `internal/server/inferencecatalog/seed/catalog/models/sand-ai/magi-2/assets/magi2-sglang-patch.tar.gz`
- **Target specs**: `sand-ai/magi-2` SGLang Diffusion specs (NVIDIA Blackwell NVFP4, NVIDIA Hopper/Blackwell GPTQ INT4, PPU-ZW810E GPTQ INT4, and DMD2 fast-step LoRA variants).
- **Rebuild & verify**:
  ```bash
  python3 build/inference-templates/magi-2-sglang/build.py
  python3 build/inference-templates/magi-2-sglang/build.py --check
  python3 -m unittest discover -s build/inference-templates/magi-2-sglang -p 'test_*.py'
  ```
- **Verification**: Validated on 2x NVIDIA RTX PRO 6000 Blackwell (98 GiB) with `lmsysorg/sglang:dev-magi2` (NVFP4 + Sol-Attn + Cache-DiT S5/S7 + DMD2 v3 6-step/8-step LoRA, and GPTQ INT4 + Sol-Attn + DMD2 v3 6-step LoRA) on 2026-12-30/31.

## What this asset does

1. **Load-time DMD2 LoRA fusion (`patch_magi2.py --patch-sglang`)**: Injects an optional `SGLANG_MAGI2_LORA_PATH` hook into `sglang/multimodal_gen/runtime/loader/component_loaders/magi2_packed.py` that fuses BF16 dense DiT LoRA adapters (`alpha/rank * lora_B @ lora_A`) into the loaded dense tensors right before per-block tier placement, adding zero runtime overhead and remaining compatible with NVFP4, GPTQ INT4, and BF16 MoE expert weights.
2. **Multi-component directory assembly (`patch_magi2.py --prepare-dir`)**: Assembles the unified MAGI-2 model root (`base`, `text_encoder`, `turbo_vae`, `vae`, `ear_vae`) from mounted component directories and materializes `audio_latent_stats.safetensors` (exact 672-byte EAR-VAE latent statistics from `sand-ai/MAGI-2`) when a quantized base checkpoint repository omits it.
