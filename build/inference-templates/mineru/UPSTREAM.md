# MinerU logits processor upstream notes

Upstream reference: [mineru-vl-utils](https://github.com/opendatalab/mineru-vl-utils/tree/c9797cde8f54cc48306196fc6aebe73ea31dd4a3).

## Legacy V1 module (`mineru-logits.tar.gz`)

`mineru_logits_processor.py` is an unmodified copy of
`mineru_vl_utils/logits_processor/vllm_v1_no_repeat_ngram.py`, under Apache-2.0
(see `LICENSE.txt`). It implements the legacy vLLM V1 batch interface and is
used by the `fp16-vllm-nvidia-turing` spec on `cuda12.9-vllm0.31.0-r2` with
`VLLM_USE_V2_MODEL_RUNNER=0`.

The upstream module, including its `ImportError` guidance, is preserved verbatim.
See the [vLLM 0.31 interface documentation](https://docs.vllm.ai/en/v0.31.0/features/custom_logitsprocs/).

## Model Runner V2 module (`mineru-logits-v2.tar.gz`)

`mineru_logits_processor_v2.py` (Apache-2.0) implements the same
`vllm_xargs.no_repeat_ngram_size` constraint for vLLM Model Runner V2's
`vllm.v1.worker.gpu.sample.logits_processor.LogitsProcessor` interface. It is
used by the `fp16-vllm-nvidia` spec on `cuda13.0-vllm0.34.0-r1` without setting
`VLLM_USE_V2_MODEL_RUNNER=0`.

## Packaging and verification

Run from the repository root after updating sources:

```sh
python3 -B build/inference-templates/mineru/package.py
python3 -B build/inference-templates/mineru/package.py --check
```

Then update the asset `sha256` and `size_bytes` in
`internal/server/inferencecatalog/seed/catalog/models/opendatalab/mineru2.5-2509-1.2b/model.yaml`.
Both archives use deterministic timestamps, ownership, and permissions.
