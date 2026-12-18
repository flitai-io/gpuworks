# ADR 0145: 单机 Mooncake NVLink 使用部署独占的 GPU 卡组

日期：2026-12-09 · 状态：已接受

## 背景

NVIDIA SGLang 的 Mooncake CUDA IPC 需要每个 P/D 容器能打开同一部署对端的 GPU 缓冲区。只授予角色自己的计算卡时，H20 上的 CUDA IPC 打开失败。给同一部署的两个容器授予共同卡组后，按角色限制计算卡，才能完成交接。

## 决策

1. 调度器选择同一 NVLink clique 内互不重叠的整卡作为 P/D 计算卡。一个部署的 P/D 容器都可访问本部署独占的卡组，`CUDA_VISIBLE_DEVICES` 只确定各自用于计算的卡。工作负载之间的设备隔离由运行时授予控制。`instance` 的启动快照保存卡的硬件身份。
2. 实例写入事务检查同一节点上所有租户的 GPU 声明。卡组由第一条实例从写入开始预留。该模式与 Slurm、外部卡分配、共享显存和休眠互斥。普通实例按既有的状态和休眠声明计账，旧的普通失败记录不会成为新卡组的永久占用。
3. NVLink 实例进入终态也保留卡组，直到 Agent 确认停止和清理。节点失联期间继续持有，重连时重发清理。最后一个持有者的清理确认才释放整组。实例的 `gpu_cleanup_confirmed` 保存确认，`nvlink_grant_active` 是启动快照里有卡组且尚未确认清理的部分索引列。
4. 服务端只向上报 `launch.nvlink_group` 的 Agent 发布含 `nvlink_cards` 的启动配置。旧 Agent 可以继续运行其他模式。能力位和启动字段遵循 [ADR 0122](0122-compat-code-support-window.md) 的 N−2 兼容窗口。
5. NVLink 模式需要宿主 IPC 和 PID namespace。按 [ADR 0129](0129-container-host-access-refused-by-default.md) 的安全开关处理，评估对两项分别给出提示。
6. 节点失联时继续保留卡组。管理员明确删除节点时，只在同一事务内释放通过删除检查的节点上的卡组。单独删除部署仍须等待清理确认。重新使用退役机器的卡前须隔离旧容器。

2026-12-15，维护者在 [PR #320](https://github.com/flitai-io/gpuworks/pull/320#issuecomment-7727342683) 中同意第一版暂用全局 `container_host_access` 开关。新建和克隆需要管理员放行宿主 PID 和 IPC，原样编辑保留警告。默认配置下无法直接部署内置 NVLink 档位。打开开关会同时允许其他工作负载申请特权和宿主目录挂载，影响范围超过本部署。2026-12-18 在两张 H20 上用 Docker 部署一个预填充实例和一个解码实例，两端均使用 NVLink。重启前后各验证四个提示词，流式和非流式回答一致。停止后 Agent 已释放两张卡。[ADR 0146](0146-deployment-scoped-nvlink-namespaces.md) 提议将共享范围缩小到单个部署。
