# DeepSeek-V4.1-Flash-1017

The mixed FP8/FP4 checkpoint is about 510.3 GB. This template carries recipes for four engines:

- **SGLang**, from the [SGLang cookbook](https://docs.sglang.io/cookbook/autoregressive/DeepSeek/DeepSeek-V4_1). It needs the dedicated `lmsysorg/sglang:dev-dsv41` image (CUDA 13); the V4 image or older runners will not work.
- **vLLM (NVIDIA)**, from the [vLLM recipe](https://github.com/vllm-project/recipes/blob/main/models/deepseek-ai/DeepSeek-V4.1-Flash.yaml). It needs vLLM 0.31.0 or later; Ascend uses the separate vLLM-Ascend image below.
- **DeepInfer**, DeepSeek's open-source inference framework [DeepInfer](https://github.com/deepseek-ai/DeepInfer) at commit `774ce24`. The image `gpuworks/deepinfer:774ce24-r9` adds an OpenAI-compatible HTTP server (DeepSeek's deepseek-recipe protocol layer), a single-node local Engram fetch and a multi-node request relay. It serves text input only; the open-source release has no prefill/decode disaggregation.
- **pico-dgx-ds4**, the community project [pico-dgx-ds4](https://github.com/Picom-code/pico-dgx-ds4) (MIT, v2.0 = commit `22a39ac`), which runs this model TP4 on four DGX Spark (GB10) boxes with RoCE between the ranks. The weights are pre-converted per rank and published on ModelScope as `gpuworks/DeepSeek-V4.1-Flash-1017-pico-dgx-ds4-tp4`, one subfolder per rank (about 128 GB); each node downloads only its own. The image `gpuworks/pico-dgx-ds4:v2.0-22a39ac-r7` carries pico's engine and front end plus a launcher that writes pico's fleet configuration from the platform's peers file (for a RoCE switch or for a cabled ring, see `--topology`), probes the RoCE GID in the container, and starts the OpenAI-compatible front end on rank 0.

## Profiles

| Profile | Hardware | Notes |
| --- | --- | --- |
| `fp4-callable-nvidia-h20-pdr8-dspark5` | 8× H20-3e with at least 140 GiB per GPU | One instance runs P, D and Router. P uses TP4/CP4, D uses TP4/attention DP4. DSPARK block size 5, 1,000,000-token context. |
| `fp4-sglang-nvidia-h200-tp8` | 8× H200/H20 | Upstream H200 low-latency command, 1M context, no speculation |
| `fp4-sglang-nvidia-h200-tp8-throughput` | 8× H200/H20 | Upstream H200 high-throughput command: up to 256 running requests |
| `fp4-sglang-nvidia-h200-tp4-engram-host` | 4× H200/H20 (141 GB) | `SGLANG_ENABLE_DSV41_ENGRAM_HOST_TABLE=1` moves the ~196 GB Engram tables to host memory, leaving ~73 GB of backbone per GPU; needs ~250 GB of host RAM; 1M context |
| `fp4-sglang-nvidia-h200-tp4-engram-host-dspark` | 4× H200/H20 (141 GB) | The above plus DSpark; context capped at 256K (at 1M the decode CUDA-graph capture needs another 12 GiB that does not fit) |
| `fp4-sglang-nvidia-b200-tp4` | 4× B200/B300/GB300 | Upstream Blackwell low-latency command with DSpark |
| `fp4-sglang-nvidia-b200-tp4-throughput` | 4× B200/B300/GB300 | Upstream Blackwell high-throughput command: no DSpark, up to 256 running requests |
| `fp4-vllm-nvidia-h200-tp4-engram-host` | 4× H200/H20 (141 GB) | Upstream H200 command: TP4 with the Engram tables in host memory (`--engram-config {"cpu_offload":true}`) |
| `fp4-vllm-nvidia-b200-tp2` | 2× B200 | Upstream B200 command: TP2, Engram tables in host memory (THP), for low concurrency |
| `fp4-vllm-nvidia-b300-tp2` | 2× B300 | Upstream B300 command: TP2, Engram tables in host memory, up to 256 running requests |
| `fp4-vllm-nvidia-blackwell-dep8` | 8× B200/B300 | Upstream single-node DEP command: data parallel 8 with expert parallel, for throughput |
| `fp4-deepinfer-nvidia-blackwell-ep` | 4 or 8× B200/B300 (one node) | Expert parallel and attention data parallel over every GPU; automatic placement prefers the whole 8-GPU node; no RDMA NIC needed |
| `fp4-deepinfer-nvidia-blackwell-ep-multinode` | B200/B300, 4 or 8 per node, 2+ nodes | Expert parallel across nodes; needs a host-RDMA compute network |
| `int8-vllm-ascend-a3-tp4-dp4` | A3/910C × 16 logical dies | 1017 W8A8, DP4 × TP4, 150K context, ~781.5 GB of weights; Engram tables in host memory |
| `w4a8-vllm-ascend-910b-tp8` | 8× 910B (A2), 64 GiB each | 1017 W4A8 (Eco-Tech), TP8 + expert parallelism, 1M context, 64 concurrent sequences, no speculative decoding; Engram tables in host memory |
| `fp8-pico-nvidia-gb10-tp4` | DGX Spark (GB10) × 4, 1 GPU per node, **RoCE switch** | pico-dgx-ds4 v2.0, TP4, 1M context, 16 session slots; speculative decoding, copy drafts and the `prediction` field; all four boxes on one RoCE switch (`--topology switch`) |
| `fp8-pico-nvidia-gb10-tp4-ring` | DGX Spark (GB10) × 4, 1 GPU per node, **switchless ring** | The same engine and weights over pico's cabled ring (`--topology ring`): no switch, four point-to-point cables; the engine's switch-only settings (`DSGB10_RING_DIRECT`, `DSGB10_RING_RSBAL`) are left out. Unit-tested against pico's own ring fleet file, **not yet validated on hardware** |

The two 4× H200 SGLang profiles are platform additions; every switch they use comes from the upstream documentation.

H20 reuses these profiles without changing their spec names. Under the default parameters, the 96 GB variant uses either SGLang 8-GPU profile; the three 4-GPU profiles still fail memory admission, while the 141 GB variant can be evaluated with them. Matching the model name does not bypass GPU-count or reported-memory checks. The H200 measurements below do not validate these shared profiles on H20; the new H20 P/D profile has separate hardware acceptance.

## H20 single-instance P/D prerequisites

`fp4-callable-nvidia-h20-pdr8-dspark5` uses the dedicated
H20 runner and digest-checked launcher asset in [model.yaml](model.yaml). The `callable` engine
runs one foreground supervisor. Select one node, one replica and eight full GPUs.
The first four visible devices run P, the remaining four run D, and the CPU Router
listens on the platform-assigned API port. Both workers enable multimodal input.
P uses 32,768-token chunks with up to 8 running requests and 8 prefill requests per batch.
D allows 256 running requests. Router admits 8 active requests, including at most one image request,
and up to 128 waiting requests with a 1,800-second timeout. The body limit is 8 MiB.
Waiting images release their execution slots. The router retains up to 64 MiB of queued image JSON
and returns HTTP 429 when another image would exceed that budget.
The previous launcher was tested with the locally built r1 runner on eight H20-3e GPUs on 2026-12-03.
Streaming chat, image input and a 995,008-token input succeeded. The engine returned HTTP 400
for a 1,001,028-token chat input and then served a short request. For 140K input and 220 output
tokens, mean TTFT at C32/C64 was 67.29/130.84 s and mean TPOT was 8.07/7.97 ms.
The November results below cover the earlier profile.

The host profile targets eight H20-3e GPUs, NVSwitch, two NUMA nodes and 2 TiB of
RAM; it does not admit 96 GB H20 GPUs. P and D each load the model and keep their
own Engram tables in host memory. Admission reserves 124 GiB per GPU. Original
weights are mounted read-only, with separate P overrides and the original D
SGLang package. P uses numerically checked centered-FP8 `wo_a`, CP4 routing,
packed Engram communication and Q8 sparse prefill. A rejected `wo_a` check
falls back to BF16. Other optimizations retain their own checks; a failed check
can stop startup rather than silently selecting a fallback.

The variant declares host IPC, `SYS_NICE`, `IPC_LOCK`, unlimited memlock and a
10800-second startup timeout for both the platform and the supervisor, allowing time for weight loading from shared storage and warm-up. Each worker binds to its GPU NUMA nodes.
The platform provisions a per-instance writable cache directory for the two
workers' separate compiler caches. Model weights are mounted read-only.

The router becomes ready when both workers are healthy. If a child exits, the
supervisor shuts down the process groups and the platform can recreate the instance.
The router gives both workers a shared three-second deadline for each health or metrics probe.
KV-cache occupancy (`sglang:token_usage`) and prefix-cache hit rate (`sglang:cache_hit_rate`)
come from P. Other native metric families come from D. Per-request prefix-cache hits come from P usage.

On 2026-11-15, the single-container profile passed hardware acceptance on
8×H20-3e with 2 TiB host RAM and NVSwitch. Requests went through GPUWorks with
exactly 140000 input and 220 output tokens, one warm-up batch and two measured
batches per concurrency. All 192 measured and 96 warm-up requests were valid;
all 288 random prompt hashes were unique and native `cached_tokens` was zero.
Radix cache remained enabled.

| Concurrency | Measured requests | Mean TTFT (s) | Mean TPOT (ms/token) | TTFT / TPOT change from manual P/D |
| --- | --- | --- | --- | --- |
| 32 | 64 | 59.0847 | 8.0292 | +0.49% / +1.69% |
| 64 | 128 | 115.7796 | 8.1573 | +0.13% / +3.16% |

TPOT is computed per request as `(last output time - first output time)/219`
and then averaged. The largest regression across the four metrics was about
3.2%, within the 10% reproduction tolerance. Killing the Router cleared the
old GPU processes in about 14.7 seconds; GPUWorks recreated the workload and
it became ready in about 600 seconds. A Chinese streaming request and a
140000/220 single-request calibration passed after recovery. This evidence
covers this profile only.
Validated image ID: `sha256:257f5c28493fac98dc275230e43fbcbf5d629e49fc64b8b136fefc363fc2c391`.

## Ascend A3 prerequisites and measurements

The A3 profile uses a complete immutable snapshot of
`Eco-Tech/DeepSeek-V4.1-Flash-1017-w8a8` and the pinned vLLM-Ascend v0.30.0rc2
A3 image. It declares 512 GiB of `/dev/shm` and `memlock_unlimited` so both
shared Engram tables can be registered and pinned; the host needs enough free RAM.

On 2026-10-23 the profile passed platform health, `/v1/models` and a real chat
request on 16× 910C with native Docker. That result does not extend to runveil.

## Ascend 910B (A2) measurements

On 2026-11-29, on one 8× 910B3 machine (64 GiB, full HCCS), with the engine run directly (vLLM 0.30.0 +
vLLM-Ascend 0.30.0rc2, not through a container runtime) and the weights of `w4a8-vllm-ascend-910b-tp8`.
Inputs are natural text assembled from the platform's built-in conversations with a fixed output length;
the "chat" row replays the built-in multi-turn conversations with outputs ending naturally. The first two rows were
measured at a 256K context and the rest at 1M; short requests gave the same numbers at both (755 and
741 tok/s for 64 streams of 4K).

| Scenario | TTFT p50 | TPOT p50 | Total output tok/s |
| --- | --- | --- | --- |
| 8K in / 1K out, 1 stream | 1.11 s | 25.4 ms | 38 |
| 4K / 1K, 16 streams | 4.21 s | 36.9 ms | 387 |
| 4K / 1K, 64 streams | 17.6 s | 68.4 ms | 741 |
| Chat, 64 streams | 1.67 s | 52.2 ms | 921 |
| 200K / 1K, 1 stream | 34.9 s | 28.1 ms | — |
| 1,006,693-token input, 1 stream | 326 s | 39.9 ms | — |

Against the previous arguments (32K context, 16 concurrent sequences, `--async-scheduling`): one stream
decodes at 39.4 instead of 37.8 tok/s, 64 streams give 741 instead of 387 tok/s, and 64 chat streams 921
instead of 364 tok/s. DSpark (3 draft tokens) was 15% slower for one stream on these weights and level at
32 and 64 streams, so it stays off. These are figures from the engine run directly; a platform
deployment has not been measured yet.

## DeepInfer prerequisites

- **Single node**: the Engram tables (~197 GB) live in the container's `/dev/shm`; the template declares 450 GiB of shared memory, so the host needs that much free RAM. The template declares `memlock_unlimited`, so the platform starts the container with `--ulimit memlock=-1:-1` to pin that host memory. Each DP rank takes up to 128 concurrent requests, 1024 on 8 GPUs.
- **Multi-node**: every node sits on the same host-RDMA compute network with GPUDirect-capable NICs; the platform adds `/dev/infiniband`, `IPC_LOCK` and an unlimited memlock for that network, so no privileged mode is needed. Only rank 0 serves; the other nodes take requests over `MASTER_PORT+7`.
- Both profiles declare `api.metrics`, so the monitoring center shows running/waiting requests, token counters and TTFT/TPOT distributions.

## pico-dgx-ds4 prerequisites

- **Four DGX Spark boxes on one host RDMA parameter network**: two RoCE rails per box (the CX7 ports on its two PCI domains), every box one switch hop from every other (profile `fp8-pico-nvidia-gb10-tp4`). The platform writes the rails into the peers file and the launcher builds the fleet configuration from it. Deploy on 4 nodes with 1 GPU each; rank 0 serves.
- **Switchless ring** (profile `fp8-pico-nvidia-gb10-tp4-ring`): no switch, four cables closing a loop 0 → 1 → 2 → 3 → 0. On every box port f0 of the ConnectX-7 goes to the next rank and port f1 to the previous one: four cables, and the two PCI domains of each port (`rocep1s0f0`/`roceP2p1s0f0` for f0, `rocep1s0f1`/`roceP2p1s0f1` for f1) are each their own /24 per link. All four ports of every box must be attached to the deployment's compute network and have an IPv4 address (a rank's own address on each link; the two ends of a cable on one /24, different on every link). The launcher builds pico's fleet file by device name and stops with a message naming the rank, device and subnet if a port is missing, the two ends of a cable are not on one subnet, or the ports look like a switch fabric. An open daisy chain (a missing 3 → 0 cable) is not supported. The ring profile is unit-tested against pico's own ring fleet file (`homelab.conf`) but has not been validated on hardware yet.
- **Tokenizer**: the per-rank weights repository has no root tokenizer and pico's front end has no `/v1/tokenize`, so both profiles declare `api.tokenizer_ref` (the model's own ModelScope repository at a pinned commit) for platform benchmarks; without it a benchmark fails with a tokenizer 404.
- **Per-rank weights and a writable directory**: `subfolder: rank${GPUWORKS_NODE_RANK}` makes each node download only its own rank; the `dirs` entry `/state` (64 GiB) holds the fleet configuration, session spill and engine socket, and is kept with the deployment.
- **Container options**: the engine reads its Engram shards with io_uring and has no fallback, and Docker's default seccomp profile refuses `io_uring_setup`, so the template passes `--security-opt seccomp=unconfined`; it also declares `memlock_unlimited`.
- **Node environment** (outside the template): GB10 memory is unified, so the page cache competes with the engine; keep the host page cache small before a start, or the session cache may get 0 GiB. If Engram sits on a loop device, turn on direct I/O for it.
- **Monitoring**: pico's front end has no `/metrics`; the launcher in the image exports engine metrics on a separate port the platform reserves (`api.metrics.port: separate`, `${GPUWORKS_METRICS_PORT}`): running and waiting requests (dsfront's admin status), session-cache usage, speculative draft/accepted tokens, and, from dsfront's per-request completion line, prompt/cached/generated token counters (throughput and the prefix-cache hit rate) and a TTFT histogram. TPOT and end-to-end latency come from the gateway. "Waiting" counts only requests held at dsfront's gate and is usually 0; session-cache usage is the fill of pico's session store, close to but not the same as a vLLM KV pool.
- **Page cache before a start**: GB10 memory is unified, and a node that has just downloaded its weights has a large page cache; the engine sizes its session cache by the smallest free memory of the four ranks and can end up with tens of MB, which silently disables long-context and multi-turn reuse. Before the first deployment, drop the page cache on the nodes (`echo 3 | sudo tee /proc/sys/vm/drop_caches`).

## Measured

### pico-dgx-ds4 v2.0 (2026-11-20, 4 × DGX Spark, RoCE switch)

One-stream decode: chat 84.3 and code 131.3 tok/s (median of pico's own bench); 16 users with different prompts 353 tok/s in total. Random load (50–4000 tokens in, 64–1024 out) at 1/4/8/16 users: 94/148/175/212 tok/s in total, no errors. Cold prefill about 8.5–9.1K tok/s, first token of a 512K prompt after 66 s; four agentic sessions growing to 1M: all 113 requests succeeded, TTFT p50/p95 13.9/32.6 s. Deployed from this template, chat, long-context and concurrent requests through the gateway were verified.

### SGLang (2026-10-20, Vast 8× H200 SXM container node, runveil)

~1.67k input and exactly 512 output tokens per request, against the engine on the node; concurrency 16 after warm-up:

| Profile | Concurrency | Total output | Per stream | Mean TTFT | Mean TPOT | Start to ready |
| --- | --- | --- | --- | --- | --- | --- |
| 8× H200 | 1 | 66 tok/s | 67.5 tok/s | 0.21 s | 14.8 ms | 18 min |
| | 16 | 329 tok/s | 20.6 tok/s | 0.52 s | 47.7 ms | |
| 4× H200 + Engram host table | 1 | 86 tok/s | 89.6 tok/s | 0.22 s | 11.2 ms | 20 min |
| | 16 | 306 tok/s | 19.5 tok/s | 0.54 s | 51.4 ms | |
| 4× H200 + Engram host table + DSpark (256K) | 1 | 112 tok/s | 116.8 tok/s | 0.22 s | 8.6 ms | 22 min |
| | 16 | 502 tok/s | 32.5 tok/s | 0.39 s | 30.8 ms | |

Chat, thinking mode (`chat_template_kwargs.thinking=true`) and tool calls passed; DSpark accept length 2.4–3.0.

DSpark also starts at 1M context if `--max-running-requests` is capped at 64 (the 12 GiB scales with max running requests × context length), but measured 80 tok/s at concurrency 1 and 200 tok/s at 16, slower than without DSpark, so no profile is offered for that combination.

### DeepInfer (2026-10-21/22, Nebius, platform evaluations)

Random data, ~4.2k input tokens (chat template included) and exactly 1024 output tokens (`ignore_eos`), load sent by the node agent, tokenizer loaded from ModelScope:

| Profile | Hardware | Concurrency | Output throughput | TTFT p50 | TPOT p50 |
| --- | --- | --- | --- | --- | --- |
| Single node | 8× B200 | 8 | 937 tok/s | 0.23 s | 2.4 ms |
| | | 256 | 8,337 tok/s | 5.3 s | 7.8 ms |
| | | 1024 | 20,222 tok/s | 12.1 s | 10.6 ms |
| Single node | 8× B300 | 256 | 9,309 tok/s | 3.4 s | 6.4 ms |
| | | 1024 | 17,035 tok/s | 14.6 s | 20.0 ms |
| Multi-node | 2 nodes × 8× B300 (InfiniBand) | 256 | 3,718 tok/s | 17.6 s | 11.5 ms |
| | | 1024 | 12,513 tok/s | 17.9 s | 20.1 ms |
| | | 2048 | 13,495 tok/s | 66.7 s | 16.8 ms |

Every request succeeded. On this mixed prefill/decode load the cross-node prefill of the multi-node profile has a much lower per-GPU throughput than a single node, so the single-node profile is the better fit; the multi-node profile raises the concurrency ceiling (1024 per node).

## Notes

- With a host driver older than 580 the SGLang engine reports `No accelerator`: put the image's `/usr/local/cuda-13.0/compat` first in the container's `LD_LIBRARY_PATH` and set `TRITON_LIBCUDA_PATH` to it (`/usr/local/cuda/compat` is too old).
- On runveil (docker-less container nodes) SGLang sizes its thread pool to the host core count; ~3600 threads at TP8 stall PRoot while loading weights. Limit `OMP_NUM_THREADS` and friends to 4 (the platform does this by default for SGLang on runveil).
- vLLM tunes kernels on its first start, which can take more than 10 minutes; the recipes set `VLLM_ENGINE_READY_TIMEOUT_S` to 3600.

Undeclared AMD, Hygon, PPU and Apple combinations are outside this template's coverage; Ascend is limited to the 910C Docker profile above.
