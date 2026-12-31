# Marlin-9B

Serve the BF16 weights on one NVIDIA H20. The 32,768-token context budget covers the prompt and the generated tokens.

The `deepseek_r1` parser separates reasoning from the final answer. Set `temperature` to zero for greedy decoding and check both fields in the response.

## H20 validation

On 2026-12-31, the GPUWorks template started on one H20-3e. Both chat requests returned HTTP 200 through the gateway, and the stream ended with `[DONE]`. The arithmetic check returned `5` and the capital check returned `Paris`. Both replies included a separate reasoning field.

| Request | Input tokens | Output tokens | First nonempty delta (ms) | Total (ms) |
| --- | ---: | ---: | ---: | ---: |
| Text | 23 | 68 | — | 13554.75 |
| Streamed text | 22 | 44 | 973.11 | 2513.32 |

Each row is one functional check at concurrency one. Times were measured at the client through the gateway. The first nonempty delta can contain reasoning. Token counts come from `usage`. The samples do not measure sustained throughput.
