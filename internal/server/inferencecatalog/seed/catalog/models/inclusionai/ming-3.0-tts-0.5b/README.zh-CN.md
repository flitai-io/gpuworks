# Ming-3.0-tts-0.5B

## Apple 芯片（mlx-audio 0.6.13）

2026-12-27 在 Mac Studio（M4 Max 16 核 CPU / 40 核 GPU，128 GB，macOS 26.5）上经 GPUWorks 部署与网关验证，环境包 `metal15.0-mlx-audio0.6.13-r2`，档位 `mlx8-mlx-audio-apple`。

| 项目 | 结果 |
| --- | --- |
| 一句中文（30 字） | 0.99 秒生成 5.2 秒音频 |
| 单路生成时间 / 音频时长 | 0.19 |
| 4 路并发，每个请求 P50 | 3.5 秒 |
| 4 路并发合计 | 5.3 倍实时 |
| 进程内存 | 1.9–2.2 GB |

生成的中英文语音由 ASR 模型转写回来核对，与原文一致。

- `voice` 选内置音色（灵小柔、灵楷、US_James），或用 `instruct` 描述音色。
- 声音克隆：`ref_audio` 传参考音频的 data URL，`ref_text` 传它的文字（可省略）。
- 请求在引擎里逐个处理，并发时排队。
- 默认返回 WAV；环境包里没有 MP3 编码器。
- 要求 macOS 15 及以上。
