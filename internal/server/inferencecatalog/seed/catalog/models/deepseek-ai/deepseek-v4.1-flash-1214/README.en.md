# DeepSeek-V4.1-Flash-1214

DeepSeek's 2026-12-12 update of V4.1-Flash. The weights have exactly the same structure as [DeepSeek-V4.1-Flash-1017](../deepseek-v4.1-flash-1017/README.en.md) (identical `config.json`): 748B parameters (552B backbone + 196B Engram), 1M context, text and image input, MIT license. Compared with 1017, 1214 mainly improves agentic coding and long-horizon tasks and uses parallel tool calls to cut tool round trips. DeepSeek recommends `temperature=1.0` and `top_p=1.0`.

## Recipes

| Recipe | Hardware | Notes |
| --- | --- | --- |
| `fp8-pico-nvidia-gb10-tp4` | DGX Spark (GB10) × 4, one GPU per node, **RoCE switch** | Pico v2 spark-max Wave 12 engine (126 session slots, 640-row wide steps; outputs are bit-exact in this recipe) behind the front end of Mia's AI Lab 1214 recipe (1214 encoding, image input, Anthropic `/v1/messages`), 1M context; per-rank pre-converted weights, see below |
| `fp8-pico-nvidia-gb10-tp4-max-speed` | Same | Same engine and weights with Wave 12's max-speed profile: FP4/FP8 decode and prefill paths, OEA and a recalibrated gate; 1.4–1.6× the default recipe's throughput at high concurrency, outputs no longer bit-exact |
| `fp8-pico-nvidia-gb10-tp4-turbo` | Same | max-speed plus relaxed draft acceptance and MoE expert pruning on verify rows: about 1.6× at one stream, **lossy** (one-stream GSM8K 94.5%, default 99.0%) |
| `fp8-pico-nvidia-gb10-tp4-ring` | DGX Spark (GB10) × 4, **switchless ring** | The default recipe's engine and weights over a cabled ring (`--topology ring`); **not yet verified on hardware** |
| `exl3-tensorfold-nvidia-gb10-tp2` | DGX Spark (GB10) × 2, one GPU per node, RoCE | Mia's AI Lab 1214 two-node recipe (TensorFold `83b5b7f1` + 74 patches) on Mia-AiLab's EXL3 2.9 bpw weights with per-rank packed Engram tables, TP2, 1M context, 8 concurrent slots, image input, Anthropic `/v1/messages`; see below |

## DGX Spark (GB10) × 4

Four DGX Sparks run TP4, one rank per box, with RoCE between ranks; rank 0 serves the OpenAI-compatible API and Anthropic `/v1/messages`, and runs the image encoder.

- **Engine and front end**: the image `swr.cn-southwest-2.myhuaweicloud.com/gpuworks/pico-dgx-ds4:mia1214-2f87081-r3` ships two engines: Mia's AI Lab `DeepSeek-V4.1-Flash-1214-4x-DGX-Sparks` v1.2 (`2f87081`, 16 session slots) and Pico v2 spark-max Wave 12 (bonellisystems `fa535b1`, 126 session slots); both serve behind the Mia recipe's dsfront (1214 encoding). Each recipe picks one with the launcher's `--profile`: `w12-lossless` by default, plus `w12-max-speed`, `w12-turbo`, and the Mia recipe's own `lossless` and `oea`.
- **Weights**: converted per rank from the official 1214 checkpoint and published on ModelScope as `gpuworks/DeepSeek-V4.1-Flash-1214-pico-dgx-ds4-tp4`, one subdirectory per rank (`rank<r>/`: a ~72.4 GiB weight file and two Engram shards, ~128.4 GB); `rank0/` also holds the tokenizer and `vision/` (the 266 vision-tower tensors plus the checkpoint's own `inference/vision.py`, `image_processor.py` and `config.json`, ~0.97 GB). Each node downloads only its own share.
- **Images**: rank 0 runs the encoder of the checkpoint's vision tower (PyTorch) in the container, up to 50 images per request; the encoder can also take video frames, but the model declares text and image input only, so the platform gateway refuses video; if it exits it is restarted after 2 s, 10 s, 60 s, 300 s, then every 15 min, image requests answer 503 meanwhile and text is unaffected. The first image request takes ~8 s (encoder warm-up), later ones ~0.5 s.
- **Custom arguments**: arguments in the deployment form's custom arguments are dispatched by the launcher: dsfront options (such as `--thinking`, `--no-thinking`, `--effort N`, `--temperature`, `--top-p`, `--max-tokens`, `--encoding`, `--table-tokens`) go to the front end and replace its defaults; `--no-prediction` drops the default `--prediction`; everything else (such as `--setenv DSGB10_OEA=4,12,9` or `--slots N`) is appended to every rank's engine, where the last occurrence wins; `--profile` switches profiles. Options the platform manages (`--listen`, `--model-name`, `--tokenizer`, `--fleet`, `--rank` and so on) are refused with a hint. `DSGB10_*` environment variables override the template's `--setenv` of the same name.
- **Node prerequisites**: the four boxes share one host RDMA parameter network (two RoCE rails each); docker uses the cgroupfs driver; a model directory on a loop device needs direct I/O (`losetup --direct-io=on`, lost on reboot); drop the page cache once before the first deployment (GB10 memory is unified, and page cache crowds out the session store).

### Measured (2026-12-15, 4 × DGX Spark, 200G RoCE switch)

Direct to rank 0, code prompts, `temperature=0`, 4096 output tokens per request; aggregate throughput (tok/s):

| Profile | 1 stream | 4 | 8 | 16 | 32 | 64 |
|---|---:|---:|---:|---:|---:|---:|
| Mia 1214 recipe (`--profile lossless`, 16 slots) | 135 | 211 | 246 | 297 | — | — |
| `w12-lossless` (default) | 133 | 196 | 235 | 324–348 | 444 | 607 |
| `w12-max-speed` | 138 | 240 | 312 | 476–503 | 703 | 981 |
| `w12-turbo` | 216 | — | — | 549 | — | — |

Accuracy (GSM8K first 200 / HumanEval 164, greedy): `w12-lossless` 99.0% / 97.6% (bit-exact, independent of concurrency); `w12-max-speed` 99.0% / 95.1% at one stream and 98.5–99.0% / 96.3% at 16; `w12-turbo` 94.5% / 96.3% at one stream.

- turbo's gain comes from computing only a few experts on speculative verify rows: the effect is small in multi-stream batches but **single-stream** accuracy drops noticeably (the figures above are at one stream); choose per workload.
- Time to first token: 0.13–0.15 s for short prompts; p50 0.3 s with 16 streams of 4K outputs.

**Prefill** (2026-12-16, through the gateway, random-content prompts that miss the prefix cache, `max_tokens=1`, so time to first token is the prefill time; measured after the deployment warmed up):

| Input | `w12-lossless` TTFT | Speed | `w12-max-speed` TTFT | Speed |
|---:|---:|---:|---:|---:|
| 2K | 0.36 s | 5,400 tok/s | 0.35 s | 5,900 tok/s |
| 8K | 0.85 s | 9,500 tok/s | 0.66 s | 11,900 tok/s |
| 32K | 2.8 s | 11,300 tok/s | 2.1 s | 15,400 tok/s |
| 128K | 10.7 s | 11,800 tok/s | 7.8 s | 16,300 tok/s |
| 256K | 21.3 s | 11,900 tok/s | 15.4 s | 16,500 tok/s |
| 8 × 8K at once | 1.0–6.9 s | 9,200 tok/s total | 0.8–5.3 s | 11,900 tok/s total |

The first few long requests right after the deployment starts are noticeably slower (about 22 s at 128K); after that the figures hold.

## DGX Spark (GB10) × 4 · Hyperflare

Profile `fp4-flare-nvidia-gb10-tp4` runs Local Inference Lab's signed 1214 runtime core for four DGX Spark (Hugging Face `local-inference-lab/DeepSeek-V4.1-Flash-1214-FLARE`, branch `gb10`) on NVIDIA Hyperflare (`flare` 0.7.5). It uses MXFP4 experts and DSpark speculative decoding (up to seven draft tokens, adaptive verification), with 32 request slots, 1M context, and text and image input.

- **Image**: `gpuworks-runner:cuda13.2-flare0.7.5-r1` contains the official release binary, NVIDIA's CUDA 13.2 forward-compatibility user-mode driver (`cuda-compat-13-2` 595.58.03) and the RDMA user-space libraries.
  - The R580 driver that DGX OS ships (CUDA 13.0) rejects a kernel-node attribute in the core's CUDA graphs, so `flare run` stops at "Prepare execution" with `CUDA_ERROR_INVALID_VALUE`.
  - The image's entrypoint switches to the compat libraries when the host driver is older than 595, and uses the host driver on 595 or newer. The hosts need no driver upgrade.
- **Weights**: the upstream core, unchanged, grouped per rank on ModelScope `gpuworks/DeepSeek-V4.1-Flash-1214-FLARE-gb10-tp4`. Each `rank<r>/` holds the signed core (`model.safetensors`), `publisher.json`, and that rank's weights, kernels, graphs and Engram shards, about 129.6 GB. Each node downloads only its own rank.
- **Startup**: every node runs `flare run --rank <r> --rendezvous <rank0>:<port> --prestaged` on its own files. Flare checks the core's signature on every start. The template's `--dangerously-approve-key` and `--dangerously-accept-publisher` accept only this publisher (Local Inference Lab, key fingerprint `937c0143…`), which also accepts the model's MIT license. A deployment serves about 40 seconds after its containers are created.
- **Node requirements**: the four nodes share one "host RDMA" parameter network (two RoCE rails each). The Engram tables are read from disk with io_uring, so the template sets `seccomp=unconfined`.

### Measurements (2026-12-17, 4 × DGX Spark, 200G RoCE switch)

These were measured through the platform gateway with coding prompts, `temperature=0`, 4,096 output tokens per request and thinking on (the default). Throughput is aggregate tok/s:

| Concurrency | Aggregate tok/s | Per-stream p50 | TTFT p50 / max |
|---:|---:|---:|---|
| 1 | 107 | 107 | 0.23 s |
| 4 | 189 | 56 | 0.89 / 1.69 s |
| 16 | 323 | 22 | 2.97 / 5.21 s |
| 32 | 480 | 17 | 1.96 / 3.87 s |

Accuracy was 95.0% on the first 200 GSM8K problems and 96.3% on the 164 HumanEval problems (greedy, 16 concurrent requests).

**Prefill** was measured through the gateway with random prompts that miss the prefix cache and `max_tokens=1`:

| Input | TTFT | Speed |
|---:|---:|---:|
| 2K | 0.58 s | 3,600 tok/s |
| 8K | 1.17 s | 6,800 tok/s |
| 32K | 3.40 s | 9,300 tok/s |
| 128K | 12.3 s | 10,300 tok/s |
| 256K | 24.5 s | 10,400 tok/s |

Compared with `fp8-pico-nvidia-gb10-tp4` (the default profile):

- Single-stream throughput is about 0.8×.
- Throughput is on par at 4 and 16 streams and slightly higher at 32.
- Prefill is somewhat slower.
- It has 32 request slots, against pico's 126.

Image understanding works: a picture of about 400 tokens gets its first token in about 1.4 s end to end.

## DGX Spark (GB10) × 2

Two DGX Sparks run TP2, one rank per box.

- **Engine**: the image `swr.cn-southwest-2.myhuaweicloud.com/gpuworks/tensorfold-dsv41:mia1214-f0e2a37-r1` is the TensorFold engine that Mia's AI Lab `DeepSeek-V4.1-Flash-1214-2x-DGX-Sparks` (`f0e2a37`) builds (`83b5b7f1` + 74 patches, NVIDIA PyTorch 26.07), with the runtime assets the recipe generates for these weights at a 1M context and 4 or 8 slots (RoPE tables, token map, sm_121 Triton AOT kernels) and the vision encoder. The launcher `/opt/dsv41/serve.py` sets the recipe's engine environment from the platform's peers file; rank 0 runs `tensorfold-dsv41 serve` and the image encoder, rank 1 `tf-dsv41 follow`.
- **Weights**: the main weights are `Mia-AiLab/DeepSeek-V4.1-Flash-1214-EXL3-v3-2.9bpw` (212.95 GB, a full copy on each box, on ModelScope and Hugging Face); the Engram tables of the official shards 47/48, packed for two ranks, are on ModelScope as `gpuworks/DeepSeek-V4.1-Flash-1214-engram-tensorfold-tp2`, and each node downloads only its own share (~101 GB).
- **First start** takes about 10 minutes (the engine writes its prepared state to the managed `/state` directory and reuses it later); later starts about 6 minutes.
- **Thinking is on by default** (`--reasoning-effort high`); a request can turn it off with `chat_template_kwargs.enable_thinking=false`. Custom arguments are appended to rank 0's `tensorfold-dsv41 serve`; `TF_*` and `NCCL_*` environment variables override the recipe's settings of the same name.

### Measured (2026-12-15, 2 × DGX Spark, 200G RoCE)

Thinking off, code prompts, 4096 output tokens per request:

| Streams | Aggregate tok/s | Per stream p50 | TTFT p50 / max |
|---:|---:|---:|---|
| 1 | 85–89 | 85–89 | 0.23–0.27 s |
| 2 | 119 | 63 | 0.35 / 0.47 s |
| 4 | 142–144 | 36–38 | 0.6 / 0.9 s |
| 8 | 160 | 21 | 1.1 / 1.9 s |

GSM8K first 200 98.5%, HumanEval 164 97.0% (4 streams, greedy). Eight slots take the same memory as four (one shared 2M-token KV pool); about 4–6 GiB stays free per box after load. Images work; OCR occasionally drops a letter (2.9 bpw quantization).

**Prefill** (measured the same way): 0.93 / 3.1 / 11.5 / 49.6 / 110 s to first token at 2K / 8K / 32K / 128K / 256K input, i.e. 2,100–2,800 tok/s; concurrent requests are prefilled one after another, so 8 requests of 8K arriving together total about 2,600 tok/s with 3.3–24.9 s to first token.

Compared with the four-node default recipe: about 0.65× at one stream and 0.7× at four, with at most 8 concurrent streams (126 on four nodes); it needs only two boxes.
