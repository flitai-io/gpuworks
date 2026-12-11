# ADR 0143: 跨节点的任务执行：每个节点一个 rank，卡一起占，一个 rank 失败整个执行失败

日期：2026-12-01 · 状态：已接受；补充 [ADR 0142](0142-job-runs-hold-cards-through-their-own-rows.md)

## 背景

集合通信测试这类任务要在几个节点上同时运行一次：每个节点一个进程，彼此在 rank 0 汇合（NCCL 的 `NCCL_COMM_ID` 引导）。[ADR 0142](0142-job-runs-hold-cards-through-their-own-rows.md) 的任务执行只有一个节点；它在「后果」里预告了多机任务沿用同一个模型。多节点推理部署已经有一套挑网络、给地址的规则（`network.Service.ComputeGroup`、`planning.CheckGroupNetwork`、`planning.GroupPeers`、`deploy.computeNetworkEnv`），任务应当用同一套，而不是再写一份。

## 决策

1. **格式。** 任务用 `x-gpuworks.job.nodes: {min, max}` 声明可跨的节点数（`max` 不超过 64；不写即单节点），`max` 大于 1 必须 `network: host`。这样的任务可以引用 rank 变量 `NNODES`、`NODE_RANK`、`NODE_ADDR`、`MASTER_ADDR`、`MASTER_PORT`——名字与推理多机启动的一致，规则同平台变量：每处带默认值、全文件一致，`NNODES` 默认 `1`、`NODE_RANK` 默认 `0`，所以不经平台的 `docker compose run` 就是单节点运行（见[应用格式](../reference/app-format.md#多节点任务)）。只有平台能跨节点运行。

2. **rank 是任务执行的行。** 一次执行的每个节点是 `app_job_run_ranks(run_id, node_rank, node_id, state, exit_code, code, message, started_at, finished_at, updated_at)` 的一行，rank 0 是 master；`app_job_run_cards` 的主键加上 `node_rank`（两个 rank 在各自节点上可以有同一个卡号）。执行行上的 `node_id`、`gpu_count` 保留为 rank 0 的事实（`gpu_count` 也是每个 rank 的卡数），线上的旧字段对单节点执行意义不变，另加 `ranks`。迁移 321 把已有执行各变成 rank 0、卡变成 rank 0 的（重建卡表以改主键）。同一个节点上一次执行只有一个 rank，所以节点上报的状态按「执行 + 节点」找到它的 rank，线协议的状态不变。

3. **卡在一个事务里一起占。** 创建执行的同一个写事务里按节点读每个 rank 的卡、实例与已占的卡，任何一张不空闲就整个回滚（`*approw.CardClaimError` 带 rank）；部分唯一索引与 ADR 0142 相同。每个 rank 卡数必须相同。rank 0 节点上的 master 端口从应用端口范围分配，在实例端口的同一把锁下挑选，存在执行行的 `master_port`，部分唯一索引 `(node_id, master_port) WHERE master_port > 0 AND finished_at IS NULL` 保证一个端口同时只属于一个未结束的执行；执行结束即释放。

4. **网络沿用多节点推理的规则。** apps 包不选网络，只声明窄接口 `RankPlanner`；装配根用 `network.Service.ComputeGroup` 与 `planning.PlanJobRanks` 实现它：同一个计算网络，否则管理网兜底，否则 409 `APP_JOB_COMPUTE_GROUP`；持卡的 rank 再过 `CheckGroupNetwork`（加速卡网络、udocker 与 RDMA 等）。每个 rank 的 `NODE_ADDR` 是 `GroupPeers` 给它的地址，`MASTER_ADDR` 是 rank 0 的；网络选择变量（`NCCL_SOCKET_IFNAME`、`NCCL_IB_*` 等）与主机 RDMA 的容器选项来自 `deploy.RankNetworkEnv`、`deploy.RankNetworkDockerArgs`，即 `computeNetworkEnv` 与 `rdmaDockerArgs` 本身。表单的「网络分组」由 `planning.JobNetworkGroups` 从同一份解析结果算出。没有把 `nettest` 用作启动器，也不写 peers 文件：任务只需要 rank 变量。

5. **厂商。** 持卡的多节点执行只在厂商定义声明了 `multiNodeJobs` 的节点上运行（`accelerator.MultiNodeJobs`，目前只有 NVIDIA），否则 409 `APP_JOB_MULTI_NODE_VENDOR`；只用 CPU 的执行不受限。AMD、海光的 RCCL 读同名的 `NCCL_*` 变量，很可能不改代码就能用，但没有验证，所以没有声明。

6. **一起启动。** NCCL 的引导里 rank 0 起一个监听，其余 rank 连它：连接被拒时线性退避重试（`NCCL_SOCKET_RETRY_CNT` 默认 34、`NCCL_SOCKET_RETRY_SLEEP_MSEC` 默认 100，第 k 次等 k×100 ms），约 60 秒后放弃；rank 0 等其他 rank 则没有时限。各节点拉镜像的快慢可能相差远超 60 秒，所以不能各拉各的、拉完就起。agent（能力 `apps.jobs.ranks`）在 `WaitForRanks` 为真时只拉镜像、上报 `ready` 并等待；所有 rank 都 `ready` 后，server 给每个节点发不再等待的 body，各 rank 在几秒内创建容器。创建后 30 分钟内（含拉镜像）仍没有全部 rank 运行过，最早一个没运行的 rank 以 `APP_JOB_START_TIMEOUT` 失败。

7. **任何一个 rank 失败，整个执行失败。** 执行跟随它的 rank 在同一个写事务里结算：第一个失败的 rank（结束最早的）成为执行的失败（码、说明、退出码与 `failed_rank`），其余还在运行的 rank 被取消（执行进入 `canceling`，每个 rank 的 body 带 `Cancel`：SIGTERM、宽限期、SIGKILL）；所有 rank 都结束时执行结束——有失败为 `failed`，有取消为 `canceled`，全部退出 0 为 `succeeded`——并一起释放所有 rank 的卡和端口。节点丢失与 ADR 0142 第 6 条相同，只是丢的是那个 rank。取消即取消所有 rank；节点从未接手、现在也接不了的 rank 立即结束，执行不必等它。

8. **旧 agent。** 只有 `apps.jobs` 的 agent 照常运行单节点执行；跨节点执行的 rank 只放到有 `apps.jobs.ranks` 的节点上，否则 409 `APP_JOB_NODE_INELIGIBLE`（`reason` `agent`）。

## 放弃的做法

- **各 rank 拉完镜像就起，靠应用自己重试汇合。** nccl-tests 不重试；NCCL 自己约 60 秒就放弃，而一个节点拉几 GB 的镜像远不止 60 秒。
- **先在每个节点建好容器但不启动，再统一启动。** 运行时驱动没有「只建不启」，要为所有驱动加一步；等镜像就绪已经把启动的间隔压到秒级。
- **把 rank 的地址存进库。** 地址由网络配置推导，不是新的事实；渲染时按 rank 的节点现算（一次下发只算一次）。启动前网络被改到 rank 之间不再连通时，没启动的 rank 以规划的失败码失败；已经启动的 rank 照常被认回。

## 后果

- 单节点执行的线协议、状态与行为不变，只多了 `ranks`（一项）。
- 结果表通常只在 rank 0 打印，日志路由用 `?rank=N`，默认 rank 0。
- 同一个执行的两个 rank 可以落在共用一个容器运行时的两个逻辑节点上（一台主机上的两个 agent）：跨节点执行的 rank 容器名带 rank（`gwjob-<执行 ID>-r<rank>`，单节点执行仍是 `gwjob-<执行 ID>`），建过的标记里记下容器名，容器标签 `gpuworks.state-dir` 记下建它的 agent 的状态目录；agent 只认回、读日志、删除自己标记里的容器，孤儿清理跳过标着别的 agent 的容器。升级前以 `gwjob-<执行 ID>` 建的 rank 容器按空标记认回。
