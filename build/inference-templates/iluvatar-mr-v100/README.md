# 天数 MR-V100 与 MR-V100 DUO 可选推理目录

这个包为单机整卡部署提供 24 个模型、31 个 vLLM 档位。每张卡至少需要 32 GiB 显存。
两种卡共用 14 个单卡档位和 6 个双卡档位。四卡档位只匹配普通 MR-V100。
具体模型及权重来源见 [各模型的配置](catalog/models)。

| 卡型 | 模型数 | 单卡 | 双卡 | 四卡 | 合计 |
| --- | ---: | ---: | ---: | ---: | ---: |
| MR-V100 | 24 | 14 | 6 | 10 | 30 |
| MR-V100 DUO | 18 | 14 | 6 个常规档和 1 个兼容档 | 0 | 21 |

## 打包和导入

从仓库根目录运行以下命令。

```sh
go run ./cmd/gpuworks-pack-catalog \
  --catalog build/inference-templates/iluvatar-mr-v100/catalog \
  --output /tmp/iluvatar-mr-v100.gpuworks-catalog.tar.gz
```

在“推理模板 → 导入”上传这个文件。也可将包作为请求体提交到
`POST /api/v1/inference-templates/import`。导入会保留已有官方模型的元数据和档位。
同名用户档位默认返回冲突，确认要替换时用 `?overwrite=true` 或界面确认覆盖。
这个包不会随系统安装自动导入。

从旧版 30 档升级时，在同一入口上传新包并确认覆盖。原有 30 个档位的 ID、权重来源、
镜像和启动参数保持不变，另加一个 DUO 双卡兼容档。已导入旧版 31 档的环境也需覆盖导入，
才能更新 Llama 的容量估算和 DUO 兼容档的选择规则。

## 选择档位

- Qwen3-8B 可选单卡或双卡。卡数按单机计算。Agent 通过普通 Docker 授予选中的卡并挂载
  `/usr/local/corex/lib64` 下的驱动库。模板沿用该库路径，设备编号由 Agent 分配。
- Llama-3.1-8B-Instruct 和 Llama-3.2-3B-Instruct 的仓库同时提供原始权重和 safetensors。
  下载按完整仓库预留磁盘，显存估算只计入 vLLM 加载的 safetensors 分片和引擎开销。
- 权重源为 `local` 的档位要求预先登记对应的本地权重。例如 Qwen4-35B-A3B 的 W4A8
  双卡和四卡档使用本地量化权重，登记时请将来源 ID 设为 `Qwen/Qwen4-35B-A3B-W4A8`。
  BF16 和 FP8 均为四卡档，分别使用上游 `Qwen/Qwen4-35B-A3B` 和
  `Qwen/Qwen4-35B-A3B-FP8`。如果旧版已将 W4A8 登记为 BF16 的上游 ID，
  请先核实本地文件的精度并更正 W4A8 的来源 ID，再覆盖导入。只改显示名仍会混用权重。
  权重、镜像均需单独准备。
  带 `--trust-remote-code` 的档位会执行模型代码，部署前请核对权重来源和版本。
- 同一仓库和卡数只保留一份 BF16 档位，已登记的同源权重可直接匹配。W4A8 使用独立的本地来源。
  Qwen4 的 FP8、BF16 和 W4A8 都在同一模型下。GLM-4.7-Flash 请使用四卡档。
  覆盖导入后，旧包中单列的 FP8 和已合并的本地档位仍可选择。如需下线，请按
  [覆盖导入会保留什么](../../../docs/reference/inference-catalog-package.md#覆盖导入会保留什么)
  处理。仍被部署引用的档位不能删除。
- 文本生成中，GLM-4-9B 使用 `/v1/completions`，请求体传 `prompt`。其他生成档位使用
  `/v1/chat/completions`。
  模型声明的最大上下文与档位中为显存预留空间的启动上限分别配置。

### DUO 双卡通信

在 MR-V100 DUO 上部署 Qwen4-35B-A3B W4A8 时，省略档位名会选择常规双卡档，
保留镜像默认的卡间通信方式。若集合通信超时，可在界面选“共享内存兼容”档，或在请求中
将 `template_spec_name` 设为 `w4a8-vllm-iluvatar-mr-v100-duo-tp2-shm`。该档沿用相同的本地权重和
关闭思考的设置，仅匹配 MR-V100 DUO。它在固定的 0.31.0 镜像中设置
`VLLM_ILU_FORCE_NCCL_COMM=1` 和 `NCCL_P2P_DISABLE=1`，让集合通信走
PyTorch 分布式后端并禁用 GPU 间的 P2P 传输。本次测试中使用了共享内存。
绕开 P2P 可能影响吞吐，其他档位均保留默认设置。

## 文本检索

| 任务 | 权重仓库 | 请求路径 | JSON 主输入 |
| --- | --- | --- | --- |
| 稠密向量 | `BAAI/bge-m3` | `/v1/embeddings` | `input`，单条文本或文本列表 |
| 文档重排 | `BAAI/bge-reranker-v2-m3` | `/v1/rerank` | `query` 和 `documents`，可用 `top_n` 限制返回条数 |

两个档位均为单机单卡 BF16，使用 vLLM 的 pooling 模式和同步 JSON 响应。每条输入最多
512 个 token，重排时查询和单篇文档合并计算。BGE-M3 每条输入返回一个 1024 维向量。
重排结果中的 `index` 对应原始文档列表中的位置。

## 验证范围

2026-12-10 至 12 日在单机四张 MR-V100 32 GiB、CoreX 5.0.0 环境做过部分档位验证。
当时使用厂商运行时并挂载宿主机 SDK 目录。生成档位保留原有卡数组合，不据此推断其他
并行度可用。当前目录按普通 Docker 驱动库挂载调整了库搜索路径，镜像均按摘要固定。

- Qwen4 系列使用 `dev-community-acr-registry.cn-shanghai.cr.aliyuncs.com/dev-community/vllm-iluvatar@sha256:14f35bd3a4c85b2972c22c3be98c5d6a809cc9a75b160993f11d70c8e30a2022`。
- 其余模型使用 `registry.iluvatar.com.cn:10443/release/vllm@sha256:7efd5d69061dfa8462c6578e95e5706c4e90097fedee888dc927d389c9ca66fa`。

2026-12-25 在单机两张 MR-V100 DUO 32 GiB、CoreX 5.0.0 上分别选一张卡实测两个检索档位。
使用上面的常规镜像（vLLM 0.27.1），按 GPUWorks 解析的命令运行普通 Docker，只读挂载
模型、`libcuda.so.1` 和 `libixml.so`。批量向量、中文相关性排序、重排和 `top_n` 均已验证。
上述两个检索模型只验证了单卡，尚未在普通 MR-V100 上复测。

同一天用 Qwen3-0.6B 做双卡通信对照，两个固定镜像使用默认设置均有成功记录。
0.31.0 的默认路径也曾超时。两次启用兼容参数的测试均返回了普通和流式正文。
这些对照只验证镜像、设备和接口。现场没有 Qwen4 W4A8 本地权重，未验证该模型的
实际推理效果或吞吐量。

Gemma 3（4B、27B）、Qwen3-VL（4B、8B）、Qwen3.8-27B 和 Qwen4-35B-A3B 的
11 个档位使用 `--max-num-batched-tokens 256`。该批次预算下尚未验证图片输入。

离线测试覆盖目录导入、卡型筛选、Llama 磁盘与显存估算、DUO 自动选档与整卡调度、
NCCL 环境变量及启动参数解析。
真机验证仅覆盖部分档位。可用以下命令重跑目录测试。

```sh
go test -count=1 -run '^TestIluvatar' ./internal/server/api ./internal/server/deployment
```
