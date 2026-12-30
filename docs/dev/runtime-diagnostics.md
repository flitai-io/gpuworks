# 运行时检查与故障诊断规范

本页规定节点预检、运行期诊断（`doctor`）、部署预检、容器/Kubernetes 运行时兼容兜底与运行期失败归因的分工和契约。新增或修改这些路径前先读本页；码与状态的格式契约以 [ADR 0067](../adr/0067-runtime-outcomes-as-codes.md) 为准，厂商与设备授予接缝以[接入一个新的加速卡厂商](add-accelerator-vendor.md)为准。

## 按用户场景落位

每项检查或兼容性处理只放到**最早能可靠观测该事实、且对应用户场景正确**的阶段，不另起炉灶：

| 阶段 | 用户场景 | 代码落点 | 适用条件 |
|---|---|---|---|
| **接入前预检** | 添加计算节点或 Kubernetes 集群**之前**，拦住会阻断接入或首次启动的静态环境问题 | 宿主机 SSH：`internal/server/provision/precheck.go`<br>Kubernetes：`internal/server/kubemanifest/check.{go,sh}`（生成 `gpuworks-precheck.sh`） | 仅限接入前即可只读确认的静态宿主机/集群条件；不依赖引擎镜像或具体模型。 |
| **运行期诊断（Doctor）** | 节点已接入后，由控制台「诊断」或 `gpuworks-agent doctor` 排查运行时故障或配置漂移（含经 `install.sh` 跳过 SSH 预检接入的节点） | `internal/agent/app/doctor*.go`、`internal/agent/app/card_smoke*.go`、`internal/agent/gpu/cardsmoke/`、`internal/server/diagnostics/` | 宿主机驱动、容器运行时配置、文件属主/权限、逐卡运行时冒烟、RDMA/UCX 等运行态事实。 |
| **部署期预检** | 创建或评估部署时，基于已确定的「硬件 × 拓扑 × 引擎参数 × 运行时」组合给出结论 | `internal/server/deploy/launch_preflight.go`、`internal/server/deployment/launch_preflight.go` | 只对**可证明必败**的组合硬拒绝；无法证明或依赖宿主机条件的风险一律发非阻断 `messages.Warning`。 |
| **运行时兼容兜底** | 构造容器或 Kubernetes Pod 时，直接消除确定且安全的兼容性差异 | `internal/agent/engine/`、`internal/agent/runtime/kube/` | 改动作用域受限、无副作用、不破坏正常路径（例如仅在注入 `libvgpu.so` 时附带配套环境变量，不影响整卡模式）。 |
| **运行期失败归因与探测** | 实例启动失败、超时退出或运行中异常时，给出可本地化的根因与处理方向 | `pkg/enginelog/failure.go`、`internal/server/healthcheck/`（[ADR 0043](../adr/0043-health-by-probe-not-rules.md)） | 依赖特定模型、内核或引擎版本的故障，不在启动前靠脆弱规则猜；只在实例实际失败或超时时匹配外部日志并转成结构化码。 |

同一问题若同时影响「接入前」和「已接入后的配置漂移」（例如昇腾宿主机采用 `ascend-docker-runtime` 时 `/usr/bin/runc` 属主非 `root`），接入前预检与运行期诊断服务不同用户场景，可按同一判定口径同时覆盖，但两者都必须限定在命中的厂商与运行时条件下触发，不得对未使用的运行时产生误报。

## 硬约束

### 1. 码、状态与本地化（ADR 0067）

- 检查结果统一使用 `id`（`lower_snake`）、`status`（仅 `proto.Check*` 五个值：`pass`/`warn`/`fail`/`skip`/`na`；`skip`/`na` 不得渲染为通过）、`code`（`UPPER_SNAKE`）、`params` 与可选的 `evidence`/`recheck`（注：纯 shell 的 Kubernetes 预检脚本 `internal/server/kubemanifest/check.go` 按行输出 `kubemanifest.CheckCode` 码，而非 JSON 结构）。
- agent 与 server 共用的码定义在 `internal/proto`，仅 server 产生的码定义在 `internal/server/messages`，引擎日志归因码定义在 `pkg/enginelog`；调用点一律引用常量，不写字面量。
- 新增码必须在同一改动里补齐 `ui/src/i18n/locales/{en,zh}` 文案；英文原文仅作 fallback。
- 外部系统输出（容器运行时 stderr、引擎日志、Kubernetes/HAMi 响应、SSH 输出）只在调用它的适配器边界按文本识别并当场转码，仓库内部 error 永不按文本解析。

### 2. 无侵入接入与诊断

- 接入预检、安装脚本与 `doctor` 必须保持对宿主机现有业务的零中断：不得无条件重启宿主机上的 `docker`、`containerd` 或 `k3s` 等容器运行时，避免杀死同机已在运行的容器。
- 需要修改宿主机运行时配置时，仅输出明确的处理命令供运维在维护窗口自行执行。

### 3. 运行期失败分类边界

- 新增 `pkg/enginelog` 分类规则必须附带真实失败日志夹具（`testdata/`），并在单测中验证**健康启动日志不会误命中**。
- 某些日志行（例如 vLLM 慢初始化期间的 `INFO` 提示）在健康启动里也会出现；这类线索只能在实例最终失败或超时退出时作为归因依据，不得在运行中仅凭单条日志判失败。
- 服务「能不能正常回答」由 [ADR 0043](../adr/0043-health-by-probe-not-rules.md) 的最小推理探测判断，不用阈值规则替代，也不把 `/health` 返回 HTTP 200 等同于推理功能必然正常。

### 4. Kubernetes 与共享调度器契约

- 读取 Kubernetes 节点的 `Status.Capacity`、`Status.Allocatable` 或 Pod 资源字段时，**禁止用 `strconv.Atoi` 解析**：Kubernetes `resource.Quantity` 会将 `1000`、`4000` 等整数格式化为 `"1k"`、`"4k"`，必须使用 `internal/agent/runtime/kube/kubeapi` 内**仅依赖标准库**的 Quantity 解析器（按 [ADR 0052](../adr/0052-kubernetes-nodes.md) 决策 4，**禁止引入 `k8s.io/apimachinery` 或 `client-go`**）。
- 构造普通 `device-plugin` 占位 Pod（`cards_borrow.go`）与实例 Pod（`podspec.go`）申请扩展资源（如 `nvidia.com/gpu`、`nvidia.com/gpumem`、各厂商 `device-plugin` 资源）时，扩展资源必须**同时写入 `Requests` 与 `Limits` 且数值一致**（满足严格校验 `requests == limits` 的准入 webhook，不依赖 API Server 后置默认补齐）。HAMi 占位 Pod（`cards_hami.go`，由 `TestHAMiHoldPodNamesTheCardAndGoesThroughHAMisScheduler` 守卫）与 ACK 共享 GPU 占位 Pod（`cards_ack.go`）目前保持经实集群验证的仅设 `Limits` 形态；若后续改为同时写 `Requests`，须经真实 HAMi/ACK 集群准入验证并同步更新 ADR 0052 与单测。
- 修改 Kubernetes 借卡或 HAMi 适配时，遵循 [ADR 0052](../adr/0052-kubernetes-nodes.md)，并与[接入 Kubernetes 集群](../how-to/connect-kubernetes.md)中的行为说明保持一致。

### 5. 文档同步

- 任何新识别的硬件/运行时故障、新增加的 `pkg/enginelog` 失败码或新的 K8s/HAMi 兼容限制，必须在同一改动中同步更新[排障指南](../how-to/troubleshooting.md)或[接入 Kubernetes 集群](../how-to/connect-kubernetes.md)，并按 `CLAUDE.md` 同步 `docs-en/` 译文与哈希标记。
- 属于上游组件自身的安装/配置坑（例如特定版本的 HAMi 缺陷），先沉淀到对应操作指南与排障文档；只有确认可安全观测或修复的部分才进入代码。

## 评审检查清单

1. **阶段正确**：该检查/修复是否放在了与用户场景匹配的阶段（接入前预检 / 运行期诊断 / 部署预检 / 运行时兜底 / 失败归因）？是否避免了对无关厂商或运行时的误报？
2. **契约合规**：新检查与失败原因是否全部使用 ADR 0067 常量码、五态枚举与带类型参数，并补齐 en/zh 文案？
3. **无侵入性**：预检、诊断或安装路径是否存在无条件重启宿主机 `docker`/`containerd`/`k3s` 的行为？
4. **K8s 边界**：是否使用 `kubeapi` 标准库 Quantity 解析替代了 `strconv.Atoi`（且未引入 `k8s.io/apimachinery` / `client-go`）？普通 `device-plugin` 占位 Pod 与实例 Pod 的扩展资源是否同时写了相等的 `Requests` 与 `Limits`（HAMi/ACK 占位 Pod 改动是否附实集群验证与 ADR 0052 更新）？
5. **分类与夹具**：新增 `pkg/enginelog` 规则是否有失败夹具与「健康日志不误报」用例？
6. **文档同步**：是否同步更新了中文与英文排障/K8s 文档，并通过 `make check-doc-links` 与 `make check-translations`？
