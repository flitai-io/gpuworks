# Ornith-1.5-122B

## Apple 芯片（Splash 1.9.2）

2026-12-27 在 Mac Studio（M4 Max 16 核 CPU / 40 核 GPU，128 GB，macOS 26.5）上经 GPUWorks 部署与网关实测，环境包 `metal26.4-splash1.9.2-r1`，档位 `mlx4-splash-apple-dflash2`。单路与并发均为每请求最多 512 token 输出、默认采样；预填充为冷启动（不复用前缀缓存）；GSM8K 为每题一次作答。

| 指标 | 结果 |
| --- | --- |
| 单路 decode（代码 / 数学 / JSON / 中文对话） | 142–148 / 144–149 / 152–170 / 100–108 tok/s |
| 4 / 8 / 16 路合计 | 176 / 226 / 284 tok/s |
| 16 路 TTFT P50 | 0.51 s |
| 冷预填 6.9K / 27.5K token | 750 / 626 tok/s |
| GSM8K 前 100 题 | 97/100 |

- 要求 M3 及以上芯片与 macOS 26.4 及以上，Metal 可用内存不低于 86 GiB（128 GB 内存的 Mac）。工具调用与思考内容经网关验证通过；权重已在节点上时，从点击部署到就绪约 81 秒。
- 发布方的 MLX 4bit 权重（70 GB），常驻约 72 GB；部署前先停掉这台 Mac 上其他大模型。

## Apple 芯片，含 M1/M2（llama.cpp b13584）

Splash 需要 M3 及以上芯片和 macOS 26.4 及以上，其他 Mac（macOS 15 及以上）使用档位 `q4km-llamacpp-apple`：发布方的 Q4_K_M GGUF 与视觉投影器，4 个槽位、每槽 64K 上下文，需要 128 GB 及以上内存（M1 系列中为 M1 Ultra）。2026-12-27 在同一台 M4 Max 上经 GPUWorks 部署与网关实测，环境包 `metal15.0-llama.cpp-b13584-r1`：

| 指标 | 结果 |
| --- | --- |
| 单路 decode | 53 tok/s |
| 4 路合计 | 90 tok/s |
| 4 路 TTFT P50 | 0.96 s |
| 冷预填 6.9K token | 505 tok/s |
| GSM8K 前 100 题 | 95/100 |
| Metal 占用 | 约 75 GiB |

- 工具调用、图片输入和 8 路并发下的输出正确性均验证通过；权重已在节点上时，从点击部署到就绪 39 秒。
- 部署前请先停掉 Mac 上的其他大模型，否则 macOS 会把它们换出到磁盘。
