# SkyCUA CUDA Runner Image

Builds `gpuworks/gpuworks-runner:cuda13.0-skycua0.1.0-rN` (`linux/amd64`) for
[Accio-org/SkyCUA](https://github.com/Accio-org/SkyCUA) (Apache-2.0).

SkyCUA's dual-speed `vllm_unified` engine shares one resident `Qwen3.8-27B`
backbone between its fast action heads (`vllm_overlay`) and vLLM slow
generation, and pins a specific `vllm-0.36.0rc1.dev802` wheel together with
`flash-linear-attention==0.6.2` and `transformers==5.27.1`. Because this
runtime is dedicated to SkyCUA bundles, it stays out of the system image
catalog (`catalog: false` in `build/runner-images/matrix.yaml`) and is
referenced directly by the `accio-lab/skycua-27b` inference template.

## Build inputs

Prepare the build context with the pinned SkyCUA source tree (omitting demo
videos) and the pinned vLLM wheel:

```bash
mkdir -p /tmp/skycua-ctx/src_clean /tmp/skycua-ctx/wheels
cp build/skycua-runner/Dockerfile build/skycua-runner/serve.sh /tmp/skycua-ctx/

# 1. Pinned SkyCUA commit (41490cd327296e3fdfae4b166487cea679f2cfa6)
curl -fL -o /tmp/skycua-ctx/skycua.tar.gz \
  https://github.com/Accio-org/SkyCUA/archive/41490cd327296e3fdfae4b166487cea679f2cfa6.tar.gz
tar -xzf /tmp/skycua-ctx/skycua.tar.gz --strip-components=1 -C /tmp/skycua-ctx/src_clean \
  --exclude='*/docs/assets' --exclude='*/assets/demos'
rm -f /tmp/skycua-ctx/skycua.tar.gz

# 2. Pinned vLLM wheel (SHA-256 verified inside Dockerfile)
curl -fL -o /tmp/skycua-ctx/wheels/vllm-0.36.0rc1.dev802+g3e204248f-cp311-abi3-manylinux_2_28_x86_64.whl \
  "https://wheels.vllm.ai/3e204248f3a1adbb4cffec3672bb681529c856d9/vllm-0.36.0rc1.dev802%2Bg3e204248f-cp311-abi3-manylinux_2_28_x86_64.whl"

docker buildx build --platform linux/amd64 \
  --provenance=false --sbom=false --load \
  -t gpuworks/gpuworks-runner:cuda13.0-skycua0.1.0-r1 \
  /tmp/skycua-ctx
```

## Notes

- Built with `--provenance=false --sbom=false` so a single plain manifest
  digest publishes identically to Docker Hub, Quay, Huawei SWR, and
  `registry.zstack.ai`.
- Package installs are split across layers so every newly added layer stays
  under 1 GB compressed.
- `serve.sh` redirects JIT compiler caches (Triton, TorchInductor, FlashInfer,
  vLLM) to `/tmp/skycua-cache` by default, initializes PPU SDK env if present,
  and execs `skycua-serve "$@"`.

## T-Head PPU Image (`Dockerfile.ppu`)

Builds `gpuworks/gpuworks-runner:hggc13.0-skycua0.1.0-rN` (`linux/amd64`,
`catalog: false`) as a thin ~41 MiB pure-Python overlay on top of
`swr.cn-southwest-2.myhuaweicloud.com/gpuworks/gpuworks-runner:hggc13.0-vllm0.34.0-r2`.
`patch_skycua_ppu.py` adds SM-aware KV cache dtype selection (`bfloat16` on
PPU-ZW810E SM 8.0, `fp8` on SM 8.9+), PPU-native CUDA `PLA FlashQLA` GDN
prefill, fused BF16 `torch.addmm` LoRA (or startup weight merge on dedicated
`vllm_split` fast-only workers), and vLLM CUDA `rms_norm` + Triton
`RMSNormGated`.
