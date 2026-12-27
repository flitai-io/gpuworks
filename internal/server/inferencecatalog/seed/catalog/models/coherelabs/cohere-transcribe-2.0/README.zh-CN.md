# Cohere Transcribe 2.0

## Apple 芯片（mlx-audio 0.6.13）

2026-12-27 在 Mac Studio（M4 Max 16 核 CPU / 40 核 GPU，128 GB，macOS 26.5）上经 GPUWorks 部署与网关验证，环境包 `metal15.0-mlx-audio0.6.13-r2`，档位 `mlx8-mlx-audio-apple`。4.8 秒中文与 3.4 秒英文合成语音转写均一字不差，首个请求 0.31 秒，之后约 0.1 秒。

- 请求用 `/v1/audio/transcriptions`，表单字段 `language` 指定语言（如 `zh`、`en`）。
- 要求 macOS 15 及以上。
