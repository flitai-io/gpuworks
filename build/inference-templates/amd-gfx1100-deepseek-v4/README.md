# AMD RDNA 3 (gfx1100) DeepSeek-V4-Flash Candidate Templates

## Deliverable

Standalone importable template YAML [deepseek-v4-flash.yaml](deepseek-v4-flash.yaml)
(no build step required). These profiles stay out of the built-in catalog until
full 4-card W7800 / W7900 hardware validation and throughput benchmarks are
completed.

## Target Models and Specs

RDNA 3 (`gfx1100`, Radeon PRO W7800 48 GB / W7900 / W7900D) has no native FP8
or FP4 matrix units, so all profiles use 4-bit weights:

- `deepseek-ai/deepseek-v4-flash`:
  - `iq4xs-llamacpp-amd-gfx1100-4x48g`: `llama.cpp b13559`
    (`quay.io/gpuworks/gpuworks-runner:rocm10.0-llama.cpp-b13559-r2`) on
    4 × 48 GB `gfx1100` (192 GB total VRAM, all layers in VRAM via `-ngl 99`),
    `unsloth/DeepSeek-V4-Flash-GGUF` `UD-IQ4_XS` (`137,903,959,808` bytes /
    `128.43 GiB` across 4 shards, identical on ModelScope and HuggingFace),
    32K unified KV context (`-c 32768 -np 2 -fa on --kv-unified --jinja --metrics`).
  - `iq4xs-llamacpp-amd-gfx1100-1x48g-offload`: same `rocm10.0-llama.cpp-b13559-r2`
    runner and `UD-IQ4_XS` weights on 1 × 48 GB `gfx1100` + host RAM MoE offload
    via `--fit on` (places attention, shared experts, and as many routed MoE
    layers as fit into 48 GB VRAM and streams the rest from host RAM; requires
    at least 160 GiB free host RAM; keep default `mmap` in memory-capped
    containers because `--load-mode none` allocates the full 129 GiB into
    anonymous RSS).
  - `w4a16-vllm-amd-gfx1100-tp4`: conservative `vLLM 0.33.0`
    (`quay.io/gpuworks/gpuworks-runner:rocm10.0-vllm0.33.0-r2`) on
    4 × 48 GB `gfx1100` (`TP=4`, `16 GiB` shared memory),
    `Intel/DeepSeek-V4-Flash-W4A16-AutoRound` (`155,590,474,496` bytes /
    `144.90 GiB` safetensors, `~36.2 GiB`/card), 32K context, `--block-size 256`,
    and the standard `deepseek_v4` tokenizer, reasoning, and tool-call parsers.
- `deepseek-ai/deepseek-v4-flash-0731`:
  - `w4a16-vllm-amd-gfx1100-tp4`: same conservative 4 × 48 GB `vLLM 0.33.0`
    profile with `Intel/DeepSeek-V4-Flash-0731-W4A16-AutoRound`
    (`162,673,342,384` bytes / `151.50 GiB` safetensors, `~37.9 GiB`/card).

Card-selection environment variables (`ROCR_VISIBLE_DEVICES`,
`HIP_VISIBLE_DEVICES`, `CUDA_VISIBLE_DEVICES`) are omitted so GPUWorks' AMD
device grant controls card visibility.

## Import

1. In GPUWorks, open **Inference Templates → Import Template** and upload
   `build/inference-templates/amd-gfx1100-deepseek-v4/deepseek-v4-flash.yaml`.
2. Deploy on a single Linux amd64 node with 1 × 48 GB (CPU offload profile) or
   4 × 48 GB AMD Radeon PRO W7800 / W7900 / W7900D (`gfx1100`) GPUs. Both
   runner images declare public `image_sources`.

## Verification Status

- **Live 1-card W7900D 48 GB check (2026-12-30)**:
  - Verified `llama.cpp b13559` (exact upstream tag `b13559`, SHA-256
    `ec0c7b0c596143c8f2d897602a6666e67e99eeaafaa0e10181e3662d0b69ff8d`, built
    with ROCm HIP `gfx1100` + AVX2 matching `rocm10.0-llama.cpp-b13559-r2`)
    natively loads `unsloth/DeepSeek-V4-Flash-GGUF` `UD-IQ4_XS` (`deepseek4`
    architecture), auto-fits `45,985 / 49,136 MB` (`93.6%`) VRAM on 1 ×
    Radeon PRO W7900D 48 GB via `--fit on` with the remaining MoE experts in
    host RAM, serves `/health`, and generates tokens live. Bare-metal CPU
    throughput tuning is still pending (the test container had a 16-vCPU cgroup
    quota and pod memory cap).
- **Static runner & control-plane checks (2026-12-30)**:
  - Audited `vLLM 0.33.0` inside `quay.io/gpuworks/gpuworks-runner:rocm10.0-vllm0.33.0-r2`:
    confirms `DeepseekV4ForCausalLM`, `models/deepseek_v4/amd/rocm.py` with
    Triton sparse-attention fallback when AITER is disabled on `gfx1100`, and
    the `deepseek_v4` tokenizer, reasoning, and tool-call parsers.
  - Verified via `internal/server/inferencecatalog/seed/amd_gfx1100_deepseek_v4_candidate_test.go`
    that strict YAML parsing, `chipmatch`, `placement.Resolve`, `deploy.Materialize`,
    and `planning.Input.Evaluate` pass on simulated 4 × 48 GiB and 1 × 48 GiB
    `gfx1100` nodes and reject wrong card counts, 32 GiB cards, and `gfx1201`.
- **Pending real 4 × 48 GB `gfx1100` hardware validation**:
  - Live 4-card startup, multi-GPU memory split, streaming reasoning +
    `deepseek_v4` tool-call verification, and throughput benchmarks for both
    `iq4xs-llamacpp-amd-gfx1100-4x48g` and `w4a16-vllm-amd-gfx1100-tp4`
    (confirming `AutoRound` W4A16 MoE/linear kernel dispatch on `gfx1100` under
    `rocm10.0-vllm0.33.0-r2`) before promoting into the built-in catalog.
