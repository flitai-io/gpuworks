# EmbeddingGemma 2

## Apple silicon (vllm-metal 0.35.0)

Deployed on 2026-12-27 through GPUWorks on a Mac Studio (M4 Max, 16-core CPU / 40-core GPU, 128 GB, macOS 26.5) and called at `/v1/embeddings` through the gateway, with the environment package `metal15.0-vllm0.35.0-r1` and the profile `bf16-vllm-apple`: vectors have 768 dimensions and are normalized; "apple silicon gpu" scores a cosine similarity of 0.835 with "Mac 显卡" ("Mac graphics card") and 0.628 with "banana bread".

- Needs macOS 15 or later. This profile serves text embeddings only.
