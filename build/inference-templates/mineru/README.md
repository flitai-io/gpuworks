# MinerU2.5-2509-1.2B logits processor assets

This recipe builds the two offline logits processor archives shipped by the
built-in `opendatalab/mineru2.5-2509-1.2b` inference template so MinerU's
`vllm_xargs.no_repeat_ngram_size` constraint works without installing client
packages at container startup.

## Outputs and target specs

| Asset path | Target spec | Engine image | Processor entrypoint |
| --- | --- | --- | --- |
| `internal/server/inferencecatalog/seed/catalog/models/opendatalab/mineru2.5-2509-1.2b/assets/mineru-logits-v2.tar.gz` | `fp16-vllm-nvidia` (Ampere+) | `gpuworks/gpuworks-runner:cuda13.0-vllm0.34.0-r1` | `mineru_logits_processor_v2:MinerUNoRepeatNGramLogitsProcessor` |
| `internal/server/inferencecatalog/seed/catalog/models/opendatalab/mineru2.5-2509-1.2b/assets/mineru-logits.tar.gz` | `fp16-vllm-nvidia-turing` (Turing) | `gpuworks/gpuworks-runner:cuda12.9-vllm0.31.0-r2` | `mineru_logits_processor:VllmV1NoRepeatNGramLogitsProcessor` (with `VLLM_USE_V2_MODEL_RUNNER=0`) |

See [UPSTREAM.md](UPSTREAM.md) for the upstream `mineru-vl-utils` provenance of
the legacy V1 module and details of the Model Runner V2 port.

## Rebuild and verify

Run from the repository root with Python 3 (standard library only):

```sh
# Rebuild both archives deterministically
python3 -B build/inference-templates/mineru/package.py

# Verify both checked-in archives match rebuilt bytes
python3 -B build/inference-templates/mineru/package.py --check
```

Use `--v1` or `--v2` to rebuild or check a single archive. After updating an
archive, update the corresponding `sha256` and `size_bytes` in
`internal/server/inferencecatalog/seed/catalog/models/opendatalab/mineru2.5-2509-1.2b/model.yaml`.

## Regression tests

`make test-inference-template-assets` runs `package.py --check` and the
standard-library archive tests in `test_mineru_logits_processor_v2.py`.
Tensor-level tests require PyTorch and are enforced in strict mode:

```sh
# Stdlib-only archive and reproducibility tests
python3 -B build/inference-templates/mineru/test_mineru_logits_processor_v2.py -v

# Full suite including PyTorch tensor masking (fails if torch is absent)
GPUWORKS_TEST_STRICT=1 python3 -B build/inference-templates/mineru/test_mineru_logits_processor_v2.py -v
GPUWORKS_TEST_STRICT=1 CGO_ENABLED=0 go test -count=1 -v -run '^TestMinerULogitsProcessorV2$' ./internal/server/inferencecatalog/seed
```

## Hardware verification

- **V1 (`mineru-logits.tar.gz`)**: verified on 2026-12-08 on GeForce RTX 2080 Ti × 1
  with `gpuworks/gpuworks-runner:cuda12.9-vllm0.31.0-r2` (image OCR benchmark) and
  single-page PDF parsing with MinerU 2.7.6 on Quadro RTX 8000 (SM 7.5).
- **V2 (`mineru-logits-v2.tar.gz`)**: verified on 2026-12-22 on NVIDIA H20-3e × 1
  with `gpuworks/gpuworks-runner:cuda13.0-vllm0.34.0-r1` via `/v1/chat/completions`
  with `vllm_xargs.no_repeat_ngram_size=3`. End-to-end MinerU 2.7.6 CLI PDF
  parsing on 0.34.0 has not yet been recorded.
