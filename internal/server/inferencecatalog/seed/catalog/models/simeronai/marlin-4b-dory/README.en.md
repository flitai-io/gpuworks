# Marlin-4B-Dory

Serve on a single NVIDIA H20 via `/v1/chat/completions` with standard or SSE streaming responses. The combined context is 4,096 tokens. The default output limit is 256 tokens and the default `temperature` is 0. The model handles one request at a time and returns HTTP 429 when busy.

The PyTorch implementation uses the checkpoint author’s fast mode with two recurrent passes (`K=2`). Each pass keeps separate attention and recurrent state. This preset uses the non-thinking format of the supplied chat template for text-only conversations.

## H20 validation

On 2026-12-31, the GPUWorks template started on one H20-3e. Both chat requests returned HTTP 200 through the gateway, and the stream ended with `[DONE]`. The model answered `5` for `2 + 3` and streamed the numbers 1 to 5. Requesting 4,096 output tokens left no room for a prompt and returned HTTP 400. The next request, `17 × 23`, returned `391`.

| Request | Input tokens | Output tokens | First nonempty delta (ms) | Total (ms) |
| --- | ---: | ---: | ---: | ---: |
| Text | 29 | 2 | — | 17863.96 |
| Streamed text | 36 | 10 | 2745.56 | 11795.94 |

Each row is one functional check at concurrency one. Times were measured at the client through the gateway. The first nonempty delta can contain reasoning. Token counts come from `usage`. The samples do not measure sustained throughput.
