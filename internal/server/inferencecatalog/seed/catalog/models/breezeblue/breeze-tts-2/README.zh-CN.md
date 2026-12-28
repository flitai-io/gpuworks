# Breeze TTS 2

## 许可

模型权重、衍生模型以及自部署生成的音频仅限研究和非商业用途（BreezeBlue Research and Non-Commercial License）。商业使用前须取得 BreezeBlue 的授权。使用前请阅读[许可全文](https://huggingface.co/BreezeBlue/Breeze-TTS-2/blob/main/LICENSE)。

## NVIDIA H20-3e × 1（vllm-omni 0.34）

2026-12-27 用镜像 `cuda13.0-vllm-omni0.34.0-r1` 和档位 `bf16-vllm-nvidia-general` 的启动参数在一张 H20-3e（140 GB）上实测。

| 并发 | 每个请求 P50 | 请求/秒 | 合计倍速（音频时长 / 墙钟时间） |
| ---: | ---: | ---: | ---: |
| 1 | 0.82 秒 | 1.08 | 5.9x |
| 4 | 1.94 秒 | 1.84 | 9.6x |
| 16 | 7.93 秒 | 1.86 | 10.0x |

生成的中英文语音由 ASR 模型转写回来核对，与原文一致。

- `instructions` 用文字描述音色或语气，例如“年轻女性，声音温暖自然”。
- 声音克隆：`ref_audio` 传参考音频的 data URL，`ref_text` 传它的文字，两个字段缺一不可。
- 引擎同时生成两个请求，其余排队，因此 4 路以上总吞吐不再增加。
- 显存占用约 8.3 GB，需要 16 GB 及以上的卡。首次启动要编译和预热，需要几分钟。

## Apple 芯片（mlx-audio 0.6.13）

2026-12-27 在 Mac Studio（M4 Max 16 核 CPU / 40 核 GPU，128 GB，macOS 26.5）上经 GPUWorks 部署与网关验证，环境包 `metal15.0-mlx-audio0.6.13-r2`，档位 `mlx8-mlx-audio-apple`。

| 项目 | 结果 |
| --- | --- |
| 一句中文（30 字） | 4.01 秒生成 10.2 秒音频 |
| 单路生成时间 / 音频时长 | 0.39 |
| 4 路并发，每个请求 P50 | 8.3 秒 |
| 4 路并发合计 | 2.5 倍实时 |
| 进程内存 | 4.8–9 GB |

生成的中英文语音由 ASR 模型转写回来核对，与原文一致。

- `instruct` 用文字描述音色或语气，例如“年轻女性，声音温暖自然”。
- 声音克隆：`ref_audio` 传参考音频的 data URL，`ref_text` 传它的文字，两个字段缺一不可。
- 请求在引擎里逐个处理，并发时排队。
- 默认返回 WAV；环境包里没有 MP3 编码器。
- 要求 macOS 15 及以上。
