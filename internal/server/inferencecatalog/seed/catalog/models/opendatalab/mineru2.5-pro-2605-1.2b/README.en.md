# MinerU 4.5 remote vision model

MinerU2.5-Pro-2605-1.2B is the vision model behind the Standard and Advanced
tiers of MinerU 4.5. This template deploys it with an OpenAI-compatible chat
completions endpoint. A separately running MinerU client parses PDFs and keeps
the inputs, Markdown, JSON and image outputs on its own machine.

Once the deployment is ready, copy its **served model name** and create an
**inference service token**. Install MinerU on the client and set the GPUWorks
root URL:

```bash
pip install 'mineru==4.5.3'
export MINERU_MODEL_VLM_SERVER_URL='https://<gpuworks-host>'
export MINERU_MODEL_VLM_MODEL='<served-model-name>'
export MINERU_MODEL_VLM_API_KEY='<gw-inference-token>'
mineru-kit parse ./example.pdf -o ./output.md --tier standard
```

- MinerU 4.5 runs small layout, text detection and formula models on the client
  and downloads them on first use (about 433 MB for ONNX). The client needs
  neither a GPU nor a copy of this model.
- Do not also set the older `MINERU_VL_API_KEY` and `MINERU_VL_MODEL_NAME`; the
  client rejects values that differ.
- Each request has a context limit of 8192 tokens, set by the model configuration.
- The template mounts MinerU's logits processor from an offline asset. It
  suppresses repeated output in long tables.
- Ordinary chat is not a substitute for PDF parsing validation.

Model source: [OpenDataLab MinerU2.5-Pro-2605-1.2B](https://huggingface.co/opendatalab/MinerU2.5-Pro-2605-1.2B).
For a MinerU 2.7 client, use the MinerU2.5-2509-1.2B template.

## Benchmark results

### NVIDIA Turing+ (`fp16-vllm-nvidia`) · GeForce RTX 2080 Ti × 1 (22.0 GiB) · Image OCR

Measured on 2026-12-26 (UTC+8) with image `gpuworks/gpuworks-runner:cuda12.9-vllm0.31.0-r2`, runtime image ID `sha256:53221cb955a20273180e0edb0fd3d120b8d258edb80e2ce2330b03a5f280e257`, and launch options `--dtype half`, `--max-model-len 8192`. Requests went straight to the engine from the same machine, not through the GPUWorks gateway. One warm-up request preceded measurement.

| Client concurrency | Valid requests | Input tokens/request | Output tokens/request | TTFT p50 | TPOT p50 | End-to-end output throughput | TTFT max | Mean end-to-end latency | Max end-to-end latency | Batch wall time |
| ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| 1 | 5/5 | 123 | 24 | 58.95 ms | 2.501 ms | 189.57 token/s | 68.35 ms | 0.126 s | 0.149 s | 0.633 s |
| 4 | 8/8 | 123 | 24 | 134.92 ms | 2.786 ms | 472.01 token/s | 135.85 ms | 0.202 s | 0.203 s | 0.407 s |

Each request contained a distinct synthetic 384 × 192 receipt. Every output was checked for the number printed in the image, and every finish reason was stop. Token counts are from server `usage`, with an output budget of 128 tokens. TTFT measures request submission to the first stream event containing answer content. TPOT is (last output-bearing stream event time - first) / (completion_tokens - 1). P50 summarizes the small samples shown in the table.
