# MinerU2.5-Pro logits processor

## Output

`internal/server/inferencecatalog/seed/catalog/models/opendatalab/mineru2.5-pro-2605-1.2b/assets/mineru-logits.tar.gz`,
used by the `fp16-vllm-nvidia` spec of `opendatalab/mineru2.5-pro-2605-1.2b`.

## Source

`mineru_logits_processor/` holds unmodified files of
`mineru_vl_utils/logits_processor/` from
[mineru-vl-utils 2.1.2](https://github.com/opendatalab/mineru-vl-utils/tree/f7f08a17087fc40492f095bc8e95ce257e951bb1/mineru_vl_utils/logits_processor),
under Apache-2.0 (see `LICENSE.txt`). Only the package name differs, so that the
engine loads the processor without installing the PDF client. The upstream file
for vLLM before 0.19 is left out; nothing imports it.

MinerU sends `vllm_xargs.no_repeat_ngram_size` with its recognition requests.
Without the processor vLLM ignores that argument and long tables can loop.

`MinerULogitsProcessor` picks the implementation from the vLLM version: V1
before 0.31, both interfaces from 0.31 to 0.33, V2 from 0.34. The spec therefore
runs vLLM's default V2 model runner and does not set `VLLM_USE_V2_MODEL_RUNNER`.

The recipe for the older MinerU2.5-2509 template is in `../mineru`; it holds the
V1-only processor.

## Validated

2026-12-26, one GeForce RTX 2080 Ti (22 GB, driver 580.126.09), image
`gpuworks/gpuworks-runner:cuda12.9-vllm0.31.0-r2`: deployed from the template in
GPUWorks, then parsed a PDF through the gateway with the MinerU 4.5.3 client in
the Standard and Advanced tiers. `no_repeat_ngram_size` took effect on vLLM's V2
model runner.

## Rebuild and check

```bash
python3 build/inference-templates/mineru2.5-pro/build.py
python3 build/inference-templates/mineru2.5-pro/build.py --check
```

The archive is byte-for-byte reproducible. After a rebuild, update `sha256` and
`size_bytes` in the template's `model.yaml`.
