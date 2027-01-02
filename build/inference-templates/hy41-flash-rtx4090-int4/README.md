# Hy4.1-Flash INT4 on RTX 4090

This recipe builds `internal/server/inferencecatalog/seed/catalog/models/tencent/hy4.1-flash/assets/hy41-flash-rtx4090-int4.tar.gz`.
Both `int4-vllm-rtx4090-24g-tp4-pp2-1m` and `int4-vllm-rtx4090-48g-tp2-pp2-1m` run its `apply_patch.py` in the container's writable layer. The throughput specs use the base image directly.

The SM89 path inherits the scoring loop in `amd/compressed_indexer.py`.
Its full-sized masked copy can exhaust GPU memory on a long prefill.
The patch reuses the private FP32 score buffer, packs valid candidate groups and drops the temporary logits before the next chunk.
It preserves the original expansion function as a fallback. It never writes to the model directory.

The installer verifies three source digests before changing either Python file.
At each start it compares the original and replacement operations on 16 CUDA inputs.
A missing device, mismatched source or failed comparison stops startup.
For a new upstream image, review the implementation and repeat the GPU checks before changing any digest.

## Rebuild

Run from the repository root with Python 3.10 or newer.

```sh
recipe=build/inference-templates/hy41-flash-rtx4090-int4
python3 -B "$recipe/build.py"
python3 -B "$recipe/build.py" --check
python3 -B -m unittest discover -s "$recipe" -p 'test_*.py'
```

After changing the payload, update `sha256` and `size_bytes` in the model spec with the printed values.
The offline tests cover the source guard, recovery from an interrupted install and failure before writing. Only an actual GPU start exercises the tensor comparisons.

## Validation

On 2026-12-28 one TP4 × PP2 replica ran on eight 24 GB GeForce RTX 4090 cards with
`docker.io/lazymio/vllm-backport:v0.14.5-sm89@sha256:90a0eb2a7d21550b3fb2f03f8c7bba5006e798c749e6228a507d2636ed8d1d7e`.
The 1M profile passed the startup checks and completed 1,048,320 input tokens plus
220 output tokens. The 256K throughput profile uses the unmodified image and
has no asset or pre-start hook.

On 2026-12-27, two single-node TP2 × PP2 replicas ran on eight 48 GB RTX 4090 cards with
`docker.io/lazymio/vllm-backport:v0.14.5-sm89@sha256:90a0eb2a7d21550b3fb2f03f8c7bba5006e798c749e6228a507d2636ed8d1d7e`.
The hardware run used a pre-start script. Packaging was checked separately by comparing the patched modules and the generated CUDA self-test with that script against the same [v0.14.5 sources](https://github.com/wtdcode/vllm-backport/tree/v0.14.5/vllm/models/hy_v4_flash).
