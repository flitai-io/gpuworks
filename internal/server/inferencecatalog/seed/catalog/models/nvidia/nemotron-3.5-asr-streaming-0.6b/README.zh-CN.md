# Nemotron 3.5 ASR Streaming 0.6B

## Apple 芯片（mlx-audio 0.6.13）

2026-12-27 在 Mac Studio（M4 Max 16 核 CPU / 40 核 GPU，128 GB，macOS 26.5）上经 GPUWorks 部署与网关验证，环境包 `metal15.0-mlx-audio0.6.13-r2`，档位 `mlx8-mlx-audio-apple`。4.8 秒中文与 3.4 秒英文合成语音转写均一字不差，首个请求 0.47 秒，之后约 0.06 秒，进程内存 1–1.2 GB。

- 请求用 `/v1/audio/transcriptions`，表单字段 `language` 用带地区的写法（如 `zh-CN`、`en-US`），不填时自动识别；只写 `zh` 会报错。
- 接口在整段音频上传后返回结果，不做实时流式识别。
- 要求 macOS 15 及以上。
