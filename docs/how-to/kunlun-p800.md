# 昆仑 P800 部署

现场测试版在两台八卡 OAM 节点上识别到 KL3。单机单卡以 SWR r2 部署 Qwen3.8-27B，网页流式回答正确。该次验收未测试跨机 RDMA 或 PP。Agent 在宿主运行 xpu-smi 时也从宿主 sysfs 核对设备，此行为同样适用于 PCIe。

## 当前能力

P800 PCIe / KL3 使用 `kunlunxin` 厂商和 `xre` 框架，已验证的运行时为 Linux amd64 上的 Docker 和 nerdctl；runveil 尚未开放。该组合支持整卡 TP（Tensor Parallelism，张量并行）、PP（Pipeline Parallelism，流水线并行）和引擎 DP（Data Parallelism，数据并行）。镜像与模型须支持所选组合；跨节点部署另须满足下文通信前提。PD、分区、sleep 和 CPU 权重卸载（`cpu_offload_gb`）尚未开放。多个平台副本、引擎 DP 和跨机 TP 是不同拓扑。 P800 OAM 的设备准入及模型验证范围见下文单卡档说明。

复用宿主已有 Docker daemon。独立 socket/data-root 不隔离宿主网络；不要在同一网络命名空间另起使用 `--bridge=none` 的 dockerd，这可能删除已有 `docker0`。镜像或推理测试不需要重启现有 Docker，离线探针使用容器级 `--network none`。

原生探测使用 `xpu-smi -q -x`。只兼容已观察到的 process_info 内 XML 闭合标签错误，其他 XML 错误仍失败；未知 ECC 状态显示遥测告警，不据此拒绝调度；已知不可纠正 ECC 错误使该卡不可调度，其余卡继续上报；PCI 清单补充 CLI 未列出的卡。只读库存可以使用命令缓存，设备注入必须重新核对 UUID、PCI BDF、minor、sysfs 字符设备；占用由公共计算进程清单持续上报。

启动准入对手写未知命令 fail closed：无法确认命令是否请求受限功能时，评估/创建返回 `LAUNCH_FEATURES_UNKNOWN`，调度拒绝使用 `launch_features_unknown`，不把未知命令当成未请求这些功能。昆仑必须显式选择至少一张卡，空选不会自动获得全部 XPU。设备注入以本次选卡为准，先清理模板或用户参数中由平台接管的 XPU/XDR 设备映射与冲突 runtime 选项，再注入本次设备；`/dev/infiniband` 等不受该后端管理的设备映射保留。

GPUWorks 单机设备接入只核对并注入所选 XPU 和控制设备，不要求 XDR、RDMA 设备、IPC_LOCK 或 memlock 放宽。单机多卡的镜像与卡间通信组合仍须单独验证；这不等于承诺任意镜像都能运行。单机多卡 BKCL 集合通信不能使用 `lo`：启动装配使用节点管理网络上报的真实非 loopback 接口，agent 派生 `BKCL_SOCKET_IFNAME`；缺少可用接口时在容器创建前明确失败，单卡不受此限制。

## Docker 上的 P800 OAM 硬件切片

在 Linux amd64 Docker 测试节点上，管理员可在 **GPU 设备 → 物理 GPU** 找到 96 GiB P800 OAM 父卡。确认节点、卡号和 PCI 地址，在 dGPU 列点 **创建 dGPU**，选择 **4 × 24 GiB** 或 **2 × 48 GiB**。维护期间须独占该卡，先排除平台外进程、虚拟机及其他调度器的占用。Agent 通过驱动的 SR-IOV 接口变更布局，需有写入权限。等待设备清单刷新，再选择空闲 VF。

停止使用该父卡的所有实例，等待资源释放后，在同一行点 **恢复整卡**。这会移除全部子卡。如果仅需复用一个 VF，停止占用它的实例即可。若未能确认结果，先核对实际设备和 Agent 日志，不要连续提交。两种 Web 操作均待实机验收，既有双实例记录使用管理员提前建好的四等分池。

节点页显示每个 VF 的容量和所属物理卡的 PCI 地址。选择 Qwen3-0.6B 的 24 GiB VF 档，分别将两个部署固定到同一父卡的不同 VF。每个实例独占自己的 VF，XRE 实施固定显存上限，算力与带宽共享。停止或删除实例后可重新分配同一个 VF；恢复整卡须先排空该父卡上的全部实例。

Qwen3-0.6B 的 OAM 整卡和 VF 档共用 XRE vLLM r3。请先在节点构建或导入镜像。已有站点档位保留原镜像，可在部署时手选 r3。原 r2 在这组配置的预热中超时。构建方法与归档导入说明见 [Docker VF 模板](../../build/inference-templates/kunlun-oam-docker-vf/README.md)。部署持有 VF 后，GPU 页的 dGPU 列表展示实例和硬件上限。管理员在维护窗口变更 VF 池规格；现有实例运行期间使用原来的硬件上限。48 GiB 诊断档需要手动导入。两档的上下文均固定为 2,048 token。

## 镜像与模型档位

“镜像 → 系统”提供 `vLLM · XRE`，框架版本 `5.0.21.46`、vLLM `0.25.1`、Linux amd64。内置档位使用不可变引用 `gpuworks/gpuworks-runner:xre5.0.21.46-vllm0.25.1-r1`，通过镜像目录的公共副本获取；模板不依赖私有仓库登录。发布该档位前须完成[镜像发布条件](../../build/runner-images/xre/README.md)。

“推理模板”内置 Qwen3-0.6B 和 Qwen3.8-27B 的 P800 档位。搜索模型并选择 Qwen 组织，即可查看“昆仑 P800 · BF16 权重 / FP16 计算”。这两个档位保留官方 BF16 权重，加载时使用 FP16 计算，不是量化权重，也不表示镜像中的所有算子支持 BF16。选择其他计算精度前须验证对应模型和镜像。27B 档位标注“纯文本”，使用 `--language-model-only`，不表示视觉路径已验证。

这两个内置档位各使用一张 96 GiB 级 P800 PCIe。OAM 单卡档随格式 4 的[试用模板包](../../build/inference-templates/kunlun-oam-trial/README.md)提供，只接受单节点和一张卡。Agent 在创建容器前核对 KL3、PCI 身份和设备节点。OAM 已覆盖型号匹配和设备准入测试，当前单卡档的准确镜像组合仍需逐项验收。

若旧部署连续失败并提示 `Kunlun device is not a supported P800 PCIe/KL3`，升级控制端后还须在“计算节点”升级实际运行该部署的 Agent，待重新上线后重试。XRE 驱动兼容性显示 `unknown` 只表示缺少对应兼容性规则，允许继续部署。

27B 的默认上下文为 8192 token（输入与输出合计），最多并发一个序列；更长上下文需重新评估显存并验证。权重来源可选固定 revision 的 Hugging Face 或 ModelScope 原版。

该配方将 `--max-num-batched-tokens` 设为 256，长输入需要多轮分块预填充，因此首字等待会随输入长度增加。8192 的上下文上限不代表长输入能一次完成预填充；提高分块预算前需重新验证显存及图配置。

新部署的 Qwen3.8-27B r1 档位默认关闭 `enforce_eager`，使用下面的 PIECEWISE 配置，包含 18 个 `splitting_ops`。该默认配置面向单张 96 GiB P800 PCIe、8192 token 上下文、最多 1 个序列，capture size 固定为 `[1]`。`backend: eager` 是编译配置中的后端名称，不表示 `enforce_eager` 已打开。

Qwen3-0.6B 的 P800 单卡模板默认使用 PIECEWISE [1]，保留 2048 token 上下文及单序列测试预算。模板更新不自动修改已有部署。若需回退 eager 模式，须恢复完整旧 eager 配置并重新评估；仅将 `enforce_eager` 设为 On，不代表它与下面的 Graph 配置组合已验证。

```json
{
  "mode": 3,
  "cudagraph_mode": "PIECEWISE",
  "backend": "eager",
  "cudagraph_capture_sizes": [
    1
  ],
  "pass_config": {
    "fuse_norm_quant": false,
    "fuse_act_quant": false
  },
  "splitting_ops": [
    "vllm::unified_attention_with_output",
    "vllm::unified_mla_attention_with_output",
    "vllm::mamba_mixer2",
    "vllm::mamba_mixer",
    "vllm::short_conv",
    "vllm::linear_attention",
    "vllm::plamo2_mamba_mixer",
    "vllm::qwen_gdn_attention_core",
    "vllm::gdn_attention_core_xpu",
    "vllm::olmo_hybrid_gdn_full_forward",
    "vllm::kda_attention",
    "vllm::sparse_attn_indexer",
    "vllm::rocm_aiter_sparse_attn_indexer",
    "vllm::deepseek_v4_attention",
    "vllm::hpc_rope_norm_forward",
    "vllm::unified_kv_cache_update",
    "vllm::unified_mla_kv_cache_update",
    "vllm::gdn_attention_core"
  ]
}
```

登记本地权重时选择包含 `config.json` 和权重分片的模型目录，填写与档位相同的仓库身份 `Qwen/Qwen3-0.6B` 或 `Qwen/Qwen3.8-27B`。如权重以归档分发，先在节点上解包，再登记解包后的模型目录。部署时选择已登记模型与昆仑芯目标，确认档位、镜像和计算精度，再评估、创建。内置目录不包含模型权重或镜像文件，离线节点须预先准备两者。

Qwen4-35B-A3B-FP8 的 XRE r2 档使用单张 OAM、TP1/PP1 和自动上下文。双卡 TP1/PP2 在引擎初始化时被 N-gram PLE 拒绝，FP8 embedding 也要求 TP1。相同模型名可能有在线和本地两条登记，选用本地权重时核对卡片的来源及已就位节点数。一次单卡实测从创建到就绪为 17 分 05 秒，其中加载权重为 14 分 12 秒。该路径不显示通用加载估时，启动等待上限仍然生效。

已有私有环境仍可使用[可导入模板包](../../build/inference-templates/kunlun-p800/README.zh-CN.md)。在“推理模板 → 导入模板”上传该包；不要上传 `docker save` 镜像归档。导入包只添加用户档位，直接锁定私有镜像摘要，不替换内置档位，也不会自动新增镜像系列。需要登记其他已验证镜像时，在“镜像 → 自定义 → 添加自定义镜像”选择 vLLM、XRE、实际框架版本及 amd64。系统目录和自定义目录分别展示。

1. 在两节点准备相同的已验证镜像。记录不可变摘要、引擎版本及镜像中的实际 Python/入口路径，不以同名 CUDA 兼容字段判断原生运行能力。
2. 登记本地权重时填写完整仓库标识，例如 `deepseek-ai/DeepSeek-R1-Distill-Qwen-7B`。目录短名不是仓库标识；已有相同文件可以登记规范身份，无需复制或下载。
3. 导入 spec 时，`weights.sources[].repo_id` 必须与模型 `source_id` 对应，`gpus.vendor` 为 `kunlunxin`，卡名谓词匹配该 spec 适用的板卡型号。缺少 spec 或身份不对应会导致 Web 无兼容档位。
4. spec 使用镜像中已验证的直接入口 `/opt/vllm025-venv/bin/vllm serve`，明确 dtype、上下文和显存参数。agent 按每个节点实际分配的卡设置 `XPU_VISIBLE_DEVICES` 和 `CUDA_VISIBLE_DEVICES`。例如，每节点两张卡时两个值都是 `0,1`，每节点一张卡时都是 `0`。
5. 单卡 spec 可明确固定 TP=1；跨机 spec 的 placement resolver 应核对每节点卡数，并把全局 TP 留给部署。两节点各两卡的请求使用 TP=4、PP=1、nnodes=2，而不是在 resolver 返回 TP=2。

## Qwen3.8-Flash-Next 的 OAM TP8 部署

在一台节点上分配八张 96 GiB P800 OAM，设置 TP=8、PP=1、引擎 DP=1 和一个副本。用部署节点的非回环接口建立本地通信。在实例启动配置中核对八个设备映射，以及两个可见性变量的值 `0,1,2,3,4,5,6,7`。如果第一个 worker 能初始化、后续 rank 报设备越界，先检查实际分配和 agent 版本。

在现场版模型卡选择「单机 8 卡 · 公开 r2 · BF16 分段图」和原版 BF16 权重。预览应显示公开 SWR 镜像 `xre5.0.21.46-vllm0.25.1-r2`、TP8、自动上下文、分段图尺寸 1 和 2，以及关闭前缀缓存。该档省略 MTP 参数。若旧 dense/MTP3 部署使用公开 r2，首条聊天可因缺少 SHORT_CONV 复制函数而失败。请新建公开 r2 档部署并验证流式回复。升级会保留旧档位和部署。确认无部署引用后，可在推理模板的规格详情中删除不用的旧档位。

需要试验 Dense/MTP3 时，使用与原版 BF16 权重共同验证过的定制 Qwen4Exp 镜像摘要。客户报告定制 vLLM 0.25.1 镜像在驱动 `5.0.21.46` 上支持 262144 token 上下文、`FULL_AND_PIECEWISE` 图捕获、MTP=3 和前缀缓存。该镜像还修正了 worker 建立 XPU context 的顺序和图内算子。下述命令为该定制镜像生成独立导入包。

官方推理模板目录继续使用格式 3。27B 多卡和 Qwen4 FP8 单卡试用档通过独立模板包导入。先将 GPUWorks 服务端升级到支持格式 4，再导入这些试用档或本节的 TP8 模板包。格式 4 的放置规则需要服务端提供运行时和并行拓扑。在 GPUWorks 源码根目录执行下面的命令。将环境变量 `FLASH_NEXT_IMAGE` 设置为客户已验证镜像的完整仓库名和 manifest 摘要，确认权重与模板固定的原版 revision 一致。在 **推理模板 → 导入模板** 上传生成的包，选择单机八卡或双机各四卡，总 TP=8，PP=1、引擎 DP=1。双机选择 host-RDMA 网络及实际接口，按下文准备每个节点的 XDR 和 BKCL 网口。该档位为 dense 注意力实验配置。超过模型的稀疏预算后，dense 回退会改变注意力计算，需单独验证长文质量。放置规则读取请求的节点数和并行度，要求全局 TP8 和对称分卡。该档位要求 Docker，通过设备映射访问宿主 verbs 设备，并使用宿主 IPC。主机须提供足够的共享内存。模板以 FP16 计算，显式选择 `FULL_AND_PIECEWISE` 图模式，保留 64 个序列、MTP=3、前缀缓存和多模态入口。验收时核对 worker 日志中生效的图模式及回放状态。全图回放减少整步解码的主机派发开销，分段图可在部分算子需要拆图时复用其余计算。推测解码会额外占用状态与工作区，比较吞吐时同时记录接受率和可用 KV 容量。

```bash
python3 build/inference-templates/kunlun-flash-next-tp8/build.py --image "$FLASH_NEXT_IMAGE" --output /tmp/flash-next-oam-tp8.tgz
```

更换镜像后，先验证全部 rank 完成初始化并返回正确文本，再分别验证长上下文、缓存复用、工具调用和图像/视频输入。若 worker 卡在 XCCL 建连，保留各 rank 的首个错误和设备日志。优先优雅停止本部署，只清理可确认归本实例所有的资源。

### OAM 客户试用与日志

现场试用版在新装或升级时安装 Qwen3-0.6B、公开 r2 Flash-Next 和 GLM-5.3-Flash 档位。Qwen3.8-27B 和 Qwen4-35B-A3B-FP8 各有独立模板包。使用支持格式 4 的服务端，在「推理模板 → 导入模板」上传对应包。已导入并修改的同名用户档位保留原配置。

| 模型 | 单机 | 双机 |
|---|---|---|
| Qwen3-0.6B | 单卡，或选择单机多卡 TP2/4/8 | 选择多机多卡档 |
| [Qwen3.8-27B（导入）](../../build/inference-templates/kunlun-oam-trial/README.md) | 32 序列 OAM 档支持 TP1/2/4/8 | 同一档支持双机 |
| [Qwen4-35B-A3B-FP8（导入）](../../build/inference-templates/kunlun-qwen4-oam/README.md) | r2 单卡 TP1/PP1，自动上下文 | r2 的 PLE 加载器不支持跨卡切分 |
| Qwen3.8-Flash-Next | 公开 r2 八卡 TP8 | 定制镜像通过独立试验包导入，每机四卡，总 TP8/PP1 |
| GLM-5.3-Flash | 定制 256K 镜像，八卡 TP8 | 试验档每机四卡，总 TP8/PP1 |

0.6B 和 27B 的双机档每节点可选 1/2/4 卡跑总 TP2/4/8，或每节点 1/2/4/8 卡跑 TP1/2/4/8 搭配 PP2。多机首次运行前，确认每台节点可取得相同镜像与权重，并选好带 XDR 的 host-RDMA 网络，逐 rank 核对 `BKCL_RDMA_NICS`。

Flash 档使用八张 96 GiB OAM。GLM 的两个拓扑都使用定制 256K 镜像，以及登记为 `GLM-5.3-Flash-BF16` 的原版权重。双机档仍需实机验证，尤其是镜像的初始化屏障能否按每台四个 worker 放行。

试用中断时先记下部署 ID、每个 rank 的实例 UUID 和失败时间。在设置中创建覆盖该部署、两台节点及失败时间的诊断包。在每个 Docker 节点运行随包的 `collect.py`，指定实际 socket、部署 ID、该节点实例 UUID 及一个新输出文件。它记录设备、网卡、引擎事件和该实例的通信参数。加 `--include-engine-log` 可附带原始引擎日志，交付前应审阅内容。容器已回收时仍可获得主机信息，结合控制端诊断包里的启动失败记录排查。

## 单机 PP 与 DP

PP 按层分割一份模型，各 stage 传递中间激活；DP 启动多份模型副本并分发请求，每个副本仍按 TP × PP 切分权重。vLLM 的总卡数为 TP × PP × DP，增加 DP 不会减少每个副本的权重显存。平台副本数控制独立部署单元，不代替引擎 DP。

在 Web 中先选两张空闲整卡。PP2 使用 TP=1、PP=2、DP=1；DP2 使用 TP=1、PP=1、DP=2（高级参数中的“数据并行数”）。核对评估结果确实分配两张卡、预览命令包含相应参数，再创建。它们均不要求 XDR；切换为多机仍执行 XDR 和计算网络检查，不因使用 DP 而绕过。

DP 镜像必须正确处理每个 rank 已分片的设备映射：当 `assigned_physical_gpu_ids` 已指定时，不能再次对本地卡号加 DP 偏移。否则第二个 rank 会在单卡映射中查找编号 1 而失败。使用包含该修复的精确镜像；仅放开平台能力门控不能修复镜像。单机入口不应继承构建机的网卡名称；agent 统一校验并注入 BKCL 接口，模板不再设置 BKCL 通信参数。

## 双机通信前提

- 两节点须具备与内核匹配且可工作的 XDR，这是多机的硬性前置：`/dev/xdrdrv` 必须是真实字符设备，缺失或类型不对时该 rank 在设备注入阶段直接失败，报 `accelerator runtime unavailable: Kunlun multi-node runtime requires XDR`，整个多机单元随之失败。节点本身仍会上线、被探测、被调度，单机也照常可用，所以这个前置不满足时只有多机会坏，排查前先在每个节点上确认 `modinfo xdr` 有输出且 `/dev/xdrdrv` 存在。agent 只验证和接入设备，不安装、编译或加载驱动，不改变 KASLR 或启动项。
- 已配置可达的计算网络，并确认网络清单中的 RDMA 端口、接口和 IP 对应。网络清单不改变主机网络，也不代表链路带宽已测定。
- 主机 RDMA 计算网络由通用网络层提供 `/dev/infiniband`、无限 memlock、`IPC_LOCK` 和 `GLOO_SOCKET_IFNAME`；昆仑 prober 注入所选 XPU、控制设备和 XDR，并派生 BKCL 所需的 XDR/verbs 开关及 `BKCL_SOCKET_IFNAME`，不枚举全部 HCA 或重复添加网络参数。控制端按各 rank 所选活动 RDMA 端口的顺序生成 `BKCL_RDMA_NICS`。创建前核对每端的预览。现场有逐卡或多轨道映射时，可在部署环境覆盖该列表，并核对每个 rank 的实际网口和所选卡。XDR 必须为真实字符设备；多机启动缺少这些已解析资源或 netdev、或设置有限 memlock 时明确拒绝。
- `IPC_LOCK` 与 memlock 放宽仅用于通信内存注册。模板和宿主挂载遵循通用管理员信任模型，不应额外声明其他 GPU 或设备目录。

镜像须提供对应 RDMA 用户态库及已验证的通信参数。平台不设置绕过驱动检查的全局默认项，不修改内核启动参数。使用前须核对供应商支持的内核、驱动和镜像组合。

## 验证与边界

内置单卡配置不代表多卡或跨节点的模型与通信组合已验证。PP 和引擎 DP 是已开放能力，使用前仍须验证所选拓扑；PD、sleep/wake 和 runveil 当前不在该镜像的可用范围内。

真实硬件验收应先验证每机单卡，再验证集体通信和双机部署。Web 创建时选择正确档位、两个节点和 TP=4/PP=1；核对每 rank 命令、模型/镜像获取来源，再验证 health、普通 HTTP、SSE DONE 和网页文本。仅握手成功或收到 HTTP 200 不等于返回有效文本。

相关支持边界见 [厂商支持矩阵](../reference/support-matrix.md)。

硬件目录显示 `Kunlunxin P800 PCIe` 和 `Kunlunxin P800 OAM`，厂商存为 `kunlunxin`。各单卡模板匹配其卡型带品牌前缀的目录名称和节点上报的名称。硬件身份随运行时与模型组合的验证进入能力选择。Partition 可用性由动态分区能力检查给出，不设静态 Partition 功能轴。引擎 PD 模式仍由引擎 Profile 定义；厂商限制只定义在 accelerator 能力表，`ProfileForTarget` 根据它派生该目标可用的 PD 模式。

模型目录保留 Qwen3.8-27B 的多模态元数据；试验场根据正在服务的实例启动参数识别 `--language-model-only`，该部署只显示文本输入，同一权重的其他视觉部署不受影响。
