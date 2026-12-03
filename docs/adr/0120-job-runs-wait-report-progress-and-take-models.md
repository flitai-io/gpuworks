# ADR 0120: 任务执行可以等卡、报告进度、以模型为输入并把输出登记为模型

日期：2026-12-02 · 状态：已接受；补充 [ADR 0113](0113-job-runs-hold-cards-through-their-own-rows.md)、[ADR 0114](0114-job-runs-over-several-nodes.md)、[ADR 0117](0117-app-permissions-and-the-platform-api.md)、[ADR 0118](0118-structured-job-results.md)

## 背景

训练应用和验收套件在实际使用中需要几样平台已有构件之外的东西：卡被占着时排一会儿队而不是让每个应用自己轮询重试；运行几个小时的任务告诉控制台做到了哪里；拿一个平台上已有的模型做输入、把训练的输出交回平台部署；任务自己调用模型网关、别的应用和平台 API；取消时留够时间存检查点；以及几处小问题（特权任务看到全部卡却从 0 编号、单节点任务要 RDMA 只能整个特权、代表用户的身份头 10 分钟过期、列表拿不到完整结果、退出的容器钉住旧镜像）。格式见[应用格式](../reference/app-format.md)，用法见[运行任务](../how-to/run-apps.md#运行任务)。

## 决策

1. **等卡是一个最小的队列。** 发起请求带 `wait: {timeout_seconds}`（1–86400）时，卡拿不到（被占、空闲卡不够、各 rank 卡数不同）的执行以 `waiting` 存进 `app_job_runs`：什么都不占（卡的行不 `held`、没有端口与模型），不发给节点；`wait_deadline` 是带类型的列，等待的规则存在 rank 的 `rule`、`rule_count`、`rule_equalize` 列，指名的卡是不 `held` 的卡行。`waiting_since` 就是创建时间，不另存；`wait_reason` 读时由同一个占卡函数只读地算出（不存）。
   - **规则：每张卡先到先得。** 一张卡如果有更早（按创建时间与 ID）的等待中的执行要它，它对之后的每次占卡都算忙（`approw.CardBusyQueued`，`reason` `queued`），带不带 `wait` 都一样；指名卡的 rank 要那几张卡，按规则选卡的 rank 要它节点上的每一张卡（规则在等待时不知道会选哪几张，按全节点算是保守的）。`all_idle` 有任务的 `gpus.min` 张空闲就占，不等全部空闲。多节点执行所有 rank 一起占。这条规则在占卡的事务里检查（读节点上等待中的 rank，部分索引 `idx_app_job_run_ranks_waiting`），并发的发起与占卡轮次不会越过它。
   - **轮次。** 调度领导者在可能有卡被释放时（任务执行的状态、取消、删除事件，推理实例的任何变化）合并成至多每秒一轮，另每 15 秒一轮：按创建顺序读等待中的执行（部分索引 `idx_app_job_runs_waiting`，至多 1000 行，无排序），到期的以 `APP_JOB_WAIT_TIMEOUT` 失败，其余至多尝试 64 次占卡，每次一个与发起相同的写事务。等待中的执行按它创建时的应用版本占卡与启动（[ADR 0119](0119-app-versions-indexes-and-the-apps-repository.md)，保留规则把它的版本留着）；那个版本已不再保留、模型不在了、节点不再能服务的等待中的执行以相应的码失败。
   - **它不是什么。** 没有优先级、没有抢占、没有预留：推理放置不变，也从不为任务等待，部署可以拿走等待中的执行想要的空闲卡。上限是每个实例 32 个、全平台 1000 个等待中的执行。
2. **进度只保留最新一份。** agent 给每次执行设 `GPUWORKS_PROGRESS_FILE`（与结果文件同一个目录），容器运行时在文件修改时间变化时读它，至多每 5 秒一次，内容变了才随 `running` 状态上报原文（至多 4 KiB）；server 用 `appspec.ParseProgress` 校验（JSON Schema 在 `docs/reference/app-progress.schema.json`），把每个 rank 最新的一份存进 rank 的带类型列（`progress_step`、`progress_total`、`progress_eta_seconds`、`progress_message_en`、`progress_message_zh`、`progress_at`）与 `app_job_run_progress_metrics`（至多 8 行），不留历史。只带进度的上报走现有的状态批处理：hub 按执行合并（每个执行只留最新一份）、每批一个写事务，且**不发总线事件**（领导者不会为它读执行）。上界：3000 个运行中的执行每 5 秒各一份，约 600 份每秒，按批合并进事务，每份是一行更新加至多 9 行指标的删写。
3. **取消宽限期由任务声明。** `x-gpuworks.job.cancel_grace_seconds`（1–3600，默认 30）在创建时存进执行的 `cancel_grace_seconds`（应用之后可能被重新导入），下发到节点（线协议早有这个字段），执行显示它。
4. **模型作为输入。** `type: model` 的参数取平台模型 ID；发起时按部署读模型的同一条规则（`store.ModelSourceOn`，只认已就绪的位置：节点本地存储、节点挂着的共享存储、nfs_cache 的节点缓存）为每个 rank 的节点解析出宿主机目录，读不到就拒绝（`APP_JOB_MODEL_NOT_PRESENT`）。任务执行从不触发下载或复制。目录只读挂在 `/gpuworks/models/<参数名>`，平台设 `<参数名>`、`<参数名>_PATH`、`<参数名>_NAME`；每个 rank 用了哪个模型（ID、当时的名字、路径、文件修订）存进 `app_job_run_models`，模型删掉后记录仍在。等待中的执行在占到卡时才解析模型。
5. **模型作为输出，记录来源。** 平台 API 新增成员 `models`（权限 `platform.models`，需要授权）：`POST models` 把调用方数据目录里的目录登记为模型，走控制台「登记节点已有路径」的同一条代码（节点读出恰好一个完整模型、`within` 让节点解析符号链接后检查目录仍在数据目录之内，数据目录以点开头也不受存储扫描的影响），行是 `local` 来源的普通模型，落在应用数据所在的存储上（共享存储为存储的单行、存储相对路径）；`models.app_instance_id`、`models.app_job_run_id` 两个带类型的列记下来源。应用只能列出与删除自己登记的、没有部署在用的模型，删除不动文件。返回控制台里模型与部署表单（`/deploy?model=<id>`，部署页已有的参数）的地址。
6. **任务有自己的节点本地端点。** 声明 `gateway`、`calls` 或 `platform` 的任务（权限与授权规则同常驻服务，任务的声明计入应用的权限）每次执行在每个 rank 的节点上得到一个端口（应用端口范围，在实例端口的同一把锁下分配，存在 rank 的 `endpoint_port`，部分唯一索引在 rank 没结束时占住它）。agent 以执行 ID 作 `gateway` 流的 Ref；server 按执行认出调用方（`RunParty`：执行没结束、在那个节点有没结束的 rank、能力取任务自己的声明与授权），token 与网关 key 从主密钥按执行 ID 派生、不存储，执行结束即失效；模型调用换成实例自己的网关 key（用量记在实例名下，同 ADR 0111），平台 API 以实例的身份行事。
7. **其他。**
   - 特权任务看得到宿主机的全部卡：它的卡可见性变量按「容器看得到宿主机设备」的视图（`runtime.ViewHost`）经同一条厂商无关的注入路径算出宿主机的写法，运行时驱动里没有厂商分支。
   - `x-gpuworks.job.rdma: true`（权限 `rdma`，需要授权）让单节点任务得到与主机 RDMA 网络上的 rank 相同的选项（`deploy.RDMADockerArgs`），不必特权。
   - 一个执行分组的第一个执行由同一个实例经平台 API 带合格的代表身份发起时，7 天内这个分组后来不带身份的执行记为那个用户；第一个执行就是记录，不另存分组行。
   - 列表可以 `include=result` 带完整结果（一页至多 50 个）；执行分组的概况带 `marker`，平台 API 可以长轮询它（`wait_seconds` 至多 60），处理器订阅总线、按执行的变化醒来，不轮询数据库。
   - `GPUWORKS_CONSOLE_URL` 是运行它的节点安装时记下的服务器地址（`nodes.server_url`），未知时为空。
   - 容器退出后 agent 把日志的最后 10 MiB 存进状态目录、记下结局、再删容器；日志路由对已删的容器读存下的日志，回答码不变；重启后找不到容器时上报记下的结局而不是 `APP_JOB_CONTAINER_LOST`；文件随执行删除，孤儿清理带上它们。

## 取舍

- **按卡先到先得，而不是全局先到先得。** 全局排队会让一个等某台机器的大任务挡住别处所有任务；按卡算只挡想要同样卡的。代价是规则选卡的等待按整个节点算，可能比必要的多挡一些。
- **规则读时算出等待原因，而不是存起来。** 原因每一轮都可能变，存起来就是每轮的写；读时用同一个占卡函数只读地算，代价是读等待中的执行多几次按节点的读。
- **进度只留最新，不留曲线。** 曲线属于应用；平台存历史就成了任意存储。
- **任务端点按执行派生 token，而不是复用实例的。** 执行结束 token 即失效，日志里抄到的 token 用不了多久；代价是每个请求要读一次执行。
- **模型来源用两个列，而不是一张关系表。** 一个模型至多由一个实例登记。

## 不做的

- 优先级、抢占、为推理预留卡、跨实例的队列视图。
- 进度的历史与曲线；任务执行中下载模型；跨实例删除或管理模型。

## 后果

- 迁移 268（`app_job_run_waits`）给执行、rank 加列，新建 `app_job_run_progress_metrics`、`app_job_run_models` 与三个部分索引；迁移 269（`model_app_provenance`）给模型加来源列与索引。迁移 261 改为创建它当时的 rank 表形状（新列由 268 加），新库与升级的库一致。
- agent 新能力 `apps.jobs.endpoint`、`apps.jobs.models`；不支持的节点不能运行要端点或模型的任务（`APP_JOB_NODE_INELIGIBLE`，`reason` `agent`）。
- `APP_JOB_GATEWAY_UNSUPPORTED` 不再存在。
