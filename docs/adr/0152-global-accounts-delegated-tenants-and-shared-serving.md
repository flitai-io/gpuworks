# ADR 0152: 全局账号与多租户成员关系、受控宿主租户委托、租户组上限与跨租户共享路由

日期：2026-12-17（2026-12-21 按架构评审修订） · 状态：提议中（修订 [ADR 0094](0094-tenant-as-ownership-scope.md) 决策 1、3、4、9，修订 [ADR 0136](0136-tenant-accounts-sign-in-and-compatibility.md) 决策 1–4、6、10、11，修订 [ADR 0143](0143-multi-factor-sign-in.md) 决策 2、4、6，修订 [ADR 0099](0099-resource-ownership-classified.md) 决策 3、4 并补充其决策 1、2、4，修订 [ADR 0100](0100-account-and-tenant-states.md) 决策 1、6 并补充其决策 5、8，修订 [ADR 0101](0101-action-authorization.md) 决策 3、5、6、7，修订 [ADR 0103](0103-metering-facts.md) 决策 1；补充 [ADR 0102](0102-count-limits-and-resource-scope.md) 决策 1、3、4、6 与 [ADR 0104](0104-audit-events.md) 决策 7 及其 2026-12-20 修订；扩展等级的说法见 [ADR 0084](0084-extension-levels-and-table-kind-registry.md)）

## 背景

[ADR 0094](0094-tenant-as-ownership-scope.md) 与 [ADR 0136](0136-tenant-accounts-sign-in-and-compatibility.md) 假定每个租户各自拥有一套独立账号、独立的 `/t/<slug>/login` 登录入口与租户级 `admin` 角色，编译模块经 `Host` 只读租户，且部署永不跨租户被网关路由。这套形态在多租户实际演进中遇到四类结构性摩擦：

1. **同一人跨多个租户的重复账号与分裂登录**：当一台 server 为同一组织承载多个隔离租户（如不同项目、开发与生产环境）时，按租户拆账号意味着同一人要维护多套用户名、密码、外部身份链接与 MFA 因子（[ADR 0143](0143-multi-factor-sign-in.md)），分别从不同 `/t/<slug>/login` 登录；外部目录连接器也不得不为同一身份源按租户重复配置与对账。目前尚未存在多租户生产数据，是把账号模型改为全局唯一身份加多对多成员关系的无痛窗口。
2. **扁平与多级治理的角色冗余与委托缺口**：非默认租户内建的租户管理员角色与扩展层多级组织委派角色重叠，且 [ADR 0136](0136-tenant-accounts-sign-in-and-compatibility.md) 决策 10、11 将建/改/启停租户硬锁给平台管理员、只给模块提供只读租户接口，导致编译模块无法在守住核心容量与审计不变量的前提下把子树内的租户、成员与审计只读查看权委派给组织级管理员。
3. **一组租户的联合硬上限与配额超卖**：[ADR 0102](0102-count-limits-and-resource-scope.md) 只有单租户与单账号两层上限。多租户共享同一上层预算（例如一组租户允许静态配额之和大于共同上限、运行时由共同硬帽子兜底）时，核心缺少不感知组织树的通用「租户组上限」执行点。
4. **跨租户受控模型推理复用**：[ADR 0099](0099-resource-ownership-classified.md) 决策 4 规定网关只路由本租户部署，[ADR 0103](0103-metering-facts.md) 决策 1 假定请求租户与被调用部署租户永远相同。需要把公共或指定租户的部署以只读推理方式共享给其他租户时，既不能跨租户迁移部署、破坏 `tenant_id` 隔离，也不应在部署运维路径上施加阻塞上层网关容灾切流的硬写拦截。

本 ADR 仅定义开源核心的纯机制与扩展契约；组织树结构、目录同步映射、共享目录产品流与功能可用性策略留在扩展中。

## 决策

1. **账号、外部身份与 MFA 因子改为平台全局实体；新增多对多成员表 `tenant_memberships`（修订 ADR 0094 决策 1、3、4、9，ADR 0099 决策 3，ADR 0143 决策 2、4、6）。**
   - `users` 与 `user_identities` 去掉 `tenant_id` 列，从租户数据移入平台全局身份清单（`// Ownership: platform.`）：用户名 `users(username)` 与外部身份 `user_identities(source, subject)` 恢复全平台唯一；`users` 新增可空列 `last_active_tenant_id`（`INTEGER NULL`）记录该账号最近一次活跃的租户（供决策 2 登录后恢复上下文）；`local_admin` 为全站恢复管理员标记，底线计数（ADR 0100 决策 4）在全局 `users` 上保证至少存在 1 个启用且未锁定的 `local_admin`。
   - `mfa_factors`、`mfa_totp_factors` 与 `mfa_challenges`（[ADR 0143](0143-multi-factor-sign-in.md)）随 `users` 去掉 `tenant_id`，按全局 `user_id` 绑定（`mfa_challenges` 唯一键为 `token_hash`），同一个人在所有租户下共用同一套第二因素；`notice_reads`（[ADR 0099](0099-resource-ownership-classified.md)）随 `users` 归属全局账号。
   - 新增租户数据表 `tenant_memberships`（`// Ownership: tenant.`）：列为 `tenant_id`（`NOT NULL; check:tenant_id > 0`，无默认值）、`user_id`（`NOT NULL`）、`role`（`admin` 或 `user`）、`created_at`；唯一键 `(tenant_id, user_id)`，索引 `(tenant_id)`、`(user_id)`；加约束 `CHECK (role != 'admin' OR tenant_id = 1)`（决策 3）。
   - `management_sessions`、`platform_tokens` 与 `sign_in_tickets` 仍存 `tenant_id NOT NULL`，语义修订为「该会话/令牌当前绑定的活跃租户」；创建、认证与切换时均核对 `tenant_memberships` 存在 `(tenant_id, user_id)` 且目标租户处于活动状态。
   - [ADR 0099](0099-resource-ownership-classified.md) 决策 3 中 `deployments.owner_account_id`、`api_keys.user_id`、`benchmark_runs.created_by` 的 `tenantguard` 核对规则修订为：该 `user_id` 在 `tenant_memberships` 中属于资源所在租户，或该账号为平台管理员（默认租户的 `admin`）。

2. **登录统一收口为 `/login`，新增活跃租户切换路由与多标签页/长连接防护；连接器只操作全局账号（修订 ADR 0136 决策 3、3.1、4、6）。**
   - 取消按 slug 拆分的 `/t/<slug>/login`、密码登录请求体中的 `tenant` 字段与 `sign-in-options` 的 `tenant` 参数；所有用户统一经 `/login`、`POST /api/v1/auth/login` 与 `POST /api/v1/auth/login/mfa` 登录，租户 DTO 的 `sign_in_path` 统一为 `/login`。
   - 登录成功后按该账号在活动租户中的 `tenant_memberships` 选定初始活跃租户：仅属 1 个活动租户时直接进入，控制台隐藏切换器；属多个活动租户时，若 `users.last_active_tenant_id` 非空且仍指向该账号所属的活动租户则进入该租户，否则回退至最小 `tenant_id` 的活动租户，并更新 `users.last_active_tenant_id`。`GET /api/v1/auth/me` 返回当前 `tenant` 与所属活动租户摘要列表 `tenants[]`。账号无任何成员关系时回 `403 TENANT_MEMBERSHIP_REQUIRED`；所属租户全部停用时回 `403 TENANT_DISABLED`。
   - 新增会话路由 `POST /api/v1/auth/switch-tenant`（请求体 `{tenant_id}`，属于账号自己的路由，不另设动作）：校验目标租户活动且存在成员关系后，在同一事务更新当前管理会话的 `tenant_id` 与 `users.last_active_tenant_id`（**保留原会话的 `credential_ref` 不变**），并返回新的活跃租户信息，不重签发外部登录；启用核心审计时记录 `auth.switch_tenant` 审计事件。
   - **长连接重校验与多标签页防错写**：
     - 长期管理流（`/api/v1/events` SSE 见 `internal/server/api/events.go`、节点/容器终端流、日志跟踪流）在建立时记录打开时的租户 id，并在周期性 `managementStreamAccess` 复核（`internal/server/api/auth_stream.go`）中同时校验 `session.TenantID` 仍等于流建立时的租户（且成员关系与租户仍有效）；一旦检测到租户已切换，立即终止流（SSE 发送 `tenant_switched` 结束事件供控制台按新租户重连），杜绝平台管理员切到非默认租户后旧流继续推送平台全量事件。
     - 因为同浏览器多标签页共享同一个 `HttpOnly` 会话 Cookie，控制台发出的管理写请求携带当前标签页期望租户请求头 `X-GPUWorks-Tenant-ID`（无头时仅对非 Cookie 认证或未带头的旧脚本跳过）；若请求头存在且与当前 `session.TenantID` 不一致，server 直接拒绝并返回 `409 TENANT_CONTEXT_MISMATCH`，防止标签页 B 切换租户后标签页 A 静默改写错误租户。
   - 连接器经 `host.accounts`（ADR 0085）直接查找、建立、链接、锁定与停用全局账号，不再需要按租户分轨的 `Accounts().In(tenant)`；单租户安装（无额外租户时）经连接器或本地新建的账号自动写入默认租户（`tenant_id = 1`）的成员行，多租户成员关系由平台管理员或扩展经决策 4 维护。

3. **非默认租户不设租户级 `admin`；明确原租户管理员动作归属；全局账号路由与租户成员路由分离；补全全安装缺省成员回退行（修订 ADR 0136 决策 1、2、11.3，ADR 0101 决策 3、5、6、7，ADR 0143 决策 6）。**
   - 核心角色上限表中仅默认租户（`tenant_id = 1`）保留 `role = admin` 标识平台管理员；非默认租户不再存在 `role = admin` 的成员，所有非默认租户成员的 `tenant_memberships.role` 均为 `user`，其允许动作由扩展经 `actions.restrictions`（ADR 0101 决策 5，含缺省成员回退行）按 `(tenant_id, user_id)` 收紧。
   - **原 `ScopeTenant + LevelAdmin` 动作归属**：除 `users.read` / `users.manage` 移至平台范围与 `audit.read` 按决策 4 区分平台管理员直调与编译模块受控只读委托外，对其余 5 个原租户管理员级动作作如下划分：
     - `batches.create` 与 `batches.cancel` 下调为 **`LevelMember`**（与 `/v1/batches` 的 `batches.submit` 语义对齐；普通成员可经控制台创建并取消**本人发起**的批处理任务，跨账号读取或取消他人任务仍由处理器检查 `batches.read_all`）；
     - `batches.read_all`、`apikeys.manage_all` 与 `held_actions.decide` 保持 **`LevelAdmin`**，在非默认租户中统一收口给平台管理员（单租户吊销他人 API Key 在扩展降权/移人路径已由决策 4 的 `Host.RevokeTenantAPIKeys` / `Host.RemoveTenantMember` 承载；若后续确需向扩展委派管理他人批处理或待批决策，按决策 4 增量增加受控 `Host` 方法，不恢复非默认租户 `admin`）。
   - **全安装缺省成员回退行、独立槽位与标记版本（修订 ADR 0101 决策 5、6）**：`actions.restrictions` 的缺省成员回退行（`user_id = 0, default_member = true`）允许 `tenant_id = 0`（覆盖键 `0/default_member/<extension>`），表示全安装默认成员回退集合。**实现隔离**：由于 `internal/server/auth/action_restrictions.go` 当前会将未初始化的 `Claims.TenantID == 0` 归一化为 `DefaultTenantID`（`1`），编译快照必须将全安装 `tenant_id = 0` 回退行存放在独立字段/槽位中，绝不与未初始化 claims 共用 `tenants[0]` map 键。单个推送方对一名普通成员（`role = user`，不作用于平台管理员）的动作贡献按顺序回退：`账号行 (tenant_id, user_id)` → `租户回退行 (tenant_id, default_member = true)` → `全安装回退槽位 (0, default_member = true)` → 全集，再与该推送方的租户硬限制行及跨推送方取交集；快照编译期预合并，热路径零分配。这样新租户创建的第 0 毫秒（尚无租户专属回退行之前）新加入的普通成员即受全安装回退行约束，消除新建租户时的异步推送空窗。**兼容标记**：当持久化写入 `tenant_id = 0` 的全安装回退行时，核心将 `pstate.actions.restrictions.default_member` 标记从 v1 抬升至 **v2**，阻止仅支持 v1 租户级回退行的旧版本在该数据库上启动而静默忽略 `tenant_id = 0` 行。
   - 账号管理路由 `/api/v1/users…`（创建本地账号、列表、锁定/解锁、停用/启用、重置密码、重置 MFA、全局吊销 API Key）收口为平台范围全局操作（仅平台管理员，`users.read` / `users.manage` 改为平台范围），取消 `?tenant_id=` 查询参数及非默认租户的 `grant-admin` / `revoke-admin`；`POST /api/v1/tenants` 去掉请求体中的可选 `admin` 字段。
   - 新增租户成员管理路由：`GET /api/v1/tenants/{id}/members`、`POST /api/v1/tenants/{id}/members`（`{user_id}`）与 `DELETE /api/v1/tenants/{id}/members/{user_id}`，属于 `tenants.manage`（平台范围、管理员级）；扩展管理路由需要由非平台管理员调用时，按 ADR 0101 决策 7 声明 `RouteScopeTenant` 成员级，由扩展依据调用方 `user_id` 自行校验委派范围，并由 `console/manifest` 按调用方实际权限控制扩展导航显隐（补齐 ADR 0101 第 5 步）。

4. **仅向编译模块开放受控 `Host` 租户、成员、共享 Key 绑定清理与审计委托，完整守住容量、集群写路径与审计契约不变量（修订 ADR 0136 决策 10、11，补充 ADR 0104 决策 7 及其 2026-12-20 修订）。**
   - 插件包继续保持对租户与审计的既有边界；仅编译模块的 `Host` 新增以下受控方法（均要求传入当前请求上下文 `ctx`，无请求上下文时以 `HOST_READ_CALLER_REQUIRED` 或同类拒绝码拒绝）：
     - 写委托：`Host.CreateTenant(ctx, req)`、`Host.RenameTenant(ctx, tenantID, name)`、`Host.SetTenantState(ctx, tenantID, disabled, reason)`、`Host.AddTenantMember(ctx, tenantID, userID)`、`Host.RemoveTenantMember(ctx, tenantID, userID)`、`Host.RevokeTenantAPIKeys(ctx, tenantID, userID)`、`Host.PurgeSharedModelKeyBindings(ctx, sharedName)`；
     - 读委托：`Host.AuditEventsInTenant(ctx, tenantID, filter, cursor, limit)`。
   - **与 ADR 0104（2026-12-20 T1 审计底座修订）的契约对齐**：
     - 取消非默认租户 `admin` 后，核心的 `ActionAuditRead`（`ScopeTenant, LevelAdmin`）、`Host.AuditEvents`、`Host.QueryAuditEventsPlatform`、`Host.ExportAuditEvents` 与 `Host.VerifyAuditChain` 均维持平台管理员级守卫（审计导出与哈希链校验统一收口给平台管理员，不向非默认租户委派导出）；
     - `Host.AuditEventsInTenant(ctx, tenantID, filter, cursor, limit)` 是面向编译模块受控委派管理员的**在线只读分页缝隙**：调用时须具备活的请求上下文 `ctx`，并**显式豁免核心的 `audit.read` 管理员级校验与调用方租户绑定**（由编译模块在进入前校验调用方对 `tenantID` 的委派管辖权）；读取与投影严格复用 ADR 0104 租户级读契约（按 `(at, id)` 倒序分页、剥离哈希链列与 `peer_addr`、拒绝 `client_addr` 与 `credential_ref` 过滤、`auth.Secretbox` 加密游标、绝不暴露导出或链校验）；
     - **审计未启用时的行为与自审计去重**：当当前构建/运行时未激活 `app.AuditStoreUser`（`auditEnabled == false`）时，`Host.AuditEventsInTenant` 返回与 `Host.AuditEvents` 一致的类型化不可用拒绝，而全部 `Host` 写委托跳过 `audit_events` 追加、正常完成业务写入；当核心审计已启用时，全部 `Host` 写委托在同一写事务内追加核心 `audit_events`（`actor_user_id` 为请求调用方、`on_behalf_of` 为模块 id、`tenant_id` 为目标租户），并**标记当前请求的 `store.Audit` 已记账**（对齐 ADR 0104 2026-12-20 修订的自审计去重规则，使扩展路由中间件不补写重复的 2xx 兜底 `ok` 事件）。
   - **不弱化既有不变量与多节点集群写语义**：全部写委托与核心管理写路由（如 `POST /api/v1/tenants`、`/api/v1/users`）走同一复制存储写路径——在多节点集群中，请求落在任意成员（含非调度主节点 follower）时均由复制存储一致提交或返回标准的集群不可用拒绝（[ADR 0147](0147-one-cluster-refusal-and-console-reconnect.md)），不要求扩展在调用写委托前自行转发主节点。`Host.CreateTenant` 复用与 `POST /api/v1/tenants` 相同的写事务与检查链——严格执行 `tenant_capacity@1`（含 ADR 0136 决策 11.4、11.8、11.9：无生效推送表时仍以 `409 TENANT_CAPACITY_NOT_SET` 拒绝新建）、平台限制、`tenancy` 标记与 `RaiseDataFileTenancy`；租户仍只停用不删除（ADR 0136 决策 5）。

5. **区分全局账号停用与单租户移出/吊销，并明确多节点缓存复核界限（修订 ADR 0100 决策 1、6）。**
   - `users.disabled_at` 与 `users.locked_at` 留在全局 `users` 表上：停用全局账号立即删除该账号在**全部租户**的管理会话，并拒绝其在全部租户的平台令牌与推理 API Key，运行中实例照常运行。
   - `POST /api/v1/users/{id}/revoke-api-keys` 增加可选请求参数 `tenant_id`（缺省表示全平台吊销，指定时仅吊销该租户内的未吊销 Key）；`Host.RemoveTenantMember` 与 `DELETE /api/v1/tenants/{id}/members/{user_id}` 在移出成员的同一事务里，**仅删除该账号在被移出租户内的管理会话、平台令牌与推理 API Key**，绝不影响该账号在其他租户的凭据与会话。
   - **多节点集群缓存失效界限与成员关系复核**：
     - 管理会话按请求读库，因此移出租户或停用在集群全部成员上**即时生效**；
     - 推理 API Key 的进程内缓存（`internal/server/store/apikey_cache.go`、`apikey_recheck.go`）：执行 `RemoveTenantMember`、`RevokeTenantAPIKeys` 或停用的 server 进程立即推进缓存 generation 并驱逐该账号条目；其余集群成员每 **`apiKeyRecheckEvery`（5 秒）** 回库复查一次缓存 Key 的行状态、属主与作用域（数据库短暂不可达时受 **`apiKeyUnconfirmedLimit`（30 秒）** 兜底上限约束；5 分钟仅是 argon2id 密钥摘要重算 TTL，并非吊销失效界限）。`apikey_recheck.go` 中的 `apiKeyOwnerRefused` 须同时核对全局 `users.disabled_at` 以及 `(k.TenantID, k.UserID)` 仍在 `tenant_memberships` 中；
     - 平台令牌缓存沿用 [ADR 0085](0085-external-identity-connectors.md) 决策 7 界限（执行进程即时驱逐，其余集群成员最晚 1 分钟 TTL 到期失效；将来若拉长须同步引入跨进程失效通道）。

6. **新增编译模块限制类推送表 `tenant_group_limits`（补充 ADR 0102 决策 1、3、4、6）。**
   - 表行为 `{group_key, tenant_ids[], dimension, gpu_model?, max, notice?}`：`group_key` 为推送方定义的稳定非空标识，`tenant_ids` 为去重后的非空租户 id 列表，维度与 `max` 口径完全复用 [ADR 0102](0102-count-limits-and-resource-scope.md) 决策 1 封闭清单。多个推送方对同一 `(group_key, dimension, gpu_model)` 取最小；属限制类表，推送方掉线照常执行，永不驱逐运行中实例。
   - **允许配额超卖、运行时硬帽子兜底与并发防超额**：
     - 校验不要求组内各租户（或子组）的 `count_limits` 之和不超过 `tenant_group_limits.max`。用量快照在已有的按租户汇总之上按 `tenant_ids` 预编组级占用，意图、启动、网关三处准入同步核对「`账号（在本租户内） ∩ 本租户 ∩ 包含本租户的全部租户组`」，全部满足才放行，热路径查不可变快照零分配；
     - **跨租户并发建部署事务校验**：对 `dimension = deployments`，除快照预检外，创建部署的写事务（`internal/server/store/tenant_store_deployment_cap.go` 的 `WithDeploymentCap` / `deploymentRoom`）须在同一事务内对覆盖目标租户的每条 `tenant_group_limits` 按 `group.tenant_ids` 聚合重数未删除部署，防止同组内两个不同租户并发 `POST /deployments` 击穿可能滞后至多 `DefaultMaxAge`（1 分钟）的快照上限；
     - **替换腾卡积分与组级在途占位**：ADR 0102 决策 3.2 的 `AdmitReplacing` 替换腾卡积分与 `used + pending <= max` 守卫（`internal/server/countlimit/counter.go`）按每条 `tenant_group_limits` 独立评估，且 `Counter.pending` 跨 `group.tenant_ids` 聚合在途占位，确保同一调度轮次中同组多个租户同时拉起副本不会越过共享组上限。
   - `LIMIT_EXCEEDED`、`REQUEST_LIMIT_EXCEEDED`、`count_limit_reached` 与 `GET /api/v1/limits` DTO 的 `level` 枚举增加 `tenant_group`（并带 `group_key`）；ADR 0102 决策 1、4 中账号行与资源范围行的归属匹配改为核对 `tenant_memberships`。

7. **新增编译模块纯路由推送表 `shared_deployments`、Key 共享模型子表 `api_key_shared_models`、跨租户监控隐私隔离与计量口径（补充 ADR 0099 决策 1、2、4，ADR 0100 决策 5、8，修订 ADR 0103 决策 1）。**
   - 新增推送表 `shared_deployments`：每行 `{shared_name, deployment_id, allowed_tenants}`，其中 `allowed_tenants` 为「全部租户」或显式租户 id 列表；同一生效快照内 `shared_name` 必须全局唯一（冲突整表拒绝）。
   - **纯路由、零部署写拦截**：本表不改变部署归属（部署永不跨租户迁移，卡与显存始终计入提供方租户及其租户组），也不在部署删除、停止、缩容至 0、修改 `served_name` 或重建等写路径增加硬拦截。路由构建与查表时，若目标 `deployment_id` 不存在或提供方租户已停用（读 ADR 0100 内存租户状态快照，零分配），自动跳过该共享条目；扩展可订阅 `tenant_state`（ADR 0100 决策 8）与部署删除事件同步清理目录状态。
   - **网关两步查表、同名遮蔽、模型名改写与按需唤醒**：
     - **本租户优先且停止态不回落**：请求到达 `/v1/*`（含试验场与批处理）指定 `model = M` 时，路由快照先查本租户未删除部署 `(caller_tenant_id, served_name = M)`。若本租户存在该部署，**无论其当前是活动、已停止、缩容至 0 还是失败，一律停留在本租户部署并按其状态路由或报错，绝不静默回落到 `shared_pool[M]`**（避免悄然改由其他模型应答）；仅当本租户不存在名为 `M` 的部署时，再查 `shared_pool[shared_name = M]`，核对 `caller_tenant_id` 在 `allowed_tenants` 内且提供方租户活动、部署存在；仍未命中回 `MODEL_NOT_FOUND`（不泄露未授权共享服务）。`/v1/models`、试验场模型列表与批处理目标校验合并列出获授权的共享 `shared_name` 并对被本租户同名遮蔽的 `M` **去重**，仅返回共享名、可用状态与模型摘要，绝不泄露提供方节点、实例、日志与部署明细。
     - **请求与响应 `"model"` 改写**：由于 `shared_name` 独立于提供方内部的 `served_name`（且允许提供方随时改名），共享路由在入口将请求中的 `"model"` 由 `shared_name` 改写为引擎实际模型名（`internal/server/proxy/model_rewrite.go`），并在 JSON、SSE 与 WebSocket 出口改写回 `shared_name`（`internal/server/proxy/model_reply.go`），避免引擎不匹配并防止泄露提供方内部 `served_name`。
     - **休眠按需唤醒**：跨租户调用命中处于休眠状态的共享部署时，**允许按提供方部署自身的按需唤醒与优先级策略触发唤醒**（`demand(dep.ID)`，见 `internal/server/proxy/wake_hold.go`）；调用方优先级设置不抬升或覆写提供方部署的优先级类别，提供方若不希望被唤醒只需关闭该部署的按需唤醒开关。由此触发的让卡事件（`YIELDED_FOR_WAKE`）严格遵守 ADR 0099 决策 7 的跨租户脱敏规则（绝不点名其他租户部署）。
   - **API Key 共享模型作用域（以 `api_keys.restricted` 为唯一判据）与级联清理**：
     - 保持 `api_key_deployments`（ADR 0099 决策 1、2）双父表同租户的 `tenantguard` 约束不变；新增子表 `api_key_shared_models(api_key_id, shared_name)`（`// Ownership: tenant, from APIKey.`，唯一键 `(api_key_id, shared_name)`）。
     - **显式 `restricted` 判据，杜绝清理提权**：继续以 `api_keys.restricted`（`internal/server/store/apikey_scope.go` `APIKeyIdentity.Allows`）作为区分不限范围与受限 Key 的**唯一依据**。`restricted = false` 的不限范围 Key 可调用本租户自有部署以及当前对本租户开放的全部 `shared_name`（遵循本租户优先）；`restricted = true` 的受限 Key 仅可调用 `api_key_deployments ∪ api_key_shared_models` 显式授权之并（创建/编辑受限 Key 时要求两表合计至少有 1 项，网关放行前实时复核该 `shared_name` 仍在 `shared_deployments` 对本租户的开放范围内）。当级联清理删空 `api_key_shared_models` 且 `api_key_deployments` 也为空时，**`api_keys.restricted` 保持 `true`，该 Key 拒绝一切调用（fail closed，与 `dropDeploymentGrants` 一致），绝不静默提权为不限范围 Key**。
     - **级联清理与缓存驱逐**：删除源部署或停用提供方租户时，核心在同一写事务内自动清理 `api_key_shared_models` 中指向受影响 `shared_name` 的全部历史行；扩展在管理员写请求中手动下架共享条目时，经 `Host.PurgeSharedModelKeyBindings(ctx, sharedName)` 在释放 `shared_name` 供复用前同步清理旧绑定行（停止或缩容至 0 不摘除共享条目，保留旧 Key 绑定）。上述清理与 `Host.PurgeSharedModelKeyBindings` 均须对齐 `dropDeploymentGrants`，对受影响 Key 立即调用 `apiKeys.forget` / `forgetScope` 驱逐本进程作用域缓存（其余集群成员在 `apiKeyRecheckEvery = 5s` 内复核失效）。
   - **跨租户请求监控隐私隔离（`ux.db`、`monitor_requests`、`LookupInTenant`）与用量展示**：
     - `ux.db` 的请求明细与检索表（`internal/server/uxstore/partition.go`）新增调用方租户列 `caller_tenant_id`（`NOT NULL`，存量历史行回填为所属部署的 `tenant_id`），在 `proxy/request_record.go` 写入每次路由请求的调用方租户。
     - **提供方部署监控脱敏**：`GET /api/v1/monitor/deployments/{id}/requests`（`view=live` 与 `view=history`，`internal/server/app/monitor_requests.go`）仅列出 `caller_tenant_id == deployment.tenant_id` 的本租户逐条请求明细，**绝不向提供方暴露其他租户的逐条请求、调用方 `api_key_id`、经 `ListAPIKeysAcrossTenants` 反查的 Key 名称、`user_id`、`trace_id`、`path`、`body_bytes` 或采样参数**；部署级总吞吐、延迟与错误率聚合图仍反映整部署真实负载而不含任何调用方身份。
     - **消费方请求追踪与用量展示**：`uxstore.LookupInTenant(callerTenantID, ...)` 改为按 `caller_tenant_id = callerTenantID` 检索（而非仅扫本租户 `deployment_id`），使消费方可按 `trace_id`/`request_id` 查回自己发起的共享调用，但对外输出时**剥离提供方内部 `deployment_id` 与 `instance_uuid`**，改为展示 `shared_name`。消费方侧的用量分析查询（读取 `UsageHourly`/`UsageDaily`）遇到指向其他租户的 `deployment_id` 时不反查提供方部署元数据，按共享名聚合展示且不泄露提供方部署信息。
   - **跨租户网关限流、批处理中途摘除与计量归属（修订 ADR 0099 决策 4，ADR 0103 决策 1）**：
     - **网关限流扣减归属**：跨租户调用共享部署时，`concurrent_requests` 与 `requests_per_minute`（ADR 0102）**仅计入调用方租户（及调用方账号/租户组）**，不重复计入提供方租户；
     - **批处理中途共享撤销**：`/v1/batches` 在提交时校验目标 `model` 命中本租户部署或已授权 `shared_name`；任务排队或执行期间若对应共享条目被下架、源部署被删除或提供方租户被停用，**已完成子请求保留既有跨租户计量归属**，尚未发出的剩余子请求因路由不到目标模型而按 `MODEL_NOT_FOUND` 失败，不驱逐部署也不变更批处理归属；
     - **跨租户计量归属**：取消「请求的租户与被调用部署的租户总是同一个」的前提；跨租户调用共享部署时，**token 用量（`UsageHourly`、`UsageDaily`）记在调用方租户与调用方 Key/账号下，卡时（`card_time_hourly`、`card_time_daily`）仍记在部署所属提供方租户与 `owner_account_id` 下**。

## 扩展等级

- 账号全局化、`tenant_memberships`、统一登录与 `api_key_shared_models` 为核心 L1 机制，不开放成可插拔判定函数。
- `tenant_group_limits` 与 `shared_deployments` 为 L2 推送表种类，先只对编译模块经进程内 `Host.PushState` 开放（列进 `ModuleTableKinds`，不冻结 `pkg/extapi` 线上 schema，与 ADR 0101、0102、0136 决策 11.4 相同）；热路径只读原子快照，零分配。
- `Host` 受控委托方法只增不改、仅编译模块可用，受核心事务、容量表与审计守卫；未安装扩展的 server 行为不变（无 `tenant_group_limits` 与 `shared_deployments` 行时不重算组占用、路由零额外分配，仍受 ADR 0136 决策 11.4 缺省单租户约束）。

## 取舍

- **全局账号 + `tenant_memberships` vs 维持按租户拆账号**：放弃了「同一人在两租户彼此完全隐身、各自一套密码/MFA」，换来统一 `/login`、单套外部目录对接、单一离职停用收口与无痛跨租户切换；趁尚未产生多租户生产数据尽早翻转，避免未来不可逆的账号合并。
- **取消非默认租户 `admin` + 编译模块受控 `Host` 委托 vs 保留租户管理员**：避免在租户层与多级组织层维护两套重叠管理角色；通过要求全部写委托走同一核心事务、`tenant_capacity@1` 与 `audit_events`，把风险收在核心不变量内而非靠只读 `Host` 一刀切。
- **`tenant_group_limits` 展平租户集合 vs 核心内置层级结构**：核心不感知任何组织树或层级规则，由扩展将上层分组展平为 `tenant_ids[]` 下推；核心只需把组内已有租户占用求和，零递归、表体积小且天然支持配额超卖。
- **`shared_deployments` 纯路由零写拦截 vs 核心强拦停/删/缩 0**：避免因共享标签阻塞提供方故障救急、释放 GPU 卡或上层网关多源容灾切流，同时省去部署 5 条写路径的拦截钩子；源部署删除或提供方租户停用时网关自动跳过路由，控制台用强确认提示兜底误操作。
- **独立子表 `api_key_shared_models` + 沿用 `api_keys.restricted` vs 放宽 `api_key_deployments` 跨租户检查**：不打破 `tenantguard` 对双父表同租户的简洁静态/动态不变量，解耦消费方 Key 与提供方内部 `deployment_id`，同时保住受限 Key 目标清空后 fail closed 的安全不变量。

## 后果

- **迁移、重名阻断与降级兼容标记**：重建 `users`（增 `last_active_tenant_id`）、`user_identities`、`mfa_factors`、`mfa_totp_factors`、`mfa_challenges`（去掉 `tenant_id`）、建表 `tenant_memberships`（为已有账号回填原 `tenant_id` 成员行）与 `api_key_shared_models` 须在同一迁移中完成。因 `tenancy` v2（`CreateTenant`）已合入主线，测试/预发库可能已存在跨租户重名 `users(username)` 或 `user_identities(source, subject)`，迁移执行前须先做**前置重名扫描并 fail closed**，返回列出冲突行的可操作诊断信息后中止，绝不静默覆盖或合并。因该结构变更同时影响**包括单租户在内的全部安装**，核心在迁移执行时**无条件将 `tenancy` 标记抬升至版本 3**（不同于 `tenancy` v2 仅在新建第二个租户时抬升），升级后的单租户与多租户安装均不可降级回旧版本（`PLUGIN_STATE_TOO_NEW`）。此外，当 `actions.restrictions` 写入全安装回退行（`tenant_id = 0`）时，核心同步将 `pstate.actions.restrictions.default_member` 标记升至 **v2**，防止仅认 v1 的旧版本静默忽略全安装回退行。
- **架构约束与守门清单更新**：账号与外部身份恢复全平台唯一键直接修订 ADR 0094 决策 9.2，实施时须同步退役/修订 `scripts/arch-constraints.txt` 中的 `store_global_unique_account_keys`（及 `scripts/arch-constraints.md`、`scripts/check_architecture.sh`、`scripts/structcount/uniquekeys.go`），更新 `AGENTS.md` / `CLAUDE.md` 中关于账号唯一键的说明，并同步更新 `internal/server/store/tenant_guard_tables.go` 的表归属清单（将 `users`、`user_identities`、`mfa_*`、`notice_reads` 移出租户数据表，登记 `tenant_memberships` 与 `api_key_shared_models`）。
- **新码与路线**：新增 `TENANT_MEMBERSHIP_REQUIRED` 与 `TENANT_CONTEXT_MISMATCH`（含 en/zh 文案）；路由清单黄金文件新增 `POST /api/v1/auth/switch-tenant` 与 `/api/v1/tenants/{id}/members` 族路由；移除 `/t/<slug>/login`、`/users` 的 `?tenant_id=` 与非默认租户 `grant-admin`/`revoke-admin`。
- **热路径与规模守门**：`tenant_group_limits` 与 `shared_deployments` 的网关/放置热路径均须用 `testing.AllocsPerRun` 证明零分配，并按仓库规模规则跑 `GPUWORKS_FLEET_NODES=200` churn 与 `TestFleetGatewayLoadAcrossProcesses` 验证无退化。
- **与并行工作的关系**：审计底座（ADR 0104 及其 2026-12-20 T1 修订）合并后，`Host.AuditEventsInTenant`、`Host` 写委托的 `on_behalf_of` 审计与自审计去重测试直接接入同一 `audit_events` 契约套件。

## 实施状态

未实施。建议分两步落地，并与既有未完结前置协同：

1. **地基（账号全局化、全安装回退行与受控委托）**：决策 1 至 5（迁移前重名阻断与 `tenancy` 标记版本 3、架构约束更新、统一 `/login`、`switch-tenant` 含长连接重校验与多标签页租户校验、独立槽位全安装缺省成员回退行 `0/default_member/<extension>`、成员路由、单租户 `revoke-api-keys`、`apikey_recheck` 成员校验、编译模块受控 `Host` 写委托与 `Host.AuditEventsInTenant`）；同时继续按 ADR 0136 放行清单逐条完成 `pendingTenantActions` 剩余动作的租户隔离与第二租户测试（`apikeys.read`、`apikeys.manage`、`playground.use`、`usage.read`、`logs.read`、`monitor.read`、`ai.ask`、`mcp.call`、`held_actions.read/cancel/collect`），使非默认租户成员能完整使用 API Key、试验场、日志与监控。
2. **增量推送表（租户组上限与共享路由）**：决策 6 与 7（`tenant_group_limits` 含跨租户并发建部署事务校验与 `AdmitReplacing`/组级 `pending`、`shared_deployments`、`api_key_shared_models` 含 `restricted` fail-closed 与缓存驱逐、`ux.db` `caller_tenant_id` 与跨租户监控/追踪脱敏、两步本租户优先网关查表含 `model` 改写与按需唤醒，以及跨租户计量归属测试）。
