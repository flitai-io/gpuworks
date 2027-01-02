# 构建安全可信的生产环境

本文面向在生产环境部署和运营 GPUWorks 的架构师、运维负责人与安全工程师，系统说明平台的安全设计哲学与整体信任架构，并按网络、身份认证与登录、控制面机器级配置、计算节点与容器隔离、运维审计与应急响应五个方向提供可落地的分层加固实践。

如需查看单机或集群的反向代理与 TLS 配置细节，见[生产环境部署](deploy-production.md)；如需查阅全部安全默认值与接口边界，见[安全默认值清单](../reference/security.md)与[安全模型与信任边界](../explanation/security-model.md)。

## 设计哲学：防跨边界扩权与体验平衡

GPUWorks 的安全架构遵循四条基本原则：

1. **不防同权，专防跨边界扩权与爆炸半径放大**：当攻击者已经取得 Server 宿主机的 `root` 权限时，Server 进程本身做的自我防护没有意义；当攻击者已经取得某台计算节点的 `root` 权限时，节点上的 `gpuworks-agent` 同样无法对抗本机 `root`。平台真正要守住的是跨边界扩权闸口：推理 API Key 泄露绝不触碰控制面，被盗管理员会话绝不绕过二次核验直接打开宿主机终端，即便 Web 管理员密码泄露也无法仅凭 Web 权限突破到 Server 主机代码执行或全集群计算节点 `root`。
2. **三路同步收口，消除木桶效应**：只封死 Web 终端，却放任控制台开启特权容器或上传未签名包升级控制面，攻击者仍能拿下全集群宿主机 `root`。GPUWorks 将宿主机 Web 终端、容器宿主访问与控制台升级三条扩权通路统一收口至主机 `root` 所有的 `server.yaml` 硬天花板。
3. **收紧永远零阻力，放宽才触发核验**：关闭 Web 终端总开关、断开在途会话、关闭 MCP、缩紧出站或会话策略、吊销令牌、停用插件及日常模型部署永不弹出额外验证，确保应急止血零卡顿；只有放宽策略、打开宿主机终端或提权时才触发高危二次确认。
4. **默认值分层设定，保障平滑升级**：对常规推理无需开放且风险极高的路径默认从严，如 `/v1` 强制鉴权、`allow_container_host_access: false` 与 `console_upgrade: signed_only`；对强依赖小团队使用习惯的能力默认保持平滑并支持一键收紧，如 `webterm_max_mode: host`、`high_risk_action_verification_mode: off` 与节点默认允许终端。

下图展示了三层控制权分离（Web 控制台 / 控制面 `server.yaml` / 计算节点本地 CLI），说明为何即使管理员凭据泄露也无法通过网页抬高底层安全上限：

![三层控制权分离：为何网页无法抬高宿主机与节点底线](../assets/diagrams/security/zh/security-escalation.png)

## 整体安全架构与三道信任边界

GPUWorks 由控制面 `gpuworks` 与计算节点 `gpuworks-agent` 两个静态单二进制组成。系统以三道清晰的信任边界隔离网络入口、控制面、计算节点与推理容器，同时诚实划定边界终点——若攻击者已取得宿主机 `root`，该宿主机上的软件层不再构成边界：

![GPUWorks 的三道信任边界与边界终点](../assets/diagrams/security/zh/security-architecture.png)

> **公网与高危环境上线前必做 5 件事**
>
> GPUWorks 默认面向可信内网开箱即用；若对外暴露 `/v1` 推理服务或处于公网可达的高危网络，上线前请务必逐项完成：
>
> 1. **分端口与反代隔离**：将管理控制台与 `/v1` 推理网关拆至不同监听端口，管理面放 VPN / 内网或 IP 白名单 + HTTPS 反代之后，并正确配置 `trusted_proxies` 防止登录限流误伤全员。
> 2. **强制两步验证与二次确认**：为所有管理员账号绑定 TOTP，并在「设置 → 安全」开启 `high_risk_action_verification_mode`（`totp` 或 `password_and_totp`）。
> 3. **控制面与计算节点双向关闭 Web Terminal**：在控制面 `server.yaml` 将 `webterm_max_mode` 设为 `off` 并重启；同时在计算节点安装时传 `--enable-web-terminal-host no --enable-web-terminal-container no`，或在存量节点免重启执行 `sudo gpuworks-agent web-terminal --disable-host --disable-container`（确需保留容器排障时至少将控制面收紧为 `container`、节点禁用宿主机终端，按需临时 `--enable-host 30m`）。
> 4. **锁死容器宿主机访问与升级入口**：保持 `allow_container_host_access: false`，公网环境将 `console_upgrade` 设为 `off`（或至少保持默认 `signed_only`，严禁设为 `all`）。
> 5. **最小权限令牌与审计巡检**：按需签发最小范围平台令牌，定期巡检审计日志并熟悉文末 30 秒止血步骤。

## 网络架构与流量隔离

![公网与高危环境的最小暴露拓扑](../assets/diagrams/security/zh/security-network.png)

### 控制面、节点面与推理面三面分流

不要把管理控制台、节点接入与对外推理网关共同监听在 `0.0.0.0`。在 `server.yaml` 中显式拆分 `listen.console`、`listen.agent` 与 `listen.gateway`，Server 只绑定列出的具体网卡地址，非承载路径直接返回 `404`：

```yaml
listen:
  # 仅绑定办公运维网或 VPN 网卡：承载 Web UI、管理 API 与 Playground
  console:
    - 10.10.0.10:8800
  # 仅绑定计算节点管理网网卡：承载 /api/v1/agent/connect、/install.sh 与 /dl/*
  agent:
    - 10.20.0.10:8800
  # 仅绑定业务接入网或 DMZ 网卡：承载 /v1 与 /serve/*
  gateway:
    - 172.16.0.10:8800
```

控制面始终保留本机 `127.0.0.1` 维护入口供升级、健康检查与同机命令使用，既防止运维误改地址锁死访问，也不向外部暴露维护通道。详见[配置与环境变量](../reference/configuration.md#监听规则)。

### 入口 HTTPS 与真实客户端 IP 传递

生产入口必须使用 HTTPS，可在 `server.yaml` 配置 `tls_cert_file` 与 `tls_key_file` 启用原生 TLS 1.2+，或前置七层反向代理、四层负载均衡。

无论采用七层反代还是四层透传，**入口必须把真实客户端 IP 交给 GPUWorks**：

- **七层反向代理**：Nginx 或云七层网关转发 `X-Forwarded-For`、`X-Forwarded-Host`、`X-Forwarded-Proto` 与 `X-Forwarded-Port`，并在 `server.yaml` 的 `trusted_proxies` 中精确列出代理连接 Server 时的源 IP 或受控网段，严禁填写 `0.0.0.0/0`。若代理改写了外部地址且浏览器未发送 `Sec-Fetch-Site`，在 `trusted_origins` 中登记完整浏览器入口地址，避免管理写请求触发 `403 MANAGEMENT_ORIGIN_REJECTED`。
- **四层 TCP 透传**：HAProxy `mode tcp` 或云网络型负载均衡两端同步开启 PROXY protocol v2，在 `server.yaml` 配置 `proxy_protocol_from`，在 HAProxy 后端追加 `send-proxy-v2` 与 `check-send-proxy`。

这是因为登录防爆破限流同时按**账号名**与**客户端 IP**计数，同一来源累计 5 次失败即返回 `429 LOGIN_THROTTLED` 并指数退避至最长 15 分钟。入口若未交出真实客户端 IP，所有经反代访问的管理员都会共用同一份限流计数，单点输错密码就会导致全员被锁，访问日志也会丢失真实来源。具体配置模板见[生产环境部署](deploy-production.md#反代与-tls)。

### 节点加密通信、出站防 SSRF 与算力容器隔离

- **节点长连接与服务网加密**：节点默认经 WSS 与 yamux `ctrl` / `data` 双通道主动外连控制面，无需开放入站端口；封闭机房可选 `server_dial` 反向纳管，连接阶段使用节点 Token 派生的 HMAC 挑战认证。集群启用独立服务网络后，网关经节点 `19443` 端口以 TLS 1.3 公钥固定和实例级 HMAC 令牌转发请求，推理引擎端口始终只绑定节点 `127.0.0.1`。
- **管理节点出站防 SSRF**：控制面发起出站 HTTP 请求前会校验全部 DNS 解析并将连接绑定至已校验 IP，重定向每跳复查，永久拒绝云元数据 `169.254.169.254`、链路本地地址与保留地址。高敏内网建议在「设置 → 安全」或 `server.yaml` 开启 `outbound_restrict_private_hosts: true`，并将确需访问的内网仓库或采集器精确加入 `outbound_allow_private_hosts`。
- **算力容器 HTTP 入口隔离**：对外开放 Jupyter、TensorBoard 等算力容器网页时，优先配置独立泛域名如 `https://*.apps.example.com`，且主机名与控制台域名不同，避免同主机端口池引发容器间 Cookie 共享或干扰控制台登录态。

## 身份认证、登录与权限收敛

### 持久化会话、强口令与两步验证

管理控制台使用服务端持久化会话与 `HttpOnly` 不透明 Cookie，HTTPS 入口自动附加 `Secure` 标记。每次鉴权都实时核对会话状态与用户当前角色：

- 在 `server.yaml` 通过 `session_idle_timeout` 与 `session_max_lifetime` 控制空闲超时与绝对有效期；后台只读轮询与 SSE 心跳不延长空闲期限。
- 修改密码或执行 `sudo gpuworks reset-password` 会在同一事务中原子撤销该用户全部管理会话，并同步断开在途 SSE 与 Web 终端。
- 新建或修改密码支持 8–128 个 Unicode 字符短语，拒绝常见弱口令、整段重复与连续序列。建议所有管理员在右上角「账户 → 两步验证」绑定 TOTP 身份验证器。

### 企业 SSO 集成与应急逃生通道

接入外部身份连接器时，建议在 `server.yaml` 中收敛本地密码与自动建号策略：

```yaml
auth:
  # local_admin：仅本地管理员可使用密码登录，其余用户改经企业 SSO 登录
  local_password: local_admin
  external:
    # existing：仅放行由管理员显式链接过的外部身份，拒绝未链接账号自动建号
    provision: existing
```

GPUWorks 绝不按用户名或邮箱自动合并外部身份，防止外部身份源误配导致管理员账号被接管；同时在 `local_password: local_admin` 下永久保留本地管理员的密码登录能力，确保外部身份源故障时运维仍保有应急救援通道。

### 高危操作二次身份确认

管理员可在「设置 → 安全」开启高危操作二次身份确认，选择 `password`、`totp` 或 `password_and_totp`。

![三条高危路径的逐层校验机制](../assets/diagrams/security/zh/security-stepup.png)

关键行为与边界：

- **覆盖范围**：打开宿主机 Web 终端、放宽安全/终端/出站/认证/会话/MCP 策略、升级服务端或插件（含启用、回滚与覆盖）、轮换或导入平台 SSH 密钥、创建 `write` 平台令牌、授予管理员、绑定外部身份以及重置他人密码或 MFA。
- **独立计时与防自锁**：同一会话 5 分钟内连续操作免重复验证，密码与 TOTP 独立计算过期时间互不延长；切换模式前自动检查当前管理员是否已设本地密码或已绑 TOTP，防止自我锁死。
- **防止在控制台关掉**：开关保存在数据库中，只验证密码时，偷到密码的人能先关掉它。在 `server.yaml` 设置 `high_risk_action_verification_min_mode` 后，控制台不能把它调得更宽松。
- **封锁令牌绕过**：开启 `high_risk_action_verification_mode` 后，受保护的高危放宽路由必须由交互式登录会话完成核验，`write` 平台 API 令牌与 MCP 写入工具均无法绕过。
- **集群注意**：二次验证窗口保存在各 server 成员内存中，集群入口在多成员间轮询且未开启会话粘性时，落到另一成员的后续请求会提示重新验证。

### 三类凭据严格隔离

| 凭据类型 | 适用平面 | 边界与建议 |
|---|---|---|
| 管理登录会话 | Web 控制台与管理 API | 供真人交互使用，受双期限、TOTP 与 Step-up 约束 |
| 平台 API 令牌 `gwp_` | 自动化脚本、CI/CD、MCP | 仅存 SHA-256，按用户角色与令牌范围交集鉴权；默认 `read`，务必配置有效期；任何平台令牌都无法管理令牌 |
| 推理 API Key | `/v1` 数据面与批处理 | 默认强制校验，可按指定部署限定模型作用域，生产环境保持 `inference_open_access` 关闭 |

## 控制面机器级硬配置

控制台中的安全开关保存在数据库中，适合日常运营调整；但在管理员账号失陷时，数据库开关本身也可能被改写。GPUWorks 在主机 `root` 所有的 `server.yaml` 中提供五项机器级硬限制，Web 控制台与管理 API 只能读取，无法放宽，修改后须重启控制面生效：

```yaml
# Web 终端最高允许模式：off | container | host，默认 host
webterm_max_mode: container

# Web 终端命令风控底线：enforce | observe | off，默认 enforce
webterm_guard_min_mode: enforce

# 高危操作前验证身份的底线：off | password | totp | password_and_totp，默认 off
# 设为含 totp 的值前，先让所有管理员绑定两步验证
high_risk_action_verification_min_mode: totp

# 是否允许控制台开启容器宿主访问及非可信模板引入宿主参数，默认 false
allow_container_host_access: false

# 控制台升级策略：off | signed_only | all，默认 signed_only
console_upgrade: signed_only
```

### 控制台签名升级的开源可信闭环

- 在线升级与纯离线拖包上传均复用同一套 Ed25519 信任链：官方 `.tar.gz` 归档自带 `RELEASE.sig`，纯离线站点无需额外保管校验文件。
- 仓库只含公钥，运行中的旧版 Server 在执行任何上传归档前先验签，基于开源源码自行编译或伪造签名的归档一律拒绝。
- 开发者在测试环境验证自编译包时，可在宿主机直接执行 `sudo gpuworks upgrade --archive <file>`，或在开发机 `server.yaml` 显式设置 `console_upgrade: all`。

### 终端 Kill Switch 实时熔断与主机最小权限

- **1 秒断连**：会话守护每秒复查登录会话、终端总开关与 `webterm_max_mode` 上限。关闭控制台终端总开关后，变更同步至集群全部成员，所有在途宿主机、推理容器与算力容器终端在 1 秒内强制断开；活跃会话面板亦支持单条和一键全部断开。
- **非 root 服务用户与密钥保护**：Linux systemd 下默认以专用非 `root` 用户 `gpuworks` 运行控制面；`<data>/master.key`、数据库及初始凭据强制 `0600` 权限，启动和升级自动收紧存量文件。
- **存储路径保护与插件隔离**：`storage_denied_paths` 默认禁止将 `/etc`、`/proc`、`/sys`、`/dev`、`/var/run`、`/var/lib/docker` 等敏感目录配置为存储；启用扩展插件时，可在 `server.yaml` 的 `plugins` 节配置 `require_isolation: landlock`、`deny_permissions` 与 `auto_approve_unchanged: false` 收窄权限，详见[插件的信任与站点策略](../reference/configuration.md#插件的信任与站点策略)。

## 计算节点主权与推理容器隔离

### 无 SSH 纳管与节点凭据最小可见性

GPUWorks 支持无 SSH 接入计算节点，节点通过一次性安装命令主动外连控制面，无需将计算节点 SSH 密码存入平台或下发平台 SSH 公钥。节点独立 Token 仅保存在权限为 `0600` 的 `<state>/gpuworks-agent.conf` 中，绝不出现在 `ps` 进程列表、`systemd unit` 或启动脚本里。

### Agent 本地终端主权与热控制 CLI

对于跨团队共享节点或核心生产节点，节点运维可通过两步把终端主权留在节点本机：

1. **安装时声明默认基线**：在安装参数中指定 `--enable-web-terminal-host=no --enable-web-terminal-container=yes`。后续重装或升级 Agent 时若未显式改写这两个参数，已有本地策略自动保留，不会静默恢复放开。
2. **运行时免重启热切换**：通过本机 `0600` 权限的 `<state>/agent.sock` 实时调整策略，无需修改配置文件、无需重启 Agent，也不影响正在运行的推理容器：

```bash
# 临时开放宿主机和容器终端 30 分钟，纯内存倒计时，到期自动关闭并踢断对应在途会话
sudo gpuworks-agent web-terminal --enable-host 30m --enable-container 30m

# 永久关闭宿主机终端，永久允许容器终端（先内存踢断再落盘，只读盘亦可应急止血）
sudo gpuworks-agent web-terminal --disable-host --enable-container forever

# 查看本机当前终端生效策略与剩余临时放行时长
sudo gpuworks-agent web-terminal status
```

### 容器逃逸红线与多租户边界

- **自定义宿主访问拦截**：`allow_container_host_access: false` 时，部署自定义参数、克隆部署与 Web 导入自定义模板中的 `--privileged`、宿主命名空间、额外能力、放宽安全配置、宿主设备、敏感目录挂载及交出宿主设备的厂商环境变量一律拒绝；完整清单见[部署启动参数来源](../reference/deployment-launch-sources.md#取得宿主访问的项)。
- **内置可信模板红线**：随官方二进制内嵌或经签名通道同步的内置模板受自动化测试红线守护，严格禁止声明 `--privileged` 或宿主逃逸参数，仅放行极少数经审计的引擎必需选项，老版本存量部署亦不受影响。
- **非默认租户硬隔离**：默认租户之外的业务租户无论开关如何，均禁止宿主路径挂载、命名卷、宿主访问参数，且禁止从节点侧发起评测。
- **Playground 沙箱**：对话试验场 HTML 预览运行在不带 `allow-same-origin` 的不透明源 `iframe` 沙箱中，默认由 CSP 阻断网络请求，无法触及控制台会话。

## 分场景安全加固基线

根据合规等级与团队规模，可按以下三档基线选择配置：

| 配置维度 | 档位 A：团队研发 / 内部试用 | 档位 B：标准企业生产（推荐） | 档位 C：金融合规 / 高敏隔离区 |
|---|---|---|---|
| **网络与 TLS** | 内网直连或反代 HTTPS | 必须 HTTPS + `listen` 三面分流 + 真实 IP 传递 | 原生 TLS 1.2+ 或双层隔离反代 + 物理网卡三面隔离 |
| **登录与身份** | 强口令 + 管理员 TOTP | 企业 SSO + 管理员全员 TOTP + `session_idle_timeout: 8h` | `local_password: local_admin` + `provision: existing` + `session_idle_timeout: 2h` |
| **Step-up 二次确认** | `off` 或 `password` | `totp` 或 `password_and_totp` | `password_and_totp` |
| **`webterm_max_mode`** | `host` | `container` | `off` |
| **`webterm_guard_min_mode`** | `enforce` | `enforce` | `enforce` |
| **`high_risk_action_verification_min_mode`** | `off` | `totp` | `password_and_totp` |
| **Agent 本地终端** | 默认开启 | 安装时 `--enable-web-terminal-host=no` | 宿主机与容器全关，排障时本机 `30m` 临时放行 |
| **`allow_container_host_access`** | `false` | `false` | `false` |
| **`console_upgrade`** | `signed_only` | `signed_only` | `off`，仅宿主机 CLI 升级 |
| **出站私网策略** | `false` | 按需开启并维护精确白名单 | `outbound_restrict_private_hosts: true` + 最小白名单 |
| **推理网关 `/v1`** | 强制 API Key | 强制 API Key + 按模型限定作用域 | 强制 API Key + 定期轮换 + 独立网关监听 |

### 标准企业生产 `server.yaml` 参考

```yaml
listen:
  console:
    - 10.10.0.10:8800        # 仅限办公运维网 / VPN 访问
  agent:
    - 10.20.0.10:8800        # 仅限 GPU 计算节点网段访问
  gateway:
    - 172.16.0.10:8800       # 仅限业务调用方 / API 网关访问

data_dir: /opt/gpuworks/server/data

# 仅填写反代连接 Server 时的源地址，严禁填写 0.0.0.0/0
trusted_proxies:
  - 10.10.0.5/32

session_idle_timeout: 8h
session_max_lifetime: 72h

# 机器级防扩权硬限制
webterm_max_mode: container
webterm_guard_min_mode: enforce
# 管理员全部绑定 TOTP 后再启用
high_risk_action_verification_min_mode: totp
allow_container_host_access: false
console_upgrade: signed_only

# 结合企业 SSO 时建议启用
auth:
  local_password: local_admin
  external:
    provision: existing

usage_report: false
```

重启控制面并在「设置 → 安全」确认 `inference_open_access` 与 `playground_preview_network` 保持关闭、管理员绑定 TOTP 后开启 `high_risk_action_verification_mode`，即可完成标准生产基线部署。

## 运维审计、备份与应急止血

### 审计与密钥备份

- **全量写操作审计**：所有管理写路由与高危读取操作均写入带哈希链校验的审计存储，不记录明文密码、密钥、请求体敏感字段与外部身份原始凭证，详见[审计事件的存储与哈希链](../reference/audit-events.md)。在「设置 → 数据保留」按合规要求设置审计留存天数。
- **定期备份核心资产**：对 `<data>/master.key` 与控制面数据库建立加密异地备份。丢失 `master.key` 将导致已加密的云厂商凭据、AI Key 与平台 SSH 私钥无法解密。定期核对 `<data>/install-history.jsonl` 审查控制面安装与升级记录。

### 疑似账号泄露时的应急止血步骤

以下收紧操作均免二次确认，可在 30 秒内完成止血：

1. **立即清场终端**：在控制台「设置 → 终端」关闭 Web 终端总开关或点击「断开全部」，全集群在途终端 1 秒内强制断开；如怀疑控制面异常，在目标 GPU 节点直接执行 `sudo gpuworks-agent web-terminal --disable-host --disable-container`。
2. **原子撤销会话**：修改受损账号密码，或在 Server 主机执行 `sudo gpuworks reset-password`，一次性撤销该账号全部活跃会话并切断在途 SSE 与终端。
3. **清点持久化凭据**：前往「平台 API 令牌」吊销可疑 `gwp_` 令牌，检查「账号」页是否存在未授权管理员或外部身份链接，按需轮换平台 SSH 密钥与受损节点的 Per-Node Token。
