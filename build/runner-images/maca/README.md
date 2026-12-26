# MACA (MetaX) runner images

## Why the base is the vendor's image

The MACA stack is not redistributable the way CUDA and ROCm are: torch, the MACA
toolkit and the vendor's flash-attention build are installed inside the vendor's
images, and there is no public wheel index or apt repository this directory could
install them from. So the base is the vendor's own public image, pinned by digest,
and `maca/Dockerfile.vllm` adds only the platform's self-description
(`/opt/gpuworks/image.json`, the labels and the `requires` gate).

The pinned base is `cr.metax-tech.com/public-ai-release/maca/vllm-metax` tag
`0.30.0-maca.ai3.9.0.1010-torch2.10-py312-ubuntu24.04-amd64`: amd64 manifest
`sha256:326a0ba09611a39b4f342e54fc6dd3f4a8340038ca250ef89c3f12b4acbdadeb`,
config `sha256:02c5c0f75a150691b600967bcffae26cc19cbf481cc0e226611b23898e7436b5`
(read 2026-12-12). The vendor registry does not serve anonymous pulls (a manifest
request returned HTTP 401 on 2026-12-15): run `docker login cr.metax-tech.com`
with a vendor account, or use a site mirror configured with credentials, before
pulling or building the base.

## What the base's own configuration says (measured 2026-12-13)

- No `USER`: the image runs as root.
- There is no `ENTRYPOINT` and `Cmd` is `/bin/bash`; the engine is reached through
  the absolute path `/opt/conda/bin/vllm`.
- `PATH` does not list `/opt/conda/bin`, and the system `python3` (3.12) carries no
  vllm metadata, so `shared/assert_requires.sh` fails with
  `engine: no dist metadata for vllm` unless that directory comes first. The
  recipe puts `/opt/conda/bin` first in the image's `PATH`, so the manifest
  writer, the build-time gate and `verify.sh` all resolve the conda interpreter;
  templates keep using the absolute entrypoint.
- No card selection variable is set — neither `MACA_VISIBLE_DEVICES` nor
  `CUDA_VISIBLE_DEVICES` — so the agent's device grant is the only thing that
  selects cards.
- `MACA_PATH`, `CUDA_PATH=/opt/maca/tools/cu-bridge` and `LD_LIBRARY_PATH` point at
  the image's own MACA user space; the recipe does not touch them.

## The requires gate

The entry declares `requires: [engine, engine_import]`. Both were run against the
pinned base in a GPU-less container on 2026-12-13 with the shared script and
passed: vllm 0.30.0 metadata and module are present, `import vllm` succeeds
offline, and the CLI-path assertions of `engine_import` pass. Unlike the MUSA,
ROCm and XRE stacks, this one imports without host driver libraries, so the
stronger gate is declared instead of being deferred to hardware.

## Acceptance on real hardware

Measured 2026-12-12 on one MXC550 card (mx-smi/KMD 3.100.0, host MACA 3.8.5.14,
Linux amd64, Docker): vLLM 0.30.0 on the Maca FLASH_ATTN backend served Qwen3-0.6B
BF16 on a single card and answered a real `/v1/chat/completions` through the
platform gateway; stopping the deployment left no container, process or device
use. The importable package `build/inference-templates/metax-mxc550/` pins a
public image by digest for the same single-card path.

Not verified, and therefore not claimed: any card count above one, pipeline or
data parallelism, PD, dGPU, sleep, and performance tuning. No numeric reference
check (card logits against CPU logits) has been run for this backend; one belongs
in the acceptance of the revision that gets listed in the catalog.

## Build verification

Built and passed `./verify.sh` on 2026-12-16 for
`registry.zstack.ai/gpuworks/gpuworks-runner:maca3.9.0-vllm0.30.0-r1`
(image id `sha256:d2951d69a1f4`, built from the pinned base whose config
digest is `02c5c0f75a15`): `/opt/gpuworks/image.json` matched, the
`engine` and `engine_import` gates passed inside the image, no patch
leftovers appeared, and the config/history check found no inline credentials.
The verification containers used host networking because the builder host's
dockerd has no `docker0` bridge; the recipe itself needs no network.

## Publication contract

1. Verify the pinned base's manifest and config digests before building, and keep
   its provenance and third-party notices with the revision.
2. Build with `./build.sh --backend maca`, then `./verify.sh` for the manifest,
   the labels and the `requires` gate.
3. Run the hardware acceptance above on a host whose driver matches the image's
   MACA version. Record the pair in the revision's evidence.
4. Publish the exact artifact under the immutable revision tag in Docker Hub,
   Quay and SWR, then `make image-manifest-verify`: every platform and blob must
   be readable anonymously.
5. The matrix entry stays `catalog: false` until step 3 has passed and an
   inference template references the tag. A tag nobody has run on real hardware
   must not reach the built-in catalog.

## vLLM 0.32.0 MXC550-tuned recipe (`maca3.9.0-vllm0.32.0-r1`)

`maca/Dockerfile.vllm-032` upgrades the same digest-pinned MACA 3.9.0 vendor base
to `vllm==0.32.0` and the SHA-256-pinned `vllm_metax==0.32.0+g97189b` wheel while
preserving the base's MACA 3.9 PyTorch 2.10, `mcoplib 0.4.15` and `flash_attn`
stack:

- Preserves the base's MXC550 fast QSA kernel as
  `vllm_metax/models/qwen4_exp/metax/ops/qsa_mxc550_fast.py` before upgrade and
  dispatches BF16 QSA (`num_tokens > 0`) to it plus `sigmoid(output_gate)`
  (avoids v0.32.0's GB300-tuned Triton split-K regression on MXC550; verified
  `cos=0.999994`, 5.6×–87.8× faster).
- Applies two MACA 3.9 compatibility shims (`moe_align_block_size` 7-arg when
  `scatter_idx is None` for `mcoplib 0.4.15`; `apply_rotary_emb` imported from
  `flash_attn.layers.rotary`).
- Installs an opt-in `.pth` hook (`gpuworks_maca_w8a8_lmhead.py`, activated only
  when `METAX_W8A8_LMHEAD=1`) that quantizes large vocabulary heads
  (`vocab >= 100000`) to per-channel INT8 via `cutlass_scaled_mm` (`cos=0.999918`,
  `top1=100%`, CUDA-graph safe, 2.0× faster `lm_head`).

Measured on one MXC550 (64 GiB HBM, MACA 3.9.0.31, `torch 2.10.0+metax3.9.0.8`,
2026-12-25) with Qwen4-35B-A3B (`--engram-config '{"cpu_offload": true}'`,
`--mamba-ssm-cache-dtype bfloat16`, `MTP=4`, `METAX_W8A8_LMHEAD=1`):

- **W4A8 INT4 MoE** (22.93 GiB weights, 874,346 KV tokens, `--gpu-memory-utilization 0.88`):
  `163–197.5 tok/s` single-stream (`5.06 ms` TPOT at 25K context), `699 tok/s` at C=8,
  `1,522 tok/s` at C=64 (`OSL=128`), `1,895 tok/s` end-to-end / `2,257 tok/s` peak decode
  at C=80–96 (`OSL=512`), 12.6×–20.3× APC hot TTFT reduction at 8K–16K; full GSM8K accuracy
  `1,276 / 1,319` (**96.74%**, `temperature=0.0`, `max_tokens=2048`), tool calling `4/4`
  (`qwen3_coder` + `qwen3` reasoning parser).
- **W8A8 INT8 MoE** (37.93 GiB weights, 495,516 KV tokens, `--gpu-memory-utilization 0.93`):
  `140–179 tok/s` single-stream, `892 tok/s` at C=16, `1,221 tok/s` at C=32 (`OSL=128`),
  `1,469 tok/s` end-to-end / `1,591 tok/s` peak decode at C=48 (`OSL=512`), 12.6×–19.3× APC
  hot TTFT reduction at 8K–16K; full GSM8K accuracy `1,275 / 1,319` (**96.66%**), tool
  calling `4/4`.
- **BF16 official weights** (`Qwen/Qwen4-35B-A3B`): exact safetensors sum is `105.84 GiB`
  total (`38.19 GiB` PLE offloaded to host RAM + `67.65 GiB` GPU weights including `60.00 GiB`
  routed MoE), exceeding a single 64 GiB MXC550 card; requires `2× MXC550` (`TP=2`,
  `~33.8 GiB/card`).

Build & push from a host with `docker login cr.metax-tech.com` and buildx:

```bash
cd build/runner-images
./build.sh --only maca3.9.0-vllm0.32.0
./verify.sh registry.zstack.ai/gpuworks/gpuworks-runner:maca3.9.0-vllm0.32.0-r1
```

Built, verified (`./verify.sh`), and published to Huawei SWR on 2026-12-26 for
`maca3.9.0-vllm0.32.0-r1`
(`swr.cn-southwest-2.myhuaweicloud.com/gpuworks/gpuworks-runner:maca3.9.0-vllm0.32.0-r1`,
manifest digest `sha256:12a16875e47f951e886425aae6930a76065970b838d335d4624a9d45d016268c`,
config/image id `sha256:29b087b9b740`, built from the pinned base whose config
digest is `02c5c0f75a15`): `/opt/gpuworks/image.json` matched, `vllm 0.32.0` and
`vllm_metax 0.32.0+g97189b` installed with SHA-256 verification, all four
runtime fixes and the `.pth` hook verified inside the image, `engine` and
`engine_import` gates passed, no patch leftovers or inline credentials appeared,
and added layers stayed well below the 1 GB target (`839.4 MB` compressed /
`873 MB` uncompressed for `vllm==0.32.0`, `12.5 MB` for `vllm_metax` +
`qsa_mxc550_fast.py`, `0.2 MB` for patches/manifest).
