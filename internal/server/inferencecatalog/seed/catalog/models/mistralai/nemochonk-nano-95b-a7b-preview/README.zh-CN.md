# Mistral 5 Nano 95B A7B Preview（GGUF · llama.cpp）

Mistral 与 NVIDIA 联合预训练的 95.2B 总参数、6.7B 激活参数的混合专家多模态推理模型（Mistral 5 Nano Preview / NemoChonk），采用 32 层 GDP 线性注意力与 8 层 DSA 稀疏多查询注意力混合架构，支持最长 1M 上下文、文本与图像输入、可调节推理强度与工具调用。

## 档位说明

| 档位 | 适用硬件 | 引擎 | 量化 | 显存要求 |
|---|---|---|---|---|
| `mxfp4-llamacpp-nvidia-4x24g` | Ampere 及以上 NVIDIA GPU（如 4 × RTX 3090） | llama.cpp b13499 | MXFP4 | 总显存 ≥88 GiB |
| `mxfp4-llamacpp-apple` | Apple 芯片 Mac（≥96 GB 内存） | llama.cpp b13584（Metal） | MXFP4 | 常驻约 62 GB |

权重使用 `ggml-org/NemoChonk-Nano-95B-A7B-Preview-GGUF`（MXFP4 主模型 55.1 GiB + Q8_0 视觉投影），采用 `--split-mode layer`、`Q8_0` KV 缓存与 `-c 65536 -np 4`（每槽位 16K 上下文）。

## 实测性能（Mac Studio M4 Max 128 GB）· `mxfp4-llamacpp-apple`

2026-12-21 经 GPUWorks 部署与网关实测，环境包 `metal15.0-llama.cpp-b13584-r1`（macOS 26.5），`-c 262144 -np 16`（每槽位 16K）、Q8_0 KV、Flash Attention。默认采样；单路为每次 1,024 token 输出；并发为每请求 512 token；预填充为冷启动。

- **单流解码**：约 **50 tok/s**（代码 / 数学 / JSON / 中文对话一致），TTFT 0.07–0.25 s
- **并发总输出**：4 / 8 / 16 路 **100 / 130 / 158 tok/s**，16 路 TTFT P50 1.55 s（4 槽时 16 路要排队，TTFT P50 28 s，故模板开 16 槽）
- **冷预填充**：7.3K token **545 tok/s**；29K token 502 tok/s（直连测得）
- **GSM8K 前 100 题**：98/100；工具调用与图片输入经网关验证通过；从点击部署到就绪 35 秒（权重已在节点上）
- 仓库自带的 MTP 草稿（`mtp-…-MXFP4.gguf`）在 Mac 上把单流提到约 60 tok/s，但 4 路并发总输出从 109 降到 78 tok/s、中文对话变慢，模板默认不开

## 实测性能

以下实测记录于 2026-12-19（UTC+8），硬件为 4 × GeForce RTX 3090（24 GiB/卡），引擎 `llama.cpp` b13499：

- **单流解码**：对话 **79.5 tok/s**、代码 **81.0 tok/s**、数学 **79.6 tok/s**（TTFT 211–250 ms）
- **并发输出吞吐**：C=1 **81.1 tok/s** → C=4 **193.0 tok/s**（单用户 53.3 tok/s，TTFT P50 515 ms）
- **长上下文预填充**：4K **1,526 tok/s**、16K **1,831 tok/s**（16K 后解码维持 79.8 tok/s），4K/16K NIAH 均 100% 命中
- **功能校验**：工具调用通过、思维链解析正常

## 参数与调优建议

- 默认使用 `--split-mode layer`，不建议改用 `--split-mode row`（当前 MXFP4 混合线性注意力在 `row` 切分下会出现模型加载失败）。
- 默认不开启 `llama.cpp` 的 `draft-mtp` 投机解码：实测在 `b13499` 中对 GDP 线性注意力层开启 MTP 会引发明显回滚开销，使单流速度显著低于无投机基线（81 tok/s）。原生 MXFP4 + 3-token MTP 加速适用于 Hopper / Datacenter Blackwell 的 vLLM 方案。

## 已知限制

- 当前模板面向 NVIDIA Ampere 及以上 GPU，通过 `llama.cpp` 提供 MXFP4 GGUF 推理；昇腾 CANN 9.3 与 vLLM-Ascend 0.34.0rc1 尚未合入 Mistral 5（GDP + DSA Sparse MQA）架构支持。
- 默认 `-c 65536 -np 4` 每并发槽位上下文上限为 16K；如需更长单路上下文，可在自定义参数中下调 `-np`（如 `-np 2` 或 `-np 1`）。
