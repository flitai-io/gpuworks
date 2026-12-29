# DeepSeek-V4.1-Flash-1214 on DGX Spark

Import [dgx-spark.yaml](dgx-spark.yaml) under **Inference templates → Import → Local file**. It adds three optional text chat profiles to `deepseek-ai/deepseek-v4.1-flash-1214` and keeps the existing Pico profiles. Use one dedicated GB10 on each Linux/arm64 node.

| Nodes | Profile | Runtime | Weights per node | Writable space per node |
| --- | --- | --- | --- | --- |
| 1 | `exl3-hyperflare-gb10-x1-yaoning` | [HyperFlare](https://github.com/sxuff/deepseek-v4.1-flash-single-spark) 0.7.5, CUDA 13.2 | 321.1 GB, EXL3 1.60 bpw | 512 GiB |
| 3 | `fp4-spark-engine-gb10-tp3-yaoning` | [spark-engine](https://github.com/fly9i/spark-engine) 0.3.32, CUDA 13.0 | 510.3 GB, original FP4 | 176 GiB |
| 4 | `fp8-sparking-gb10-tp4-yaoning` | [sparking](https://github.com/tu95/sparking) 0.2.1, CUDA 13.5 | 129.4 GB, one Pico FP8 shard | 64 GiB |

## Before starting

- The YAML pins each image by manifest digest in a private registry. Check access from the target nodes. If necessary, mirror the image and update its `image` reference before import. Keep the Linux/arm64 platform and the matching launcher. Weights are acquired separately at the revisions in the YAML.
- Use an agent with `mount.managed_dirs` and, for multiple nodes, `launch.peers_file`. Reserve the writable space above in addition to the weights, image and site disk reserve. The deployment retains its working files under `/state` on each node.
- Review the requested unlimited memory lock and unconfined seccomp profile against your site's container policy. These settings apply to the inference containers.
- For three or four nodes, select a shared, switched dual-rail RoCE network. Each node needs two distinct HCAs on port 1 with their own IPv4 addresses. The four-node launcher needs a common RoCE v2 GID index on both local rails. The switchless ring is outside this profile.

## First start

**One node.** The launcher exports and signs a local core from the EXL3 checkpoint. Keep the state directory private to the deployment. Temporary and final embedding tables coexist during export. Allow space for both. Subsequent starts on the same node reuse the signed core.

**Three nodes.** Leave the GPUWorks layout at **TP1 × PP3** to allocate one device on each node. Selecting generic TP3 fails the scheduler's divisibility check for 64 attention heads. The callable launcher uses the node count and rank to run the engine's native TP3 partitioning. Each node reads the full checkpoint and builds its own shard on the first start.

**Four nodes.** Keep **TP4 × PP1** and the rank-specific subfolder in the template. Each node needs its own `rankN` directory under the model mount, including its Engram files. The frontend reads the tokenizer from `rank0`. Automatic benchmarks can fall back to the original DeepSeek tokenizer pinned by `api.tokenizer_ref` because the shard repository has no tokenizer at its root.

Use a streaming request to `/v1/chat/completions` to check text generation. The profiles do not declare a metrics endpoint.

## Memory observations

GPUWorks checks each GB10's capacity against `gpu_memory_mib_per_device` in [dgx-spark.yaml](dgx-spark.yaml). **A device that passes this check can still run out of memory.** HyperFlare's model allocation alone exceeded its threshold. All three profiles still lack per-device peak measurements.

| Nodes and engine | Threshold per GB10 | Engine log | Whole-node unified memory |
| --- | ---: | --- | --- |
| 1 · HyperFlare | 108 GiB | Two starts each reported 108.5 GiB for the model. | The highest sample was 117.93 GiB in the chat test hour (Dec 22, 12:00–13:00) and 120.53 GiB in the model export hour (06:00–07:00). |
| 3 · spark-engine | 103 GiB | At startup, rank 0 reported 96.4 GiB allocated within 98.8 GiB reserved. | The highest sample across the three nodes in the chat test hour was 117.81 GiB (Dec 22, 11:00–12:00). |
| 4 · sparking | 95 GiB | Rank 3 reported 1.07 GiB free before session cache allocation. | Usage rose by 98.63–98.88 GiB per node and returned to within 0.04 GiB of baseline after shutdown. |

During the December 21–22, 2026 runs (UTC+8), the driver did not expose per-device usage. The agent sampled `MemTotal − MemAvailable` about every 10 seconds. The hourly summaries cover 33,862 samples across all workloads, include the OS and other processes, and can miss brief spikes.

Pico and sparking ran in the same hour on December 21. To isolate the sparking run, the four-node comparison uses snapshots before startup (22:31:58), just before shutdown (22:45:41) and after shutdown (22:45:51).

## Validation

On 2026-12-22 the three launchers and their image filesystems served text requests on one, three and four DGX Sparks via PRoot with NVIDIA 580-series drivers. Docker archive loading and GPUWorks deployment with simulated agents were checked separately. The registry images preserve the tested image configurations and uncompressed layers. GPUWorks-managed Docker inference on these devices, vision input, maximum context length and output equivalence remain unverified.
