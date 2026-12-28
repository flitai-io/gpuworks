# Ling-3.3-flash

InclusionAI（百灵）开源的 560B 总参 / 25B 激活混合架构多模态 MoE 模型（共 72 层：63 层 Kimi Delta Attention 线性注意力 + 9 层 Compressed Sparse Attention MLA 稀疏全注意力，512 路由专家 top-8 激活，集成 Qwen3-MoE ViT 视觉编码器，并支持 6.43B 三层 MLA DSpark 投机解码草稿模型）：支持原生 1M（`1,048,576`）上下文、文本/图像/视频多模态理解、可开关深度思考与原生工具调用（`ling3` 解析器）。

平头哥 PPU-ZW810E 全部档位直接消费官方 [`inclusionAI/Ling-3.3-flash`](https://modelscope.cn/models/inclusionAI/Ling-3.3-flash) 原版块量化 FP8 权重（53 个分片，527.79 GiB，无需离线重转量化），基于公网镜像 `gpuworks/gpuworks-runner:hggc13.3-sglang1.0.0-r2`（华为云 SWR 与 Docker Hub 双公网源），启动前自动应用随模板下发的 75 KiB 确定性运行期补丁包。

## 档位

| 档位 | 硬件 | 精度与原生 HBM KV 池 | 适合 |
| --- | --- | --- | --- |
| `w4a8-sglang-ppu-810e-tp8-dspark` | **8 × PPU-ZW810E（96 GiB）** | W4A8 MoE + BF16 Dense · BF16 KV **1.75M** · DSpark（`block=4, draft=5`） | **默认推荐：极速单路 + 满血 1M 原生 BF16 KV**：单路数学 **179.8 tok/s**、JSON **172.4 tok/s**（稳态峰值 **235.1 tok/s**），32 路 **1,131.3 tok/s**（48 路稳态峰值 **1,955.8 tok/s**），GSM8K-12 **12/12**，NIAH 4K–128K **5/5** |
| `w4a8-sglang-ppu-810e-tp8-throughput` | **8 × PPU-ZW810E（96 GiB）** | W4A8 MoE + BF16 Dense · BF16 KV **2.27M** · DeepEP（无投机） | **超高并发极限吞吐 + 双路 1M KV**：64 路端到端 **1,549.2 tok/s**（稳态 **1,908.4**），128 路端到端 **2,340.7 tok/s**（稳态峰值 **2,724.2 tok/s**，折合单卡 **340.5 tok/s**） |
| `int8-sglang-ppu-810e-tp8-dspark` | **8 × PPU-ZW810E（96 GiB）** | INT8 MoE + BF16 Dense · BF16 KV **572K** · DSpark（`block=4, draft=5`） | **近无损 INT8 高精度 + DSpark 加速**：单路数学 **108.4 tok/s**、代码 **105.2 tok/s**（稳态峰值 **143.1 tok/s**），32 路 **650.9 tok/s**，GSM8K-12 **12/12**，NIAH 4K–128K **5/5** |
| `w4a8-sglang-ppu-810e-tp4-dspark` | **4 × PPU-ZW810E（96 GiB）** | W4A8 MoE + BF16 Dense · BF16 KV **360K** · DSpark（`block=4, draft=5`） | **4 卡半机部署 560B / 8 卡机双副本**：单路数学 **102.6 tok/s**、JSON **88.7 tok/s**（稳态峰值 **120.1 tok/s**），8 路 **300.3 tok/s**（6 路稳态 **428.2 tok/s**），NIAH 4K–128K **5/5** |

## 模板替你做的事

- **零离线转换 Block-FP8（`[128, 128]`）→ PPU SM 8.0 流式加载适配**：直接消费官方 `inclusionAI/Ling-3.3-flash` FP8 分片，并在读取前按 EP 路由专家归属预过滤（单卡磁盘 I/O 降低 `ep_size` 倍，本地盘加载 560B 权重仅需 ~35–47 秒）。所有 Dense、KDA、CSA、共享专家与 ViT 线性层保持无损 BF16 直走 `acblas` BF16 Tensor Core，路由 MoE 专家在 GPU 上流式转为 MSE 最优逐通道有符号 INT4（`w4a8`，8 卡单卡权重 `38.06 GiB`、4 卡 `73.95 GiB`）或对称逐通道 INT8（`int8`，8 卡 `69.59 GiB`）。
- **KDA 6 路融合 GEMM 与 64-SM Verify 核调优**：BF16 Dense 模式下将全部 63 层 KDA 的 `b_proj` 融合进 `fused_qkvbfg_proj`（每步减少 63 次小 GEMM 启动），并将 `fused_kda_conv_gating_verify` 的 `KDA_VERIFY_BLOCK_V` 从 4 调优至 16 适配 64-SM PPU-ZW810E（实测提速 1.60×、逐位等价）。
- **SM 8.0 原生 CSA INT8 Indexer + Triton Paged INT8 MQA + 自适应 SAIL FlashMLA**：将 Hopper 专属 FP8 CSA 索引替换为 SM 8.0 原生 INT8（prefill 走 `deep_gemm.per_token_cast_to_int8` + `deep_gemm.int8_mqa_logits`，decode/verify 走图安全 Triton 分页 INT8 Tensor Core MQA 核并支持设备端 `num_blocks` 早停）；稀疏 MLA 按行数自适应分发 `flash_mla_with_kvcache(indices=...)`（`rows <= 8`）与无填充 `flash_mla_sparse_fwd`（`rows > 8`）。
- **SM 8.0 DSpark SWA-2048 投机解码**：为 `TritonAttnBackend` 补齐 DSpark `draft_context_window_size=2048` 滑动窗口截断（同时覆盖 Eager 与完整 CUDA Graph 回放，绕开 64-SM 上 FlashInfer 协作启动限制），实测草稿接受率达 70%–92%（单步最高接受 `5.5` tokens），单路解码提速 3×–4×。

## 实测：平头哥 PPU-ZW810E（2026-12-27）

单 ICN 域 **平头哥 PPU-ZW810E**（SM 8.0，每卡 96 GiB HBM3，PPU SDK 2.2.2，SGLang 1.0.0 `hggc13.3-sglang1.0.0-r2` + `ling33-flash-ppu-810e.tar.gz`，确定性采样 `temperature=0.0`）。

**解码吞吐与原生 HBM KV 池（tok/s）**

| 负载 / 指标 | 8 卡 W4A8 + DSpark（1.75M KV） | 8 卡 W4A8 + DeepEP（2.27M KV） | 8 卡 INT8 + DSpark（572K KV） | 4 卡 W4A8 + DSpark（360K KV） |
| --- | ---: | ---: | ---: | ---: |
| 单卡权重显存（目标 + 草稿） | **38.06 + 1.57 GiB** | **39.81 GiB** | **69.59 + 1.76 GiB** | **73.95 + 3.00 GiB** |
| 原生 BF16 KV 池 | **1,751,488（>1.75M）** | **2,276,032（>2.27M）** | **572,160** | **360,832** |
| 单路数学（512t） | **179.8** | 46.5 | **108.4** | **102.6** |
| 单路 JSON（512t） | **172.4**（峰值 **235.1**） | 48.2 | **95.9**（峰值 **143.1**） | **88.7**（峰值 **120.1**） |
| 单路代码（512t） | **127.9** | 48.3 | **105.2** | **74.3** |
| 单路对话（512t） | **121.3** | 48.4 | 67.5 | **72.2** |
| 4 路并发总输出（256t/路） | **376.9**（单路 `94.2`） | 165.5 | **287.5**（单路 `71.9`） | **233.6**（单路 `58.4`） |
| 16 路并发总输出（256t/路） | **792.7**（单路 `49.5`） | 563.5 | **509.8**（单路 `31.9`） | 206.5（6 路稳态 **428.2**） |
| 32 路并发总输出（256t/路） | **1,131.3**（稳态 **1,526.5**） | 962.3 | **650.9** | **311.8** |
| 48 / 64 路并发总输出（256t/路） | 48 路 **1,156.8**（稳态 **1,955.8**） | 64 路 **1,549.2**（稳态 **1,908.4**） | 64 路 586.4 | 64 路 296.7 |
| 128 路并发总输出（256t/路） | — | **2,340.7**（稳态峰值 **2,724.2**） | — | — |

**长上下文冷预填、Radix 热前缀命中与准确性验证（`chunked_prefill_size=16384`）**

| 指标 | 8 卡 W4A8 + DSpark | 8 卡 INT8 + DSpark | 4 卡 W4A8 + DSpark |
| --- | ---: | ---: | ---: |
| 冷预填 16K / 32K / 64K / 128K | **4,484 / 6,861 / 7,794 / 7,634 tok/s** | **5,186 / 7,748 / 8,304 / 7,853 tok/s** | **3,206 / 5,581 / 6,122 / 5,865 tok/s** |
| Radix 热前缀命中（64K / 128K） | **126,356 / 194,177 tok/s** | **69,908 / 88,384 tok/s** | **72,412 / 112,351 tok/s** |
| 大海捞针 NIAH 4K–128K | **5 / 5（100%）** | **5 / 5（100%）** | **5 / 5（100%）** |
| GSM8K-12（`temp=0`） | **12 / 12（100%）** | **12 / 12（100%）** | **11 / 12** |
| 深度思考 / 工具调用（`ling3`）/ 视觉理解 | **3 / 3 全通过** | **3 / 3 全通过** | **3 / 3 全通过** |

## 部署提示

- 单副本所用加速卡须位于同一 ICN 互联域内（16 卡双路 PPU-ZW810E 服务器勿跨 Socket 组 TP8/TP4）。
- 如需完整 **1M（`1,048,576`）上下文**，请选用 8 卡 `w4a8-sglang-ppu-810e-tp8-dspark`（**1.75M** 原生 BF16 KV 池）或 `w4a8-sglang-ppu-810e-tp8-throughput`（**2.27M** 原生 BF16 KV 池）；8 卡 INT8 档位（`572K` KV）适合追求近无损路由专家精度的场景，4 卡 W4A8 档位（`360K` KV）适合半机部署或单机双副本部署。
- 模板已挂载 `/root/.cache/sglang` 与 `/root/.cache/ppu_rtccache` 持久化缓存目录：首次全新启动会一次性 JIT 编译 SAIL DeepGEMM 核（约 5–8 分钟），后续重启直接命中缓存，本地存储约 165–280 秒就绪。
- 目标权重（`inclusionAI/Ling-3.3-flash`，527.79 GiB）与 DSpark 草稿权重（11.97 GiB，ModelScope [`gpuworks/Ling-3.3-flash-dspark`](https://modelscope.cn/models/gpuworks/Ling-3.3-flash-dspark) / Hugging Face `inclusionAI/Ling-3.3-flash-dspark`）均已支持 ModelScope 与 Hugging Face 双源。
