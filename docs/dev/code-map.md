# 代码地图

`CLAUDE.md`「架构总览」只保留高价值的协议约束和一份「看代码看不出来的约束」清单；每个包做什么的
逐包说明放在这里。想知道某个目录/包的职责，先看这一页；想知道为什么某处这样设计、什么是唯一产地、
哪里禁止什么，回 `CLAUDE.md`。

阅读下文时，几个反复出现的说法可以这样理解：

- **装配根**负责创建各模块、传入依赖，并安排启动和关停。
- **对账（reconcile）**：比较期望状态（desired state）与实际状态，并推动实际状态向期望状态收敛。
- **unit** 是可独立调度、启动、失败、重试与扩缩的一份服务副本；单机副本只有一个 rank，多机副本包含 leader 和 follower。PD 分离中的 P（prefill，预填充）与 D（decode，解码）各自按副本管理。
- **叶子包**位于依赖关系的底层，供上层复用基础能力；各包允许依赖哪些模块，以对应条目的说明为准。
- **唯一产地**指一类规则、类型或计算只在指定位置定义或实现，其他模块共用它。

节点、部署、PD 分离等领域术语的完整定义见 [`CONTEXT.md`](../../CONTEXT.md)。

## server 侧（`internal/server/`）

- `app`：装配根（config/store/bus/hub/HTTP 接线、启动与优雅关停、accesslog、admin bootstrap）。扩展模块的契约（`Extensions`、`Module` 及可选的 `Migrator`/`Initializer`/`Service`、`Host`）在 `extensions.go` / `extension_host.go`，`New` 只调一次 `startExtensions`（`extension_start.go`），`Run` 的后台循环与模块服务都登记在 `businessWorkerPlan`（`business_workers.go`）一张表里，每项声明归属：只在 leader 上的随领导任期启停，每个成员上的随业务代际运行（[ADR 0109](../adr/0109-member-serving-state.md) 决策 2 末段）；见 [扩展点](extensions.md)。
- `cli`：server 命令行（子命令分发、`serve` / `migrate` / `reset-password` / install 与 upgrade / expose / support-bundle 的参数解析与执行）；`cmd/gpuworks` 只调用 `cli.Main`，单独构建的服务端经 `cli.Options` 带入版本名、扩展模块、发布通道与安装钩子并追加子命令，不得与内置子命令重名。
- `api`（+`api/dto`）：REST 层，按域拆分为数十个文件，DTO 与 entity 严格分离；部署创建/评估委托 `deployment`，handler 只做解码与映射；`auth` JWT 登录鉴权，以及动作的封闭词汇（`action*.go`，ADR 0101：每个动作的名字、范围与级别）；核心路由到动作的表在 `api/route_actions_table.go`，不带动作的路由清单在 `api/route_actions.go`。
- `hub`：agent 会话管理、desired state 推送（含来源规则、代理、同步组成员与凭据，凭据只随 state.sync 下发）、server_dial。
- 拉取设置（ADR 0048、[ADR 0050](../adr/0050-model-pull-sources-and-proxies.md)）：规则（镜像规则与模型站点规则同表，种类由 `match` 是否带 `http(s)://` 决定）、代理、同步组、凭据带类型的表在 `store`（迁移见 `migration_pull_settings.go`），API 在 `api/pull*.go`。

  `planning.PullCandidatesFor` 是启动、期望状态重放、镜像页拉取、多机预拉取共用的唯一镜像候选入口；`planning.PullSettingsFor` 取一台节点适用的规则与代理，模型文件任务的候选（`PlanModelFileTasks`，hub 重放与 controller 推送共用）和 server 自己读元数据的候选（`ServerFetchCandidates`）也由 `planning` 一处算出；`controller/image_acquisition.go` 决定节点缺镜像时是否从同组节点复制，并在内存里记节点对的 3 小时冷却。
- `store`：GORM entity + 版本化迁移（`schema_migrations`），SQLite（glebarez 驱动，全仓统一，勿混用 modernc）。单独构建的服务器所加模块的表走 `OpenWith` 的命名空间迁移：每个模块一个命名空间，步骤与标记同一事务记入 `namespace_migrations`（只在传入迁移集时建表），所建对象必须带该集的表名前缀，核心表不用保留前缀 `ee_`；本构建不认识的命名空间只告警，模块经 `ExtensionTables` 读写自己的表。
- `controller`：每资源一个 reconcile 文件，手写 workqueue（`workq.go`，不引 client-go）。部署不分形态走同一套 unit 对账（`units.go` / `unit_launch.go`，ADR 0029），PD 专属的启动与漂移检查在 `pd*.go`。总线事件只把变化记进 `event_routes.go`，每 250 ms 按依赖入队：节点事件入队在该节点上有实例的部署，模型文件事件入队用到该模型的部署，节点存储状态变化只入队未稳定的部署，读失败或对象已不存在时退回入队全部部署；节点状态另走 2 秒一次、带池退避的合并（`node_status.go`）。
- 多机与 PD 的自动放置（[ADR 0057](../adr/0057-units-placed-by-writing-the-pick-back.md)）：`planning/unit_choice.go` 挑节点（`ChooseReplicaNodes`、`ChoosePDUnits`，建立在 `SuggestUnitGroups` 的分组上），`planning/unit_trial.go` 是 API 与 controller 共用的单元试算；`api/deployments_auto_units.go`（创建与评估时补节点）与 `deployments_auto_scale.go`（按副本数扩缩、PD 增加单元、`PUT /placement-mode`）；`controller/unit_auto.go` 在单元要启动时只换放不下的 rank（复用换节点的候选与写回），`controller/pinned_cards.go` 给手动钉卡被占的 PD 单元与单机副本写 `pinned_gpus_unavailable`（占卡者只在写入记录时读取）；`store/units_auto.go` 是 `deployments.units_auto` 列的迁移与写入。
- `netplan`：纯叶子包（只依赖 `proto`），节点网络的唯一决策处：角色 / 类型词表、按挂载与网卡清单解析每个节点每个角色走哪张网（RDMA 网络的 HCA 与 bootstrap 推断在 `rdma.go`）、管理网兜底、多机组共享的参数网络、两节点间的存储同步路径、能否承载服务、服务转发地址。
- `network`：网络服务，核心流程询问“某角色走哪张网、哪个地址”的唯一入口；store 行 → netplan 模型的唯一转换（`convert.go`）；网络、挂载与管理网角色的校验和变更。

  网络目录经 `Catalog` 注入：`StoreCatalog` 为库里全部网络，`ManagementOnly` 不声明任何网络、一律走管理网与 agent 隧道；`app` 创建唯一实例分给 hub、controller、proxy 与 api。`nettest`（网络内部测试编排）与 `servingdial`（服务网络转发拨号）是它的周边叶子包。
- `parallelism`：叶子包，部署并行度（全局 TP、PP 与节点数）及每节点卡数换算的唯一实现；planning 从 placement 构造它，scheduler 按它定分组大小、权重分摊与头数整除。
- `nodelabel`：叶子包（只依赖 `accelerator`），节点标签的词表：保留域 `gpuworks.ai/` 与系统标签键（清单在 `SystemKeys`，生成在 `planning.SystemLabels`）、人写标签的校验 `ValidateWritten`（节点标签与按标签加载网络共用，拒绝保留域）、部署节点条件的校验与归一 `NormalizeRequirements`（系统键只认 `SystemKeys` 里声明的，值去重排序）。store 与 planning 都依赖它，彼此不必互相依赖。
- `kvbackend`：叶子包，KV 卸载后端目录（按引擎划分的描述行：默认行、厂商白名单、是否外部、替代的原生键、保留它的 PD 角色、拓扑上限，ADR 0069），只依赖 `accelerator`、`engines`、`pdmode`，无 `init()` 与包级变量；`deploy/kv_backends.go` 据此发布选择键与 `kv_backends`，`deploy/kv_offload.go` 做互斥与门禁，`deploy/kv_render_vllm.go` 渲染、`kv_compose.go` 合成 `--kv-transfer-config`。
- `pdmode`：叶子包，PD 分离模式目录（引擎、角色、连接器、线协议、TP 规则、端口、传输），PD 规则的唯一产地；`planning/pd*.go` 据此校验 `placement.pd`、给出 PD 的 unit 与部署状态（实例与 unit 的对应由所有形态共用的 `planning.MatchUnits` 推导），`deploy/pd.go` 按角色注入连接器与环境，`controller/pd*.go` 提供 PD 的启动参数与漂移检查，`proxy/pd*.go` 做两阶段路由与降级。
- `healthcheck`：部署的健康检查，每分钟给开启的部署经网关发一个最小请求（`proxy.Proxy.Probe`，不记账），最近 10 次结果只在内存里；上次在没有就绪副本时得到的结果，副本恢复后约 10 秒内再检查一次（就绪与否问 `proxy.Proxy.ServesNow`，只读内存）；由 `app` 接线与提供部署列表。
- `pdverify`：PD 交接自检，逐个 prefill 实例经网关做一次内部交接并判定传输方式，结果写实例时间线；由 `app` 接线。
- `scheduler` / `planning` / `estimate`：调度管道（filters → GPU planner → scorers）+ schedule_explain；显存估算：`pkg/estimate` 只放模型侧硬件事实（dtype 每元素开销、多模态 tower 运行时缓存），server 侧 `estimate` 是其门面，把 model config + 参数算成 VRAM breakdown（部署表单/详情）与 scheduler 请求输入，另含 dtype 硬件矩阵；模型 config.json 解析在 `pkg/modelconfig`。休眠、让卡与定时副本数的规则在 `planning` 里各有唯一实现，API、自动化与驻留仲裁共用，客户端不重复：`sleep_level.go`（`ResolveSleepLevel` 定一次休眠落在 L1 还是 L2，`OrderSleep` 检查资格、定级别并写休眠指令，运维休眠、定时计划、自动休眠、让卡与让位唤醒都经它）、`replica_schedule.go`（定时副本数的范围与拒绝原因 `ReplicaBounds` / `ScheduledReplicasRefusal`，以及汇总成部署 DTO 的 `schedule_capabilities` 的 `ScheduleCapabilitiesOf`）、`replica_scaling.go` / `replica_scaling_units.go`（`Scaling`：多机与 PD 副本的增减，处理器和自动化的定时副本数都走它）、`yield_eligibility.go`（部署能否设出让策略的唯一判定，设置接口、创建和部署 DTO 的 `yield_policy_eligible` 共用）。
- `sleep`：sleep/wake 策略叶子包（按模型参数量与卡数估算每实例的睡眠残留、L1 主机内存余量、资格判断、唤醒准入），不读 store；调度账本和 API 只负责提供快照、持久化与错误映射。agent 在实例独占卡时实测残留（`internal/agent/engine/sleep_residue.go`），测不到则回退估算。
- `automation`：调度分析的执行者，评估器按 10 秒 tick 执行定时计划与唤醒等位，驻留仲裁在让卡到期时（闲置时间满、一轮服务结束、等待完成的上限到）由一个定时器触发，只通过 `Source` / `Actions` 接口读写，动作经与 API 相同的生命周期锁；由 `app` 接线（`automation_adapter.go`）。
- `yieldpolicy`：叶子包（仅标准库），部署的出让策略（`never` / `idle` / `timeslice` / `anytime`）及其参数的唯一产地：取值范围、默认值与归一、让卡规则 `Yields` 与让卡条件 `TermsOf`；store（列值）、网关（唤醒时请求最多等多久）、放置与驻留仲裁（谁可以让谁休眠）共用，见 [出让策略](../explanation/service-levels.md)。
- `deploy`：引擎参数组装、instance 状态机（含 `optimizing`、sleep/wake；状态枚举定义在 `internal/proto`）。
- `deployment`：部署用例层。创建、克隆与评估一个部署（请求类型与调用方 `Caller`（租户与属主账号）进，部署行、预览或 ProductError 出；服务端建出的部署只来自创建与克隆两个用例；`Kind` 区分请求错误、集群当前状态的冲突与服务端故障，api 映射成 HTTP 状态）以及部署的读模型（`StoreRows`/`ListRows` 行查找、`EffectiveState`/`EffectiveStates` 部署展示状态的唯一推导，列表、监控中心与批处理共用、`ModelPreparation` 模型准备观测）。不依赖 `net/http` 与 `api`（`make check-architecture` 守护），api 的 handler 只做解码、调用、映射；自动化、批处理、MCP 复用同一实现。编辑、节点删除、存储移除与评测执行器尚在 api，按组迁入。
- `proxy`：`/v1` OpenAI 兼容反代 + API key；睡眠实例返回 503。PD 交接在 `pd_sequential.go` / `pd_concurrent.go`，请求的 prefill 阶段（实例、等待、prefill 实例自报的排队与 Prefill、降级原因、`pd.prefill` span）由 `pd_stage.go` 记下，进请求记录与在途表。 网关不持有 store、不订阅事件总线、不导入 hub：它读写所经的接口在 `proxy/plane`（路由行快照 `Snapshots`、请求路径上的查找 `Lookups`、回写 `Reports`、需要控制面的调用 `ControlPlane`），本进程的实现在 `proxy/storeplane`（store 与总线之上，隧道经 hub），由 `app` 接线；行类型暂时仍是 store 的实体。
- `inferenceapi`：稳定的推理操作词表与 Contract（openai.chat/embeddings/rerank 等），被目录、部署快照、proxy、Playground 共享。
- `aihelper`：AI 助手的 agent 循环（流式、并行工具、步数预算）、任务种子与已知故障表；工具以提问用户的身份在进程内读本平台 API（`APIReader`，由 `api` 按请求提供，复用同一路由与鉴权）：`cluster_overview`、`search_api`（目录 `apidocs_gen.go` 由 `docs/reference/api.md` 生成并由测试守护）、`call_api`（jq、条数与长度上限、敏感字段脱敏、时间换算）、`search_metrics`；不可读的 GET 路由及原因在 `apiread.go`。`app/aiservice.go` 组装每次请求。

  已知故障规则表 `signature.go` 与种子上下文 `seed.go` 是纯函数。server 侧任务（实例诊断、模型适配、调度不上、节点健康、自由提问）的上下文组装在 `app/aitasks.go`、`app/aicontext.go`，工具实现在 `app/aitools.go`，前端常驻侧边栏在 `ui/src/assistant/`。

  估算器负责产生数值；OpenAI 兼容 LLM 在预组装上下文上跑只读工具 agent 循环。未配置 LLM 时，规则命中与适配表仍可用。

  同一套工具经 MCP 对外提供：协议在叶子包 `mcp`（JSON-RPC、版本协商、方法分发，不认识调用者与工具），`api/mcp.go` 只做开关、限流并以调用者身份运行工具（`aihelper.Tool.Run`，与助手的 agent 循环同一份调用、报错与截断）。鉴权用平台 API 令牌（`api/platform_tokens.go`）：`managementAuth` 识别会话或令牌，令牌范围由路由声明（`sessionOnly`、`readTokensRead`，见 `api/auth.go`）；校验结果在 `store` 里短时缓存，吊销即失效。
- `provider` / `provision`：云厂商（aliyun/digitalocean/runpod/compshare/autodl/vast/zstack）租机与 SSH 预检查/安装接入。`provider/hpc_cluster.go` 是云上 HPC 集群计算节点的规则（节点经集群条目接入、平台不开关机、不计入账号的实例，ADR 0075），`provider/hpc_listing.go` 是账号下 HPC 集群的实时列表（`HPCClusterProvider`，与托管 Kubernetes 的 `ClusterProvider` 并列，`GET /providers/{id}/hpc-clusters`）；阿里云 E-HPC 的识别和列出在 `provider/aliyun/ehpc.go`。`slurmboot` 渲染接入脚本，`setup.sh --check` 与 `provider/slurm_apply_plan.go` 是只检查不改动的那一遍。

  阿里云签 V3 请求、经云助手（`provider.ConnectionCloudAssistant`，一种不走 SSH 的连接方式）安装；`provision/connectivity.go` 是预检查里节点↔server 双向连通判断的唯一实现。SSH 安装（Linux 与 Mac）都是上传 agent 与 `installscript.Script` 后运行它（`provision/install_script.go`，`install_command.go` 生成 curl 与离线包两种手工安装命令），启动配置由脚本经 `gpuworks-agent configure` 记下，不在 provision 里另拼 systemd/nohup 启动命令。

  Vast、RunPod、CompShare 的驱动实现可选接口 `provider.ServerDialPortMapper`（CompShare 另实现 `provider.InstancePortMapper`，只对容器实例生效）（`provider/server_dial_ports.go`；各自的 `server_dial.go`，读实例已监听端口的 `provision.ListeningPorts`）：为 server 拨入的 agent 选平台已映射且空闲的 TCP 端口并记录公网地址，带外恢复也用它跟随被重新编号的端口。

  `provider` 的可选 `DriverFactory` 绑定应用级依赖，`InferenceNodeLifecycleProvider` 由驱动判断节点归属并提供生命周期处理。`provider/zstack/cloud/agent_install.go` 组织主机接入准备与共享 SSH 安装，`host_onboarding.go` 负责 Cloud 主机检查和初始快照；`cloud/resourceclaim.Service` 负责所选 GPU 的占用、释放与核对，占用所需的查询、变更和核对接口由该子包维护；`cloud/inventory` 保存发现、接入与占用共用的主机/GPU/容量类型，`cloud.Driver` 适配资源接口并组装服务。`cloud/apiclient` 负责远端 API 通信。部署暂不做 CPU/内存累计预留，当前不启动定时核对任务，超时或中断后的自动恢复待实现。`app` 不引用具体厂商实现。
- `recovery`：独立 SSH 旁路恢复离线 agent（刻意放在 controller 外，SSH 可阻塞几十秒）。登录前先重读关联的云厂商实例（`endpoints.go`）：被平台重新编号的 SSH 端点与 server_dial 的映射地址在这里跟随，一个云账号的实例清单一轮内只读一次（30 秒缓存）。
- `requestdrain`：纯叶子包（仅标准库），一段服务期接纳的请求集合：撤下时先停止接纳，已接纳的请求在上限内跑完，再截断剩下的；还没开始回答就被截断的请求用所有者给的拒绝应答。哪些请求是会话、拒绝怎么答由所有者注入；控制面集群的业务代际用它做 5 秒排空（`app` 只装配）。
- `installscript`：agent 安装脚本 `/install.sh` 的唯一来源（叶子包），server 提供、SSH 向导上传、离线包内嵌的是同一份。
- `offlinepkg`：离线包 `/dl/gpuworks-agent.run` 的构建与服务（自解压 sh：三个平台的 agent + `installscript.Script`，server 启动后第一次被请求时构建，存进 `<data_dir>/offline/`，不含 token）。
- `tsdb` / `logstore`：内嵌时序库 + FTS5 日志检索。
- `tenantscope`：叶子包（不依赖本仓库），独立存储（`ux.db`、`stats.db`、`logs.db`、`metrics.db`）按租户回答时收的部署与 key 集合（`Deployments`、`Keys`）；只由 store 的租户句柄读出（`DeploymentScope`、`KeyScope`，[ADR 0099](../adr/0099-resource-ownership-classified.md) 决策 5），构造函数在 store 之外的调用由预算 `tenant_scopes_built_outside_store` 守住。
- `uxrecord` / `uxstore`：网关逐请求记录（叶子包，网关、请求存储与监控 API 共用）与它的存储：独立 `ux.db`，单写协程按 UTC 日分区写请求日志（`req_`，超出每秒预算时异常请求全留、正常请求抽样并记权重）、分布网格（`grid_`）与覆盖计数（`cnt_`，后两者按全部请求统计），保留按整日删表；请求表带 `trace_id`（不建索引，按时间窗经部署索引查找，见 `lookup.go`）。
- `tracecontext`：叶子包，W3C Trace Context：解析 `traceparent`/`tracestate`、网关新起 trace 的时间有序 trace id、span id、按 trace id 低 56 位的比例采样；网关在 `proxy/request_identity.go` 为每个转发请求确立网关 span 并透传给引擎（ADR 0046）。
- `rollup` / `statsdb`：用量分析的长期统计（[ADR 0055](../adr/0055-long-term-statistics.md)）。`rollup` 是累加器：网关结束的每个请求（Token 用量、服务质量）、指标入库的每个 GPU 样本、每分钟一次的持有 GPU 快照（卡时）在内存里按小时累加，取出的是增量，写失败还回去。`statsdb` 是数据目录下独立的 `stats.db`：服务质量、GPU 利用、卡时的按小时与按天表、日汇总、按保留期分批删除、补算进度。Token 用量在主库（`store/usage_stats.go`）。`app/opsstats.go` 把三者串起来：定时写出、按天汇总、按数据保留设置（`store/data_retention.go`）清理全部存储，升级时从 ux.db 补一次历史（`opsstats_backfill.go`），并实现 `api.Analytics`；复制库里 Token 用量的日汇总与保留只在 leader 上做（`opsstats_usage.go`）。
- `schedactivity`：调度分析的调度活动（`docs/reference/api.md` 的「调度活动」）。store 在事件写入后把调度事件与实例的状态、休眠、移除事件交给它（`store.SetEventObserver`；哪个事件算哪个原因、涉及哪些卡由 `store/scheduling_activity.go` 一处定义），它按分钟累加最近约 25 小时：各原因的次数、每张卡的切换、每个部署的让出 / 被让 / 唤醒，以及每个部署至少一个副本醒着、有副本占卡的时间段。启动时从事件日志回放一次（`store.ReplaySchedulingActivity`），每个整点后整小时写进 stats.db 的三张小时表。`Service` 实现 `api.SchedulingActivity`：调度活动接口、共卡部署统计与节点时间线的统计都读它，不读事件日志；`app/schedactivity.go` 把它接进统计循环。
- `templateexport`：把运行中的部署写成平铺推理模板（[把部署另存为推理模板](../how-to/save-deployment-as-template.md)）：启动参数经 `deploy.ExportLaunchArgs` 从引擎实际生成的命令行反推并校验能重建原命令，GPU 选择器只匹配实测的型号，权重写实例所读副本解析到的 commit，缺可靠来源的字段写成注释；实测用健康检查的最小请求。不导入 store，读部署的部分在 `app/catalog_templates.go`，经 `api.CatalogTemplates` 接给 `POST /deployments/{id}/catalog-template`。
- `traceexport`：叶子包，把网关逐请求记录（`uxrecord.Request`）事后构造成 OTLP span，以 OTLP/HTTP JSON + gzip 批量推给 Collector；有界队列、重试、状态计数、测试 span。配置只来自平台设置 `telemetry_export`（`store/telemetry_export.go`，header 值加密），由 `app/telemetry_export.go` 应用并实现 `api.TelemetryService`。
- `imagecatalog`：镜像目录与分发（含 commandmode、社区目录）。各部分职责如下：
  - `imagecatalog/manifest`：镜像域 schema 与系统目录导入规则 `ImportOfficial`。
  - `imagecatalog/pullref`：纯叶子包，拉取候选的唯一实现，store、imagecatalog 与 planning 共用。`Copies` 产镜像自己的等价副本（模板 `image_sources`、目录 `registry_sources`、原名）；`PlanCandidates` 把适用于节点的来源规则产生的替代地址排在副本之前，并处理禁止回源。
  - `imagecatalog/community`：社区仓库卡片与 tag 浏览的叶子子包。`Browser` 持有可注入的 HTTP 客户端与按仓库配置指纹缓存的 tag 列表；Docker Hub / quay / OCI 三种 tag 列表 API 在 `registry.go`。
  - `imagecatalog` 本包：内嵌种子 `catalog-seed.json`、启动同步 `SyncSeed`、手动导入 `ImportManifest` 与写库适配（`seed.go`、`manifest_sink.go`）。检查更新从发布通道读取，使用 `api.Deps.Outside` 的 `distribution.Client`，API 侧见 `api/updates.go`。
  - 与 store 的边界：store 只提供引用计数 `ImageReferenceCounts` 与缺失系统行的删除/弃用 `ReconcileMissingOfficialImages`（`store/image_references.go`），不依赖 manifest 包；系统行上「运维开关不被导入覆盖」也由 store 的 upsert 保证。
  - API 入口：目录写入与检查更新在 `api/images_catalog_import.go`，节点分发在 `api/images_nodes.go`。
- `modelmeta`：模型元数据。
- `internal/server/sourceurl`：纯叶子包（仅标准库），站点规则的语法、匹配与 `Plan`（叠加、去重、回源判定）的唯一实现；`store` 按种类分派校验，`planning` 与 `modelmeta` 调用。
- `nodeaddr`：节点地址校验。
- `modelcache`：叶子包，`nfs_cache` 存储节点缓存的淘汰计划（纯函数：上限、保留空间、按最近使用从旧到新、只淘汰未被引用且有共享副本兜底的缓存）；调度准入（`planning.CachePlan`）与 controller 淘汰共用。存储与模型文件的数据结构、位置查询（`store.ModelLocation`，宿主机路径的唯一产地）在 `store/storage*.go`、`model_files.go`、`model_location.go`，见 ADR 0034。
- `storageremount`：按需重新挂载存储（[ADR 0116](../adr/0116-storage-remount-on-demand.md) 决定 4、5）：逐节点判定能否现在重新挂载（`Decide`），收到请求时按当下读到的事实再判一次，只给可以的节点发 RPC，同时最多 16 个、每个限时 4 分钟，请求结束后不再发出；不依赖 store、`net/http` 与 `api`，事实经窄接口 `NodeReader` 读入（实现在 `api/storage_remount.go`）。
- `prepobs`：叶子包，模型准备的内存观测（有界、过期、不落库）：hub 持有 agent 复制进度帧（`Copies`，按会话作废、按节点反向索引），controller 持有缓存淘汰阶段（`Phases`）。controller 另记实际选中的准备节点（`controller/preparation_view.go`）；`planning.PrepareModelView` 把这些与持久化的模型文件状态归约成部署的准备视图，API 经 `Deps.Preparation`（`deployment.ModelPreparation`） 读取。失败缓存复制的重试由 `controller.RetryCacheCopy` 编排。
- `acquisition`：部署页展示用的纯函数 resolver，只列出已持有模型的存储（`present`）、节点取模型时可保存到的存储（`targets`）与模板的权重来源（`providers`），不做选择、不做 I/O；镜像和模型怎么到达节点由节点启动时按拉取设置决定，不在这里（ADR 0048）。逐节点预估（`nodes`）在 evaluate 里由 `planning` 算出。
- `inferencecatalog`：ADR 0009 扁平目录（原始模型 + 可执行 spec 列表）、`inferencecatalog/seed`（内置包）、`inferencecatalog/packages`（内容寻址包仓库，DB 只存 digest/投影）。
- `chipmatch` / `hardwarecatalog` / `placement` / `partitioncap`：spec GPU 谓词与上报硬件事实匹配、假想规划用静态加速卡目录、spec 内嵌 Starlark 拓扑 resolver（确定性、无 I/O、硬限额），以及部署请求与存储列共用的放置文档 `placement.Document`（钉卡、并行度、PD 与多机副本形状，请求严格解码、存量行宽松读；规则在 `planning`）、dGPU 能力推导（status/reason 文本唯一产地）。
- `messages`：语言中立 ProductError（稳定 code + 插值参数 + 英文 fallback），人类可读文本归客户端 locale。
- `webterm`：web 终端会话策略（kill switch、并发上限、空闲超时、审计）。
- `agentbin`：构建时将所选平台的原始 agent 保存在 `bin/dl/`，首个平台作为 zstd 基准，其余平台存为差分。Server 启动时按发布清单校验并准备完整文件，缓存按清单隔离。节点下载和升级继续读取完整 agent。同一构建的完整 Agent 可放入 `<data>/dl/` 恢复损坏的平台；自定义覆盖包的升级仍需随附清单。
- `webui`：`go:embed` 内嵌前端构建产物（`internal/server/webui/dist`），文本资源在首次被请求时 gzip 一次并缓存在内存，构建产物不再附带 `.gz` 副本。`HandlerFS` 服务任意同布局的构建，单独构建的服务端经 `app.Extensions.UI` 换上自己的控制台。
- `extpkg`：插件包（`.gwpkg`）的处理，不拉起进程：`extpkg` 按协议的校验顺序校验包并在数据目录里安装、重新校验与移除（`Host`）；`extpkg/archive` 带上限地读取包；`extpkg/trust` 解析根密钥、主机信任的签发者、吊销与最低版本并导入信任更新与吊销列表；`extpkg/layout` 管 `<data>/plugins/` 的暂存、原子切换与文件哈希缓存；`extpkg/catalog` 导入包索引并选择可装的版本；`extpkg/compat` 是核心降级的版本标记检查。持久化在 store 的 `plugin_*` 表里，经窄接口访问，不依赖 store。
- `pushstate`：插件推送表在核心里的部分：校验、按 tick 一个写事务持久化（`store/pstate` 的带类型行）、启动时读入、零分配的执行钩子、extclock、掉线宽限、覆盖与卸载；`fleetcap` 是按接入顺序的核心容量选择规则。不依赖 store、进程或 HTTP。
- `pluginexec`、`pluginhost`：`pluginexec` 是 `gpuworks plugin-exec` 跳板，在 `execve` 插件之前施加沙箱；`pluginhost` 监管插件进程并在两对 socketpair 上说 `gwx/1`（握手、健康、宿主接口）。
- `pluginbridge`：把 `extpkg`、`pushstate` 与 `pluginhost` 接成插件宿主：启动时校验已安装的包并读入推送状态，运行时启动已启用的常驻插件，按启动时校验的包认定推送方，承担 `/api/v1/plugins` 的安装、启用、停用与卸载；`app` 的内置模块 `plugins` 只做装配。
- `featuregate`：功能可用性的叶子包（只依赖 `messages`）：功能键、四种可用性（完整、只读、锁定、隐藏）与预先构造的拒绝；扩展路由与控制台清单经它询问扩展模块提供的功能来源，社区路径从不查询。
- `menu`：控制台菜单的叶子包（只依赖 `messages`）：内置分组与条目的唯一定义（稳定 id、路径、图标、允许的角色），扩展条目的并入，管理员覆盖的布局、校验与按角色解析，按查看者的动作收窄（每个内置条目声明页面读取的动作），以及按版本缓存的解析结果；store 存覆盖（[ADR 0111](../adr/0111-console-menu-management.md)）。
- `consolemenu`：菜单管理的服务：按 `menu` 的规则与 store 的覆盖解析每个查看者的菜单、服务管理员的编辑（读取、预览、保存、重置），收发 api 的 DTO；经 `api.Deps.Menus`（接口 `api.ConsoleMenus`）交给 api，api 只做解码、调用与状态码映射，不依赖 `menu`。
- `accounts`：经外部身份到达的账号规则（[ADR 0085](../adr/0085-external-identity-connectors.md)）：身份源归哪个扩展（`Registry`）、经来源登录时找或建账号（按 `auth.external.provision`）、连接器能对本来源的账号做什么；管理员不受连接器管辖，由 store 在写入的事务里检查。只经本包声明的窄接口 `Store` 读写，`app` 把 `*store.Store` 适配给它并把 store 的错误转成码；编译模块经 `app.Host.Accounts()` 拿到它。
- `mfa`：登录第二因素的词汇与无状态算法（[ADR 0143](../adr/0143-multi-factor-sign-in.md)）：`Methods()` 是 server 支持的方法的唯一清单（今天只有 `totp`），TOTP（RFC 6238）的生成、校验与 `otpauth://` URI；叶子包，不做 I/O。因子与方法材料由 store 保存（`account_mfa*.go`），api 只经它说出一个方法。
- `displayname`：账号显示名的唯一规则（[ADR 0135](../adr/0135-account-display-name-and-sign-in-without-provisioning.md)）：去掉首尾空白，之后有效 UTF-8、不超过 128 个字符、不含控制字符；叶子包，不依赖本仓库。store 的每条写入与 `accounts` 对连接器 profile 的校验都经它。
- `holdpass`：扩展模块请求的调度保持重新应用（`Host.ReapplySchedulingHolds`）：合并请求，两次全表写事务之间有下限间隔，失败退避重试；只依赖标准库，由 app 作为只在 leader 上的工作者接进 `businessWorkerPlan`。
- `leaderterm`：后台工作者的归属（只在 leader 上 / 每个成员并写明理由，零值被拒绝）与领导任期运行器 `RunTerm`（任期开始时启动、结束时取消并等全部返回）；`Current` 记下正在运行的任期，只在 leader 上的工作者建在 store 的任期视图（`store.WithTermContext`）上，它们不带 context 的 store 调用随任期结束，任期结束后最多再跑一个最后写入的期限，失去多数派的成员上等数据库的工作者因此在排空期限内返回；只依赖标准库，不知道领导如何观察，由 app 交给今天的控制器监督（[ADR 0109](../adr/0109-member-serving-state.md) 决策 2 末段）。
- `replicated`：进程内存里的复制库设置（`Setting[T]`，一个设置行一个）：读、每 5 秒跟随（`Group.Follow`，每个成员都跑）、读失败时沿用正在生效的值、本进程保存后不被更早开始的读覆盖、从不把默认值写回；`Seed` 只在行不存在时写入回落值，由 leader 在任期开始时做。数据保留、请求追踪导出与集群上的四项 `server.yaml` 设置都经它（[ADR 0120](../adr/0120-member-local-data-in-a-cluster.md) 决策 6）。
- `clustersettings`：控制面集群成员上的更新通道、自动检查更新、用量上报与出站策略：四个 `replicated.Setting`，存在复制库的设置行里、全集群一份，回落值与初始值是本成员 `server.yaml` 的值，启动时与本成员 `server.yaml` 不同记一行 Warn；单机不用它，仍读写 `server.yaml`（[ADR 0120](../adr/0120-member-local-data-in-a-cluster.md) 决策 6）。
- `benchqueue`、`benchexec`：评测排队（[ADR 0124](../adr/0124-benchmark-runs-queue-on-conflict.md)）。`benchqueue` 是叶子包（不依赖本仓库），冲突规则的纯函数：两个运行怎样冲突、未结束的运行里谁可以准入、排在第几、被谁挡住；store 的创建与准入事务和评测的读模型共用它。`benchexec` 拥有准入循环、server 发压执行体、目标快照与逐请求明细的文件格式，由 app 作为 `leaderterm.Leader("benchmarks", …)` 只在 leader 的任期里运行：任期开始时把上一任期留下的运行写失败，以条件更新先占后执行，任期的状态是 `RunTerm` 的局部值、随任期丢弃；取消经当前任期找到执行。
- `selfinstall` / `installcred`：`gpuworks install` / `upgrade` 的实现（复制二进制、写 service 定义、从发布通道或发布站拉发布件、带备份可回滚）、控制台升级的启动守卫、无 systemd 时的 `serve --supervise` 守护循环，与首启 bootstrap admin 凭据记录（叶子包，install 与 server 两端共用，不得反向依赖 server）。
- `cluster`（+`cluster/identity`）：控制面集群的数据库成员。启动并监管 `gpuworks-dqlite` 子进程（父进程退出时子进程随之退出；辅助程序不在本仓库构建，就绪声明里的协议版本须等于 `HelperProtocolVersion`），经 go-dqlite 的纯 Go client/driver 提供应用与本地调度两个 SQL 池、写入者准入、法定人数证明与快照、成员探测；`identity` 是成员证书、传输策略（允许与吊销的成员密钥）及其 TLS 校验。集群文件在 `linux && dqlite` 下构建，其余平台是返回不可用的桩。
- `enrollment`：成员加入用的注册协议客户端与目录、成员关系的线上类型。成员生命周期（关闭态成员、业务代际、材料复制与证明、业务门）在 `app` 的 `dqlite` 标签文件里；成员侧命令与三成员安装器在 `cli`。
- `distribution`：发布通道客户端（ADR 0040）：签名信封与索引 schema、同时请求所有发布源取第一个验签通过的索引、文件按 sha256 校验并换源续传；发布方通知 `notices.json` 的 schema、校验、本地匹配与拉取（`notices.go`，ADR 0054）；默认源与信任公钥是包内常量。只依赖标准库（`check-architecture` 守护），selfinstall 与 api 共用。
- `diagnostics`：远程排查。调试采集（server 与所选节点的 debug 会话、所选部署请求原文的记录，一次一个、按时长与大小自动结束）与诊断信息收集（时间范围内的日志、调试采集文件、节点诊断与脱敏的数据库快照打包下载）；数据源由 `app/diagnostics_sources.go` 提供，`gpuworks support-bundle` 走同一套收集。控制面集群上一次收集覆盖每个成员（`bundle_members.go`、`member_part.go`）：成员各自从本机目录交出日志、角色记录与卡顿报告，经 enrollment 监听上的成员认证路由 `/_cluster/diagnostics` 取回（`app/cluster_diagnostics.go`），不依赖数据库与 leader。
- `hostidentity`：管理 server 所在机器的身份事实（系统 UUID、主板序列号、machine-id、根文件系统 UUID）：直接读取，root 才能读的两项由 systemd 在启动前以 root 用 `install` 复制进单元自己的 `/run/gpuworks/host-identity.<单元>/` 的副本补齐（源路径与副本文件名的表、副本目录的规则也在这里，核心安装钩子按它渲染 drop-in）；`app.Host.HostIdentity`、插件的 `POST /host/v1/host-identity` 与诊断信息收集读它，原始值不出 server。
- `usagereport`：用户体验改进计划（ADR 0054，字段见 `docs/reference/usage-report.md`）：叶子包，日报结构与裁剪、进程内计数器（API 路由/错误码/panic、登录、agent 连接问题，由 `api.countUsage` 中间件与 hub 写入）、SLS WebTracking 与 Cloudflare 收集端的发送、每日发送时刻，以及检查更新附带的装机规模 `FleetReport`；库侧日汇总是 `store/usage_report.go`，调度与组装在 `app/usage_report.go`，通知铃铛服务在 `app/notices.go`。
- `kubemanifest`：叶子包，Kubernetes 集群接入 manifest（Namespace、RBAC、Secret、PriorityClass、agent DaemonSet）的纯函数渲染；集群接入与 enroll 接口在 `api/kube.go`，离开集群的节点回收在 `app/kube_nodes.go`（ADR 0052）。
- `slurmcluster`：Slurm 集群条目的用例，从 HTTP handler 里搬出：条目视图（节点数、GPU 节点数、缺失节点及原因、状态与卡住判断、等待原因、删除阻断，每类查询对所有条目只读一次）、agent 上报节点名单的处理（按摘要判断，每条目最多一分钟写一次，同一条目的上报逐个处理）、平台代执行接入用的一次性地址码、平台看到的接入过程。这些都只在内存里，`Memory.Forget` 一次清掉一个条目的全部；api 只做解码、调用与转成 DTO，云账号来源与可执行的操作仍在 api。
- `apprepo`：应用仓库的索引在 server 数据目录下的存放（按索引包的摘要，读过的在内存里解析一次）与经出站客户端读取添加的仓库（逐个文件按索引核对）；不碰数据库。
- `apps`（+`apps/approw`）：应用（[ADR 0144](../adr/0144-apps-as-installed-compose-files.md)）的 server 侧：安装应用（导入时用 `appspec` 检查、内置应用的写入、卸载）、为常驻服务创建实例（实例名、存储规则、选节点与分配 28200–28999 内的端口）、用 `appspec.Resolve` 从应用文件渲染每个实例的期望状态、在调度领导者上把变化下发到节点并跟随节点离线与回来，以及应用网关：把 hub 交来的 `gateway` 流当作 HTTP 连接，只接受该实例自己的 key、来自它所在节点的流，再交给平台的 `/v1`。入口方式由 `EntryMode` 一处算出，`EntryByName`/`EntryByPort` 供网页入口按请求查询（带缓存），入口端口池里的端口在创建实例或打开它时分配（`EntryPortFor`），每个实例的身份密钥由装配时交来的函数派生、渲染进 `GPUWORKS_IDENTITY_SECRET`。它自己声明要调用的 store 方法（`Store`）与 hub 的部分（`Nodes`），不导入 store：store 收发的是叶子包 `approw` 的行类型。任务执行（[ADR 0146](../adr/0146-job-runs-hold-cards-through-their-own-rows.md)）也在这里：表单字典（`JobOptions`：能拿到实例数据的节点与它们的空闲卡）、发起（参数经 `appspec.Resolve` 检查，占卡在 store 的同一个事务里）、列出、取消、删除，把节点的任务执行渲染进它的完整期望状态（`NodeJobRuns`），并在 `Run` 里每分钟结束节点丢失的 rank 与没按时全部启动的跨节点执行；store 方法经 `JobStore` 声明。跨节点执行（[ADR 0147](../adr/0147-job-runs-over-several-nodes.md)，`job_ranks.go`）每个节点一个 rank，所有 rank 的卡在 store 的一个事务里一起占（`store/app_job_runs.go`），rank 0 节点上的 master 端口在实例端口的同一把锁下分配；rank 之间的网络由装配时交来的 `RankPlanner` 规划（`app/app_job_ranks.go` 用 `network.Service.ComputeGroup` 与 `planning.PlanJobRanks`/`JobNetworkGroups`，即多机推理的 `CheckGroupNetwork`、`GroupPeers` 地址与 rank 网络环境），执行跟随各 rank 的状态在 store 的同一个写事务里结算（`store/app_job_run_settle.go`）。只有任务的应用的实例是 `jobs_only`：不运行容器，只作数据位置。实例此刻允许的操作（`actions.go`）、内置应用从内嵌索引的预装（`seed.go`）和创建实例对话框的放置字典（`placement_options.go`，与创建共用 `storageReason`/`nodeReason`）也由它算出。应用调用应用（[ADR 0148](../adr/0148-apps-call-apps-through-the-platform.md)，`calls.go`）：按名字与 ID 查调用的目标与调用方（`CallPartyByName`、`CallPartyByID`，与入口查询一样随应用主题的代数缓存）、调用目录（`Directory`，应用变化后至多每 2 秒重建一次）与页面解析（`OpenPage`）；网关把 `/apps` 交给装配时设置的调用处理（`SetCalls`），`/v1` 另要求应用声明 `gateway`。版本与仓库（[ADR 0152](../adr/0152-app-versions-indexes-and-the-apps-repository.md)）：所有安装（导入、从仓库安装、回滚、预装）走 `install.go` 的同一条路（lint、平台版本要求、授权、降级与单实例换版本的检查、镜像登记），`versions.go` 是保留的版本与回滚，`repositories.go` 是可安装的应用、仓库的读取与索引包（经 `apprepo`），等待中的任务执行按摘要用它创建时的版本渲染（`job_desired.go`）。权限（[ADR 0150](../adr/0150-app-permissions-and-the-platform-api.md)，`grants.go`）：导入按请求的 `grants` 检查文件声明的需要授权的权限、导入前的预览（`Preview`），每个执行点用 `allowed`/`requireGrants` 问授权（入口方式、网关、调用、沙箱、平台 API、特权）。任务执行的发起在 `job_create.go`（控制台与平台 API 共用，选卡规则在 store 的占卡事务里解析，`job_cards.go` 判断卡的厂商与显存），执行分组在 `job_groups.go`，结果的 DTO 与节点读模型在 `job_dto.go`、`job_results.go`；`platform.go` 是平台 API 用的、限定在调用方实例上的方法。等卡、进度、模型与任务端点（[ADR 0153](../adr/0153-job-runs-wait-report-progress-and-take-models.md)）：`job_wait.go` 是等待中的执行的期限、发起时的端口分配（`storeRun`，与实例端口同一把锁）与 `Run` 里合并后的占卡轮次（`passWaiting`，每张卡先到先得的规则在 store 的占卡事务里，`store/app_job_run_wait.go`）；`job_models.go` 按部署读模型的同一条规则（`store.ModelSourceOn`，`store/app_models.go`）解析模型参数；`job_endpoint.go` 给任务执行的节点本地端点派生 token、认出执行（`RunParty`），网关的 `/v1` 换成实例自己的 key 再转发；`platform_models.go` 是应用登记模型（经装配时交来的 `ModelRegistrar`，`app/app_models.go` 调用 `api.RegisterLocalModelDir`，即控制台「登记节点已有路径」的同一条路径）。 工作空间（[ADR 0154](../adr/0154-workspaces-are-a-platform-mechanism-apps-drive.md)，`workspace*.go`）：请求的校验（`workspace_validate.go`，名称、镜像、变量、挂载与存储挂载授权、端口、选卡）、创建与启停、重建、快照与删除（`workspaces.go`），渲染节点的期望状态并在变化时下发（`workspace_desired.go`，`NodeWorkspaces`），等卡与最长运行时间的轮次并在任务执行的等卡轮次里（`passWorkspaces`），按工作空间找到入口端口、隧道与终端的目标（`workspace_entry.go`），节点删除时的拒绝与强制释放（`workspace_node.go`），存储挂载授权（`workspace_grants.go`），DTO、`actions`、连接命令与统计（`workspace_dto.go`），任务中心的快照（`workspace_tasks.go`）；store 方法经 `WorkspaceStore` 声明，占卡在 store 的同一张占卡表里（`store/app_workspace_claim.go`，持卡者列 `holder`）。
- `appentry`：应用实例的网页入口（[ADR 0145](../adr/0145-app-web-entries.md)）：经 hub 隧道到实例网页端口的反向代理（不缓冲，SSE、WebSocket 照常），按入口方式分两种——`ServePath` 服务控制台同源的 `/app/<实例名>/`（api 在主路由上凭会话 cookie 认证管理员后调用；去掉平台 cookie 与 `Authorization`，只放行前缀内的 `Set-Cookie`），以及 `apps_listen` 端口池上的独立源（`Serve` 自己监听；一次性票据 `Ticket` 换端口自己的签名 cookie，每个请求核对会话）；每个转发的请求带签名的 `X-GPUWorks-Identity`（`identity.go`，密钥由 master.key 按实例派生）。只依赖窄接口：实例查询（`*apps.Service`）、隧道（hub）、会话（store），`app/appentry.go` 只做适配。应用调用应用（[ADR 0148](../adr/0148-apps-call-apps-through-the-platform.md)，`calls.go`、`call_proxy.go`）：`ServeCall`（节点本地端点的 `/apps`，按由 master.key、实例 ID 与代数派生的 token 认出调用方）与 `ServeAdminCall`（主 API 的 `/api/v1/apps/...`）共用一处检查——按段匹配目标声明的 API 与方法、在途数、请求体、调用深度——再经同一条隧道的另一个反向代理转发，去掉调用方的凭据，签出说明调用方的身份（`sub: app`）。`VerifyForwarded` 校验应用转交的用户身份（平台 API 的 `X-GPUWorks-On-Behalf-Of`）。 工作空间（`workspaces.go`）：入口端口池的目标推广为实例的网页端口或工作空间的 http 端口（`EntryByPort` 二者都认），控制台与平台 API 的票据（后者按转交的账号签发，每个请求核对账号仍是管理员），以及 tcp 端口的 WebSocket 隧道 `ServeWorkspaceTunnel`（每个工作空间至多 8 条、30 分钟无数据关闭、每条一行审计日志）；工作空间的页面从不经路径入口。
- `appplatform`：应用的平台 API（[ADR 0150](../adr/0150-app-permissions-and-the-platform-api.md)）：网关把 `/platform` 下的流交给它（`SetPlatform`），它按由 master.key、实例 ID 与代数派生的平台 token 认出实例、核对声明与授权、限速，再把每个路由交给 `apps.Service` 里与控制台相同的方法，限定在调用方自己的实例上；转交的用户身份经 `appentry.VerifyForwarded` 校验；日志尾部经 hub 的日志流读取。只依赖窄接口（`Parties`、`Jobs`、`Models`、`Logs`），`app/apps.go` 只做装配。任务执行经自己的端点来的请求按执行的 token 认出（`RunParty`）；`models` 成员的路由与 `jobs` 的分别核对声明与授权；执行分组的长轮询在 `apps.Service.WaitJobRunGroup` 里订阅总线、按执行的变化事件醒来。 `workspaces` 成员（`workspaces.go`）的路由与 `jobs` 的分别核对声明与授权，经 `apps.Service` 的同一组工作空间方法、限定在调用方的实例上，打开端口与隧道交给 `appentry`。推理一侧的三个成员 `deployments`、`benchmarks`、`read`（`inference.go`，[ADR 0155](../adr/0155-orchestration-is-an-app-over-the-platform-api.md)）经窄接口 `Inference` 调用 `api.AppInference`：它在进程内走控制台自己的入口（创建部署是 `deployment.Service.CreateFor`，停止、启动、删除、压测与列表是控制台的处理函数），来源写在部署与压测行的 `app_instance_id` 上，只对创建它的实例可见；`app` 在建好 API 的处理器后用 `SetInference` 交给它（`app_accessors.go`）。
- `tasks`（+`tasks/taskrow`）：任务中心的只读汇总（[ADR 0149](../adr/0149-task-center-reads-each-owner.md)）：`Provider`（种类、标签、分类、可见性、`List`）与 `Service`（按时间对各提供者的一页做有界归并、游标翻页、整页一次解析节点与用户名，以及节点上在跑什么 `NodeOccupants`），没有自己的行。各种类的提供者在所有者旁边：任务执行在 `apps/tasks.go`、批处理在 `batch/tasks.go`（经 `TaskRepo`）、Agent 升级在 `agentupgrade/tasks.go`；评测运行、模型传输、镜像传输、网络测试与节点上的推理实例在 `tasks/owners.go`，经 store 的任务读取方法（`tasks.StoreRows`，`store/task_center*.go`）读，行类型在叶子包 `taskrow`。状态到阶段的映射与标签写在 `tasks.StateWords`。api 只依赖 `TasksService` 接口与 dto，`app/task_center.go` 装配。
- `slurmboot`：叶子包，Slurm 集群接入的两份 shell 脚本的纯函数渲染：计算节点上由 slurmd 运行的健康检查 `check.sh`（本机有 NVIDIA GPU 且 agent 未运行时，先读脚本目录里仅 root 可读的 `token` 文件并问 `/slurm/token-status`，令牌仍有效才在后台装 agent，串接集群原有的健康检查）和 Slurm 管控节点上执行的 `setup.sh`（写脚本与令牌文件、改 slurm.conf、`scontrol reconfigure`，另有 `--remove`、`--uninstall-agents`）；集群条目、令牌与 enroll 接口在 `api/slurm*.go` 与 `store/slurm_cluster.go`，阿里云 E-HPC 条目的「检查并应用」由 `provider/slurm_apply*.go` 经云助手在 Slurm 管控节点上执行同一份 setup（`aliyun/ehpc_manager.go`），`api/slurm_once.go` 是平台在 Slurm 管控节点上执行时用的一次性 setup 地址（内存里的随机码，十分钟、取一次），云助手的命令里因此没有集群令牌；离开集群的节点回收在 `slurmsweep` 包（由 `app/kube_nodes.go` 的定时循环调用）。
- `kubeapply`：叶子包，用一份 kubeconfig（只认文件里自带的证书或 token）把 `kubemanifest` 渲染的对象 server-side apply 到 API server 或删除，支持 dry run，返回逐对象结果；kubeconfig 由 `provider.ClusterProvider` 为一次操作现发（ADR 0063）。`provider/cluster.go` 是集群能力：列出云账号的托管集群与 GPU 节点池、签发 kubeconfig、应用与卸载；阿里云实现在 `provider/aliyun/ack.go`。
- `bus`：事件发布。**不用 ORM 钩子**，写操作收敛进 `store` 显式方法，事务提交后 publish。
- `experiencelaunch`：设置页「功能体验模式」开关背后的启动器：在控制台端口 +10 起停独立的 `gpuworks experience` 进程（自己的数据目录与密码），`gpuworks experience` 的命令行契约（子命令与 flag 名）只定义在这里。

## agent 侧（`internal/agent/`）

- `app`：装配根：重连生命周期 + doctor 自检 + 后台任务（bench、下载重试、netprobe、modeldisk）；连接身份来自 `<state>/gpuworks-agent.conf`（命令行 flag 与环境变量可覆盖，优先级见 CLI 参考），server 发的 UUID 只存内存。
- `conn`：外连 + yamux 流；断线重连。
- `gpu`：多厂商探测器。AMD 通过 amdgpu sysfs/KFD 探测并按已发布身份注入所选 render 设备；单卡异常保留健康同伴。**不用 NVML cgo**，走 `nvidia-smi` + `/proc` + sysfs；ascend `npu-smi`、ppu `ppu-smi`、hygon `hy-smi`、Apple silicon `sysctl` + `ioreg`。`gpu.Prober` 可注入以做 hermetic 测试。
- `runtime`：docker / udocker / nerdctl（containerd，全命令固定 namespace；`pull_output.go` 把 nerdctl 重画的进度表换算成逐层字节行与解包行）driver，另有测试用 recording driver（shell out 到 CLI，不用 Go SDK）；`runtime.Driver` 可注入。
  - 从其他 namespace 导入已有镜像时，`runtime/nerdctl` 通过 CLI 导出和加载暂存标签。复制前先确认目标 containerd 镜像服务可达，发布正式标签时直接调用其 gRPC `Images.Get/Create`，只创建新名称，保留并发写入的同名标签。Agent 状态目录记录本次暂存标签和来源，后续跨 namespace 复制时回收中断任务的标签。
  - `runtime/nerdctl` 的容器身份标签：`gpuworks.image-target` 保存启动前查询到的 manifest/index digest。`Run` 只追加这一个 `--label`，保留原镜像引用。观测通过内部 `WorkloadInspection.ImageLookupRef` 按 target 查询镜像，核对返回的 target 后，将 config digest 作为容器和镜像的对外 ImageID，与 Docker 及原有镜像上报保持一致；不另外保存 config ID 标签。查询失败时不猜测 ImageID。标签缺失、无效或与不可变的 `Image` 冲突时只有镜像身份未知，容器本身照常观测，不自动补标或重建。标签可跨 agent 重启、容器创建后改 tag 保留，但不能消除 inspect 到创建之间并发改 tag 的窗口；启动前查询失败仍按原参数启动且不写标签。不要手工写入这个保留标签。
  - `kubeboot`：Kubernetes DaemonSet 的 agent 启动时从镜像交给节点状态目录里的 `agent/gpuworks-agent`（首次从镜像播种，之后沿用），新播种的一份注册前取一次 server 的 agent；此后原地升级与普通节点相同（ADR 0052 第 8 条）。叶子包。
  - `runtime/kube`：Kubernetes 节点的运行时（ADR 0052）：实例 = 钉在本节点的裸 Pod，镜像委托 `k8s.io` 命名空间的 nerdctl，日志经 apiserver，终端经 nerdctl exec；`cards.go` 是占位 Pod 借卡与空闲归还（含非整卡识别）；`devices.go` 把各卡的设备节点分到 agent 自带 device plugin 的每卡资源与共用资源；`host.go` 在节点挂载命名空间里准备 nerdctl、按 shim 认出 kubelet 的 containerd；`enroll.go` 用接入令牌换节点 token；`shutdown.go` 在 agent 退出前读自己的 DaemonSet 与本节点，DaemonSet 不再选中本节点时删掉本节点全部占位 Pod（`cardPool.releaseAllHeld`）、把卡还给 Kubernetes。`kube/kubeapi`（最小 REST 客户端，`kubefake` 是测试用的忠实假 apiserver）、`runtime/grpcwire`（标准库上的最小 gRPC 与 protobuf 编解码）、`kube/podresources`（kubelet PodResources 客户端）与 `kube/deviceplugin`（kubelet device plugin v1beta1：注册、ListAndWatch、Allocate，kubelet 重启后重新注册）是叶子包。Kubernetes 上 agent 不挂任何厂商目录：`gpu.RunCLIsOnHost` 让全部厂商 CLI 经宿主机根在节点挂载命名空间里运行（nvidia-smi 依次找宿主机、`/run/nvidia/driver`、容器里的一份），哪些厂商能在 Kubernetes 上运行（NVIDIA、昇腾、海光、PPU、AMD、昆仑芯）由 `accelerator.RunsOnKube` 决定，没有这些厂商卡的节点待命不接入；设备节点检查用 `statTool`、`lstatTool`、`globTool`，宿主机文件用 `readTool`，CLI 用 `lookCLI`（`gpu/hostexec.go`）。device plugin 以 PCI 地址命名设备的厂商（AMD）按 `Options.CardBDFs` 对到卡。
  - `slurm`：Slurm 计算节点上的借卡（ADR 0075），只经 `scontrol`、`squeue`、`sbatch`、`scancel`、`slurmd -G`：`holders.go` 把本机其他作业的卡报为平台外占用，`leaser.go` 为实例提交占位作业 `gpuworks-hold-<实例>`、按作业的 `IDX` 读出借到的卡（实现 `engine.CardLeaser`），`sweep.go` 归还空闲的卡、发现被外部结束的作业，`devices.go` 把 Slurm 的设备位置经 `/proc/driver/nvidia` 的设备 minor 对到卡。`settings.go` 是集群条目下发的设置（占位作业参数、空闲归还、排队超时、记账账号）及运行中更新，`enroll.go` 用集群接入令牌换节点身份（身份文件与回退规则同 Kubernetes），`report.go` 定期上报本集群的 GPU 节点（`sinfo`）并取回最新设置；登记与上报的报文形状和上报间隔在 `proto/slurm_agent.go`，server 的 dto 直接用它们，`integrationtest/slurm` 用真实 server 跑一遍登记与上报。由 `app/slurm_node.go` 在认出 Slurm 时接上。
  - `runtime/hostproc`：macOS 的 `host` driver（ADR 0044）。镜像是 darwin 环境包（OCI 镜像，用 `runtime/udocker/native` 的镜像库拉取与解包），引擎作为宿主进程组运行，`launch.go` 把容器形态的 spec（挂载、包内路径）翻译成宿主路径；`SupportedOn` 是它只在 macOS 可用的唯一判定。环境包由 `build/host-envs` 构建。
  - `runtime/procgroup`：不经守护进程管理的工作负载（hostproc 引擎、runveil 的 PRoot）的 pid/退出码记录、回收与整组停止，agent 重启后仍能找到它们。
  - `runtime/runveil`：udocker CLI 的薄替代（叶子包）。按 udocker P1 语义从 `UDOCKER_DIR/containers/<name>` 构造 patched PRoot 的 argv/env、生成 passwd/group、移植 `setup --nvidia`；udocker driver 默认用它启动/exec/终端/删除容器（`GPUWORKS_UDOCKER_LAUNCHER=udocker` 恢复 CLI 启动器）。udocker CLI 的供给与调用集中在 `runtime/udocker/cli.go`，runveil 下按需才供给；镜像拉取/导入/导出/创建/元数据在 `runtime/udocker/native`。`runveilcli` 是 `gpuworks-agent runveil ps/images/load/exec/logs`，直接读写 driver 的磁盘状态，不经过 agent。
- `engine` / `collector` / `dgpucache` / `sysinfo`：引擎生命周期（含 per-backend dGPU 注入器 `partition_{nvidia,ascend,ppu}.go`，按 backend ID 注册分发；进入 running 后的容器存活检查 `liveness.go`）、指标采集、libvgpu 共享区 cache 解析（dGPU 利用率上报）、系统信息（linux build tag + darwin stub）。
- `hostident`：主机的固件系统 UUID（Linux 读 DMI `product_uuid`，macOS 经 `ioreg` 读 `IOPlatformUUID`），每进程读一次，由 conn 放进 hello 的 `host_system_uuid`。
- `apps` / `sandboxapi`：节点上的应用实例（平台不自建的工具所用的长期运行容器），agent 不认识任何具体应用。`apps.Manager` 拥有全部应用状态与锁，每个实例一个 worker：按 server 下发的候选经节点的 `imagepull` 拉取镜像，在存储根内解析并创建挂载目录（0775，解析到存储外即拒绝），以 `gwapp-<id>` 在主机网络运行并打代次标签，有 `HealthPath` 时 HTTP 探活、否则 TCP 探 `WebPort`，退出后退避重建，agent 重启后接管同代次的容器，上报 `status.app`（失败码 `APP_*`）；每个实例在 `127.0.0.1:<GatewayPort>` 有节点本地网关端点，每个连接经数据通道上的 `gateway` 流送到 server（数据通道未连上时有限等待，不回退 ctrl）。实例孤儿清理不碰 `gwapp-` 容器，应用孤儿清理只删 `gwapp-` 容器。Manager 由 `app` 的装配根持有，不在 `NodeRuntime` 上；连接经 `conn.Apps` 调它。`sandboxapi` 给要求沙箱的应用一个受限的 Docker API socket（白名单调用、改写创建参数、只见自己的容器、数量上限、镜像经节点拉取），只在 docker 且守护进程 socket 在本地时提供。任务执行（`proto.AppJobRun`）也由 `apps.Manager` 运行，各有自己的 worker 与锁（`jobs.go`）：每个执行在节点上一个 `gwjob-<id>` 容器（跨节点执行的 rank 为 `gwjob-<id>-r<rank>`）、只建一次（已存在即接管、已退出即上报、建过却消失即 `APP_JOB_CONTAINER_LOST`，状态目录里有记着容器名的建过标记），应用与任务容器带 `gpuworks.state-dir` 标签，孤儿清理跳过别的 agent 的容器，设备经 `Config.GrantDevices`（引擎的 `GrantDevices`）注入，退出码即结果，取消是 `runtime.Signaler` 的 SIGTERM、宽限期、SIGKILL；`Manager.JobCards` 是执行占着的卡，装配根交给卡占用（`app/app_job_cards.go`），使任务进程不被当作平台之外的。跨节点执行的一个 rank（`AppJobRun.Ranks` 大于 1，能力 `apps.jobs.ranks`）在 `WaitForRanks` 为真时只拉镜像、上报 `ready` 并等待，收到不再等待的 body 才建容器；容器的 `ShmBytes` 与计算网络的 `DockerArgs` 照 server 下发的给。任务的结果文件（`job_result.go`）：给每次执行一个目录挂进容器并设 `GPUWORKS_RESULT_FILE`，容器退出后只读常规文件、有界地随最终状态上报；`Privileged` 只交给能运行特权容器的运行时（`runtime.SupportsPrivileged`），否则以 `APP_PRIVILEGED_UNSUPPORTED` 失败，特权任务的卡可见性变量经引擎的 `GrantDevices` 按看得到宿主机设备的视图取宿主机的编号。`job_extras.go`（能力 `apps.jobs.endpoint`、`apps.jobs.models`）：执行的节点本地端点（以执行 ID 开 `gateway` 流）、模型的只读挂载、进度文件（`GPUWORKS_PROGRESS_FILE`，按修改时间至多每 5 秒读一次、变了才上报），以及退出后把容器日志的最后 10 MiB 存进状态目录、记下结局再删容器（重启后找不到容器时上报存下的结局，日志路由读存下的日志，孤儿清理带上这些文件）。 工作空间（`proto.AppWorkspace`，能力 `apps.workspaces`、`apps.workspaces.snapshots`）由 `apps.Manager` 里自带锁与 worker 的所有者运行（`workspaces.go`、`workspace_worker.go`、`workspace_workload.go`、`workspace_snapshot.go`）：`gwws-<ID>` 容器每一代只建一次、之后只启停，绑定序号变了时提交可写层再重建（重新绑定），建过却不见了即 `WORKSPACE_CONTAINER_LOST`，端口经 `runtime` 的按主机端口发布在回环地址上，快照经 `runtime.Committer` 并有大小上限；孤儿清理从不删除 `gwws-` 容器，`Manager.JobCards` 也包括运行中的工作空间的卡。
- `imagepull`：按 server 下发的整条候选依次拉取（`image.pull.candidates` 能力），下载阶段 3 分钟无新增字节判定卡住并换下一个（只认带层 key 的字节计数；只按粗步长显示字节的层按 `StallMinRate` 放宽时限；解包阶段不判；下载持续低于 `CrawlMinRate` 满 `CrawlWindow` 且后面还有候选时同样换下一个，最后一个候选与粗步长层不判），driver 读不懂运行时的进度输出时发 `runtime.PullLineUnreadable`，这次拉取不再判卡住；driver 自造的进度行一律用 `runtime.PullLine*` 构造（`pull_lines.go`，与解析器的契约测试见 `imagepull/pull_lines_contract_test.go`），单候选含解包最多 60 分钟，拉到后在本地 tag 回原名；镜像仓库凭据写临时 `DOCKER_CONFIG`，拉完删除。
- `connbudget`：叶子包（仅标准库），连接预算（[ADR 0056](../adr/0056-image-pull-connection-budget.md)）。`Hosts` 按上游地址（仓库 host、代理）各给一个 `Pool`，一次下载是 `Session`，每个请求先取 `Lease`；session 按自己的吞吐自适应连接数（从起点加倍、收益不足退回），429/503、拒绝连接与连续重置时减半，遵守 `Retry-After`（上游级暂停，所有 session 共同等待）；`Lease.Observe` 按同一 session 内兄弟连接的中位数与自身峰值判断「爬行连接」，每窗口最多换一半。当前只有 `runtime/udocker/native` 的镜像层下载使用（`budget.go`），模型下载可复用。
- `modelfetch`：按 server 下发的候选逐个下载模型文件（ADR 0050）：任何错误状态与连接错误使地址冷却 30 分钟（与镜像共用）、5 分钟无数据为卡住且连续 2 次换下一个、有后续候选的地址最多重试 6 次（最后一个 16 次）、版本固定为 commit 时换地址续传；站点凭据只在 https 同 host 发送。
- `registryprobe`：探测仓库 `https://<host>/v2/`（5 秒超时、缓存 30 分钟，走拉取同一代理），对镜像自己的副本按可达性和延迟排序，并记失败 / 卡住端点的 30 分钟冷却。
- `dockerproxy`：docker 节点的代理管理，把节点代理写进 `docker.service.d/zz-gpuworks-proxy.conf` 并 `daemon-reload`（不重启），上报 dockerd 实际代理、权限与是否生效。
- `probe`：行为级 dGPU 探测（与真实实例相同的注入 builder，quota 容器探测）。
- `terminal`：pty 终端服务（host pty linux build tag / container exec），走 proto 终端帧协议。
- `storagemount`：叶子包，让一个存储在本节点可用并上报状态：NFS 挂载（可注入的 `mount` 命令，不经 shell）、mountinfo 解析、挂载选项白名单、按存储单飞的有时限文件系统调用（挂死的 NFS 报 `unresponsive` 而不堆积）、试挂、控制面心跳文件。
- `modelscan`：叶子包，"已完成的模型目录"校验的唯一产地（`ValidateModelDir`：可读、有非空文件、无未完成下载，不认任何布局——布局归推理模板所选引擎；完成标记名），以及共享存储的扫描（发现期按 config.json/Mistral 布局启发式识别、身份判定、未下载完痕迹、跳过原因、分页）。
- `download` / `modelsync`：可续传多连接限速 HTTP 下载（HF/ModelScope）与节点间认证直传（server 只协调端点与一次性凭据，不中转模型字节）。`download.Retryable` 是 agent 判断一次 HTTP 请求失败能否对同一地址重试的唯一规则（模型列文件、模型文件、镜像归档共用，预算 `download_status_classifiers_outside_download` 守护）。
- `netinfo` / `perftest`：网卡清单（sysfs，只读不起进程）、引擎端口范围内的主机 TCP listener（netlink sock_diag，内核只回 LISTEN socket，供调度避让）与 RDMA 带宽测试：`perftest` 运行 `ib_write_bw`，先用宿主机的，没有时解出 `assets` 内置的一份（`locate.go`），按 rail 返回带原因码的结果。
- `hostsim` / `simulate`：体验环境的模拟节点。`hostsim` 是叶子包，是「代表另一台机器的节点」的唯一策略：替代真实主机上报的主机信息、主机指标与引擎端口占用，拒绝会碰到真实主机的一切（终端、节点目录外的文件、非本节点引擎的端口、存储、镜像与模型传输、升级、评测发压、模型下载）；每个 RPC 与流类型都在 `rules.go` 显式分类，proto 新增一种而未分类时测试失败、运行时默认拒绝。真实节点的 `*hostsim.Host` 为 nil，所有方法原样放行，主线路径各只有一次调用、不感知模拟。`simulate` 提供模拟的卡、运行时（不起容器，向体验环境的引擎宿主认领端口）与该机器的 `hostsim.Host`，只由 `GPUWORKS_SIMULATED_NODE` 且父进程为写入它的体验环境时启用。

## 共享库（`pkg/` 与 `internal/` 顶层）

`pkg/`：

- `estimate`（显存估算用的模型侧硬件事实，见上）、
- `modelconfig`（HF 布局 config.json → KV 估算用归一化结构，不绑定 HF/ModelScope 任一提供方）、
- `topoparse`（NVIDIA/昇腾/PPU/昆仑芯/海光拓扑解析）、
- `enginelog`（引擎日志方言解析与校准，内置 vllm/sglang dialect；原 vllmlog 已并入）、
- `safetensors`（解析 safetensors 元数据，计算模型权重大小）、
- `modelrepo`（HF/ModelScope 仓库列举解析，server+agent 共享，支持 `BaseURL` 与带凭据的请求）、
- `httpproxy`（代理选择与 `no_proxy` 的 Go `NO_PROXY` 语义，server+agent 共用）、
- `bench`（评测字典与执行：dataset/loadgen/metrics/report/search；`search.Document` 是 Run 的 search 列的具名类型）、
- `catalogasset`（目录随带运行时资产校验解包）、
- `localization`（BCP 47 wire 文本类型）、
- `pathtrust`（特权步骤依赖一个路径前的检查：目录及其各级上级是否只有可信属主与可信组能改，路径上有没有 POSIX ACL；结果带类型，可信的属主 uid 与组 gid 由调用方给；只依赖标准库与 `golang.org/x/sys/unix`，`internal/securefile` 与 `internal/server/selfinstall` 用它，仓库外构建的模块也用它而不复制，见[扩展](extensions.md#路径信任检查pkgpathtrust)）、
- `extapi`（插件与 server 之间的线格式：包清单、发布者证书、信任更新与吊销列表、签名信封与规范 JSON、gwx/1 握手与错误、状态推送信封与首批五种推送表的行，以及持久化版本标记比较；是只用标准库的独立公开模块，根 `go.mod` 用 `replace` 指向它，`make test-extapi` 跑它的测试；`testdata/golden` 冻结线格式，已发布的黄金文件只增不改）。

`internal/` 顶层共享：

- `proto`（控制面协议；节点间复制的目标节点上报失败所带的原因码只有一份列表 `PeerTargetCauseCodes()`（`peer_transfer_target.go`），`IsPeerTargetErrorCode` 由它加上兜底码 `PEER_TRANSFER_FAILED` 得出，server 的 `messages` 与 `store` 认目标侧的码都从这里取；要让 server 认一个新的目标侧码，只加进这份列表）、
- `engines`（引擎名唯一产地，纯叶子无依赖：`VLLM`/`SGLang`/`Callable`，`Callable` 承载目录自带的 Serve Adapter、无日志方言与参数字典，需要方言/字典时用 `DialectNames()` 而非 `Names()`；`deploy` 再导出为 `EngineVLLM`/`EngineSGLang`/`DefaultEngine`，因为 `modelmeta` 经 `inferenceapi` 被 `deploy` 依赖、agent 又不能依赖 server，两侧只能共用这个叶子包）、
- `logging`（server+agent 共用的按大小轮转文件日志，`--log-file`/`--log-max-size`/`--log-keep`）、
- `stallwatch`（server+agent 共用的卡顿记录：日志写入或存储操作等待过久时取下全部 goroutine 堆栈写成报告，无本仓库依赖）、
- `logthrottle`（server+agent 共用的相同日志限频：同一类记录每 30 秒限量写入，其余计数后补一条汇总）、
- `logtext`（server+agent 共用的容器输出切行：按终端语义只保留一行中最后一个 `\r` 之后的内容，进度条重绘只剩最终一帧；超长行截断而不让日志流因 `ErrTooLong` 中断）、
- `debuglog`（限时限量的调试会话：会话期间把 debug 及以上的记录另写一个文件，进程本身的日志级别不变）、
- `accelerator`（dGPU 后端注册表 + **vendor 身份唯一产地**：`VendorNVIDIA/AMD/Ascend/PPU/Hygon` 常量、`NormalizeVendor`/`VendorKey`/`FrameworkVendor`/`InferVendor`/`KnownVendors`/`RequiresVendorCatalogImage`/`IsDomestic`，以及加速卡自带网口的能力 `CardNetworkOf`（rail 命名、集合通信库要的环境变量、容器要的主机文件）、加速卡健康词汇（`health.go`：正常/告警/故障三级、稳定的发现码、取证行 `FormatHealthEvidence`/`ParseHealthEvidence`，`health_guide.go`：按厂商+码+BDF 派生取证/复核/处理命令 `HealthGuideFor`），server+agent 共享，新增后端必须显式改这里）、
- `assets`（内嵌原生资产：libvgpu、partition probe、ib_write_bw 等）、
- `commandlog`（外部命令脱敏日志）、
- `templateprobe`（推理模板 L1/L2/L3 校验核心）、
- `testenv` / `integrationtest`（进程内集成测试 harness；`testenv.NewWithExtensions` 带扩展模块启动，`testenv/extmodule` 是各扩展点对假模块的契约测试，`testenv/extsign` 生成测试用的根密钥、发布者证书、信任更新与签名插件包）、
- `benchrun`（一次评测 Run 的执行：预热、按 search 文档逐点闭环/开环发压、把点位结果编成 `status.benchmark` 协议；server 发压、agent 发压与 `gpuworks-agent bench` 共用，两侧只提供状态、警告与逐请求明细的去处）、
- `platformmetrics`（平台自身序列的词表：GPU、dGPU、节点、网络、KV 缓存盘、评测与网关运营指标的名字、单位、label 与含义，与推理词表 `inferencemetrics` 并列，共同构成 `GET /api/v1/monitor/metrics` 的指标目录；纯叶子，agent 与 server 共用；`TestEveryMetricLiteralIsRegistered` 扫描 agent、server 与 UI 源码，要求出现的每个指标名都已登记）、
- `agentconf`（agent 启动配置的唯一定义，叶子包：`<state>/gpuworks-agent.conf` 的字段、校验、读写、默认监听地址 `DefaultListen`，以及供所有脚本读取主机上 agent 配置的 shell 函数 `ShellFuncs`，同时识别较早安装的命令行形式；agent 的 `configure`/`run`/`smoke`/`upgrade` 与 server 的安装、预检查、卸载、带外恢复共用，见 [ADR 0051](../adr/0051-agent-launch-configuration-file.md)）、
- `hwident`（硬件身份加盐的唯一产地：原始序列号或 UUID 变成按调用方盐不同的摘要与原始值的最后 4 个字符；节点身份、管理 server 的主机身份与诊断信息收集共用；纯叶子，agent 也可以用）、
- `appspec`（应用格式的唯一读法：解析与校验应用目录里的 compose 文件、只认 `${NAME}`/`${NAME:-默认值}` 的变量插值、平台变量与任务参数的交叉检查，以及按平台取值与任务参数做替换的 `Resolve`；常驻服务给其他应用的 `api`、`web.pages` 与 `calls` 在 `apis.go` 读出，页面参数沿用任务参数的声明与检查（`Page.Query`）；所有问题一次报全，每个带码与 YAML 路径；纯叶子，只依赖 `yaml.v3`，`gpuworks app lint` 用它，格式见[应用格式](../reference/app-format.md)；`permissions.go` 从文件读出权限清单，`result.go` 校验任务的结果文件，`version.go` 读版本、平台版本要求与 server 自己的发行号，`Lint` 是带调用方给的厂商清单的 `Parse`）、`appindex`（[应用索引](../reference/app-index.md)：`index.json` 的读写与校验、索引包、从应用目录生成索引的 `Build`、`apps.lock` 与内嵌快照的核对；叶子，只依赖 `appspec`，`gpuworks app index` 与 server 共用）、
- `launchd`（Mac agent 的 launchd 任务唯一产地：label、plist 位置、plist 编解码，以及 `install-service`/`uninstall` 用的安装与移除序列；纯叶子，agent 安装、server 查找已有 agent 共用）、
- `version`（server 与 agent 共用的构建版本、提交、构建时间与发布渠道）、
- `experience`（`gpuworks experience` 进程：一个带 guard 的控制台、模拟节点 fleet、为所有模拟实例应答的引擎宿主、离线 HF 仓库、种子数据与持续的轻量流量；guard 按路由器自己的路由模式判断请求，写默认拒绝，读默认放行但沿用 `aihelper` 不可读的路由一律拒绝）、
- `parentwatch`（父进程消失即结束子进程的工作，体验环境与其模拟节点共用）。

## 第一方应用

第一方应用（`acceptance`、`evalscope`、`examples/hello`）在单独的应用仓库 gpuworks-app-references 里，各自构建、测试、发布（[ADR 0152](../adr/0152-app-versions-indexes-and-the-apps-repository.md)）；平台仓库不再有 `apps/`（`make check-architecture` 守护）。平台里与它们有关的只有：

- `internal/server/appsnapshot`：生成的内嵌应用索引（`index/`，每个内置应用一个版本），由根目录的 `apps.lock` 钉住，测试核对两者一致；`make apps-snapshot APPS_REPO=../gpuworks-app-references`（`scripts/appsnapshot`）重新生成。只依赖标准库。
- `scripts/apps-repo/extract.sh`：从仍有 `apps/` 的检出（`--apps`）与平台的契约文件（`--platform`）重新生成应用仓库的目录树，可重复执行；`overlay/` 是应用仓库自己的文件（README、Makefile、CI 草稿、各模块的 `go.mod`、`sdk/go` 的契约核对）。
- 平台的契约：身份头的黄金向量 `internal/server/appentry/testdata/identity_golden.json`（`appentry` 的测试核对它就是平台签出的）、结果文件的 `docs/reference/app-result.schema.json`；应用仓库存副本并核对校验和。

## 辅助 cmd

- `cmd/gpuworks-dist`：发布通道目录树的生成与核对（`assemble` 签名索引、`verify` 逐源读回、`newer` 防乱序、`prune` 挑旧版本），由 `scripts/publish_dist.sh` / `make dist-publish` 与 CI `release-publish` 调用；上传用 rclone，本工具不持有存储凭据。
- `cmd/gpuworks-image-manifest`：从 gpuworks-runner 构建矩阵生成系统镜像目录 manifest（即内嵌种子 `imagecatalog/catalog-seed.json`，随发布进入发布通道），由 `make image-manifest` / `make image-manifest-verify` 调用；每个版本的 `registry_sources` 由 pullref 出厂改写规则推出，镜像仓清单只在 `pullref` 定义。
- `cmd/template-probe`：推理模板目录 L1/L2/L3 校验 CLI（`l1|l2-command|l3|classify|alignment|calibrate`），面向目录维护者与 CI。
- `cmd/gpuworks-catalog-model-config`：从 spec 声明的仓库拉真实 config.json，回填推理目录包的 `model_config`（估算子集），使部署期不需再取远端；gated 仓库需 `HF_TOKEN`，读不到的走 `fallback-sources.json`。默认只报告，`-write` 才落盘。

## 测试资产（`test/`）

- `l2/`（`-tags=multiproc`，真实 server/agent 二进制多进程）、
- `l3/`（`-tags=docker`，容器级）、
- `l4/`（`-tags=cloudgpu,<provider>`，云/真机；`l4/cmd/` 含 `cleanup-leaked`、`prepare-compshare-golden`、`prepare-aliyun-golden`、`ascend-nerdctl-verify`）、
- `fake-engine/` / `fake-model/`（fake 引擎镜像与 tiny 模型）、
- `fake-modelhub/` / `fake-digitalocean/`（真机测试用的独立进程：Hugging Face/ModelScope 镜像站与 DigitalOcean API 的 fake，后者的实现在 `internal/testenv/fakedigitalocean`、Go 测试可在进程内启动；不进发布包）、
- `ocifixture`（确定性合成 OCI 镜像，覆盖硬链接/软链接/whiteout/opaque dir/大 layer 等 Dockerfile 表达不了的边界）、
- `runtime-wrapper-*`（runtime 包装镜像）、
- `e2e/`（Playwright Python 脚本，真 Chrome 跑 Playground/推理目录验收，只属于显式 gpu3/L4 job，不进离线 suite）。

## 前端（`ui/`）

React + Vite，构建产物输出到 `internal/server/webui/dist` 被 server `go:embed`。参数字典由 server `/engines` 下发，**不硬编码进前端**。i18n：`ui/src/i18n/`（en/zh locales）+ `ui/i18n/`（glossary、review 状态），`make i18n-check` 是 `make ui` 的前置。
