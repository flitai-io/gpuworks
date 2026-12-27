# Cohere Transcribe 2.0 Nano

## Apple 芯片（mlx-audio 0.6.13）

2026-12-27 在 Mac Studio（M4 Max 16 核 CPU / 40 核 GPU，128 GB，macOS 26.5）上经 GPUWorks 部署与网关验证，环境包 `metal15.0-mlx-audio0.6.13-r2`，档位 `mlx8-mlx-audio-apple`。4.8 秒中文与 3.4 秒英文合成语音转写均一字不差，首个请求 1 秒，之后约 0.06 秒，进程内存 0.9 GB。

- 请求用 `/v1/audio/transcriptions`，表单字段 `language` 指定语言（如 `zh`、`en`）。
- 第一次上传采样率不是 16 kHz 的音频时要加载重采样库，可能等几十秒，之后恢复正常。
- 要求 macOS 15 及以上。
