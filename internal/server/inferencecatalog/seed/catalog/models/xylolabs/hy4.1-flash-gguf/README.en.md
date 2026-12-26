# Hy4.1-Flash · GGUF Q3_K_M · RTX 4090

These text-only profiles use the OpenAI-compatible streaming endpoint of llama.cpp b13559. The 48GB profiles require nonstandard cards. Use the eight-GPU profile for stock 24GB cards.

## Choosing a profile

| Built-in profile | GPUs per replica | Context per replica | Slots | Deployment on eight GPUs |
| --- | ---: | ---: | ---: | --- |
| 24GB long | 8 | 1,048,576 | 1 | 1 replica |
| 48GB throughput | 2 | 262,144 shared | 32 | 4 replicas |
| 48GB long | 4 | 1,048,576 | 1 | 2 replicas |

Choose the number of replicas separately at deployment. Each replica must fit on one node. Measurements used least-request routing for multi-replica deployments. The engine splits layers 47:53 across two cards, evenly for the other profiles. Long requests queue behind each single slot. On the throughput profile the 32 slots share one 256K KV pool. Space available for one request depends on the other active requests.

The window includes the chat template, input and generation. Context shifting is disabled. We checked the engine's 1M capacity setting and tested prompts up to 200,000 tokens. Check `/health`, `/v1/chat/completions` and `/metrics` before increasing concurrency with representative prompts.

## Weights and memory

The catalog selects two files from [a pinned revision of Xylolabs/Hy4.1-flash-GGUF](https://huggingface.co/Xylolabs/Hy4.1-flash-GGUF/tree/43d19f372df885d74b6eb2ff8628e2627dfba9f4), totaling 114,220,311,584 bytes. GPUWorks mounts the main and embedding shards read-only at separate paths. The pre-start script links them side by side inside the container so llama.cpp can discover shard two. Select only these files for manual downloads.

| Shard | SHA-256 |
| --- | --- |
| `Hy4.1-flash-Q3_K_M-00001-of-00002.gguf` | `31a584db7c4ca2ff79139b2a0f7eebf4a5862530f5c25ae108a2c7ebd5ec15fb` |
| `Hy4.1-flash-Q3_K_M-00002-of-00002.gguf` | `8162019e0e7ed4ee74157c704f2179a333ffc55ea8a1b0afdc9fe0efebe552e9` |

The primary shard is about 73.2 GiB. The CPU handles the IQ4_NL `per_layer_token_embd.weight` lookup (~33.2 GiB). Allow headroom for host memory and the file cache. Monitor page faults when running multiple replicas.

The weights use the [Tencent Hy License 1.0](https://huggingface.co/Xylolabs/Hy4.1-flash-GGUF/blob/43d19f372df885d74b6eb2ff8628e2627dfba9f4/LICENSE). The [Xylolabs notice](https://huggingface.co/Xylolabs/Hy4.1-flash-GGUF/blob/43d19f372df885d74b6eb2ff8628e2627dfba9f4/NOTICE) records the GGUF conversion and omission of the DFly2.1 draft. Preserve the license and notices when redistributing and check Section 10. The template contains no weights.

## Eight-GPU measurements

2026-12-26, Linux x86_64, GPUWorks deployments with the two registered local files above. Clients are simultaneous callers. Output TPS divides all generated tokens by batch wall time. TTFT includes engine queueing. Mean TPOT averages each request's first-to-last token interval divided by (output tokens − 1).

| Profile | Input → output | Clients | Mean TTFT (s) | Mean TPOT (ms) | Output TPS |
| --- | ---: | ---: | ---: | ---: | ---: |
| 48GB throughput | 1,024 → 1,024 | 1 | 0.663 | 22.299 | 43.62 |
| 48GB throughput | 1,024 → 1,024 | 8 | 1.267 | 27.062 | 278.77 |
| 48GB throughput | 1,024 → 1,024 | 16 | 2.350 | 35.418 | 420.79 |
| 24GB long | 200,000 → 220 | 1 | 176.934 | 47.091 | 1.17 |
| 24GB long | 200,000 → 220 | 8 | 830.883 | 47.206 | 1.18 |
| 48GB long | 200,000 → 220 | 1 | 132.009 | 44.980 | 1.551 |
| 48GB long | 200,000 → 220 | 8 | 344.624 | 45.088 | 3.090 |
| 48GB low TPOT (optional) | 200,000 → 220 | 1 | 148.420 | 18.590 | 1.443 |
| 48GB low TPOT (optional) | 200,000 → 220 | 8 | 379.464 | 18.720 | 2.858 |

One warm-up and one measured round per point with distinct inputs. The client targeted GPUWorks replica ports directly. The gateway was checked separately. At 32 clients the throughput warm-up averaged 51.883 ms TPOT and crossed the 50 ms stop threshold. There is no measured round at that point.

### When to use the optional low-TPOT profile

An operator must build the custom runtime and import the resulting template as described in `build/inference-templates/hy41-flash-rtx4090/README.md` in the GPUWorks repository. This profile accelerates single-sequence indexing with the same quantized shards. For one 200K prompt and 220 output tokens, faster generation came with a longer total time, from 141.87 s to 152.51 s. Prefer the stock long profile for short answers.

At eight clients, two replicas processed at most two requests at once. All eight measured requests in the optional profile succeeded. The slowest TTFT was 611.66 s. A platform probe overlapping warm-up timed out at 600 s and later checks recovered. Limit in-flight long prompts according to queue depth, probe results and TTFT.
