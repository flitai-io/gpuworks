# 云端 Agent 插件运维

当前 `gwx/1` 构建见 [GWX 部署说明](GWX.md)。下文记录 0.3.2 版的接口与验收。

这是独立 Go module `gpuworks.ai/cloud-agent`。GPUWorks 核心只负责通用包管理、进程监督、隔离的管理页面和受限模型能力；本模块负责账户、工作空间、CubeSandbox 与 Agent 适配（默认 Hermes，可保留 OpenClaw 工作空间）。核心构建不需要导入本模块。

## 标准接口与边界

- 宿主与插件通过私有 HTTP-over-UDS 通信，使用 `gpuworks.plugin/v1`。健康检查是 `GET /v1/health`，ID、版本必须匹配包 manifest。启动环境变量与完整包约定见[通用插件协议](../../docs/dev/plugin-protocol.md)。
- CubeSandbox 使用固定版本的官方 Go SDK、公开 CubeAPI 与 envd 接口；不依赖 CubeOps 私有路由或源码覆盖。Hermes 使用公开 `/v1/runs`、任务状态、事件、取消和会话接口；OpenClaw 使用 Gateway `/v1/responses`。每个工作空间持久保存 Agent 类型，不会用新的默认值重新解释旧会话。
- 模型目录来自宿主 `GET /v1/models`。推理经过工作空间 broker，再进入宿主固定部署接口 `/v1/deployments/{id}/chat/completions`；每次校验实例 epoch。用户不能指定任意上游 URL，也不会获得核心管理凭据。
- 管理页面在 opaque-origin iframe 中运行，通过 MessageChannel 访问插件管理 API。用户门户是独立 TCP 服务，登录入口由可信宿主外壳提供；不授予 iframe 弹窗或管理 origin 权限。

## 0.2 持久 Harness 层

此次参考 [Kimi Hosted Agents 总览](https://platform.kimi.com/docs/hosted-agents/overview)、[快速开始](https://platform.kimi.com/docs/hosted-agents/quickstart)和[事件流](https://platform.kimi.com/docs/hosted-agents/event-stream)中的职责分离：应用入口、持久会话与执行事件、Agent 适配、执行环境、模型服务分别管理。这里只复用架构思想，不调用 Kimi 模型或承诺其全部平台能力。

门户提交 `POST /api/v1/workspaces/{id}/runs`，携带 `Idempotency-Key` 和 `{"message":"…"}`。输入、用户消息、queued 任务和 run.accepted 事件在一个 SQLite 事务中持久化，然后返回 202。相同工作空间内同 key/同输入返回原任务；同 key/不同输入返回 409。每个工作空间最多一个 queued/running/unknown 任务。用户注销只撤销观察权限；已接受的任务继续执行。禁用账户会阻止尚未派发的任务，broker 也会检查账户权限。

`internal/harness` 不依赖 HTTP、Cube 或 OpenClaw。进程级 Runner 持有任务执行：共享任务所有权 → 准备运行时 → queued→running CAS → 调用 Agent → 事务提交终态与助手消息。容量不足保留 queued，分页扫描避免队头长期阻挡其他任务。进程重启仅接续 queued；running/unknown 交给精确 run ID 的恢复逻辑，绝不盲目重派可能已产生副作用的工具调用。

`GET /api/v1/workspaces/{id}/events` 提供有界分页；`GET .../events/stream` 使用 SSE，按 `after` 或 `Last-Event-ID` 续传。游标由插件长期密钥签名并绑定账户与工作空间，和原生 run ID 分离。客户端按游标去重；订阅、重连、状态轮询不唤醒沙箱。用户进入工作空间时，只读取持久历史、附件和事件；发送任务后才申请运行环境，提交不等待冷启动。旧 `/chat` 保留为同一日志的流式兼容观察者。

事件包括 run.accepted、run.started、agent.run.bound、agent.message.delta、run.completed/failed/unknown。正文片段先写日志再展示；单事件最多 64 KiB，每个任务最多 8192 条/16 MiB，预留 unknown 和最终确认事件空间；输入最多 1 MiB，助手投影最多 8 MiB。SSE 单连接最多 90 秒/200 事件/1 MiB，客户端自动续传。数据库不会编造升级前任务的历史事件。升级自动添加 schema 5 表，保留原账户、任务、模型快照、租约和持久卷。

这保证“提交意图持久化”和“观察可恢复”，**不等于外部工具副作用恰好执行一次**。执行中断时如果无法确认原生结果，会保持 unknown 和资源租约。OpenClaw 的成功缓存、节点持久卷和归档限制仍适用。版本化 Agent 定义、项目级 RBAC/Vault、工具审批、多 Agent 协作、上下文压缩策略、Hook 和全局配额是后续独立扩展；本版没有将它们伪装为已实现功能。

## 构建、安装和配置

需要从空白运行节点完全离线部署 CubeSandbox＋Hermes 时，使用
[完整离线分发包](offline/README.md)。下文约 9 MiB 的插件 tar.gz 只包含
控制端插件程序，不能替代运行时镜像、虚拟化和系统依赖。完整分发包携带
这些资源，由包内安装器准备独立 VM，再调用 GPUWorks 标准插件 API 加载；
模型继续使用宿主管理的已有本地部署。

在授权 Linux 构建环境中，使用 `go.mod` 要求的工具链和受限的构建资源，从本目录执行：

```sh
mkdir -p dist
CGO_ENABLED=0 go build -trimpath -o dist/cloud-agent ./cmd/cloud-agent
python3 scripts/package.py dist/cloud-agent dist/cloud-agent-0.3.2.tar.gz
```

打包脚本计算二进制摘要并生成 manifest；已有输出不会被覆盖。仅安装可信发布者的包，摘要不证明发布者身份。包版本必须与插件健康响应一致。管理员在“设置 → 集成 → 插件 → 添加插件”上传 tar.gz，再启用。成功健康握手后，“云端 Agent”菜单出现在评测之后。宿主显示“运行中”只表示插件进程就绪；尚未配置 Cube 节点时，插件页面会要求完成配置。

首版每个插件实例配置一个标准 Cube 执行节点，需要：

- Cube API URL/API Key、默认 Agent 对应的模板 ID、必要的 CubeProxy 地址与端口；Hermes 还需登记兼容清单 SHA-256。已有 OpenClaw 工作空间保留原模板。
- 稳定的节点 ID/名称、声明的 CPU/内存容量及空闲保存时间。默认沙箱模板必须实际报告 **2 CPU / 2048 MiB**，不符合时保留资源并报错。
- 沙箱内部可访问的 broker URL；它是插件门户服务地址，不是模型端点。配置验证通过不等于沙箱内网络已经验证。

插件默认门户监听 `0.0.0.0:28842`，包 manifest 声明 `portal.port=28842`、`path=/`。宿主登录链接沿用控制端协议和主机名，只替换端口。首版直接入口适用于控制端和门户均为 HTTP 的拓扑；HTTPS、不同外部域名或端口映射必须明确配置和验证反向代理，不能把 HTTP 监听当作已有 TLS。

不同端口隔离浏览器 origin，**不隔离 Cookie**。需要 Cookie 隔离时使用不同主机名，并明确门户 `origin` 与 `secure_cookie`；反向代理需保留实际来源约束。更改监听地址时，必须同时核对门户入口、broker 可达地址和安全配置，不能只修改一个端口。

## 状态、恢复与停用

宿主的插件状态目录位于其数据目录下的 `plugins/state/cloud-agent`。其中包含账户/会话/工作空间/任务/租约数据库、`config.json`、`secret` 及归档等插件状态；配置和 secret 含敏感信息，不进入代码仓库或公开证据。Cube 命名持久卷分别保存 Hermes 或 OpenClaw 会话、认证状态与用户文件，不能只备份控制端数据库。

成果归档通过标准 Files/ReadFile 接口保存可见普通文件，最多 64 个文件、总计 16 MiB、单文件 8 MiB、目录深度 4；不归档隐藏目录、Agent 私有配置或保留的 `/workspace/uploads` 输入目录。上传文件有独立持久收据和下载接口，不重复占用成果归档预算。归档按 owner/workspace/task 原子提交 manifest 与 SHA-256，任务的 archive_state/error 单独记录，下载已归档成果不会唤醒 paused 沙箱。界面数据库历史是最近 1000 条且最多 4 MiB 的投影；全量数据库导出按每页 16 条读取。原生会话导出来自官方 Gateway chat.history，是近期投影，不冒充原生全量历史。

备份应包含一致性的 SQLite 数据、配置、secret 和对应持久卷。不要在运行中只复制主 `.db` 而忽略 WAL 一致性。secret 参与卷名与凭据推导，丢失或替换会破坏原数据的关联。宿主的 token/service/invocation 是运行绑定记录，不能作为跨机器直接恢复的长期凭据。

异常进程退出后的任务收敛依赖持久化的精确 Gateway run ID，以及固定 OpenClaw **2026.5.7** 的 `agent.wait` 成功缓存（10 分钟）。仅匹配 runId、status=ok 且有有效 endedAt 时确认完成；无 ID、缓存丢失/过期、缺少结束时间或不明确错误保持 unknown，不据此回收资源。该机制不保证任意时长故障后都能自动恢复。当前不会拿近期历史中的“最新助手回复”猜补某个任务的正文，原生历史导出仍独立保留。

标准接口依据固定版本源码：[OpenResponses 将 response ID 作为 run ID](https://github.com/openclaw/openclaw/blob/v2026.5.7/src/gateway/openresponses-http.ts#L920)、[agent.wait 响应](https://github.com/openclaw/openclaw/blob/v2026.5.7/src/gateway/server-methods/agent.ts#L1489)、[成功缓存与重试错误处理](https://github.com/openclaw/openclaw/blob/v2026.5.7/src/gateway/server-methods/agent-job.ts#L2)。接口源码和 fixture 不等同于模板实测；仍需真实 Portal 任务后核对该 run ID 的成功终态，并单独验证异常退出后的自动恢复。

正常空闲回收先检查任务与运行时状态，执行保存，再独立确认 Cube paused 状态；确认后才更新租约为 stopped。暂停不删除账户、工作空间或持久卷。创建结果未知、任务未知、保存失败或所有权不符时，保留原操作标识和资源，不盲目重建或删除。

宿主使用有内存、交换、CPU、任务数和停止期限约束的 systemd service 管理插件。停用前请求 drain；有在途/未知任务或保存失败时拒绝停用。控制端退出若不能安全 drain，会保留插件 service。重新启动后，宿主通过排他锁、确切 unit、InvocationID、manifest 摘要及健康身份接管原进程，避免重复启动。已安全停止的启用插件会按记录重新启动。

升级需要先安全停用、移除旧包、安装新包并启用；移除包不删除状态目录。同一节点仅轮换 Cube API 凭据时，先等待全部租约停止且无执行中或未知任务；只提交新凭据，其他配置保持不变。候选凭据必须通过原沙箱 ID、所属账户和工作空间的只读核验后才会替换，失败保留原配置。已有工作空间保留原模型和执行节点绑定，不自动迁移到新部署或另一节点。遇到绑定变化，先核对实例与租约，再决定显式迁移。

启动诊断查看插件状态错误与状态目录下的启动器 `process.log`；插件自身 stdout/stderr 进入其确切 systemd unit journal。不要按通用进程名批量终止服务，也不要把宿主 Docker 或业务容器当作插件临时环境。

## 首版限制与真实验收

首版是单 Cube 节点配置，不提供跨节点调度、自动故障转移或工作空间自动迁移。模板容量、节点容量、空闲策略和沙箱网络均需按实际环境核对。运行时准备与独立 VM/network namespace 的安全要求见 [runtime/README.md](runtime/README.md)；禁止在共享宿主网络命名空间启动第二个 dockerd。

验收必须分别保存请求、响应、持久化状态和实际运行时证据：

1. 通过真实管理会话安装、启用插件，检查 manifest/版本、唯一 iframe CSP 和管理来源隔离；点击可信门户入口完成注册、登录，并验证不同账户不能访问对方工作空间。
2. 记录真实模型来源、revision、量化与 dtype 事实；从门户创建并唤醒工作空间，经过实际 OpenClaw 工具调用与宿主绑定推理，核对流式返回、任务状态和用户文件。
3. 空闲保存后确认 Cube paused、对应 MicroVM/CubeShim 进程和 cgroup 已释放；再次唤醒后检查同一工作空间、会话历史与文件仍在。
4. 覆盖断流、取消未确认、创建结果未知、保存失败和实例 epoch 变化，确认不伪报成功、不误回收活跃资源。
5. 分别验证安全 drain 后的恢复，以及活跃任务不能 drain 时控制端重启接管原 service；对比重启前后 unit/InvocationID，确认没有重复实例。
6. 对安装、运行与清理前后的宿主桥、路由、防火墙链顺序和既有服务连通性留证，只清理本轮确切拥有的资源。

单元测试、fixture、核心模型直接推理成功或网页能打开，都不能替代上述真实端到端验收。本 README 描述操作与验收方法，不宣称尚未完成的 E2E 已通过。


## 工具响应兼容模式

`buffer_tool_responses` 默认关闭，可在独立插件管理页面勾选并保存。该选项原子热更新，不重建生命周期对象或已有工作空间。

开启后，仅对带非空 `tools` 且 `stream=true` 的推理请求使用标准上游 `stream=false`，移除不适用于完整响应的 `stream_options`。收到有界完整 ChatCompletion 后，将原始 content、reasoning、tool_calls（含完整参数和 index）、finish_reason 及按原请求需要的 usage 转成标准 SSE；不拆字，也不制造逐 token 时间。普通文本和关闭此选项的请求仍保留原生流式响应。

代价是工具调用的首个可见片段需要等待本次完整生成结束，期间工作台仍显示任务执行状态。单次完整响应上限 8 MiB；非 200 上游保留原 HTTP 状态、有界错误 body 和 Content-Type；200 响应缺少 choices、畸形或超限时在 SSE headers 发送前返回 502，不发送成功 DONE。该兼容层不修改推理引擎源码，也不改变固定的模型、权重、量化或部署绑定。

OpenClaw 适配器保留 Host 的实际模型窗口及不可变工作空间快照；16k 部署的任务输出预算限制为 2048，Agent 有效上下文另预留 512 token（实际窗口 16384 时为 15872），用于模型模板和上下文估算差异。已有会话在正常保存、恢复时应用标准 Gateway 配置，不更换模型或清除历史。


### 持久任务与进度接口（0.2）

统一工作台通过 `POST /api/v1/workspaces/{id}/runs` 提交 `{"message":"..."}`，要求一个 1–128 字节可见 ASCII 的 `Idempotency-Key`。服务端完成持久入队即返回 `202 {task,created}`，准备沙箱和推理由执行器随后处理。同工作空间的同键同输入返回原任务，同键不同输入返回 409。未知执行结果保留待确认，不能通过重试键宣称外部工具副作用可以自动恢复或恰好执行一次。

`GET .../events?after=<cursor>&limit=100` 返回 `{events,cursor,has_more}`，事件含不透明字符串 `id`、`task_id`、`type`、`data`、`created_at`。`GET .../events/stream` 使用 SSE 的 `event: run`，支持 `after` 或 `Last-Event-ID`；二者冲突、游标篡改、错工作空间或超出当前历史均返回 400。客户端原样保存游标，不解析序号或加一。分页最多 200 条且响应有界；SSE 最长 90 秒、200 条或 1 MiB 后结束，可携最后游标继续订阅。每批重查登录状态，注销会终止订阅。

事件和状态查询只读存储，不访问运行时或唤醒沙箱。用户打开工作空间时，界面读取持久历史并订阅事件，不主动唤醒沙箱；附件选择、上传和下载同样不占用沙箱资源。发送任务后再准备运行环境。事件重连与普通状态更新不会唤醒沙箱。任务状态与沙箱资源状态分别展示，任务结束不等于资源已释放。增量输出按持久事件更新；初次加载和终态才刷新聊天投影，不再每三秒重绘整个对话。

`scripts/hosted_harness_e2e.py` 是集成安装后的真实浏览器验收入口，默认等待正常空闲暂停后验证冷状态 202、同键重试、刷新重连、单一任务/原生 run 绑定、真实文件工具和成果。凭据仅从私有文件读取；本轮实现阶段不自动运行该 live 验收。


## 0.3 默认 Hermes 与按需工作环境

管理员配置 `default_agent` 为 `hermes` 或 `openclaw`；`hermes_template_id` 指向单独预装的 Hermes 模板，`cube.template_id` 继续表示 OpenClaw 模板。新用户首次进入及新建工作空间采用当前默认 Agent；已有工作空间的 Agent 类型、模型快照、所属账户及卷保持原绑定。schema 7 把历史工作空间明确标为 OpenClaw。切换默认值不会删除原生历史。

0.3.1 的 schema 8 增加不可变的存储绑定。旧工作空间保持 PVC；新 Hermes 使用 Cube 原生可写磁盘及 Pause 快照，保存完整会话并在空闲时释放 CPU/内存。新默认入口不会选中旧 PVC 诊断会话。原沙箱或快照不可用时保留绑定并报错，不重新创建空环境冒充恢复。该方案保障节点内暂停恢复，不能代替节点故障备份；成果和历史导出也不等于完整原生数据备份。当前测试环境 PVC 的截断和 SQLite 事务实测失败，具体依据及存储检查见 [运行时说明](runtime/README.md)。升级前备份数据库，勿以忽略存储绑定的旧二进制直接降级运行新增工作空间。

Hermes 固定为官方 v0.22.6（`f0d94882e89ab8d4098b5bb2f166adfb9ee0a0ab`），适配只调用公开 HTTP API。任务使用工作空间 ID 作为 `session_id`、插件持久任务 ID 作为 `Idempotency-Key`。原生 run ID 在订阅事件前保存；浏览器断开不取消运行。Hermes 的原生幂等保留期为 24 小时，插件不会利用它无限重投 unknown 任务。状态恢复只查询原 run ID，确认终态后才能释放运行资源；`stop` 请求被接受不等于已停止。完成正文取原生终态 `output`，不把中间说明当作最终结果。

官方 Hermes 默认拒绝小于 64,000 token 的上下文。本次 16,384 token 测试使用独立、显式启用的兼容补丁，官方默认门槛保留。`hermes_compatibility_sha256` 将兼容清单摘要绑定到指定 Hermes 模板，清单包含固定原版 commit、独立补丁及修改后文件的 SHA-256；首版仅接受已登记的受管 Hermes 模板：选择 Hermes 时模板 ID 和清单摘要均为必填；该清单同时证明前台执行策略，小上下文开关只在窗口小于 64K 时启用。空值表示尚未配置 Hermes。模板还必须通过运行时清单与文件摘要核验；任意填写 64 位字符串不构成兼容证明。真实上下文来自 GPUWorks 固定部署快照，不能填写模型理论最大值、伪报 64K 或更换模型来通过检测。兼容补丁不能使 16K 具备 64K 的长任务能力；工具定义、用户输入、历史和输出仍共同占用真实窗口。Hermes custom provider 没有公开的逐任务输出预算参数，因此本插件在推理 broker 按部署限制控制每次调用输出：当前 16K 工作空间最大 2048 token，显式更小的请求值保留。该值是 Agent 策略，不覆盖宿主保存的模型最大输出事实。

0.3.2 在同一 Hermes 原生磁盘沙箱的正常暂停恢复时保留原凭据代次和原到期时间；暂停期间 broker 拒绝推理，恢复后仅允许原账户、工作空间、沙箱、操作及模型实例使用。凭据不因反复恢复而延期，临近到期、显式停用或配置变更会轮换凭据并重新配置。只有运行进程的 PID/启动时刻、配置摘要、实际配置、路径及模板源码均匹配时才复用；仍需完整的原生 API 就绪检查。此处的暂停表示临时禁止访问，不等同永久吊销凭据。

节点容量不足时，运行器保留排队任务，并尝试保存最近最少使用的空闲工作空间。只有没有排队、执行或未知任务，没有在途活动引用且运行时确认空闲的租约才可回收；保存及暂停均确认后才接纳新的工作空间。活跃任务和状态未知的环境不会被挤出。

## 附件与任务绑定

参考 [WorkBuddy 创建任务](https://www.workbuddy.cn/docs/workbuddy/Create-Task) 的输入区附件交互，文件和图片入口位于文本输入框旁；选择后显示附件卡片、上传进度、保存状态和失败重试。此处参考公开使用流程，不推断 WorkBuddy 的内部实现。

附件以原始二进制上传到 `POST /api/v1/workspaces/{id}/attachments?name=<文件名>`，返回不可变 ID、大小和 SHA-256。同名文件获得不同 ID，不能覆盖已有资料。单文件上限 32 MiB，每个任务最多 16 个附件；每工作空间 128 个、256 MiB，总共 4,096 个、1 GiB。服务端先预留配额，文件与收据提交成功后才显示 ready。输入框移除只撤销本次选择，原文件仍可在资料库选择或下载。

`POST .../runs` 支持 `attachment_ids`，入队事务验证文件已就绪且属于同一账户和工作空间。相同幂等键必须同时匹配原文与有序附件 ID。执行前通过 Cube 标准文件传输安装到 `/workspace/uploads/<id>/<原文件名>`，校验大小与摘要，不覆盖不同内容；Agent 获取明确的本次附件路径。失败发生在原生任务派发之前时，原上传仍保留。只发送附件时，使用固定的默认分析请求。

上传图片仅保证文件可用，不会为文本模型自动接入外部视觉模型。成果写入 `/workspace` 下的普通输出目录，通过独立归档接口下载；不要写入保留的 `uploads` 输入目录。

`scripts/attachments_ux_e2e.py` 分为 upload 与 run 两阶段：真实文件选择器、5 MiB 二进制、中文同名文件、图片、下载摘要、无唤醒资料访问、移动端布局，再用同一原版 Qwen3-8B 验证工具读取附件与生成成果。脚本在发送前保存幂等键，接续已提交任务时只观察原任务。真实模板启动、推理和休眠恢复仍须另留运行证据，单元测试通过不代表 live 验收通过。
