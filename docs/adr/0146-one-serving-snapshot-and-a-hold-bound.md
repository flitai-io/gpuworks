# ADR 0146: 成员能否服务只由一份快照回答；成员为一个业务请求等集群的时间有上界，到时回带码的拒绝

日期：2026-12-10 · 状态：提议中（落实 [ADR 0109](0109-member-serving-state.md) 决策 1–4 中尚未实施的所有者与快照，并修订其决策 3、4 与 [ADR 0106](0106-follower-readiness-follows-the-forward-path.md) 决策 2；修订 [ADR 0125](0125-storage-stalls-against-the-election-timeout.md) 决策 9 的交接，让 0109 决策 7 的余量交接与 CPU 饥饿共用它）

## 背景

ADR 0109 决策 1–4 规定：每个成员进程一个所有者，产出一份不可变快照；readyz、业务准入、带令牌的 `/api/v1/healthz` 都是这份快照的纯函数；路径只在最外层分类一次。这几条一直没有实施，仓库里没有 `internal/server/memberstate`。之后的补充（决策 9–15、17、18）都落在今天的结构上，于是「这个成员此刻能不能服务」在十几处各判一次，每处读自己的输入、用自己的时钟：

- **「有没有 leader」有两个来源。** readyz 看本成员数据库节点自己的判定（`cluster/node_leader.go` 的 `NodeLeader.Lost`，保持 H = max(选举超时, 2 s)，`app/member_readiness_dqlite.go:73-90`）；业务请求看转发器的观察（`member_forward.go:434-441` 的 `observedLeader`，经 `FindLeader` 每 500 ms 一次，新鲜 3 s × 档位）。观察属于转发器，转发器每个业务代际新建一个（`member_runtime_dqlite.go:192`），`lendMemberState` 只把通道与时钟的结论借给新代际，不借观察（`:254-264`）。所以节点认为有 leader、观察还没有或已过期时，readyz 200 而业务 503 `no_known_leader`（GWKS-906、GWKS-960）。
- **带令牌的 healthz 在请求上做网络 I/O。** `memberHealthAnswers` 经 `memberService(ctx, true)` → `LocalSchedulingLeader` → `db.Leader` → `client.FindLeader`，只以请求的 context 为限（`app/member_service_http.go:65-75,134`，`store/runtime_dqlite.go:248-251`，`cluster/database_process_linux.go:164`）。少数派成员上它挂到探测方超时；资格确认关闭之后，闸门对它先等最多 3 s 再拒绝（`business_handler_gate.go:104-110`）（GWKS-963）。
- **资格确认的过期由读的一方发现并处理。** `eligibleForResult` 在截止时刻之后被第一个读它的请求（readyz 也算）调用时，在这个请求的协程上同步执行失效回调（`material_eligibility.go:196-201,223-231`），回调要拿业务代际的阶段锁（`closed_business_generation.go:54`）。readyz 的回答路径因此可以等锁；一次 readyz 还要拿资格确认的锁最多四次。
- **「成员通道在用」由一个协程里设置的字段判断。** `routeReadyForReopening` 在 `!f.routed()` 时答真（`cluster_upgrade_hold.go:327-330`），`routed()` 要求 `f.server != nil`，而 `f.server` 在 `ServeMemberSessions` 里设置，它在一个协程里运行（`cluster_session_route.go:87-91`，`member_forward.go:195-211`）；激活在同一时刻经 `setBusinessHandler` → `noteOpen` 判断重新开放（`member_business_activation_dqlite.go:93`）。通道还没开始服务时，重新开放可能一次探测都没有就结束（GWKS-971）；同一窗口里 `forwardTarget` 对不领导的成员答「本成员处理」（`member_forward.go:413-415`）。
- **拒绝的连续段由任何完成的请求结束。** `serving` 在请求进入业务处理器时、`relayedAnswer` 在 leader 的回答到达时调用 `served()`（`business_refusal.go:170-178`，`cluster_upgrade_hold.go:358-361`），不看这个请求是何时被接纳的；关闭之前接纳的请求完成时，日志写「business served again after refusals」，随后照样拒绝（GWKS-897）。
- **成员为一个业务请求等集群的时间没有上界。** 业务监听器没有写超时，没有 `TimeoutHandler`，请求的 context 没有截止时间（全仓只有 enrollment 监听器有 `WriteTimeout`，`app/enrollment_server.go:222`）。请求在这些地方等，除闸门的 3 s 外都只受请求 context 的约束：写入准入的一个名额（`cluster/transaction_connector_linux.go:63-103`，名额一直持有到 COMMIT）；`database/sql` 的 4 个连接（`database_process_linux.go:126`）；连接时找 leader（包装器只在停止截断时放弃客户端调用，调用方自己的 context 结束时仍等客户端返回，`transaction_connector_linux.go:158-176`；客户端两次尝试之间的退避不看 context）；BEGIN 与语句的答复。数据库辅助程序被暂停时 3 s 的 SQL 连接存活上限（ADR 0109 决策 18）看不出来，内核照常确认（GWKS-927 第一条路径）；kill -9 leader 之后，已经当选的新 leader 上的请求仍按客户端的退避节奏找 leader（GWKS-927 第二条路径）。
- **每个已认证请求都排在写入准入后面。** `ManagementSessionByHash` 经 `s.reader()`，复制库上 `reader()` 就是 `db`（`store/store.go:171-176`，`store/replicated.go:87`）；队列化的池对每个事务都先拿写入名额（`store/replicated_writer.go:29-33` → `cluster/writer_admission.go:15-30`），只读事务也是；它不收 context，跑在 `context.Background()` 上（`store/session.go:64-75`）。所以日志检索、指标查询这类只读成员本地库的请求，同样等在一个慢 BEGIN 后面（GWKS-1029，GWKS-931 同类）。
- **集群的等待错误没有统一的答复。** `writeErr` 只把 `ErrBusinessWritesClosed`、`ErrStaleSchedulingGeneration` 与检查点忙映射为 503，带的是通用码，不带 `X-Gpuworks-Refusal` 与 `Retry-After`（`api/responses.go:42-75`）；context 超时、没有 leader、连接丢失按各处理器自己的状态码答。设置写入有自己的 4 s 预算（`api/settings_write_retry.go:24-45`），第一次尝试就超时时返回 `DeadlineExceeded`，`settingsStoreErrorStatus` 不把它当连接丢失，答 500，原因只记 Debug（`settings_read_retry.go:85-99`，`settings_error_diagnostic.go:14`）（GWKS-899）。
- **存储余量（0109 决策 7）没有实施；CPU 饥饿不触发交接。** ADR 0125 决策 9 的卡顿交接只由辅助程序的 `health` 角色记录触发（`cluster/storage_stalls.go:173-219`），这条记录按每分钟读一次的测量值写（ADR 0125 决策 2，`roleStatsEvery`）。CPU 被限到 5 % 的 leader 一条交接日志都没有（GWKS-827 2026-12-09 复测）；本进程的停顿检测（`internal/stallwatch`）按秒级的定时器间隔判断，按配额节流时协程每次只晚约一个配额周期，看不出（推断，未测）。
- **辅助程序崩溃会留下整个复制库。** 辅助程序以 `exec.Command` 启动，只设 `Pdeathsig` 与凭据（`cluster/database_supervisor_linux.go:182-199`），服务单元没有 `LimitCORE=`（`selfinstall/unit.go:77-104`），全仓只有插件把 `RLIMIT_CORE` 设为 0（`pluginexec/prepare_unix.go:46`）（GWKS-1023）。

共同的缺陷：0109 设计的是「一个所有者发布、各处只读」，实际是「各处自己去问、自己判断、自己定时限」。同一时刻两个回答可以互相矛盾；新的读方要么再问一次数据库，要么再定一个时限。

## 决策

1. **每个成员进程一个服务状态的所有者，发布一份不可变快照（落实 0109 决策 1）。** 新包 `internal/server/memberstate`，不带构建标签，只依赖标准库与 `cluster/storagetier`，由 `scripts/check_architecture.sh` 的一条规则守护（与 `featuregate_deps` 同类）。所有者属于成员运行时（`memberRuntime`），在第一个业务代际之前建好，代际撤下再装上时快照照常延续。

   快照的字段与唯一的生产者：

   | 字段 | 生产者 |
   |---|---|
   | `Self`、`Leader`、`ObservedAt`、`ObservationSeq`、`LeaderFresh` | 一个 leader 观察循环（500 ms，单次 2 s），从转发器移到所有者；转发器、healthz、`store` 的 leader 提示都读它，不再各自 `FindLeader` |
   | `NodeLeader`（0109 决策 14 的节点判定） | 角色记录与本地询问，今天的 `nodeLeadership`；每次由哪个来源改变、改成什么记一行 Debug，边沿记 Info |
   | `Routed` | 构造转发器时 `routesMemberSessions` 的结论，发布一次；`RouteServing` 由 `ServeMemberSessions` 开始服务时发布 |
   | `Route`、`ClockOffset` | 0106 的探测与 0109 决策 12 的时钟样本，今天借给每个代际的那两个所有者 |
   | `ProofValidUntil`、`ProofRefusal`、`ProofMargin` | 资格确认工作者，每次成功或失效时发布；**到期由所有者的定时器发布**，失效回调在所有者自己的协程上执行，不在读的一方 |
   | `Generation` | 闸门的 `setBusinessHandler` 装上、撤下时发布；业务代际的激活代码不变 |
   | `Hold`（升级的重新开放、宽限期） | 今天的 `upgradeHold`、`proofGrace` |
   | `Reads` | 0109 决策 14 的后台读取者 |
   | `StorageHeadroom`、`Starved` | 决策 4 的采样 |

   读方只调 `Load()`。快照只在内存里，不新增持久化事实。`BeginSchedulingLeadership` 是真正的围栏，照旧现场查询数据库的角色（0109 决策 2），不读快照。

2. **readyz、业务准入、成员应答都由同一份快照推出。** `memberstate` 提供三个纯函数，输入只有快照、当前时间与路径类：`Ready(s, now)`、`Decide(s, now, class)`、`MemberAnswers(s, now)`。readyz、闸门、`memberServiceHandler`、转发的 `wrap`、带令牌的 healthz、agent 接入的中继、重新开放的通道一半都改为调用它们，删掉各自的判断。回答 readyz 与 healthz 时不做 I/O，不拿任何会跨 I/O 持有的锁。规则相对今天的变化：
   1. **一个 leader 事实。** `Decide` 照旧要求 `LeaderFresh`。`Ready` 在 0109 决策 14 的节点判定之外，对 `Routed` 的成员再要求：进程启动后已经观察到过 leader，且最近一次成功观察距今不超过新鲜期加 H。观察属于进程，代际重建不再让它归零（GWKS-960 的重建情形消失）；进程刚启动、还没有观察到 leader 的成员回 503 `no_known_leader`（启动情形）。readyz 200 而业务 503 `no_known_leader` 的窗口因此有上界 H，不再取决于节点判定什么时候被清掉（GWKS-906）。普通选举在新鲜期内结束，不因此摘掉整个入口池（0106 决策 2 的理由仍成立）。
   2. **通道在用与否只判一次。** `Routed` 在构造时定下；重新开放的通道一半只在 `!Routed` 时答真，`Routed` 而还没有本期的计数探测时答假（GWKS-971）。`Routed`、不领导、通道还没开始服务的成员不在本地处理业务请求，回 503 `forward_not_ready`（码已有）。
   3. **带令牌的 healthz 从快照回答。** `schedulable` 取快照的 `DatabaseRole`，不问数据库；gate 不接纳业务时按 0109 决策 4 回关闭拒绝，**立即**回，不等重新开放（GWKS-963）。
   4. **拒绝的连续段只由连续段开始之后接纳的请求结束。** 最外层入口把接纳时刻放进请求的 context；`served(admittedAt)` 与重新开放的结束都只认 `admittedAt` 晚于连续段开始的请求（GWKS-897）。
   5. **readyz 的用时可见。** 从接受连接到写出回答超过 1 s 的 readyz 记一行 Warn，带各阶段的用时。回答路径不再拿锁之后，GWKS-951 剩下的 2–4 s 是在请求到达处理器之前还是之后，由这行日志判定。

   保留 0109 的三处有意例外（决策 3、7、10、14）：就绪余量内 readyz 先回 `proof_headroom` 而业务照常处理；节点判定失去多数时 readyz 先回 `no_known_leader`；都没有空间时只有 `business_write` 回 507。GWKS-907 第三个触发里「readyz 503 `proof_headroom` 时业务照样被接收」是第一处例外，按设计；那时被持有的业务请求由决策 3 限住。

3. **成员为一个业务请求等集群的时间不超过 W = 5 s，到时回带码的拒绝。** W 与 0109 决策 9 的 D 相同，不随档位放大：入口与客户端的时限是固定的。
   - **算进 W 的只有等集群的时间：** 闸门的重新开放等待、写入准入的排队、连接时找 leader、等 BEGIN 的答复、等语句与 COMMIT 的答复。处理器自己的计算、读请求正文、写响应、推理引擎的生成、转发时的流都不算，上传、导出与长推理不因 W 被截断。
   - **记账在请求上。** 最外层入口给每个业务请求（`business_read`、`business_write`、`auth`、`agent_enroll`）一份持有账，放进请求的 context；每一处等待取「它自己的时限」与「W 减去这个请求已经等过的时间」中较小者，等完把用时记进账。账的类型放在一个不带标签的叶子包里，`store` 与 `cluster` 都只读它。
   - **到时的答复按那次等待有没有把写送出去分两种：**
     - 写入准入、找 leader、BEGIN 还没有答复，或者是读：什么都没提交。503，拒绝代码 `hold_expired`，带 `Retry-After`。
     - 语句或 COMMIT 已经送到 leader、没有答复：写的结果未知。503，拒绝代码 `write_outcome_unknown`，**不带** `Retry-After`，客户端重读之后再决定是否重发。两类的区分复用停止时的分类（`writerGuard.classify` 的 not sent 与 outcome unknown，ADR 0112 决策 9）。
   - **等待真的停下来，不只是回答。** 连接时找 leader 的包装器在调用方的 context 结束时，与停止截断时一样放弃客户端调用、在它返回后关掉晚到的连接（`transaction_connector_linux.go:158-176`）；本成员的节点当选或看到新 leader 的角色记录结束正在退避的找 leader，立即再试一次，不等客户端的退避（GWKS-927 第二条路径）。
   - **会话核对不排在写入后面。** `ManagementSessionByHash` 与续期改为收请求的 context；核对走只读事务。今天队列化的池对只读事务也先拿写入名额，改为只读事务不拿：它不写，不需要与写入排队，仍用同一个连接池（4 个连接），不经 `writerGuard` 的核对（GWKS-1029）。
   - **一处映射。** `writeErr` 把 `hold_expired`、`write_outcome_unknown`、没有 leader、连接丢失统一映射为带拒绝代码的 503，记一行 Warn，带等在哪一步、等了多久。处理器不再自己把集群的等待错误映射成状态码；设置写入的 4 s 预算改为持有账的剩余，第一次尝试超时同样得到带码的 503（GWKS-899）。
   - **正文的形状不在本 ADR 定。** 本 ADR 只定义拒绝代码与条件（503 或 507、`X-Gpuworks-Refusal`、是否带 `Retry-After`、产品码）。正文用 API 统一的带类型拒绝；它落地之前沿用 0109 决策 15 的 `CLUSTER_MEMBER_NOT_READY`。
   - **已知的限制：** 请求路径上不收 context 的 store 方法仍跑在 `context.Background()` 上，持有账到不了它们，它们的等待照旧只受停止与任期的约束。实施时清点这些调用点，由一项只降不升的预算计数，新的调用点不再出现。

4. **一个交接者，三个触发（修订 0125 决策 9，落实 0109 决策 7）。** ADR 0125 决策 9 的交接（`cluster/stall_handover.go`）改为通用的交接者：同一个五分钟间隔、同一时刻只有一次尝试、只在本成员仍是 leader 时交出；维护阶段不是 `serving` 时不交接（今天卡顿交接也不看，一并补上）；只在边沿记日志。三个触发：
   - **卡顿超过选举超时**：今天的触发，不变。
   - **数据目录余量 `critical`**：0109 决策 7 原文实施（每 10 s `statfs` 加最新快照大小、两级、两次采样的滞回、`MEMBER_STORAGE_LOW`/`MEMBER_STORAGE_CRITICAL`、healthz 摘要、`cluster status`、诊断检查 `member_storage_headroom`、横幅）。目标必须答 `ok`。没有 `ok` 的投票成员可交时，尝试的结果是「保留、无处可交」，这一结论打开 0109 决策 7 的 507 与摄入限流，不再是布尔值。
   - **CPU 饥饿**：每 1 s 读 server 与辅助程序各自所在 cgroup 的 `cpu.stat`（经 `/proc/<pid>/cgroup` 找到，cgroup v2），过去 H 内被节流的时间达到 H 的一半即为饥饿，发布为快照的 `Starved`。server 被限到 5 % 时仍能做这一次读取。只支持 cgroup v2，其他情形检测关闭并记一次日志。
   - **目标的判定对三个触发相同**：五分钟内卡顿过、此刻饥饿、余量为 `critical` 的成员不选；余量触发另要求目标为 `ok`。`/_member/stalls` 的回答加上 `starved_now` 与余量级别。
   - **边界：** 交接只决定本成员交给谁，选举由辅助程序决定，仍可能选到饥饿的成员。三台里两台同时饥饿时，提交需要一个饥饿的成员确认，任何交接都消除不了；建议把这种情形定为 E15 的期望之外，由产品负责人确认（见「待定」）。

5. **辅助程序不留 core 文件。** 集群运行时启动、拉起辅助程序之前，server 把自己的 `RLIMIT_CORE` 设为 0，辅助程序继承它，不存在先拉起再设的竞态；服务单元加 `LimitCORE=0`。已安装的成员不重写单元，也由 server 自己的设置覆盖。内核对管道形式的 `core_pattern` 不按 `RLIMIT_CORE` 截断，所以完整的保护要辅助程序自己设 `PR_SET_DUMPABLE=0`，见下面企业版的跟进。

### 企业版的跟进（不在本仓库）

- 辅助程序按 ALPN `gpuworks-dqlite-sql` 把它那一端 SQL 连接的存活上限也固定为 3 s（0109 决策 18 的辅助程序一半，GWKS-907 余下的部分）。
- 辅助程序启动时 `prctl(PR_SET_DUMPABLE, 0)`（GWKS-1023）。
- 节点在饥饿时不参选或尽快让位（GWKS-827 中选举落在饥饿成员上的部分）。

### 解决与不解决的单

- 本 ADR 解决：GWKS-906、960、963、971、897（决策 2）；GWKS-927、931、899、1029（决策 3）；GWKS-829、827（决策 4，827 的选举一半除外）；GWKS-1023（决策 5，`PR_SET_DUMPABLE` 除外）。
- GWKS-951：决策 2 去掉回答路径上的锁；剩下的用时是否在 server 之外，由决策 2.5 的日志判定，不在这里猜。
- GWKS-907、GWKS-913：卡顿交接与 server 一端的 3 s 存活上限已经实施；余下的辅助程序一半是企业版的跟进，余下被持有的请求由决策 3 限住。
- GWKS-910：资格确认过期时控制器停下是 0109 决策 9 的设计；连续约 70 s 续不上的原因从代码里看不出来（`membership_unconfirmed` 是续期失败的结果：已确认的成员名单只由成功的续期更新），要 leader 上那次停顿报告的协程栈，本 ADR 不解决。

### 反转与修订的决定

- 0106 决策 2、0109 决策 3「观察不到 leader 时 readyz 仍回 200」：改为只在最近一次观察之后的新鲜期加 H 内回 200；`Routed` 的成员从未观察到 leader 时回 503。
- 0109 决策 4「一处时序差」（带令牌的 healthz 最多等 3 s 看资格确认是否重新打开）：去掉，healthz 立即回答。
- 0109 决策 1 的观察者落到进程上（原文本已如此规定，代码是每代际一个）。
- 0125 决策 9：交接者通用化，目标的判定加上「此刻饥饿」与余量，交接加上维护阶段的检查。
- 设置写入自带的 4 s 重试预算改为请求的持有账。

### 业务代码不再需要知道的

- API 处理器不为集群的等待定自己的时限或重试预算，不把没有 leader、连接丢失、超时映射成状态码；集群的等待到时，答复由 `writeErr` 一处给出。
- 没有哪个读方再判断「这个成员能不能服务」或去问 leader：readyz、闸门、healthz、转发、中继都读快照的纯函数；新的读方只能读快照。
- 只在 leader 上的工作者与插件不需要知道余量、饥饿或卡顿：交接者把领导权交出去，它们随任期结束（0109 决策 2）。

## 不采用的方案

- **给整个请求一个墙钟截止时间（`TimeoutHandler` 或写超时）。** 上传、导出、非流式的长推理合法地超过 5 s；按墙钟截断会把它们变成失败。W 只计等集群的时间。
- **对每次数据库调用都设 W，不论调用方。** 后台工作者的写入会在一次慢提交后大批失败；它们已由停止与任期的期限约束（ADR 0112、0109 决策 2），不需要第二个。
- **readyz 在 `LeaderFresh` 一变假就回 503。** 0106 决策 2 的理由：选举期间每个成员都过新鲜期，整个入口池被摘。
- **W 随档位放大。** `slow-storage@200ms` 上会到 20 s，远超参考入口的单次尝试时限，客户端只会看到入口自己的无码 503。

## 取舍与代价（按 1000 节点 / 3000 实例）

- leader 观察从每代际一个、加每次带令牌 healthz 一次、加每次调度事务一次，变为每个进程一个（500 ms）；请求路径上不再有 `FindLeader`。
- 新增的周期性工作与节点数、请求数无关：每成员每 1 s 读两个 `cpu.stat`，每 10 s 一次 `statfs`。
- 持有账是每个请求几个原子操作；会话核对离开写入队列，每个已认证请求少一次写入名额的等待。
- 代价：慢存储上一次超过 5 s 的提交，现在给客户端一个 `write_outcome_unknown`，而不是晚到的 200；客户端要重读。少数派与刚启动的成员会更早离开入口。

## 验证

- **纯函数**（不带标签）：`Ready`、`Decide`、`MemberAnswers` 按快照的每个字段取值的表；不变式「`Ready` 为真时 `Decide` 不拒绝，例外只有上面列出的几处」，以及「readyz 200 而业务 `no_known_leader` 的窗口不超过 H」。
- **外层链契约测试**（带标签）：readyz、闸门、healthz、转发由同一组快照驱动，逐格断言状态码、`X-Gpuworks-Refusal`、`Retry-After` 与正文。
- **带真实辅助程序的用例**（带标签，先在 master 上失败）：
  - kill -9 leader：幸存成员上的管理请求在 W + 0.5 s 内得到成功或带码的 503（GWKS-927 第二条路径）；
  - 暂停 leader 的辅助程序：follower 上的管理请求在 W + 0.5 s 内得到带码的 503（第一条路径）；
  - 一个写事务长时间持有写入名额：已认证的日志检索在 1 s 内回答（GWKS-1029）；同时设置写入得到带码的 503，不是 500（GWKS-899）；
  - 少数派成员：带令牌的 healthz 在 1 s 内回答（GWKS-963）；
  - follower 重建业务代际：观察不丢，readyz 不因重建变 503；进程刚启动、未观察到 leader 时 readyz 503（GWKS-960）；
  - 激活时通道还没开始服务：重新开放不在第一次计数探测之前结束（GWKS-971）。
- **单元**：关闭前接纳的请求完成不结束拒绝的连续段（GWKS-897）；余量采样（注入 `statfs` 与快照文件）的级别与滞回；`cpu.stat` 读取（注入文件）的饥饿判定；交接者三个触发的目标判定、维护阶段、三种结果；`RLIMIT_CORE` 从本进程与子进程的 `/proc/<pid>/limits` 读回为 0。
- **预期的改动**：`selfinstall` 的单元全文对照测试（`TestRenderUnitSupplementaryGroupsGolden`）多一行 `LimitCORE=0`，随决策 5 改动；设置写入在第一次尝试超时时的期望由 500 改为带码的 503，随决策 3。其余现有断言不放宽。
- 每个行为修复至少一个变异体，在单独的工作区里运行，先失败。
- 真机：以上场景按原单的复现步骤复测。

## 实施

一张单一个提交为主：
1. `memberstate` 包、所有者与各生产者的发布，旧的判断不变，契约测试对着纯函数跑；
2. 读方逐个改为读快照，删掉每代际的观察与各自的判断（GWKS-906、960、963、971、897、951 的日志）；
3. 持有账、找 leader 的放弃与重试、会话核对、`writeErr` 的映射（GWKS-927、931、899、1029）；
4. 交接者通用化与余量（GWKS-829），CPU 饥饿（GWKS-827）；
5. core 文件（GWKS-1023）。

业务代际的激活与关闭代码（成员管理面与业务面的拆分在另一处进行）不在本 ADR 内改动；所有者只要求代际装上、撤下时经闸门发布一次。

## 待定

- 三台里两台同时 CPU 饥饿是否属于 E15 的期望。建议：不属于，期望只覆盖一台；矩阵把两台饥饿的窗口记为超出定义。需产品负责人确认。

## 后果

- 「能不能服务」只有一个答案；新功能不再加一个轮询或一个时限。
- 客户端在集群出问题时得到的总是带码的答复，最晚在等了 W 之后；写的结果未知时它知道要先重读。
- leader 在磁盘将满、CPU 饥饿时让出领导权，前提是还有健康的成员可交。
