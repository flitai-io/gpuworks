# EmbeddingGemma 2

## Apple 芯片（vllm-metal 0.35.0）

2026-12-27 在 Mac Studio（M4 Max 16 核 CPU / 40 核 GPU，128 GB，macOS 26.5）上经 GPUWorks 部署并从网关调用 `/v1/embeddings`，环境包 `metal15.0-vllm0.35.0-r1`，档位 `bf16-vllm-apple`：返回 768 维、已归一化的向量；“apple silicon gpu”与“Mac 显卡”的余弦相似度 0.835，与“banana bread”为 0.628。

- 要求 macOS 15 及以上。该档位只提供文本向量。
