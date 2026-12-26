# TML Inkling-2-Mini

## Apple 芯片（Splash 1.9.1）

2026-12-21 在 Mac Studio（M4 Max 16 核 CPU / 40 核 GPU，128 GB，macOS 26.5）上经 GPUWorks 部署与网关实测，环境包 `metal26.4-splash1.9.1-r1`，档位 `nvfp4-splash-apple-dflash2`：官方 NVFP4/MXFP8 权重原样加载（与 mlx-vlm 档同一 revision，已部署过该档的 Mac 无需重新下载），DFlash-2 草稿模型来自 `incoai/Inkling-2-Mini-DFlash2`，16 条并发通道，Splash 内存预算 32 GiB（上下文约 68 万 token）。默认采样含思考；单路为每次 1,024 token 输出；并发为每请求 512 token；预填充为冷启动（不复用前缀缓存）。

| 指标 | Splash + DFlash-2（本档） | mlx-vlm（`nvfp4-mlx-vlm-apple`，同一台 Mac） |
| --- | --- | --- |
| 单路 decode（代码 / 数学 / JSON / 中文对话） | **119–120 / 130–136 / 125–130 / 73–75 tok/s** | 约 35 tok/s |
| 4 / 8 / 16 路合计 | **182 / 272 / 339 tok/s**（16 路 TTFT P50 0.53 s） | 4 路 249 tok/s（ISL 2048 / OSL 512，TTFT P50 4.0 s） |
| 冷预填 7.5K / 30K / 119K token | **1,319 / 1,201 / 860 tok/s** | 10.5K token 713 tok/s |
| GSM8K 前 100 题（开思考） | 97/100 | — |

- 要求 M3 及以上芯片与 macOS 26.4 及以上，≥48 GB 内存；M1/M2 的 Mac 匹配到 mlx-vlm 档。
- 工具调用与图片输入（`image_url`）经网关验证通过；从点击部署到就绪 60 秒（权重已在节点上）。

## V100（1CatRT 2.0）

2026-12-21 在 4 × Tesla V100-SXM2-32GB（NVLink 全互联，驱动 580.178.04）上经 GPUWorks 部署与网关实测，镜像 `cuda12.8-v100-onecat2.0.0-r1`（1CatRT 2.0.0，原 1Cat-vLLM）。单路 decode 为闲聊 / 代码 / 数学三类提示词、512 token 输出、temperature 0 的范围；32 路为每请求 256 token 的合计输出；冷预填为约 6.6K / 26K token 提示词的输入 tok/s（提示词 token ÷ 首 token 时间）；GSM8K 为测试集前 100 题（关闭思考）。

| 卡数 | 单路 decode（tok/s） | 32 路合计（tok/s） | 冷预填 8K / 32K（tok/s） | GSM8K | 说明 |
| ---: | ---: | ---: | ---: | ---: | --- |
| 2 | 31–66 | 121 | 3,218 / 3,212 | 89/100 | `nvfp4-onecat-v100-dflash2`；比上游公布的单卡 104 tok/s 慢；单卡 32 GB 在默认参数下权重占 22.46 GiB 后没有 KV 块、启动失败，所以只开放 2 卡 |
