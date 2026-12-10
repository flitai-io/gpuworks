# ADR 0146: 成员能否服务只由一份快照回答：readyz、业务准入与成员的健康应答都由同一个服务状态的所有者推出

日期：2026-12-10 · 状态：提议中（按原文落实 [ADR 0109](0109-member-serving-state.md) 决策 1–2 尚未实施的所有者、快照与边沿通知，只补下文列出的差异；修订 0109 决策 1 中资格确认一行与决策 4 的「一处时序差」，`probe_member` 改用自己的鉴权器（平台令牌按已接受的缓存，会话照旧读库）；0109 决策 14 与 [ADR 0106](0106-follower-readiness-follows-the-forward-path.md) 决策 2 不变；修订 [ADR 0125](0125-storage-stalls-against-the-election-timeout.md) 决策 9 的交接，让 0109 决策 7 的余量交接与 CPU 饥饿共用它；请求的持有上限与带码拒绝的形状由 ADR 0147 决定，本 ADR 不另定）

## 背景

ADR 0109 决策 1–4 规定：每个成员进程一个所有者，产出一份不可变快照；readyz、业务准入、带令牌的 `/api/v1/healthz` 都是这份快照的纯函数；路径只在最外层分类一次。这几条一直没有实施，仓库里没有 `internal/server/memberstate`。之后的补充（决策 9–15、17、18）都落在今天的结构上，于是「这个成员此刻能不能服务」在十几处各判一次，每处读自己的输入、用自己的时钟：

- **「有没有 leader」有两个来源。** readyz 看本成员数据库节点自己的判定（`cluster/node_leader.go` 的 `NodeLeader.Lost`，保持 H = max(选举超时, 2 s)，`app/member_readiness_dqlite.go:73-90`）；业务请求看转发器的观察（`member_forward.go:434-441` 的 `observedLeader`，经 `FindLeader` 每 500 ms 一次，新鲜 3 s × 档位）。观察属于转发器，转发器每个业务代际新建一个（`member_runtime_dqlite.go:194`），`lendMemberState` 只把通道与时钟的结论借给新代际，不借观察（`:254-264`）。所以代际重建之后，节点认为有 leader 而观察还没有时，readyz 200 而业务 503 `no_known_leader`（GWKS-960）。失去多数的成员上，节点的判定间歇地回到「有 leader」（GWKS-906），从代码看不出是哪个来源把它清掉的（见决策 2.1）。
- **带令牌的 healthz 在作答之前做两次可能挂住的 I/O。** 第一次是鉴权：`/api/v1/healthz` 在 `managementAuth` 后面（`api/api.go:124-126`），会话核对 `ManagementSessionByHash` 在 `context.Background()` 上读复制库（`api/auth.go:192`，`store/session.go:64-75`），平台令牌在 1 分钟缓存过期后同样读复制库（`store/platform_tokens.go:197-216`）；少数派成员上这次读要等 leader，没有上界。第二次是 `memberHealthAnswers` 经 `memberService(ctx, true)` → `LocalSchedulingLeader` → `db.Leader` → `client.FindLeader`（`app/member_service_http.go:65-75,134`，`store/runtime_dqlite.go:248-251`，`cluster/database_process_linux.go:163-170`）。资格确认关闭之后，闸门对它还先等最多 3 s 再拒绝（`business_handler_gate.go:104-110`）（GWKS-963）。
- **资格确认的过期由读的一方发现并处理。** `eligibleForResult` 在截止时刻之后被第一个读它的请求（readyz 也算）调用时，在这个请求的协程上同步执行失效回调（`material_eligibility.go:196-201,223-231`），回调要拿业务代际的阶段锁（`closed_business_generation.go:54`）。readyz 的回答路径因此可以等锁；一次 readyz 还要拿资格确认的锁最多四次。同一个函数也实施 0109 决策 10、11 的承接：后继的续期已在进行、本成员最近被确认过时，截止时刻之后照常接纳，直到那次续期自己的 context 结束（`:189-194,215-220`）。
- **「成员通道在用」由一个协程里设置的字段判断。** `routeReadyForReopening` 在 `!f.routed()` 时答真（`cluster_upgrade_hold.go:328-329`），`routed()` 要求 `f.server != nil`，而 `f.server` 在 `ServeMemberSessions` 里设置，它在一个协程里运行（`cluster_session_route.go:87-91`，`member_forward.go:195-211`）；激活在同一时刻经 `setBusinessHandler` → `noteOpen` 判断重新开放（`member_business_activation_dqlite.go:93`）。通道还没开始服务时，重新开放可能一次探测都没有就结束（GWKS-971）；同一窗口里 `forwardTarget` 对不领导的成员答「本成员处理」（`member_forward.go:413-415`）。
- **拒绝的连续段由任何完成的请求结束。** `serving` 在请求进入业务处理器时、`relayedAnswer` 在 leader 的回答到达时调用 `served()`（`business_refusal.go:170-178`，`cluster_upgrade_hold.go:358-361`），不看这个请求是何时被接纳的；关闭之前接纳的请求完成时，日志写「business served again after refusals」，随后照样拒绝（GWKS-897）。
- **成员为一个业务请求等集群的时间没有上界；已认证的请求排在写入准入后面；集群的等待错误没有统一的答复**（GWKS-927、1029、931、899、1026）。由 ADR 0147 处理，本 ADR 不定义。
- **存储余量（0109 决策 7）没有实施；CPU 饥饿不触发交接。** ADR 0125 决策 9 的卡顿交接只由辅助程序的 `health` 角色记录触发（`cluster/storage_stalls.go:173-219`），这条记录按每分钟读一次的测量值写（ADR 0125 决策 2，`roleStatsEvery`）。CPU 被限到 5 % 的 leader 一条交接日志都没有（GWKS-827 2026-12-09 复测）；本进程的停顿检测（`internal/stallwatch`）按秒级的定时器间隔判断，按配额节流时协程每次只晚约一个配额周期，看不出（推断，未测）。
- **辅助程序崩溃会留下整个复制库。** 辅助程序都经 `helperCommandAs` 启动（运行时的 `spawnHelper`、恢复与检查用的 `runHelper`、隔离节点 `openIsolatedNode`，`cluster/database_supervisor_linux.go:173-199,420`，`cluster/raft_native_helper.go:73`），只设 `Pdeathsig` 与凭据；服务单元没有 `LimitCORE=`（`selfinstall/unit.go:77-104`）；全仓只有插件把 `RLIMIT_CORE` 设为 0（`pluginexec/prepare_unix.go:46`）（GWKS-1023）。

共同的缺陷：0109 设计的是「一个所有者发布、各处只读」，实际是「各处自己去问、自己判断、自己定时限」。同一时刻两个回答可以互相矛盾；新的读方要么再问一次数据库，要么再定一个时限。

## 决策

1. **按原文落实 0109 决策 1–2，只补下面的差异。** 0109 决策 1–2 的以下内容原样实施，本 ADR 不重述也不放松：
   - 包 `internal/server/memberstate`（不带构建标签，只依赖标准库与 `cluster/storagetier`，由 `scripts/check_architecture.sh` 的规则 `memberstate_deps` 守护，在 `scripts/arch-constraints.md` 加它的小节；这是新键，不是放宽）；
   - 所有者属于成员进程，由成员运行时的 `start` 启动它的循环（不加进 `App.Run`）；
   - 0109 决策 1 表里的字段与派生字段：`LeaderEpoch`、`ObservationSeq` 的单调与本成员让位的围栏、`ContentSeq`/`ContentSince`、`SessionsVersion`/`SessionsSince`、`LeaderFresh`、`LeaderHeld`（`HoldWindow` = 10 s × 档位）、`DatabaseRole` = `Leader == Self && LeaderFresh`、`RoleEpoch`（`DatabaseRole` 每由真变假一次加一）；
   - 生产者的围栏（每次发布带生产者身份，丢弃已被替换的生产者的迟到发布）；
   - 0109 决策 2 的接口与发布顺序（先原子替换快照，再关闭上一份的 `Superseded()` 与内容变化时的 `Changed()`），`Watch` 的每订阅方一个协程，领导处理器的顺序（`CrossedLoss` → `LostSessions` → `GainedLeadership`），以及订阅方表；
   - `BeginSchedulingLeadership` 照旧现场查询数据库的角色，不读快照。

   差异：

   1. **一条串行的发布路径。** 所有生产者都经 `Owner.publish(producer, change)`：在所有者的一把锁内核对生产者的围栏、复制当前快照、应用这一个生产者的字段、重算派生字段与序号、原子替换，再按上面的顺序关闭通道，然后放锁。不存在「读、改、写」分开的发布，所以一个生产者不会盖掉另一个生产者同时写的字段。锁内只做内存操作，不调用任何回调。
   2. **时间派生的判断只在纯函数里由时刻、围栏与 `now` 算出。** `LeaderFresh`、`LeaderHeld`、资格确认是否接纳、余量与饥饿的窗口，在 `Ready`/`Decide`/`MemberAnswers` 里一律由快照里的时刻（`ObservedAt`、下面的 `ProofAdmitUntil` 等）、围栏与 `now` 比较得出。0109 决策 1 末段的让位围栏在这里保留：快照带 `StepDownFence`（本成员让位时记下的观察序号 n），纯函数里 `LeaderFresh` = `Leader != 0` ∧ `now - ObservedAt` 不超过新鲜期 ∧ ¬(`Leader == Self` ∧ `ObservationSeq` ≤ `StepDownFence`)。让位的发布不带新观察，`ObservedAt` 不变，但从这次发布起 `LeaderFresh` 与 `DatabaseRole` 都为假，`Decide` 立即以 `no_known_leader` 拒绝；序号大于 n 的观察再说本成员领导时才恢复；任期比当前快照更早的让位记录不设围栏（0109 决策 1 末段：它说的是一次已经过去的让位）。所有回答（`Decide`、`Ready`、`MemberAnswers` 的 `schedulable`、决策 4 的 507）都用纯函数算出的角色 `Role(s, now)` = `Leader == Self && LeaderFresh(s, now)`；快照里存的 `DatabaseRole` 与 `RoleEpoch` 只供边沿使用（订阅方、领导处理器、ADR 0147 决策 6），每次发布时由所有者按同一个函数在发布时刻算出，所以发布时两者一致，定时器晚到时只是边沿晚，回答不晚。所有者的定时器只负责在到期点发布一次，让 `Changed()` 与 `SessionsVersion` 产生边沿；定时器晚了，纯函数的回答照样正确，只是订阅方晚醒。
   3. **字段的生命期。** 快照的每个字段属于两类之一：进程（代际撤下再装上照常延续）或代际（属于某个业务代际，代际撤下时由所有者在同一次发布里清零，新代际从零开始）。增加与改变的字段，以及 ADR 0147 读的字段（字段名在两份 ADR 里相同）：

      | 字段 | 生命期 | 唯一生产者 | 相对 0109 决策 1 |
      |---|---|---|---|
      | `DatabaseRole` | 进程 | 派生：`Leader == Self && LeaderFresh`，`LeaderFresh` 按差异 2 在纯函数里由 `ObservedAt`、`StepDownFence` 与 `now` 算出；字段本身在定时器的到期点、每次观察与让位时发布，供边沿使用 | 0109 原文；ADR 0147 决策 6 以「`DatabaseRole` 变假或 `RoleEpoch` 改变」为唯一的失去领导信号 |
      | `RoleEpoch` | 进程 | 派生：`DatabaseRole` 每由真变假一次加一，只增不减 | 0109 原文；同上 |
      | `StepDownFence` | 进程 | 本成员的数据库进程留下自己让位的记录时，所有者记下此刻的 `ObservationsStarted()` | 0109 决策 1 末段的让位围栏，原文是所有者自己的值，这里放进快照，纯函数才能用它 |
      | `NodeLeader`（本包自己的类型 `NodeVerdict`：`Known`、`Since`、`NoMajority`、`NonVoter`；`Leader`：节点最近一次说出的 leader id，没有时为 0；`Epoch`：`Known` 由假变真、或 `Leader` 换成另一个非零 id 时加一；`IdentityEpoch`：只在节点说出的非零 leader id 与上一次说出的非零 id 不同时加一，中间隔着「没有 leader」的一段也按前后两个 id 比较，所以 A → 没有 leader → A 不加；由适配器从 `cluster.NodeLeader` 转换，`cluster` 一侧为此记下角色记录与本地询问给出的 leader id） | 进程 | 0109 决策 14 的角色记录与本地询问；每次由哪个来源改成什么记一行 Debug，边沿记 Info | 决策 14 已定「所有者落地后成为快照字段」；`Leader`、`Epoch`、`IdentityEpoch` 新增。ADR 0147 决策 10.2（重新开始退避中的找 leader，代价小）读 `Epoch`；决策 10.3（关闭连到前一个 leader 的连接，会把已发出的 `COMMIT` 变成结果未知）只读 `IdentityEpoch`，所以存储卡顿或 GWKS-906 那样 `Known` 来回翻转时不关任何连接 |
      | `Reads`（决策 14 读取者：最近完成的一次的成败与时刻、进行中的一次的开始时刻） | 代际 | 决策 14 的读取者（每代际一个） | 同上；决策 14 原文「新装上的代际在第一次读取完成之前（通常一次读取的时间，最多 S）不就绪」不变，代际重建时 readyz 在这段时间里回 503（不带拒绝代码），见「验证」中 GWKS-960 的用例 |
      | `Routed` | 代际 | 构造转发器时 `routesMemberSessions` 的结论，本代际发布一次 | 新增 |
      | `RouteServing` | 代际 | `ServeMemberSessions` 开始服务时发布真；`Serve` 返回错误时发布假并结束本代际（由装配循环重建） | 新增 |
      | `RouteCounted` | 代际 | 本代际自己的成员通道探测计数到的 leader（今天的 `f.counted`，GWKS-969 的规则） | 新增，从转发器移来 |
      | `ProofAdmitUntil`、`ProofBridgeUntil`、`ProofRefusal`、`ProofMargin` | 进程，生产者身份是资格确认工作者的实例 | 资格确认工作者（见差异 4） | 取代 0109 表中的 `ProofValidUntil` 一行 |
      | `Hold`（升级的重新开放、宽限期） | 进程 | 今天的 `upgradeHold`、`proofGrace` | 新增（今天借给每个代际的状态） |
      | `Starved`（最近一次判为饥饿的时刻、当前窗口的节流比例） | 进程 | 决策 4 的采样 | 新增 |
      | `PeerHeadroom`（每个投票成员最近一次回答的余量级别、`/_member/stalls` 的回答（`stalled`、`since`、`starved_within`）与回答时刻） | 进程；`DatabaseRole` 变假时清空 | 0109 决策 7 中 leader 每 30 s 一次的轮询，同一次轮询也取 `/_member/stalls`；`GainedLeadership` 时立即轮询一次，新 leader 不必等 30 s | 新增（决策 4 的 507 与饥饿时的目标判定要用） |

      `Generation`、`Route`、`ClockOffset`、`StorageHeadroom` 等其余字段按 0109 决策 1 原样实施。字段分类测试（与 `TestEveryEngineFieldIsClassified` 同类）要求每个字段都标了生命期；清理测试（与 ADR 0066 的 `TestRemovingAnInstanceLeavesNothingUnderItsUUID` 同类）断言撤下一个代际之后所有「代际」字段都是零值，而观察与它的序号保留。
   4. **资格确认：工作者仍是过期与承接的唯一判定者，读方与所有者都不执行失效。** 0109 决策 10、11 的承接不变：
      - 工作者每次状态变化时发布有效的接纳截止 `ProofAdmitUntil`（截止时刻，或按决策 11 承接到的 `unconfirmedDeadline`，今天的两处：`material_eligibility.go:189-194` 与 `:339-352` 的 `context.AfterFunc`）与承接截止 `ProofBridgeUntil`（后继续期在进行、且本成员最近被确认过时，取那次续期自己窗口的结束与「最近被确认」到期两者中较早的一个；否则为零）。`Decide` 在 `now` 早于两者之一时接纳；需要余量的授予只看 `ProofAdmitUntil`，与今天相同；`Ready` 的就绪余量（`proof_headroom`）同样只看 `ProofAdmitUntil`，承接期间 readyz 回 `proof_headroom`，与今天经 `eligibleForResult(readinessMargin)` 的结果相同。
      - 到期只有工作者自己的定时器：今天的 `armExpiry`（`material_eligibility_unanswered.go:90-115`）与续期 context 结束时的 `AfterFunc`（`material_eligibility.go:339-367`）就是工作者的协程，所有者不另设资格确认的到期定时器。`armExpiry` 到期时在工作者的锁内重新判定：承接延续时发布新的 `ProofBridgeUntil` 并重新定时，不延续时发布关闭。续期 context 提前结束时，`AfterFunc` 先同步发布关闭的接纳，再把回调排进失效协程，所以 `Decide` 与今天的读方一样立即不再接纳，不等到 `ProofBridgeUntil`。
      - 失效回调（`closeBusinessAdmission` → 宽限期或 `BeginStop` → 阶段锁）在工作者自己的一个失效协程上依次执行，不在所有者的发布路径上，也不在任何调用方的协程上。合并排队中的失效时保留最强的原因：`closeProofCanceled`、`closeProofContextEnd`（走 `BeginStop`）强于 `closeProofExpired`（走宽限期，`closed_business_owner.go:67-71`），过期不会盖掉一次要停止的关闭。阶段锁被占住时只推迟这个协程，其他生产者的发布与 readyz 都不等它。
      - `eligibleForResult` 改为无副作用：只按工作者的状态与 `now` 给出判定，不关闭接纳，不调用回调。唯一保留的是 `wakePeerRecheck`（`material_eligibility.go:207`，它唯一的调用方）：非阻塞地唤醒后台的对等方复查再看一次时钟，不改状态，不调用回调，所以保留；`material_peer_recheck_test.go` 的三个用例（`TestInFlightRenewalAsksThePeers`、`TestInFlightRenewalClosesWhenThePeersAreSilent`、`TestInFlightRenewalStopsOneWindowAfterThePeersLastAnswered`）依赖这次唤醒，期望不变。`ProofBridgeUntil` 取决于 `contactAt`（「最近被确认」），`recheckPeers` 在多数回答时推进它（`material_peer_recheck.go:83`），所以这里也是一个发布点：推进 `contactAt` 之后工作者重新发布 `ProofBridgeUntil`，`Decide` 不会按旧值在承接中途关闭。`Eligible()` 的调用方不只是读方（激活 `member_business_activation_dqlite.go`、`member_business_stage_dqlite.go:24`、`joined_closed.go:353`、`closed_business_grace.go:203`、`business_gate_reopen.go:51`、`member_service_http.go:91`、工作者循环 `material_eligibility.go:546`），它们照常调用，得到同样的回答而不再触发失效；签名不变，这些调用方的代码不改。readyz、闸门等读方改读快照。
   5. **转发器原有的每代际副作用改为本代际的订阅方。** 观察移到进程之后，今天观察循环里每次成功观察顺带做的事（`member_forward.go:460-500`）不跟着移到进程，由本代际订阅（订阅的 context 是代际的，代际撤下时结束）：
      - 每次成功观察调用本代际的 `hold.reconsider("leader_observed")`。订阅方在 `Superseded()` 上醒来，但 `Superseded()` 在任何发布时都关闭（资格确认、余量的发布也算），所以先比较 `ObservationSeq`：比上一次处理的大才算一次新的成功观察；
      - 同样只在新的成功观察上，若 `Leader` 不是本成员且本代际的 hub 还有会话，结束这些会话（今天的 `f.sessions()`/`f.drop()`）；0110 的领导处理器与 hub 兜底落地后由它们取代，在那之前保留这一条电平式规则；
      - `Leader` 相对本代际上一次看到的值变化时（本代际第一次回调也算，与今天新代际的第一次观察相同），记「business follows a new database leader」，字段与今天相同（`new_leader`、`this_member`、`leads`、`learned`、`agent_sessions_closed`、`old_leader`、`since_last_observation_ms`），关闭了会话时再记今天的第二行；
      - 重新开放的通道一半读快照的 `RouteCounted`，只认本代际自己的探测（GWKS-969 的规则不变）。

2. **readyz、业务准入、成员应答都由同一份快照推出。** `memberstate` 提供三个纯函数，输入只有快照、当前时间与路径类：`Ready(s, now)`、`Decide(s, now, class)`、`MemberAnswers(s, now)`。readyz、闸门、`memberServiceHandler`、转发的 `wrap`、带令牌的 healthz、agent 接入的中继、重新开放的通道一半都改为调用它们，删掉各自的判断。回答 readyz 与 healthz 时不做 I/O，不拿任何会跨 I/O 持有的锁。规则相对今天的变化：
   1. **一个 leader 事实，readyz 的规则不变。** readyz 仍只按 0109 决策 14 的节点判定离开入口，不按观察的新鲜期；`Decide` 仍要求 `LeaderFresh`。观察属于进程，代际重建不再让它归零，GWKS-960 的重建情形消失；进程刚启动的情形由决策 14 覆盖（节点判定的「没有 leader」从进程启动算起）。GWKS-906 是决策 14 的实施缺陷，不是规则的缺口：失去多数的成员上，节点判定间歇地回到 `Known`。从代码能看出的可能来源有两个：本地询问回答了 leader 且这次询问开始于这段的起点之后（`node_leader.go:86-105` 的 `answered`），例如一个因写入进行中而重新开始选举计时、仍报告旧 leader 的节点；或者一条 `following` 记录。实施第 0 步先加上差异 3 表中按来源的 Debug 行，在 GWKS-906 的场景下复现，按它显示的来源修正判定；修正以后的上界按决策 14 的效果表：`@160ms` 上原是 leader 的成员 2.4–4.8 s、原是 follower 的 4.8–7.2 s，每有一次进行中的慢写多出那次写的时长，都在决策 14 验收的 10 s 之内。如果来源是「节点确实还在跟随旧 leader」，那就是决策 14 已接受的「进行中的慢写」情形，记入测量结果，不另改规则。
   2. **通道在用与否只判一次，没在服务就不就绪。** `Routed` 在构造时定下，本代际不变；重新开放的通道一半只在 `!Routed` 时答真，`Routed` 而本代际还没有计数探测时答假（GWKS-971）。`Routed && !RouteServing` 时：readyz 回 503 `forward_not_ready`（码已有），不领导的成员不在本地处理业务请求，也回 503 `forward_not_ready`。`Serve` 出错时本代际结束并重建，不会永远停在这个状态。
   3. **带令牌的 healthz（`probe_member`）不为鉴权或作答等集群；会话照旧从权威存储读。** 这一类请求由它自己的鉴权器处理，不是共用的 `managementAuth` 里的一个分支，别的路由走不到它。处理顺序：
      1. 闸门不接纳业务时，按 0109 决策 4 的补充回这个状态的关闭拒绝，**立即**回，不等重新开放（去掉 0109 决策 4 的「一处时序差」）。这与今天相同，在鉴权之前。
      2. 格式不对的凭据（不是平台令牌的格式，cookie 长度不是 64，bearer 在本地验签失败，`api/auth.go:166-182`）直接按今天的 401 拒绝，不发起任何核对。
      3. **平台令牌**在 store 现有的平台令牌缓存里（`platformTokenCacheTTL`，1 分钟，ADR 0041 决策 7、ADR 0085 决策 7、ADR 0100 决策 7 已接受这一跨成员的时长）：按缓存的令牌与所属用户鉴权，用时再核对令牌的到期、范围（`tokensWithinScope`）、所属账号的停用与锁定（与今天缓存命中时相同），按快照作答（`schedulable` 取算出的角色 `Role(s, now)`，不问数据库）。这一路径不在请求里写 `last_used_at`：到期该写时交给一个后台写入，以 W 为截止，每个令牌同一时刻最多一个、整个进程最多 2 个，正在写或名额已满时跳过这一次（`store/platform_tokens.go:230-234` 今天在 `context.Background()` 上同步写）。缓存由本成员上任何一次成功的令牌核对填入，不是只由探测填入。没有新的缓存，也没有新的例外。
      4. **会话**，以及缓存里没有的平台令牌：只在 `Ready(s, now)` 为真且 `LeaderFresh` 时做权威核对，用 ADR 0147 决策 10.1 的只读会话核对（或平台令牌的核对，不拿写入名额），在单独的协程上做，这个协程自己的 context 以 W 为截止。同一凭据同一时刻最多一个；整个进程同时最多 2 个，少于业务库的 4 个连接（`database_process_linux.go:126`），满了就按前提不成立处理：长度合格的随机 cookie 能通过格式检查，名额不少于连接数时，一个卡住的 leader 会让这些核对占满全部连接。核对协程的 context 在 W 时结束，已经发给 leader 的那条只读语句也随之结束（截断只读核对没有副作用）；即使一条语句停在失去多数的旧 leader 上不返回，占住的也只是这 2 个名额之一，名额满时探测立即得到拒绝，不等。请求最多等 H（决策 14 的保持时间）。没等到、前提不成立或名额已满时立即回快照此刻的拒绝：503，`X-Gpuworks-Refusal` 带 `Decide` 此刻给鉴权这一类的代码（例如 `stateLeaderUnknown` 中 readyz 仍是 200，而这里是 `no_known_leader`），不带摘要。被放弃的核对稍后成功时，平台令牌照常进 store 的缓存，会话不缓存。这个回答透露的不比不带令牌的 readyz 多。
      5. 鉴权成功后按快照作答。正文里的节点数与 agent 会话数（`healthCounts`，今天每次以 1 s 为限读一次 `CountNodesContext`，`api/nodes_core.go:28,59-66`）只在 `Ready && LeaderFresh` 时读；否则省略这两个字段（它们本来就是可选的，读不到时今天也省略），少数派成员上的探测不为它多等 1 s。

      所以少数派成员上：用平台令牌、且令牌在本成员上 1 分钟内核对过（每隔几秒探测一次的监控总是如此）的探测在 1 s 内得到带成员状态的摘要（`business_ready`、`entry_candidate` 为 false）；用会话 cookie 的探测与冷令牌最多等 H 后得到带码的 503（GWKS-963）。少数派成员上，会话核对仍是一次要到达 leader 的复制库读，0147 只保证它在 W 时以 `CLUSTER_*` 拒绝结束，所以成员状态的回答靠令牌缓存与快照，不靠这次读：请求等的是 H，不是 W。监控与 `gpuworks status` 这类必须在少数派成员上得到回答的探测用平台令牌，运维文档（`docs/reference/api.md` 的 healthz 一节）随实施写明。会话按请求读库、在所有成员上立即失效（ADR 0085 决策 7、ADR 0100 决策 7、`docs/reference/api.md:300`）不变。
   4. **拒绝的连续段只由连续段开始之后接纳的请求结束。** 最外层入口把接纳时刻放进请求的 context；`served(admittedAt)` 与重新开放的结束都只认 `admittedAt` 晚于连续段开始的请求（GWKS-897）。
   5. **readyz 的用时可见。** 用时从处理器读完请求头开始算；新连接另经 `ConnContext` 记下接受连接的时刻，长连接上的请求不算连接建立的时间。超过 1 s 的 readyz 不逐条记：每 30 s 最多一行 Warn，带这段时间里的次数、最长用时与各阶段的用时。回答路径不再拿锁之后，GWKS-951 剩下的 2–4 s 是在请求到达处理器之前还是之后，由这行日志判定。

   保留 0109 的有意例外（决策 3、7、10、14）：就绪余量内 readyz 先回 `proof_headroom` 而业务照常处理；节点判定失去多数时 readyz 先回 `no_known_leader` 而业务按 `LeaderFresh` 判定；观察过了新鲜期而节点判定仍有 leader 时 readyz 200 而业务回 `no_known_leader`（0106 决策 2 的理由：选举期间不把整个入口池摘掉）；都没有空间时只有 `business_write` 回 507。GWKS-907 第三个触发里「readyz 503 `proof_headroom` 时业务照样被接收」是第一处例外。它与今天的行为、0109 决策 3 的这处例外一致，但是否保持是待产品负责人决定的问题（ADR 0147「修订与反转」中的待定一项，建议选项 A：保持）；本 ADR 按 A 写，产品负责人选 B 或 C 时只改 `Decide`（B）或 `Ready`（C）在 `proof_headroom` 上的一行。那时被持有的请求怎样限住归 ADR 0147。

3. **持有上限与带码的拒绝只有一处：ADR 0147。** 成员为一个业务请求等集群的上限、到时的码，以及集群的等待错误怎样映射成答复，都由 ADR 0147 定义，本 ADR 不另定上限、码或状态码，决策 2 的拒绝都以那个类型产生。本 ADR 只提供服务状态的输入，0147 需要时读快照，不另起观察：节点说出的 leader 有变化（`NodeLeader.Epoch` 前进，0147 决策 10.2 据此重新开始找 leader）；节点说出的 leader 换成另一个成员（`NodeLeader.IdentityEpoch` 前进，0147 决策 10.3 只据此关闭连到前一个 leader 的连接）；本成员失去领导（`DatabaseRole` 变假或 `RoleEpoch` 改变）。各字段的定义见决策 1 差异 3 的表。

4. **一个交接者，三个触发（修订 0125 决策 9，落实 0109 决策 7）。** ADR 0125 决策 9 的交接（`cluster/stall_handover.go`）改为通用的交接者：同一个五分钟间隔、同一时刻只有一次尝试、只在本成员仍是 leader 时交出；维护阶段不是 `serving` 时不交接（今天卡顿交接也不看，一并补上）；只在边沿记日志。
   - **卡顿超过选举超时**：今天的触发，不变。
   - **数据目录余量 `critical`**：0109 决策 7 原文实施（每 10 s `statfs` 加最新快照大小、两级、两次采样的滞回、`MEMBER_STORAGE_LOW`/`MEMBER_STORAGE_CRITICAL`、healthz 摘要、`cluster status`、诊断检查 `member_storage_headroom`、横幅、leader 每 30 s 问一次各投票成员）。
   - **CPU 饥饿**：每 1 s 读 server 与辅助程序各自所在 cgroup 从叶子到根每一级的 `cpu.stat`（经 `/proc/<pid>/cgroup` 找到路径），取最坏的一级。server 自己在单元 cgroup 下的叶子里（`pluginexec/cgroup_detect.go:95-105`），`cpu.max` 设在单元或更上层时叶子的 `nr_throttled` 为 0，所以必须逐级读。判定用墙钟比例：过去 H 内某一级被节流的周期数占该级周期数（`nr_throttled`/`nr_periods` 的增量）达到一半即为饥饿，不用 `throttled_usec`（它可能按 CPU 累加，见「实施前测量」）。cgroup v1 的 `cpu` 控制器有同样的两个计数，按 `/proc/<pid>/cgroup` 的 `cpu` 行找到时同样读（v1 的路径相对该层级的挂载点，所以与 `pluginexec/cgroup_detect_linux.go:20-31` 对 v2 的做法一样经 `/proc/self/mountinfo` 找到挂载点）；`nr_periods` 增量为 0 的层级没有配额，跳过；两者都读不到时检测关闭并记一次日志。不设配额的争用（宿主机超卖、吵闹的邻居）不在检测之内。采样由一个不带构建标签的包实现，读取的文件可注入，app 只装配。
   - **饥饿按窗口判，不按此刻。** 与卡顿相同：五分钟内被判为饥饿过的成员不选为目标。目标还要求它的回答里每个判定字段都在：`/_member/stalls` 的回答加上 `starved_within` 与余量级别，较旧版本的成员不带这些字段时算作未知，不选为目标（滚动升级是维护阶段，本来就不交接）。余量触发另要求目标的余量为 `ok`。
   - **饥饿的 leader 也能完成一次尝试。** 尝试照旧现场问每个投票成员（每个 `StallQuestionTimeout`，整次 `stallHandoverTimeout`）；一个成员没在时限内回答时，用 `PeerHeadroom` 里它最近一次的回答判定（30 s 轮询同时取余量与 `/_member/stalls`），前提是那次回答不早于 60 s（两个轮询周期），否则不选；缓存回答里的卡顿起点 `since` 按经过的时间推算。
   - **507 与摄入限流是状态，不是尝试的结果。** `MemberAnswers`/`Decide` 由快照推出：本成员余量为 `critical`、算出的角色 `Role(s, now)` 为真、`PeerHeadroom` 里没有一个投票成员最近一次（不早于 60 s）回答 `ok`，这三条同时成立时 `business_write` 回 507、按 0109 决策 7 限流摄入；维护阶段同样生效。任何一条不成立时立即恢复，不等下一次尝试。交接的尝试照旧进行（受五分钟间隔与维护阶段约束），成功交出后 `DatabaseRole` 变假，507 随之结束。
   - **码。** 交接的结果仍用现有的 `CLUSTER_LEADERSHIP_HANDED_OVER_AFTER_STALL` 与 `CLUSTER_LEADERSHIP_KEPT_AFTER_STALL`，加参数 `trigger`（`stall`、`storage_headroom`、`cpu_starvation`），en/zh 文案按参数写出触发；不加新码。
   - **边界：** 交接只决定本成员交给谁，选举由辅助程序决定，仍可能选到饥饿的成员。三台里两台同时饥饿时，提交需要一个饥饿的成员确认，任何交接都消除不了；建议把这种情形定为 CPU 饥饿验收场景的期望之外，由产品负责人确认（见「待定」）。

5. **辅助程序不留 core 文件：只降软限制，所有拉起辅助程序的路径都覆盖。** `helperCommandAs` 在第一次被调用时（`sync.Once`）把 server 进程的 `RLIMIT_CORE` 软限制设为 0，硬限制不动；函数为 `limitCoreDumps()`，放在 `cluster/helper_core_limit_linux.go`，构建约束与 `database_supervisor_linux.go` 相同（`//go:build linux && dqlite`）。三条拉起路径（运行时、恢复与检查的 `runHelper`、隔离节点）都经它，子进程继承，不存在先拉起再设的竞态。设置失败时记一行 Warn 并照常拉起。
   - **不在服务单元里加 `LimitCORE=0`。** 它同时设软、硬两个限制，硬限制降下之后非特权进程不能再升；已安装的成员也不会重写单元。进程内的软限制对新装与已装的成员相同，排障时运维可以用 `prlimit --pid <server> --core=unlimited` 临时恢复（之后拉起的辅助程序也随之恢复，排障结束要改回）。
   - **server 自己也不再写 core。** 软限制是整个进程的：server 进程里有 secretbox 的密钥、云厂商凭据与会话哈希，这是有意的结果，不只是辅助程序的副作用。在单元的附加配置里设 `GOTRACEBACK=crash` 的运维得不到 core，只得到协程栈；运维排障文档随实施补上这一点与上面的 `prlimit` 做法。
   - **之后拉起的子进程都继承。** 暴露隧道（cloudflared）、体验环境的启动器、自安装的执行器、云厂商诊断、插件宿主（插件本来就设为 0）都不再写 core。
   - 内核对管道形式的 `core_pattern` 不按 `RLIMIT_CORE` 截断交给处理程序的内容，处理程序各自决定是否落盘（见「实施前测量」）；完整的保护要辅助程序自己设 `PR_SET_DUMPABLE=0`，见下面企业版的跟进。

### 企业版的跟进（不在本仓库）

- 辅助程序按 ALPN `gpuworks-dqlite-sql` 把它那一端 SQL 连接的存活上限也固定为 3 s（0109 决策 18 的辅助程序一半，GWKS-907 余下的部分）。
- 辅助程序启动时 `prctl(PR_SET_DUMPABLE, 0)`（GWKS-1023）。之后 `/proc/<辅助程序>/` 归 root 所有；本仓库今天不读辅助程序的 `/proc`，改动时要保持如此。
- 节点在饥饿时不参选或尽快让位（GWKS-827 中选举落在饥饿成员上的部分）。

### 解决与不解决的单

- 本 ADR 解决：GWKS-960、963、971、897（决策 1、2；GWKS-963 按决策 2.3：用平台令牌的探测在少数派成员上 1 s 内得到成员状态，用会话的探测在 H 内得到带码的 503）；GWKS-829（决策 4）；GWKS-1023（决策 5，`PR_SET_DUMPABLE` 除外）。
- GWKS-906：由决策 2.1 的第 0 步测量来源后在决策 14 的规则内修正；上界按决策 14 的效果表。
- GWKS-827：部分。cgroup 配额（v2 与 v1）下的饥饿由决策 4 交出；不设配额的争用不检测；选举落在饥饿成员上的部分是企业版的跟进。
- GWKS-951：决策 2 去掉回答路径上的锁；剩下的用时是否在 server 之外，由决策 2.5 的日志判定，不在这里猜。
- GWKS-907、GWKS-913：卡顿交接与 server 一端的 3 s 存活上限已经实施；辅助程序一半是企业版的跟进；被持有的请求归 ADR 0147；评论 3 的 readyz 与准入一致性待产品负责人决定（见决策 2 末段）。
- GWKS-927、GWKS-931、GWKS-899、GWKS-1029：持有上限、读写开始之前的等待、会话核对的准入与 context、等待错误的答复归 ADR 0147，本 ADR 不定义。
- GWKS-1026：归 ADR 0147，归因待复跑确认。分析：MCP 的工具列表本身不碰集群，作答之前的集群等待只有管理鉴权（会话核对在写入名额后面，或平台令牌缓存过期后的两次池读）与 `mcp_enabled` 设置的一次池读（不收 context）；从代码看不出 5.27 s 是哪一次等待。
- GWKS-910：资格确认到期时调度角色同时丢掉，是 0109 决策 9 的设计，单子的评论 1 要的说明由它回答；连续约 70 s 续不上的原因从代码里看不出来（`membership_unconfirmed` 是续期失败的结果：已确认的成员名单只由成功的续期更新），要 leader 上那次停顿报告的协程栈，本 ADR 不解决。

### 反转与修订的决定

- 0109 决策 1 表中 `ProofValidUntil` 一行：改为工作者发布的 `ProofAdmitUntil` 与 `ProofBridgeUntil`（决策 1 差异 4）。0109 决策 10、11 的承接语义不变，只是由工作者发布、纯函数判定。
- 0109 决策 1 的订阅方表：加上决策 1 差异 5 的本代际订阅方；转发器的观察落到进程（0109 原文本已如此规定，代码是每代际一个）。
- 0109 决策 4「一处时序差」（带令牌的 healthz 最多等 3 s 看资格确认是否重新打开）：去掉，healthz 立即回答。
- `probe_member` 的鉴权：改为它自己的鉴权器（决策 2.3），平台令牌按已接受的 1 分钟缓存（ADR 0041 决策 7、ADR 0085 决策 7、ADR 0100 决策 7）作答，会话照旧按请求读库；没有新的缓存，ADR 0085 决策 7、ADR 0100 决策 7 与 `docs/reference/api.md` 的承诺都不变。
- 0125 决策 9：交接者通用化，目标的判定加上「五分钟内饥饿过」与余量，缺字段即不选，交接加上维护阶段的检查，码加 `trigger` 参数。
- 本 ADR 的上一稿曾提议「readyz 在观察过了新鲜期加 H 时回 503」，与 0109 决策 14 不采用的「按观察的新鲜期判定」相同，且在 `@160ms` 上超出决策 14 的 10 s，并会在三个辅助程序同时卡顿时摘掉整个入口池；已撤回。0109 决策 14 与 0106 决策 2 不变。

### 业务代码不再需要知道的

- 没有哪个读方再判断「这个成员能不能服务」或去问 leader：readyz、闸门、healthz、转发、中继都读快照的纯函数；新的读方只能读快照。
- 只在 leader 上的工作者与插件不需要知道余量、饥饿或卡顿：交接者把领导权交出去，它们随任期结束（0109 决策 2）。

## 不采用的方案

- **readyz 按观察的新鲜期回 503**（无论是新鲜期一过，还是新鲜期加 H）。0106 决策 2 与 0109 决策 14 的理由：选举或共用存储卡顿时每个成员都过新鲜期，整个入口池被摘；观察每次以 2 s 为限，辅助程序的循环卡顿超过 2 s 时三个成员同时观察失败。
- **readyz 与业务各自保留自己的 leader 来源，只把两者的窗口调齐。** 两个来源各有各的清除时机，调齐的数在下一次改动时又会分开。
- **所有者的定时器在截止时刻发布资格确认过期。** 会在一次慢续期时让所有成员一起关闭（0109 决策 10、11 的承接被绕过），失效回调还会在所有者的发布路径上等阶段锁。
- **`probe_member` 不鉴权，直接回摘要。** 摘要比 readyz 多出调度角色、入口候选与余量，0109 决策 4 规定它带令牌。
- **会话也进 `probe_member` 的缓存（本 ADR 的上一稿）。** 会话按请求读库、删除后在所有成员上立即失效是 ADR 0085 决策 7、ADR 0100 决策 7 的决定，也是 `docs/reference/api.md` 对用户的承诺；ADR 0085 决策 7 还要求延长任何缓存时同时给出跨进程失效。为一个健康摘要放松它不值得：需要在少数派成员上得到回答的探测用平台令牌即可。
- **在服务单元里加 `LimitCORE=0`。** 见决策 5。
- **只读本进程 cgroup 的 `cpu.stat`，或用 `throttled_usec`。** 见决策 4。

## 取舍与代价（按 1000 节点 / 3000 实例）

- leader 观察从每代际一个、加每次带令牌 healthz 与每次调度事务各一次 `FindLeader`（`LocalSchedulingLeader` → `db.Leader` → `client.FindLeader`，`store/runtime_dqlite.go:248-251`，`cluster/database_process_linux.go:163-170`），变为每个进程一个（500 ms）；请求路径上不再有 `FindLeader`。调度事务的提前拒绝改读 `DatabaseRole` 之后，失去领导之后最多晚一个新鲜期才生效；它只是提示，`BeginSchedulingLeadership` 现场查询，是围栏。
- 新增的周期性工作与节点数、请求数无关：每成员每 1 s 读两条 cgroup 路径上每一级的 `cpu.stat`（通常 3–5 级），每 10 s 一次 `statfs`，leader 每 30 s 问每个投票成员一次。
- 每个业务请求在最外层多一个 context 值（接纳时刻，决策 2.4），网关也在其中；替换掉的是每请求对资格确认与观察的读取。
- `probe_member` 不新增缓存：平台令牌用 store 现有的缓存；核对的协程整个进程最多 2 个，少于业务库的 4 个连接。
- 代价：用会话 cookie 的探测在少数派成员上只得到带码的 503；server 不再写 core；不设配额的 CPU 争用不触发交接。

## 验证

- **纯函数**（不带标签）：让位一行：`StepDownFence` ≥ `ObservationSeq` 且 `Leader == Self` 时，在新鲜期内任何 `now` 上 `Role` 为假、`Decide` 回 `no_known_leader`；所有者测试：每次发布（观察、让位、定时器、其他生产者）之后，存的 `DatabaseRole` 等于发布时刻的 `Role(s, now)`，`RoleEpoch` 在每次由真变假时前进一次；`Ready`、`Decide`、`MemberAnswers` 按快照的每个字段取值的表；不变式「`Ready` 为真时 `Decide` 不拒绝，例外只有决策 2 末段列出的几处」；`now` 越过 `ObservedAt` + 新鲜期、`ProofAdmitUntil`、`ProofBridgeUntil` 时纯函数的回答随之改变，与定时器是否已发布无关。
- **所有者**（不带标签）：
  - 并发的生产者各发布自己的字段，没有一个字段丢失；被替换的生产者的迟到发布被丢弃；发布顺序（先替换、后关闭通道）；
  - 字段分类测试：每个字段都标了生命期；
  - `NodeLeader.Epoch` 只在 `Known` 由假变真、或 `Leader` 换成另一个非零 id 时前进，`Since`、`NoMajority` 的变化不让它前进；`NodeLeader.IdentityEpoch` 只在 leader id 换成另一个非零 id 时前进：A → 没有 leader → A 让 `Epoch` 前进而 `IdentityEpoch` 不动，A → B 两者都前进；`RoleEpoch` 只在 `DatabaseRole` 由真变假时前进（ADR 0147 读的三个边沿）；
  - 让位：一次让位的发布之后，不经新的观察，`Decide` 立即以 `no_known_leader` 拒绝，`DatabaseRole` 为假；序号不大于 `StepDownFence`、说本成员领导的迟到观察不让它恢复，序号更大的观察才恢复；
  - 本代际的订阅方只在 `ObservationSeq` 前进时动作：资格确认、余量的发布不触发会话结束与 `hold.reconsider`；
  - 撤下代际之后所有「代际」字段为零，观察、`ObservationSeq` 与 `SessionsVersion` 保留；新代际的会话在「别的成员领导」的观察上被结束，上一代际的订阅方不再被调用；「business follows a new database leader」一行的字段与今天相同。
- **资格确认**（不带标签）：慢续期跨过截止时刻时照常接纳，经 `Decide` 与经 `armExpiry` 两条路径都是；续期 context 提前结束时 `AfterFunc` 先发布关闭，`Decide` 在回调执行之前就已拒绝；续期 context 结束后关闭；`Eligible()` 被激活、宽限期、闸门重新开放等调用方调用时不关闭接纳、不调用回调；排队中的「过期」与「context 结束」合并后执行的是 `BeginStop` 一路；阶段锁被占住时 readyz 在 50 ms 内回答，其他生产者的发布不被推迟；承接期间 `Ready` 回 `proof_headroom` 而 `Decide` 接纳。
- **`probe_member`**（不带标签）：平台令牌缓存命中时不做任何 I/O 作答，到期该写的 `last_used_at` 不在请求里写；会话在任何状态下都不从缓存作答；格式不对的凭据不发起核对；同一凭据最多一个核对、整个进程最多 2 个，满了立即回拒绝；后台的 `last_used_at` 写入以 W 为截止、最多 2 个；冷凭据在前提不成立时立即回 `Decide` 给鉴权类的代码，在核对挂住时 H 后回拒绝；`Ready && LeaderFresh` 不成立时不读节点数；鉴权器只挂在 `probe_member` 一类上（按路径类表逐行断言）。
- **外层链契约测试**（带标签）：readyz、闸门、healthz、转发由同一组快照驱动，逐格断言状态码、`X-Gpuworks-Refusal`、`Retry-After` 与正文；加 `Routed && !RouteServing` 一行。
- **带真实辅助程序的用例**（带标签，先在 master 上失败）：
  - 真实少数派成员：1 分钟内用过的平台令牌在 1 s 内得到摘要；会话 cookie 与冷令牌在 H 内得到带码的 503（GWKS-963）；
  - follower 重建业务代际：观察不丢；新代际的第一次读取完成之前 readyz 是决策 14 的 503（不带拒绝代码，最多 S），之后为 200，不再出现 readyz 200 而业务因丢了观察回 `no_known_leader` 的窗口（GWKS-960）；
  - 激活时通道还没开始服务：重新开放不在第一次计数探测之前结束；`Serve` 失败时本代际结束并重建（GWKS-971）；
  - GWKS-906 的场景（停掉两个成员）：失去多数之后超过决策 14 效果表的上界、再加上那时进行中的写的时长（决策 14 原文），readyz 不再回 200；一次 `Known` 来回翻转不关闭任何到 leader 的连接；
  - 三个辅助程序的循环同时卡顿到档位容忍的上限：至少两个成员的 readyz 保持 200（0106 决策 2）；
  - 在 leader 存储上注入延迟（GWKS-1029 的形状），按 ADR 0147 的边界断言已认证的日志检索；
  - leader 卡住时，大量格式合格的随机 cookie 打到 `probe_member`：同时进行的核对不超过 2 个，同一时刻的业务读仍能取到连接；
  - `RLIMIT_CORE`：运行时、`runHelper`、隔离节点三条拉起路径的子进程 `/proc/<pid>/limits` 读回软限制为 0、硬限制不变。
- **单元**：关闭前接纳的请求完成不结束拒绝的连续段（GWKS-897）；成为 leader 时立即轮询一次 `PeerHeadroom`，本身为 `critical` 的新 leader 不因空的 `PeerHeadroom` 回 507 等满 30 s；余量采样（注入 `statfs` 与快照文件）的级别与滞回；饥饿采样（注入 cgroup 文件）：配额设在祖先一级、多级取最坏、没有配额的层级跳过、v1 路径经 mountinfo、读不到时只记一次；交接者：三个触发、同一间隔内两个触发、维护阶段、较旧版本的对等方（缺字段不选）、饥饿时用缓存的回答、三种结果与 `trigger` 参数；507 在无法尝试（间隔已用、维护阶段）时照样生效、对等方恢复 `ok` 后立即结束。
- **规模**：决策 2.4 改动了每请求路径，用 `GPUWORKS_FLEET_NODES=200` 在改动前后各跑一次 `TestFleetGatewayLoadAcrossProcesses`，对比 server 的 CPU 秒数。
- **预期的改动**（「改代码或数据，不改校验」只允许随有名字的决策改变期望）：
  - `member_chain_contract_table_test.go` 中 `stateLeaderUnknown` 的 `member healthz` 与 `member healthz, gzip` 两格：随决策 2.3 按凭据分成两个状态，平台令牌已在缓存里时仍是 `memberHealth(1, true)`（不带节点数，因为 `LeaderFresh` 为假），会话与冷令牌时是 `notReady(refusalNoKnownLeader)`；同一行的 `readyz: ready(1)` 与 `:483-487` 的缺口项不变（readyz 规则不变）。
  - `business_gate_reopen_test.go` 的七个用例只发业务请求或 readyz（已核对，没有一个覆盖 healthz），期望不变；healthz 立即回答是新增的断言。
  - `cluster_upgrade_reopening_route_test.go:96,340,347` 的准备步骤（直接设置 `f.server`、`f.counted`）改为发布 `Routed`、`RouteServing`、`RouteCounted`，经它构造成员的 `member_reopening_rebuild_test.go:46,94` 随之改用；断言不变。
  - 其余现有断言不放宽。上一稿列出的 `selfinstall` 单元全文对照测试不再改动（决策 5 不改单元）。
- **实施前测量**（评审提出、仓库里看不出、未验证的三点）：
  - 辅助程序在一次提交等 fsync 时是否回答只读查询（决定 GWKS-1029 的等待在 Go 一侧还是辅助程序里；归 ADR 0147 的边界，测量结果同时记在这里）；
  - cgroup v2 的 `throttled_usec` 是否按 CPU 累加（决策 4 不依赖它，测量用来确认不依赖是对的）；
  - `RLIMIT_CORE` 软限制为 0 时，systemd-coredump、apport、abrt 在管道形式的 `core_pattern` 下各自是否落盘。
- 每个行为修复至少一个变异体，在单独的工作区里运行，先失败。
- 真机：以上场景按原单的复现步骤复测；GWKS-827 在单元 cgroup 上设 `cpu.max 5000 100000`，断言 leader 交出。

## 实施

一张单一个提交为主：
0. 节点判定按来源的 Debug 行，在 GWKS-906 的场景下测量（同时做上面的三项测量）；
1. `memberstate` 包、所有者、串行的发布路径与各生产者的发布，旧的判断不变，契约测试对着纯函数跑；
2. 读方逐个改为读快照，删掉每代际的观察与各自的判断，加上本代际的订阅方（GWKS-960、963、971、897、951 的日志）；资格确认的发布与失效协程；`probe_member` 的鉴权；GWKS-906 按第 0 步的结果修正；
3. 交接者通用化与余量（GWKS-829），CPU 饥饿（GWKS-827）；
4. core 文件（GWKS-1023）。

业务代际的激活与关闭代码（成员管理面与业务面的拆分在另一处进行）不在本 ADR 内改动；所有者只要求代际装上、撤下时经闸门发布一次。

## 待定

- 三台里两台同时 CPU 饥饿是否属于 CPU 饥饿验收场景的期望。建议：不属于，期望只覆盖一台；验收把两台饥饿的窗口记为超出定义。需产品负责人确认。

## 后果

- 「能不能服务」只有一个答案；新功能不再加一个轮询或一个时限。
- readyz 说就绪时业务会被处理或转给一个可达的 leader，例外只有 0109 列出的几处，且每处有上界。
- 用平台令牌的健康探测在少数派成员上也有回答，不为鉴权等集群；会话的失效承诺不变。
- leader 在磁盘将满、CPU 被配额饿住时让出领导权，前提是还有健康的成员可交；无处可交时只拒绝写入，不再写满。
