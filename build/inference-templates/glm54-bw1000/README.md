# GLM-5.4 海光 BW1000 运行时补丁与内核资产

此配方生成内置模板资产 `internal/server/inferencecatalog/seed/catalog/models/zai-org/glm-5.4/assets/glm54-bw1000.tar.gz`，供 `zai-org/glm-5.4` 的三个海光 BW1000 规格使用。

- `w4a8-sglang-hygon-bw-tp8-dflash2`（8 卡 W4A8 + DFlash2 双向块扩散投机解码，低延迟极速）
- `w4a8-sglang-hygon-bw-tp8-mtp`（8 卡 W4A8 + 原生 MTP `NEXTN` 投机解码，高并发大吞吐）
- `w4a8-sglang-hygon-bw-tp8-mtp-c32`（8 卡 W4A8、MTP 长上下文多轮增强版、200K 上下文、分级缓存、最多 32 路）

## 构建与检查

在仓库根目录执行（需 Python 3.10+）：

```sh
python3 -B build/inference-templates/glm54-bw1000/build.py
python3 -B build/inference-templates/glm54-bw1000/build.py --check
python3 -B build/inference-templates/glm54-bw1000/build.py --mtp32
python3 -B build/inference-templates/glm54-bw1000/build.py --check --mtp32
python3 -B -m unittest discover -s build/inference-templates/glm54-bw1000 -p 'test_*.py'
```

构建产物固定 mtime、文件顺序与 USTAR 格式，确保跨平台逐字节可重现。重建后将打印的 SHA-256 与字节数同步更新至 `zai-org/glm-5.4/model.yaml` 对应 spec 的 `assets` 字段。

## 补丁内容

容器启动前由 `pre_start_script` 执行 `python3 /opt/gpuworks/glm54-bw1000/apply_patch.py`（DFlash2 规格附加 `--prepare-dflash2 /models/draft /tmp/glm54-dflash2-tp8`），对 `dtk26.04-sglang0.5.23-r5` 容器内 Python 源码做幂等锚点补丁：

- **工具调用**。GLM-5.4 在输入末尾自动开启思考。r5 的思考解析器会消费第一个结束标签，工具语法只约束其后的内容，避免重复等待结束标签。DFlash2 在构造语法树前同步八卡草稿候选，避免不同卡使用不同的候选推进同一条工具语法。无语法约束的批次不增加这次同步。
- **图片输入**。r5 可能把模型声明的 `Glm5NextProcessor` 加载成纯文本分词器。三个 BW1000 规格都在启动时检查加载路径。仅当 `glm_loop` 返回分词器时，才用模型原有的图像归一化参数、分块网格、占位符和 token 预算构建 GLM-4V 处理器。已有完整处理器时沿用原实现。用随机编号与色块图核对识别结果，不能只看 HTTP 状态码。
- **GLM-5.4 LoopLM、视觉与 NextN 适配**：补齐 `glm_loop` 配置注册、共享循环层权重释放与重绑定（消除 repack 峰值 +15.75 GiB OOM）、MRoPE 3D 非连续 MLA 切片原地算子、`glm_loop_nextn` 1D/2D 位置编码保护，以及视觉编码器 `swiglu_clamped` 的 `limit=None` 空值守卫与去 `@torch.compile`（消除 8 卡并发首次编译竞争 `hipErrorNoBinaryForGpu`）。
- **Host DRAM 二层分级 KV 缓存（HiCache）兼容**：修复 `mem_cache/pool_host/dsa.py` 在 GLM-5.4 稀疏 `indexer_layer_ids` 下的主存索引池层映射，支持按需通过 `--enable-hierarchical-cache --hicache-ratio 4.0 --hicache-write-policy write_through` 挂接 200K Host DRAM 二层缓存。
- **DFlash2 TP8 适配与双向块注意力**：启动时将 `Inferact/GLM-5.4-DFlash2` 的 12 个 KV head 无损扩展为 24 个（`repeat_interleave(2)`，整除 TP=8），启用 `sliding_window_non_causal -> AttentionType.ENCODER_ONLY`，并下调 `hcu_lmhead.py` 阈值至 `>= 8192` 命中 TP8 分片。
- **BW1000 定制 Triton 内核与 HIPC W4A8 MoE**：
  - `hcu_dsa_loop.py`：Split-K (`BK=32, SA=64, SB=4`) 单/双 bank 稀疏 MLA Decode；
  - `hcu_fast_int8_linear.py`：零额外显存、bit-exact 小 M (`M <= 16`) INT8 融合反量化 GEMM；
  - `hcu_fast_standard_w4a8_moe.py` + `standard.py` + `compressed_tensors_w4a8_int8_moe.py`：解锁 BW1000 (`gfx936`, 80 CU) 预调优 HIPC W4A8 Masked 内核，替换局部专家 7 碎片映射为单 Triton 内核，向量化/分块路由计数，仅对活跃 token 量化与执行带 2 MiB guard 的融合 `silu_mul_quant`，并在 Prefill 路径及时释放 `masked_x` 且对热点单专家 `expected_m > 1024` 按 token 切分回跑（将 `chunk=4096` 下的 MoE 峰值临时显存压至 ~0.7 GiB 内，保障 `0.90` 50K+ KV 池零 OOM）。

## MTP 长上下文多轮增强版的附加包（200K）

增强版适合长文档问答、多轮对话和连续工具调用。普通聊天可以直接使用，保留相同的对话前缀有助于复用缓存。

`w4a8-sglang-hygon-bw-tp8-mtp-c32` 先应用原包，再应用同目录的
`assets/glm54-bw1000-mtp32.tar.gz`。单独执行 `build.py --mtp32` 可重建附加包。
原 DFlash2 和 MTP 规格继续只使用基础包。

- 复用上文的图片处理逻辑。该档位每个请求最多包含 4 张图片。
- 使用单机 TP8 的 HIP IPC 共享 BF16 MLA 行。每 64 个槽位为一页，按页内偏移轮换存储卡。恢复到任意对齐页后，行归属仍然有效。保留两块读缓冲区，给循环层的历史与当前窗口使用。各卡只镜像自己负责的层到主存。
- HiCache 换入时，每个 rank 都要失效本地热缓存标签。恢复第 96–103 层中的任一层时，清理范围包含第 104、105 层。这样即使只回调各卡持有的层，也不会遗漏尾部标签。单独恢复尾层时只清理第 104、105 层。
- 当一行查询可见的历史超过 2,048 个 token 时，优先保留开头 256 个与最近 128 个位置，给系统指令和当前问题留出空间。其余 1,664 个候选仍由索引器打分选择。总数保持 2,048。该策略会改变稀疏注意力的选点。它按各自的因果边界处理打包请求，保留显式设置的原生索引策略。
- 实例共享 203,776 个显存槽位。单请求的 200,000 token 上限要给消息模板、图片、生成和草稿留出空间。调度器最多同时运行 32 条，另可排队 64 条。四倍 HiCache 用主存保存可回读的非活跃前缀。长请求会按可用显存分批运行。
- 连续解码窗口按预填充结束时的活跃请求数决定是否开启。达到 16 条后最多连续解码 64 轮，期间部分请求完成不会让新一批长输入打断其余请求。整批完成会立即放行，轮数耗尽也会恢复预填充。Attention DP 沿用 r5 原有判断。
- 附加包针对固定的 r5 接口。升级运行时后先核对源码定位点、循环层数、页大小、索引数据类型与全卡互访，再验证图像、工具调用、前缀回读和长文检索。不要将它套用到多机、不同卡数或其他模型。

## 验证环境

2026-12-24，单机 8 × 海光 BW1000（`gfx936`，每卡 64 GiB HBM2e，全互联 HSW，503 GiB 宿主机内存），驱动 `6.3.31-V1.5.3.beta`，基础镜像 `gpuworks/gpuworks-runner:dtk26.04-sglang0.5.23-r5`（DTK 26.04.1、PyTorch 2.11+dtk2604、SGLang 0.5.23），真实权重 `gpuworks/GLM-5.4-Channel-INT4-w4a8`。

2026-12-31，提交 `e0d04d710` 的附加包在 8 × 海光 BW1000（gfx936，每卡 64 GiB，全互联 HSW）上通过 GPUWorks 部署验证。主机内存 1,507 GiB，驱动 `6.3.31-V1.5.8`，基础镜像 `gpuworks/gpuworks-runner:dtk26.04-sglang0.5.23-r5`。

后续尾层保护在 CPU 上回放了 r5 的逐层换入流程，覆盖全层回调和仅回调本卡持有层两种情况。运行 `python3 -B -m unittest discover -s build/inference-templates/glm54-bw1000 -p test_hsw.py` 可复查标签清理范围和换入钩子的执行顺序。
