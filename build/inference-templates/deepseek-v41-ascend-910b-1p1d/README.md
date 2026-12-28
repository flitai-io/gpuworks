# DeepSeek-V4.1-Flash-1017 Ascend 910B 1P1D Launcher Asset

## Output

- `internal/server/inferencecatalog/seed/catalog/models/deepseek-ai/deepseek-v4.1-flash-1017/assets/dsv41-ascend-910b-1p1d.tar.gz`

## Target Model & Specs

- Model: `deepseek-ai/deepseek-v4.1-flash-1017`
- Spec: `w8a8-vllm-ascend-910b-pcp8-1p1d-mooncake-dspark`

The archive contains a single `launch.py` script unpacked to
`/opt/gpuworks/dsv41-ascend-910b-1p1d` and invoked via the spec's `entrypoint`.
Because `pd_roles` allocates 16 devices over 2 nodes per role while vLLM-Ascend
`v0.32.0rc1` runs asymmetric topologies across the two roles (prefill:
`PCP8 x TP2` with eager execution and `dp_shared_memory=false, use_thp=true`;
decode: `DP8 x TP2` with 4 local DP ranks per node, `FULL_DECODE_ONLY` graphs,
and `dp_shared_memory=true`), `launch.py` translates the standard `vllm serve`
parameter vector emitted by GPUWorks (including `kv_role` and `kv_port` from
`--kv-transfer-config`) into the role-specific `vllm serve` invocation and
execs the image's `vllm` binary directly.

## Rebuild & Check

```bash
python3 -B build/inference-templates/deepseek-v41-ascend-910b-1p1d/build.py
python3 -B build/inference-templates/deepseek-v41-ascend-910b-1p1d/build.py --check
python3 -B -m unittest discover -s build/inference-templates/deepseek-v41-ascend-910b-1p1d -p 'test_*.py'
```

## Verification

- Launcher translation unit tests (`test_launch.py`) cover all four 1P1D ranks
  (prefill leader/follower and decode leader/follower), flag preservation,
  explicit `vllm` binary resolution, and topology validation.
- Target image `quay.io/gpuworks/gpuworks-runner:cann9.2-910b-vllm0.32.0rc1-r3@sha256:d4aa2da8f1cec4633070ef08dfde28b5d3f7f435c4f517c0d6370f86a57fb2be`
  verified on 2026-12-25 on Ascend 910B4 (aarch64, driver `26.0.rc1`): QLI v8
  18/18 FP32 reference tests, upstream FQLIM v1 93/93 pytest, 400/400 `mode=2`
  race regression, and real-weight `PCP=2` + DSpark A/B parity.
