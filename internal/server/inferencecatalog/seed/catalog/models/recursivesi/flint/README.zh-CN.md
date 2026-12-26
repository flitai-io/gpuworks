# Flint 40B

## Apple 芯片（Splash 1.9.2）

2026-12-27 在 Mac Studio（M4 Max 16 核 CPU / 40 核 GPU，128 GB，macOS 26.5）上经 GPUWorks 部署与网关实测，环境包 `metal26.4-splash1.9.2-r1`，档位 `mlx-mixed34-splash-apple-dflash2`。单路与并发均为每请求最多 512 token 输出、默认采样；预填充为冷启动（不复用前缀缓存）；GSM8K 为每题一次作答。

| 指标 | 结果 |
| --- | --- |
| 单路 decode（代码 / 数学 / JSON / 中文对话） | 253–300 / 269–285 / 258–312 / 185–212 tok/s |
| 4 / 8 / 16 路合计 | 405 / 535 / 653 tok/s |
| 16 路 TTFT P50 | 0.24 s |
| 冷预填 6.5K / 26.1K token | 2,311 / 1,706 tok/s |
| GSM8K 前 100 题 | 93/100 |

- 要求 M3 及以上芯片与 macOS 26.4 及以上，Metal 可用内存不低于 34 GiB（48 GB 内存的 Mac）。工具调用与思考内容经网关验证通过；权重已在节点上时，从点击部署到就绪约 24 秒。
- 权重是 mlx-community 的 3/4bit 混合量化，配合 DFlash-2 草稿模型；Splash 内存预算 32 GiB，仅文本。
