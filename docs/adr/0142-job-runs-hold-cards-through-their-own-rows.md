# ADR 0142: 任务执行用自己的行占卡，账本把它们与实例一起计入

日期：2026-12-01 · 状态：已接受；补充 [ADR 0140](0140-apps-as-installed-compose-files.md) 第 3 条

## 背景

应用的任务（见[应用格式](../reference/app-format.md#任务在平台上怎样运行)）要在平台分配的 GPU 上运行一次，结果是退出码。一次任务执行要独占它的卡：只用空闲卡（没有任何实例占着，醒着或休眠的都算；没有平台之外的进程；能接受工作），执行期间推理放置不能用这些卡，结束时立即释放；不抢占任何部署。

平台此前的卡占用完全由 `instances` 表推导：账本（`planning/ledger.go` 的 `gpuAllocations`、`allocateInstances`）、放置排序（`planning/cards.go` 的 `HeldGPUs` 与 `store/node_occupancy.go` 的 `AwakeGPUHolders`）、全局卡视图（`planning/fleet_cards.go`）都只读实例；agent 把 `Engine.HeldCards` 里的卡当作平台自己的，据此判断「平台之外的进程」与是否在卡上做运行时自检。问题是任务执行的卡从哪里来。

## 决策

1. **任务执行用自己的行占卡。** 每次任务执行是 `app_job_runs` 的一行（参数在 `app_job_run_params`），它的每张卡是 `app_job_run_cards(run_id, gpu_index, node_id, ident, held)` 的一行。`held` 为真表示卡被占着；部分唯一索引 `(node_id, gpu_index) WHERE held` 保证一张卡同一时刻只有一个任务执行占着，两个并发请求争同一张卡只有一个能提交。任务执行结束（成功、失败、取消、节点丢失）时在记录结束的同一个事务里把 `held` 置假，卡立即可用；行保留，作为它在哪里运行过的记录。
2. **两个来源互不重叠，各在自己的写事务里检查对方。** 创建任务执行在占卡的事务里读该节点的卡、实例与已占的卡（三次按节点的读）：卡不属于本节点、不能接受工作、有平台之外的进程、被任何实例占着（`proto.InstanceClaimsCards`，与账本的 `holdsClaim` 是同一条规则）或已被占，就拒绝并说明哪张卡、为什么。创建实例（`store.createInstance`，以及 `SchedulingTx.CreateInstance`）在同一个事务里拒绝被任务执行占着的卡（`ErrCardHeldByJobRun`）。写连接一次只跑一个事务，所以两边不会都在同一张卡上提交。
3. **账本把任务执行占着的卡算作整卡。** `gpuAllocations`、`FleetAllocations`、`NodeCards`、`FleetCards` 在实例之外读该节点（或全体一次）占着的卡，按整卡计入（`WholeGPUAllocated`，`AllocatedBytes` 为卡的全部显存，`GPUAllocation.JobRun`/`FleetCard.JobRun` 记是哪个任务执行）。调度快照、唤醒的准入、配额、全局卡视图因此都看到它被占着；`HeldGPUs` 也把它们算进去。新增的读都按节点（或对一张只有在用的卡才有行的小表读一次），不对实例表或任务执行表做全表读。
4. **agent 上由应用管理器运行，卡算作 agent 自己的。** 任务执行随应用的期望状态下发（`proto.AppJobRun`，能力 `apps.jobs`），由 `internal/agent/apps` 的管理器运行：每个任务执行在一个节点上一个容器（`gwjob-<任务执行 ID>`，跨节点执行的 rank 为 `gwjob-<任务执行 ID>-r<rank>`），只建一次；设备经引擎的厂商无关注入（`Engine.GrantDevices`，与实例、卡自检用的同一条路径）。管理器报告它的任务执行占着的卡（`Manager.JobCards`），组合根把这个读取函数交给卡占用（`cardOccupancy.setJobCards`），`cardsInUse` 把它与引擎的卡合在一起：任务的进程不会被报成平台之外的，运行时自检也不会在任务用着的卡上跑。`NodeRuntime` 与 `Engine` 没有新增字段；完整期望状态里任务执行先于引擎的实例应用。
5. **不会悄悄重跑。** 节点上的容器按任务执行 ID 命名，已存在就接管、已退出就上报退出码；建容器之前在状态目录里写一个标记，server 也在看到它运行后下发 `started`。找不到容器而标记或 `started` 说它建过时，任务执行以 `APP_JOB_CONTAINER_LOST` 失败，绝不再建一个。已结束的任务执行在期望状态里只带 ID（`done`），节点不再为它启动任何东西。
6. **节点丢失的规则与副本相同。** 任务执行所在的节点离线超过 10 分钟（`planning.DefaultNodeReplaceAfter` 的等待，从 server 开始观察时算起）或被删除，任务执行以 `APP_JOB_NODE_LOST` 失败并释放卡。

## 放弃的做法：把任务执行的每个 rank 写成 `instances` 的一行

这样调度、卡的库存、让卡与驱逐都不用改，但：

- 读实例表的地方都默认实例属于一个部署，要逐一检查并加测试证明不被污染：`allocateInstances` 与 `wakeStates`（`planning/ledger.go:206`、`:376`）按 `DeploymentID` 读部署取 `gpu_mem_util` 与名字，`newFleetCharge`（`planning/fleet_cards.go`）按部署取模型，`deployment/list_snapshot.go` 与 `store/fleet_ledger.go` 的 `LiveInstances` 进入部署列表与全局视图，控制器的协调（`controller/schedule.go`、`controller/pinned_cards.go`、`controller/unit_nodes.go`）与节点删除（`api/node_delete.go:66`）按实例数判断，仪表盘与指标按实例计数。
- 实例没有「成功结束」的状态（`proto.Inst*` 只有 `stopped`、`failed`），要加一个并同时改所有写死的「是否结束」判断（`planning/cards.go` 的 `holdsClaim`、`store/node_occupancy.go` 的 `AwakeGPUHolders` 与 `SleepingGPUHolders` 的 SQL、`deploy.go` 的若干状态集合）。
- agent 的引擎把任何容器退出都当作失败并重建，启动后跑就绪探针（`engine/readiness_recovery.go`、`engine/health_probe.go`）；任务要绕开这些，等于在引擎里为另一种工作负载开分支，而 `Engine` 的字段与 map 受棘轮限制。

相比之下，本决策只给账本加一个按节点读的来源、给实例创建加一个按节点的检查，agent 上的状态都在应用管理器自己的类型里。

## 检查过的读取方

| 读取方 | 处理 |
|---|---|
| `planning/ledger.go` `gpuAllocations`/`GPUAllocations`（`nodeSnapshot`、`wakeStates`、`YieldTargets` 在 `planning/lifecycle.go:131`、`planning/quota_room.go:62`） | 计入任务执行的卡（`chargeJobRuns`） |
| `planning/fleet_cards.go` `FleetCards`、`FleetAllocations`、`NodeCards`（`api/scheduling_overview_build.go:29`） | 一次读全体占着的卡后计入；卡的状态是 `job_run`（排在 `held_outside` 之前，任务自己的进程不算平台外占用），`JobRun` 标明任务执行 |
| `planning/cards.go` `HeldGPUs`（`controller/unit_pool.go:53`、`deployment/evaluate_placement.go:125`、`api/deployments_candidates.go:89`、`planning/node_failover.go:93`） | 加入任务执行占着的卡 |
| `planning/ledger.go` `suggestEviction` | 只建议让实例休眠；任务的卡仍被占，不会建议出无效的驱逐 |
| `planning/cards.go` `InstanceCards`、`SplitByCards`（`api/deployments_yield_policy.go:62`、`app/automation_adapter.go:283`） | 只关心实例之间的共卡；任务执行从不与实例共卡，不变 |
| `store/node_occupancy.go` `AwakeGPUHolders`、`SleepingGPUHolders` | 只读实例，经 `HeldGPUs` 补上任务执行 |
| `store/deploy.go` `createInstance`、`store/scheduling.go` `SchedulingTx.CreateInstance` | 在事务里拒绝被占着的卡 |
| agent `app/card_occupancy.go` `cardsInUse`（占用报告、`card_smoke.go` 自检、`card_pcie.go`、`control.go` 诊断） | 合入 `Manager.JobCards` |
| agent `engine/card_binding.go` `HeldCards` | 不变：只有实例 |

## 后果

- 部署、实例的列表、计数、仪表盘、指标与控制器协调都不会看到任务执行的行；它们只出现在账本对卡的计数里。
- 任务执行在节点离线期间不迁移；节点回来后照常上报。节点丢失与 server 重启的等待规则与副本相同。
- 第一版只记录退出码和日志，结果由应用自己的页面展示；要访问已部署模型的任务（`x-gpuworks.gateway`）还不能运行。
- 多机任务（几个节点上的 rank，`NNODES`/`NODE_RANK`/`MASTER_ADDR`/`MASTER_PORT`）沿用同一个模型：一个任务执行的卡跨几个节点，各节点的卡行属于同一个任务执行，在一个事务里一起占；每个节点各收到自己的那一份 `AppJobRun`（带 rank 与 master 地址），各自上报，任务执行在所有 rank 结束后结束。
