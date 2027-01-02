# ADR 0161: Web 终端来源网段白名单与宿主机/容器独立开关

日期：2027-01-02 · 状态：已接受；扩展 [ADR 0104](0104-audit-events.md)（审计覆盖算力容器终端拒绝）并统一 [ADR 0173](0173-native-compute-containers.md) 算力容器浏览器终端的策略检查

## 背景

此前平台层的 Web 终端设置（`settings` 表键 `terminal`，结构体 `store.TerminalSettings`）只提供一个总开关 `enabled` 与会话并发/超时参数。生产运维中存在两类高频安全加固需求：

1. **来源网络收敛**：允许控制台从公网或办公网访问，但要求 Web 终端只允许来自特定堡垒机、VPN 或运维专网网段（IPv4/IPv6 CIDR）的客户端打开；经反向代理接入时必须按受信任代理（`TrustedProxies`）解析真实客户端 IP，不能轻信未受信任来源伪造的 `X-Forwarded-For`。
2. **宿主机与容器终端分离控制**：日常排障往往允许开发者/运维打开推理容器或算力容器终端，但希望在平台侧关闭节点宿主机终端，而无需依赖修改各 server 宿主机 `server.yaml` 并重启（`webterm_max_mode` 仍是不可从控制台突破的机器级上限）。
3. **架构统一性**：浏览器 Web 终端同时存在于节点终端（`GET /api/v1/nodes/{uuid}/terminal`，`target=host|container`）与算力容器终端（`GET /api/v1/compute-containers/{id}/terminal`，容器目标），二者必须共用同一份策略判定与执行路径，避免安全边界碎片化（算力容器的独立 TCP/SSH 网关由其自身网络/密钥策略管辖，不在此限）。

## 决策

1. **保持向后兼容的持久化策略模型（不新增表或迁移）。**
   - `store.TerminalSettings`（沿用现有 `settings.key = "terminal"` 具名不透明 JSON 快照，符合 ADR 0032）增加三个字段：
     - `host_enabled`（`bool`，默认 `true`）
     - `container_enabled`（`bool`，默认 `true`）
     - `allowed_cidrs`（`[]string`，默认空切片，空表示不限制来源网段）
   - 保留原有 `enabled` 作为总开关（kill switch）。有效开关为 `EffectiveHostEnabled() = Enabled && HostEnabled`、`EffectiveContainerEnabled() = Enabled && ContainerEnabled`。
   - 向后兼容与部分更新叠加：旧库中省略 `host_enabled`/`container_enabled`/`allowed_cidrs` 的 JSON 在解码时继承默认值（`host_enabled=true`、`container_enabled=true`、`allowed_cidrs=[]`）；`PUT /api/v1/settings/terminal` 在当前持久化策略上叠加解码（仅当数据库已有行损坏不可读时回退默认值以支持修复），因此部分更新（例如紧急关闭总开关 `{"enabled":false}`）不会静默清空已配置的 `allowed_cidrs` 或重置子开关，也不会在启用 `high_risk_action_verification_mode` 时误触发二次确认拦截；完整请求体显式传入 `"allowed_cidrs": []` 仍会按预期清空。

2. **CIDR 规范化、上限与精准放宽判定（`internal/server/webterm/cidr.go`）。**
   - 单条输入支持 IPv4/IPv6 CIDR 与裸 IP（自动转为 `/32` 或 `/128`），校验时去除主机位并按标准前缀规范化、解包 IPv4-mapped IPv6（`::ffff:a.b.c.d`）、拒绝带 zone 的地址与非法格式、去重；上限 `MaxAllowedCIDRs = 64`。
   - 校验失败返回带类型产品错误：`400 TERMINAL_CIDR_INVALID`（`params: {entry}`）或 `400 TERMINAL_CIDR_LIMIT`（`params: {max}`）。
   - 当 `allowed_cidrs` 非空时采用 fail-closed：空 IP、`"unknown"` 或无法解析的地址一律拒绝。
   - `CIDRsLoosened(old, next)` 对 IPv4 与 IPv6 分别做 128-bit 区间合并与覆盖判定，精确识别「新白名单是否覆盖了旧白名单之外的任何地址」（含由非空清空为不限、扩大掩码或新增未覆盖网段）。

3. **统一 Web 终端准入顺序与错误码（节点终端 + 算力容器终端共用 `checkTerminalPolicy`）。**
   - 客户端来源 IP 统一由 `sessionPolicy.Proxies.ClientAddr(r)` 按 `TrustedProxies` 解析。
   - `GET /api/v1/nodes/{uuid}/terminal` 与 `GET /api/v1/compute-containers/{id}/terminal` 共用单一判定链：
     1. 终端服务未接线 → `503`
     2. 总开关关闭（`!enabled`）→ `403 WEBTERM_DISABLED`
     3. 来源 IP 不在 `allowed_cidrs` → `403 WEBTERM_SOURCE_NOT_ALLOWED`（`params: {client_ip, target}`）
     4. 目标独立开关关闭 → `403 WEBTERM_HOST_DISABLED` 或 `403 WEBTERM_CONTAINER_DISABLED`
     5. `server.yaml` 的 `webterm_max_mode` 上限 → `403 WEBTERM_RESTRICTED_BY_SERVER_CONFIG`
   - `webterm.Manager.Begin` 与 `Admits` 同步核验 `ClientAddr` 与目标开关，形成服务端纵深防御。
   - `GET /api/v1/nodes/{uuid}/terminal/settings` 改用强类型 DTO `dto.TerminalPreflight`（替代 `map[string]any`），返回 `host_enabled`、`container_enabled`、`allowed_cidrs`、`client_ip`、`source_allowed` 以及各目标的 `reason_code`，前端只按 server 下发结果展示与本地化，不自行推导。

4. **放宽受二次确认保护，收紧立即精准踢出不合规活跃会话。**
   - 启用 `high_risk_action_verification_mode` 时，通过 `PUT /api/v1/settings/terminal` 将 `enabled`、`host_enabled` 或 `container_enabled` 从 `false` 改为 `true`，或使 `allowed_cidrs` 变宽/清空（`webterm.CIDRsLoosened` 为 `true`），均须通过二次身份确认（`403 STEP_UP_REQUIRED`）；收紧任一开关或缩小白名单无需二次确认。
   - `PUT /api/v1/settings/terminal` 落库后，调用 `webterm.Manager.DisconnectWhere` 仅断开不再满足新策略（总开关、对应目标开关或新 CIDR 白名单）的活跃会话（退出原因为 `TERMINAL_DISABLED_BY_POLICY`），仍满足新策略的会话不受影响。例如仅关闭 `host_enabled` 只踢出宿主机终端，不中断容器终端。
   - 允许管理员保存不含当前 IP 的 `allowed_cidrs`（不强拦截，支持代配专网网段），界面通过提示文案明确告知误封风险。

5. **拒绝审计覆盖全部浏览器 Web 终端入口。**
   - `audit_refusals.go` 将 `GET /api/v1/compute-containers/{id}/terminal` 纳入与 `GET /api/v1/nodes/{uuid}/terminal` 相同的拒绝/失败审计范围（ADR 0104），使得任意 Web 终端因来源网段或开关被拒绝时，均记录操作者、`client_addr`（`TrustedProxies` 解析结果）、`peer_addr`、对象（`node` 或 `compute_container`）及准确拒绝码（`WEBTERM_SOURCE_NOT_ALLOWED`、`WEBTERM_HOST_DISABLED`、`WEBTERM_CONTAINER_DISABLED`、`WEBTERM_DISABLED`）。

## 后果

- 无需数据库迁移即可在升级后平滑生效，既有自动化测试与存量部署行为不变。
- 节点终端与算力容器终端在来源网段、总开关、容器开关与拒绝审计上行为完全一致，消除双套逻辑漂移风险；同时算力容器 SSH 仍遵循其独立的网络与密钥边界。
- 集群多成员场景下，保存设置后接收请求的成员立即精确踢出本机不合规会话，其余成员在新连接准入与下一次会话访问复核时按最新设置生效。
