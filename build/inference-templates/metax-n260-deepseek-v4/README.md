# MetaX N260 DeepSeek-V4-Flash W8A8 Candidate Templates

## Deliverable

Standalone importable template YAML [deepseek-v4-flash.yaml](deepseek-v4-flash.yaml)
(no build step required). It does not modify the built-in catalog until 8-card
MetaX N260 hardware validation is completed.

## Target Models and Specs

Both profiles run on `gpuworks/gpuworks-runner:maca3.9.0-vllm0.32.0-r1`
(`vLLM 0.32.0` + `vLLM-metax 0.32.0+g97189b` on MACA 3.9.0) and require
8 × MetaX N260 64 GiB cards on one node (`TP=8`, `16 GiB` shared memory):

- `deepseek-ai/deepseek-v4-flash` → spec `w8a8-vllm-metax-n260-tp8`:
  ModelScope `metax-tech/DeepSeek-V4-Flash-FlexSMQ-AWQ-W8A8`
  (`fd2806572dfa97c1b119bdd0fb95f6a478e3a1f2`, `297,384,457,950` bytes / `276.96 GiB`,
  `DeepseekV4ForCausalLM`, `compressed-tensors` INT8 W8A8).
- `deepseek-ai/deepseek-v4-flash-0731` → spec `w8a8-vllm-metax-n260-tp8`:
  ModelScope `metax-tech/DeepSeek-V4-Flash-0731-W8A8`
  (`d657939f0fda8be6a8572339bc1e2b2db0a897ab`, `307,608,992,082` bytes / `286.48 GiB`,
  `DeepseekV4ForCausalLM`, `compressed-tensors` INT8 W8A8).

`DeepSeek-V4.1-Flash` / `DeepSeek-V4.1-Flash-1214` are intentionally excluded
from this `vLLM 0.32.0` candidate because `DeepSeek-V4.1-Flash-1214` requires
`vLLM 0.34+` and host-RAM Engram offload (`468.94 GiB` W4A8 / `728.68 GiB` W8A8).

## Conservative Launch Baseline

The flags mirror a long-running 8 × MetaX N260 `DeepSeek-V4-Flash` vLLM
deployment (`--tensor-parallel-size 8`, `--max-model-len 131072`,
`--max-num-batched-tokens 16384`, `--max-num-seqs 16`, `--enable-prefix-caching`,
`--enable-auto-tool-choice`, `--tool-call-parser deepseek_v4`) with four
conservative additions for `vllm-metax 0.32.0` + GPUWorks:

- `--gpu-memory-utilization 0.9` (slightly below `0.92` for graph/KV headroom);
- `--block-size 256` (required by `MacaDeepseekV4IndexerBackend` in `vllm_metax 0.32.0`);
- `--tokenizer-mode deepseek_v4`, `--reasoning-parser deepseek_v4`, and
  `--reasoning-config` matching the built-in `deepseek-v4-flash` vLLM profiles;
- `VLLM_ENGINE_READY_TIMEOUT_S=1800` (explicitly set because custom entrypoint
  `[/opt/conda/bin/vllm, serve]` does not receive automatic vLLM startup-timeout
  injection, preventing vLLM's 600 s EngineCore default from aborting 277–286 GiB
  8-GPU cold loads).

Experimental runtime tuning (MRV2, MTP speculative decoding, custom Inductor
fusions, `METAX_W8A8_LMHEAD=1`) is intentionally left off until baseline
8-card correctness and stability are confirmed. Card-selection environment
variables (`MACA_VISIBLE_DEVICES`, `CUDA_VISIBLE_DEVICES`) are omitted so the
agent's multi-card device grant controls card visibility.

## Import

1. In GPUWorks, open **Inference Templates → Import Template** and upload
   `build/inference-templates/metax-n260-deepseek-v4/deepseek-v4-flash.yaml`.
2. Deploy on a single Linux amd64 Docker node with 8 × MetaX N260 (64 GiB HBM).
   The spec uses the canonical Docker Hub runner ref (`image`) with a public
   Huawei SWR pull source in `image_sources`.

## Verification Status

- **Control-plane & wheel audit (2026-12-30, no 8-card hardware yet)**:
  - Verified statically that `vllm_metax 0.32.0+g97189b` in
    `gpuworks/gpuworks-runner:maca3.9.0-vllm0.32.0-r1` (`sha256:12a16875e47f951e886425aae6930a76065970b838d335d4624a9d45d016268c`)
    includes `DeepseekV4ForCausalLM`, `DeepseekV4FlashMLAAttention`,
    `compressed-tensors` INT8 W8A8 MoE configs, and `MacaDeepseekV4IndexerBackend`
    (`block_size=256`).
  - Verified via `internal/server/inferencecatalog/seed/metax_deepseek_v4_candidate_test.go`
    that strict YAML import (`ImportUserInferenceCatalog`), `deploy.Materialize`,
    `deploy.ResolveLaunch`, and `planning.Input.Evaluate` pass on a simulated
    8 × 64 GiB `MXN260` node (`TP=8`, zero warnings, `~3.4M–3.6M` estimated KV
    tokens) and reject 2-card / 4-card / 48 GiB placements.
- **Pending real 8 × MetaX N260 hardware validation**:
  - Live engine startup on `maca3.9.0-vllm0.32.0-r1` (confirming `mcoplib 0.4.15`
    op compatibility on the `DeepseekV4` forward path and actual KV cache sizing);
  - End-to-end deployment and streaming reasoning + `deepseek_v4` tool-call
    checks through the GPUWorks OpenAI gateway before promoting into the
    built-in catalog.
