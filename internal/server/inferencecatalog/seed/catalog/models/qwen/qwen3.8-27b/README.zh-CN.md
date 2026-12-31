<!-- gpuworks:guides -->
# Qwen3.8-27B

<!-- gpuworks:spec upstream:bf16-vllm-ppu-1d4bf0f2 -->
## GPUWorks 实测性能

### PPU · BF16（`bf16-vllm-ppu-1d4bf0f2`） · PPU-ZW810E × 1（96.0 GiB/卡）

测量记录日期 2026-12-08（UTC+8）。引擎 `vllm`（镜像版本标注 `0.23.0`），镜像 `gpuworks/gpuworks-runner:hggc13.0-vllm0.23.0-r2`，运行时镜像 ID `sha256:50452109e67a5d12439d52fab90083d9d9c0c867f6239d8d4601070ac84fd7c7`。部署并行度为 `TP=1`。档位关键参数包括 `--reasoning-parser qwen3`、`--max-num-seqs 256`。

权重来自 ModelScope 的 `Qwen/Qwen3.8-27B`。记录的权重版本为 `e823e888ae17`。请求经 GPUWorks 网关发送。正式测量前先预热一次。

| 客户端并发 | 有效请求 | 输入 token/请求 | 输出 token/请求 | TTFT P50 | TPOT P50 | 端到端输出吞吐 | TTFT 最大值 | 端到端延迟均值 | 端到端延迟最大值 | 整组墙钟时间 |
| ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| 1 | 5 | 555–566 | 128 | 301.05 毫秒 | 26.316 毫秒 | 35.07 token/s | 322.74 毫秒 | 3.649 秒 | 3.669 秒 | 18.249 秒 |
| 4 | 8 | 546–564 | 128 | 999.88 毫秒 | 35.696 毫秒 | 90.62 token/s | 1225.25 毫秒 | 5.640 秒 | 5.759 秒 | 11.299 秒 |

使用随机定长文本和流式输出，输出上限为 128 token。吞吐使用整批端到端时间。

正式测量中并发 1 发起 5 个，有效 5 个，并发 4 发起 8 个，有效 8 个。各组失败及排除均为 0，预热请求单独执行。并发 1 先于并发 4 运行；并发 4 复用了并发 1 完成后的运行状态，未单独预热。P50 基于表中的少量样本。

输入和输出 token 均来自服务端 `usage`，输出预算为每请求 128 token。TTFT 从发起请求算到第一个含推理内容或正文的流式片段。并发 1 `ignore_eos=true`，结束原因 length × 5。并发 4 `ignore_eos=true`，结束原因 length × 8。

TPOT 按请求计算为（最后一个含输出的流式事件时间 − 第一个含输出的流式事件时间）÷（服务端 usage 中的 completion_tokens − 1），表中 TPOT P50 是可观测单请求 TPOT 的中位数。输出少于 2 个 completion_tokens 或首末输出事件之间没有正时间间隔的样本不计入 TPOT。并发 1 的 5 个和并发 4 的 8 个样本均可计算，TPOT 排除数分别为 0/5 和 0/8。
<!-- gpuworks:end -->

<!-- gpuworks:spec upstream:nvfp4-onecat-v100 -->
## V100（1CatRT 2.0）

2026-12-21 在 4 × Tesla V100-SXM2-32GB（NVLink 全互联，驱动 580.178.04）上经 GPUWorks 部署与网关实测，镜像 `cuda12.8-v100-onecat2.0.0-r1`（1CatRT 2.0.0，原 1Cat-vLLM）。单路 decode 为闲聊 / 代码 / 数学三类提示词、512 token 输出、temperature 0 的范围；32 路为每请求 256 token 的合计输出；冷预填为约 6.6K / 26K token 提示词的输入 tok/s（提示词 token ÷ 首 token 时间）；GSM8K 为测试集前 100 题（关闭思考）。

| 卡数 | 单路 decode（tok/s） | 32 路合计（tok/s） | 冷预填 8K / 32K（tok/s） | GSM8K | 说明 |
| ---: | ---: | ---: | ---: | ---: | --- |
| 4 | 256–432 | 1,309 | 5,411 / 5,083 | 95/100 | `nvfp4-onecat-v100`；QUASAR QAT NVFP4，256K 上下文，KV 约 159 万 token |
| 1 | 93–153 | 219 | 1,467 / 1,392 | 95/100 | `nvfp4-onecat-v100`；同上，单卡；4 路以上合计封顶约 220 tok/s |
<!-- gpuworks:end -->

<!-- gpuworks:spec upstream:int4-vllm-amd-gfx1100-w7900 -->
## Radeon PRO W7900 / W7900D（gfx1100，48 GB）

2026-12-21 经 GPUWorks 在单卡 Radeon PRO W7900D 48 GB（RDNA3，`gfx1100`）上实测，镜像 `gpuworks/gpuworks-runner:rocm10.0-vllm0.33.0-r2`（ROCm 10，vLLM 0.33.0），档位 `int4-vllm-amd-gfx1100-w7900`。RDNA3 没有 FP8 / FP4 矩阵运算，档位使用 `RedHatAI/Qwen3.8-27B-INT4`（W4A16，18.1 GiB），走 `RDNA3W4A16LinearKernel`，上下文 32K。试验场单请求：TTFT 0.99 s，TPOT 54-55 ms（18.3 tok/s）。平台评测扫描使用随机定长文本（输入 2048 / 输出 512 token，每个并发 3 轮，发压点为目标节点），87 个请求全部成功。

| 并发 | 输出吞吐（tok/s） | 总吞吐（tok/s） | 单用户（tok/s） | TTFT P99 | TPOT P99 |
| ---: | ---: | ---: | ---: | ---: | ---: |
| 1 | 12.2 | 63.8 | 12.9 | 2.23 s | 77.9 ms |
| 4 | 36.7 | 191 | 10.0 | 9.21 s | 104.3 ms |
| 8 | 50.1 | 261.4 | 6.7 | 18.8 s | 154.3 ms |
| 16 | 75.7 | 394.9 | 5.0 | 38.38 s | 204.8 ms |
<!-- gpuworks:end -->

<!-- gpuworks:spec upstream:int4-vllm-amd-gfx1201-r9700 -->
## Radeon AI PRO R9700（gfx1201，32 GB）

2026-12-22 经 GPUWorks 在单卡 Radeon AI PRO R9700 32 GB（RDNA4，`gfx1201`，开启 ECC 后可用 29.9 GiB）上实测，镜像 `gpuworks/gpuworks-runner:rocm10.0-vllm0.33.0-r2`，档位 `int4-vllm-amd-gfx1201-r9700`。权重与 W7900 档相同，在这张卡上走 `RDNAHybridW4A16LinearKernel`。档位把并发上限设为 16：vLLM 预估计算图显存时按并发上限分配一份 KV 缓存，默认 256 路要 12.25 GiB，32 GB 卡上放不下、无法启动。KV 缓存 5.5 GiB（约 13.8 万 token），上下文 32K。单请求对话 27–30 tok/s。评测负载与 W7900 相同，使用随机定长文本，输入 2048、输出 512 token，每个并发 3 轮，发压点为目标节点。

| 并发 | 输出吞吐（tok/s） | 总吞吐（tok/s） | TTFT P99 | TPOT P99 |
| ---: | ---: | ---: | ---: | ---: |
| 1 | 16.6 | 85.8 | 1.59 s | 57.5 ms |
| 4 | 50.8 | 264.6 | 6.50 s | 75.3 ms |
| 8 | 69.2 | 360.1 | 13.17 s | 111.7 ms |
| 16 | 100.0 | 520.7 | 26.36 s | 154.1 ms |
<!-- gpuworks:end -->

<!-- gpuworks:spec upstream:w8a8-vllm-metax-n260 upstream:w8a8-vllm-metax-n260-latency -->
## 沐曦 MetaX N260（64 GiB HBM，2 卡，TP=2）

2026-12-28 在 2 × MetaX N260 64 GiB（PCIe PHB 互联，MACA 3.9.0.31、驱动 3.9.25、`torch 2.10.0+metax3.9.0.8`、`mcoplib 0.4.15`）上实测，镜像 `gpuworks/gpuworks-runner:maca3.9.0-vllm0.32.0-r1`（`sha256:ea44dc5a0b5f68e448b875ec1d2ddf5b15f2ea8b1e474b17e16b3917d5dbc38c`），权重来自 ModelScope `metax-tech/Qwen3.8-27B-W8A8`（`9545cb00a1e1`）。下表性能数据直连独立容器的 `/v1/chat/completions` 接口测得（流式返回、`stream_options.include_usage=true`、`temperature=0`、`max_tokens=256`，正式测试前先发 1 条 64-token 预热请求）。两档均关闭视觉分支（`--language-model-only`），并启用原生 MTP 投机解码、ModelRunner V2 异步输出与沐曦硬件队列均衡（`VLLM_USE_V2_MODEL_RUNNER=1`、`VLLM_METAX_DISABLE_ASYNC_OUTPUT=0`、`VLLM_METAX_ENABLE_MRV2_HWQ_BALANCING=1`）、Inductor `fuse_norm_quant` / `fuse_act_quant` / `enable_qk_norm_rope_fusion` 融合、按需 `METAX_W8A8_LMHEAD=1`、`MCCL_P2P_LL_THRESHOLD=524288`、`OMP_NUM_THREADS=4` 与前缀缓存（单卡权重 `16.76 GiB`，可用 KV 缓存 `31.46–31.48 GiB` ≈ `87.1–88.7 万` token，128K 并发度 `6.64×–6.77×`）。

样本构成与口径：`C=1` 短文本取 2 条请求均值（约 72 输入 / 256 输出 token）；`C=1` 4K（约 4,939 输入）、16K（约 15,380 输入）、~20K（约 19,355 输入）与 ~39K（约 38,605 输入）各先测 1 条冷请求（唯一加盐前缀）再紧接 1 条热请求（复用同一前缀加简短尾句）；`C=4` / `C=8`（约 1,282 输入）与 `C=2` / `C=16`（约 805 输入）各发 1 组 `N` 路并发冷请求，全部 0 失败。单路解码速率按 `(completion_tokens - 1) / (t_end - t_first)` 计算，多并发合计吞吐按 `sum(completion_tokens) / 整组墙钟时间` 计算。

| 档位 | `C=1` 短文本（2 次均值） | `C=1` 4K 冷预填（TTFT） | `C=1` 16K 冷/热（TTFT） | `C=1` ~20K / ~39K 热（TTFT） | `C=4` 1K 合计 | `C=8` 1K 合计 | `C=16` 1K 合计 | 一致性与功能 |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | --- |
| `w8a8-vllm-metax-n260`（`MTP=3`, `seqs=32`） | 86.4 tok/s（11.6 ms） | 92.0 tok/s（1.41 s） | 97.8 / 91.6 tok/s（4.48 s / 0.42 s） | 96.8（0.46 s） / 82.1 tok/s（0.63 s） | **195.3 tok/s** | **248.1 tok/s** | **389.2 tok/s** | 4K/16K 大海捞针 2/2、工具调用通过、`KL=0.00000` |
| `w8a8-vllm-metax-n260-latency`（`MTP=4`, `seqs=16`） | **89.0 tok/s**（11.3 ms） | **100.9 tok/s**（1.43 s） | **93.9–105.6** / **96.7 tok/s**（4.47 s / 0.58 s） | **110.5**（0.57 s） / **95.9 tok/s**（0.63 s） | 181.6 tok/s | 238.3 tok/s | 385.6 tok/s | 4K/16K 大海捞针 2/2、工具调用通过、`256/256` 逐 token 一致（`KL=0.00000`） |

相较同套脚本下未调优的 `TP=2` vLLM 0.32.0 基线（`C=1` 短文本 `39.7 tok/s`、16K 冷 `39.1 tok/s`、`C=4` `115.7 tok/s`、`C=8` `190.2 tok/s`），单流解码提升 `2.18×–2.70×`，多并发合计吞吐提升 `1.30×–1.69×`，且无精度损失。

2026-12-29 另在真实 2 × MetaX N260 上完成了两档的 GPUWorks 全链路部署与网关验证（`gpuworks` 服务端 + `gpuworks-agent` 在 `runc` 下按卡选择性授予 `/dev/mxcd` 与 `/dev/dri/renderD*`；每档验证 2 条流式对话 + 1 条工具调用，0 失败）：预评估无告警通过（估算 KV 约 `102 万` token，实分 `88.7 万` / `87.1 万` token），`GET /v1/models` 正确暴露模型名，经 GPUWorks OpenAI 网关的流式对话正确分离 `reasoning_content` 与正文（第 2 条 256-token 流式请求：`w8a8-vllm-metax-n260` 达 `87.5 tok/s` / TTFT `159 ms`、`w8a8-vllm-metax-n260-latency` 达 `80.2 tok/s` / TTFT `168 ms`），两档 `qwen3_coder` 结构化工具调用均通过。
<!-- gpuworks:end -->

<!-- gpuworks:spec upstream:mlx4-splash-apple-dflash2 -->
## Apple 芯片（Splash 1.9.2）

2026-12-27 在 Mac Studio（M4 Max 16 核 CPU / 40 核 GPU，128 GB，macOS 26.5）上经 GPUWorks 部署与网关实测，环境包 `metal26.4-splash1.9.2-r1`，档位 `mlx4-splash-apple-dflash2`。单路与并发均为每请求最多 512 token 输出、默认采样；预填充为冷启动（不复用前缀缓存）；GSM8K 为每题一次作答。

| 指标 | 结果 |
| --- | --- |
| 单路 decode（代码 / 数学 / JSON / 中文对话） | 75–76 / 101–104 / 119–126 / 61–62 tok/s |
| 4 / 8 / 16 路合计 | 123 / 150 / 167 tok/s |
| 16 路 TTFT P50 | 1.39 s |
| 冷预填 6.9K / 27.5K token | 552 / 488 tok/s |
| GSM8K 前 100 题 | 96/100 |

- 要求 M3 及以上芯片与 macOS 26.4 及以上，Metal 可用内存不低于 34 GiB（48 GB 内存的 Mac）。工具调用与思考内容经网关验证通过；权重已在节点上时，从点击部署到就绪约 69 秒。
- M1/M2 的 Mac 匹配到 `mlx4-vllm-apple` 档。
<!-- gpuworks:end -->
