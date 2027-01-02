# ADR 0160: 两步验证一次性恢复码、高敏感权限强制绑定与带外恢复

日期：2026-12-31 · 状态：已接受；扩展 [ADR 0143](0143-multi-factor-sign-in.md) 并明确与 [ADR 0136](0136-tenant-accounts-sign-in-and-compatibility.md)（租户账号登录）的关系；向 [ADR 0094](0094-tenant-as-ownership-scope.md) 决策 9 清单追加 `MFARecoveryCode`

## 背景

[ADR 0143](0143-multi-factor-sign-in.md) 实现了身份验证器应用（TOTP）的两步登录、自主绑定/解绑、管理员重置与 `gpuworks reset-password` 清除，并把**一次性恢复码**与**平台策略强制高敏感权限账号启用两步验证**留作后续步骤。上线前补齐这两项安全闭环：

1. 用户丢失或更换手机时，除了找管理员或登录宿主机，需要能在绑定 TOTP 时拿到一次性恢复码，在紧急情况下用单次恢复码完成第二步登录，并能用当前密码与 TOTP 验证码重新生成恢复码。
2. 运维安全策略要求可开启「高敏感权限账号必须启用两步验证」开关：开启后，拥有节点终端或节点接入权限的账号如果还没绑定 TOTP，密码通过后不能直接进入控制台，必须先在登录流程内完成 TOTP 绑定，绑定后再建立会话并一次性展示恢复码；已绑定且受该策略约束的账号不能解绑最后一个主验证器。
3. 本 ADR 同时把上述机制在多租户场景下与 [ADR 0136](0136-tenant-accounts-sign-in-and-compatibility.md) 的边界写清楚。

## 决策

1. **恢复码作为第二因素方法纳入现有清单与材料表模型。**
   - `internal/server/mfa` 追加 `MethodRecoveryCode = "recovery_code"`，紧跟 `MethodTOTP` 排在 `mfa.Methods()` 中，同时提供 `mfa.IsPrimary(Method)`（目前只有 `totp` 是主因素，`recovery_code` 是依托于主因素的备用因素）。
   - 新增租户数据表 `mfa_recovery_codes`（实体 `MFARecoveryCode`，带 `factor_id`、`tenant_id`、`code_hash`、`used_at`），唯一索引 `(tenant_id, factor_id, code_hash)`，不存明文；每个恢复码为 10 位 Crockford Base32（展示为 `XXXXX-XXXXX`，50 bit 随机熵），按 `"gpuworks-mfa-recovery-v1:"` 域分隔后做 SHA-256。
   - 启用 TOTP（自主绑定或登录期强制绑定）在同一写事务内自动生成 10 枚恢复码并在成功响应里一次性返回 `recovery_codes`，之后任何状态接口都不再返回明文。
   - 登录第二步选择 `method: "recovery_code"` 时，store 按域分隔哈希以单条原子条件更新 `UPDATE mfa_recovery_codes SET used_at = ? WHERE tenant_id = ? AND factor_id = ? AND code_hash = ? AND used_at IS NULL` 核销，保证并发提交同一恢复码至多成功一次；剩余可用数为 0 时，后续登录的 `methods` 自动省略 `recovery_code`。
   - 新增 `POST /api/v1/auth/mfa/recovery-codes/regenerate`（管理会话，需要 `{code, current_password}`，其中 `code` 须为主因素 TOTP 码、不接受恢复码本身，防止泄露一枚恢复码后自刷整套新码）：在同一事务内作废全部旧恢复码并签发 10 枚新码，写入审计动作 `auth.mfa_recovery_codes_regenerate`。
   - 恢复码不可单独解绑（`POST /api/v1/auth/mfa/recovery_code/remove` 返回 `409 MFA_METHOD_NOT_REMOVABLE`）；当账号解绑最后一个主因素或管理员/运维重置其两步验证时，同一事务级联删除全部恢复码及其因子行。

2. **平台安全策略：高敏感权限账号强制启用两步验证。**
   - `store.SecurityPolicy` 增加 `require_mfa_for_privileged`（默认 `false`），经 `GET/PATCH /api/v1/security/settings` 读写。
   - 「高敏感权限」由 `internal/server/auth.HighSensitivityMFAActions()` 单一定义，为 `nodes.terminal` 与 `nodes.access`；由 `auth.RequiresPrivilegedMFA(claims)` 复用 `claims.May` 判定，不按角色名硬编码，前端亦不自算（由 `GET /api/v1/auth/mfa` 下发 `required_by_policy` 与各方法的 `can_remove`）。
   - 防自锁与放宽保护：管理员将 `require_mfa_for_privileged` 从 `false` 改为 `true` 时，调用方本人必须已绑定主因素 TOTP，否则拒绝并返回 `403 STEP_UP_MFA_NOT_ENROLLED`；将该开关从 `true` 改为 `false` 视为放宽安全策略，受 `high_risk_action_verification_mode` 二次身份确认保护（与关闭其他安全开关一致）。
   - 已绑定且受策略约束的账号，在解绑最后一个主因素时返回 `409 MFA_REQUIRED_BY_POLICY`（同时 `GET /api/v1/auth/mfa` 的 `can_remove` 为 `false`）；未绑定任何因子时仍先返回 `409 MFA_NOT_ENROLLED`。

3. **未绑定账号登录期强制引导绑定（`next_step: "mfa_enroll"`）。**
   - `mfa_challenges` 新增 `purpose` 列（`verify` 或 `enroll`，默认 `verify`）。两种用途严格隔离：`POST /api/v1/auth/login/mfa` 只接受 `purpose="verify"` 的票据，登录期强制绑定路由只接受 `purpose="enroll"` 的票据，互不通用。
   - 当 `require_mfa_for_privileged` 为 `true`、账号满足 `RequiresPrivilegedMFA` 且尚未绑定任何主因素时，`POST /api/v1/auth/login` 校验密码通过后**不创建会话、不写 Cookie**，签发 10 分钟有效的 `purpose="enroll"` 票据并返回 HTTP 200 `{next_step: "mfa_enroll", methods: ["totp"], ticket, expires_at}`，审计记 `auth.password_accepted`（无 `credential_ref`）。
   - 新增两条登录期强制绑定路由（与 `POST /api/v1/auth/login/mfa` 同进 `platformRecoveryRoutes`、`notManagementAuthenticated`、`route_sessions`、`route_effects`）：
     - `POST /api/v1/auth/login/mfa/totp/enrollment`：`{ticket, tenant?}` → 核对 `enroll` 票据与租户后签发新的 TOTP 密钥、`otpauth://` URI 与加密绑定令牌（不写库），审计记 `auth.mfa_enroll_start`。
     - `POST /api/v1/auth/login/mfa/totp`：`{ticket, token, code, tenant?}` → 校验票据与 TOTP 码，在同一事务内写入 TOTP 因子、10 枚恢复码并消费 `enroll` 票据，随即建立管理会话、写 Cookie，并返回 `{token, user, recovery_codes}`；审计记 `auth.mfa_enroll_confirm`（带新会话 `credential_ref`）。错误码计入该票据的 5 次上限与账号登录限流。
   - 账号已有主因素但所有恢复码用尽时，仍走正常的 `next_step: "mfa"`，不降级到 `mfa_enroll`。

4. **核心版本标记升级到 `mfa` 版本 2。**
   - 迁移 358 创建 `mfa_recovery_codes`、给 `mfa_challenges` 增加 `purpose` 列，并在同一事务里将核心标记 `mfa` 从版本 1 升至版本 2（`internal/server/extpkg/compat` 同步升为 2）：早于本版本的 server 不认识 `mfa_recovery_codes` 与 `purpose="enroll"` 票据（可能误把 `enroll` 票据当作 `verify`），因此拒绝打开该库（`PLUGIN_STATE_TOO_NEW`）。

5. **带外恢复路径保持完备。**
   - 单机或单成员副本库：`gpuworks reset-password` 在重置密码的同一事务内清除该账号的全部 `mfa_factors`、TOTP 密钥、`mfa_recovery_codes` 以及未完成的 `verify`/`enroll` 票据。即使 `require_mfa_for_privileged` 为开启状态，运维重设密码后账号下次登录会进入 `next_step: "mfa_enroll"` 引导重新绑定新设备，不会陷入死锁。
   - 控制面集群：仍保留 `gpuworks admin-session`（root + `SO_PEERCRED`，15 分钟短会话）作为全集群业务关闭时的带外管理入口；单用户重置仍可由另一管理员经 `POST /api/v1/users/{id}/mfa/reset` 完成。

6. **与 ADR 0136（租户账号登录）的关系。**
   - **租户作用域与登录页 slug 透传**：遵循 ADR 0136 决策 3 与 3.1，所有新增表（`mfa_recovery_codes`）与字段（`mfa_challenges.purpose`）严格按 `tenant_id` 隔离；两条登录期强制绑定路由均接受可选 `tenant`（slug，省略为默认租户），并只在解析出的租户里查找与消费票据，绝不跨租户泄露或核销。
   - **高敏感权限判定范围**：按 ADR 0101 决策 1、3、5 与 ADR 0136 决策 1.2，`nodes.terminal` 与 `nodes.access` 属于平台范围管理员级别动作，因此 `auth.RequiresPrivilegedMFA` 仅命中默认租户的平台管理员（默认租户普通成员及非默认租户管理员/成员均不拥有这两个动作，不受该开关强制约束，仍可自主绑定 TOTP 与使用恢复码）。
   - **身份连接器登录不变量**：沿用 ADR 0085 与 ADR 0143 决策 7，外部身份连接器（OIDC/SAML 等）的登录由身份源负责二次验证，且按 ADR 0085 决策 5 外部身份不会产生平台管理员，不进入 `next_step: "mfa_enroll"` 流程。
   - **带外恢复与多租户边界**：`gpuworks reset-password` 按 ADR 0094 决策 7.3 仅作用于默认租户账号；非默认租户账号丢失设备与恢复码时，由本租户管理员或平台管理员携带 `?tenant_id=`（ADR 0136 决策 2）调用 `POST /api/v1/users/{id}/mfa/reset` 清除。

## 取舍

- **恢复码采用 50 bit Crockford Base32 + 域分隔 SHA-256，而不是 bcrypt/argon2。** 恢复码为高熵机器生成密钥（而非人工口令），50 bit 随机熵配合域分隔 SHA-256 与登录限流、每票据 5 次上限已无离线或在线暴力破解可行性，且避免了每次校验遍历 10 枚慢哈希带来的 CPU 放大（保护控制面 1000 节点规模下的 CPU 预算）。
- **重新生成恢复码要求 TOTP 验证码而非恢复码。** 避免攻击者在窃取 1 枚旧恢复码和密码后立即刷新出 10 枚新恢复码持久驻留；用户真正丢失 TOTP 设备时，用恢复码登录后由管理员重置或运维执行 `reset-password` 重绑。
- **不把恢复码明文或剩余数量写进审计事件，不把策略要求持久化到 `users` 表。** 审计记录只记动作名、账号与结果码；账号是否受强制策略约束由当前 `SecurityPolicy` 与实时权限计算得出，策略调整立即生效、无陈旧标志。
- **新增的持久化事实**：`mfa_recovery_codes`（恢复码哈希与核销时间）与 `mfa_challenges.purpose`（票据用途），均无法从现有数据推出；前者直接存 `tenant_id`，已加入 ADR 0094 决策 9 租户数据清单。

## 后果

- 迁移 358 在同一事务内建表 `mfa_recovery_codes`、为 `mfa_challenges` 加列 `purpose` 并将核心版本标记 `mfa` 升至版本 2。
- 新增产品错误码 `MFA_REQUIRED_BY_POLICY`、`MFA_METHOD_NOT_REMOVABLE`，新增审计动作 `auth.mfa_recovery_codes_regenerate`，中英文文案同步补齐。
- 控制台登录页支持 `next_step: "mfa_enroll"` 强制绑定向导与 `recovery_code` 登录输入；账号安全弹窗支持一次性恢复码展示（复制/下载）、剩余枚数显示、重新生成及策略锁定提示；「设置 → 安全」新增高敏感权限强制两步验证开关。

## 实施状态

决策 1 至 6 已实施。
