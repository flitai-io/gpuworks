# 插件管理界面、模型调用与维护

这三项能力使用现有 gwx/1 的能力协商、签名路由以及宿主连接。插件可以独立构建和发布。安装仍由 `.gwpkg` 签名、发布者信任和权限批准控制。

## 管理 iframe

包在 `uses` 或 `requires` 选择 `ui.admin_iframe@1`，声明 `GET /ui`、`admin_session` 和 `html: true`。控制台在设置的集成页列出这些包，从已鉴权的插件路由读取 HTML，以不带同源权限的 sandbox iframe 打开。页面接收协议为 `gwx/1` 的 `gpuworks:plugin-connect` 消息及 MessagePort。

消息请求为 `{id, method, path, body}`，返回 `{id, status, body}`，其中返回体是文本。控制台依据宿主下发的清单只转发该包静态、非流式的 `admin_session` 路由。Plugin SDK 仍应核对路由主体与 action。可选的 `GET /portal` 返回 `{"url":"https://portal.example.org"}`，控制台校验后在 iframe 外显示独立入口。

## 模型调用

管理员在 `server.yaml` 的 `plugins.model_deployments` 中为每个包 ID 配置 1–64 个部署 ID。包同时声明所用能力及相应权限。

| 能力 | 权限 | 接口 |
| --- | --- | --- |
| `host.model_catalog@1` | `read:model_catalog` | `GET /host/v1/models`，返回该包可用范围内的模型绑定及就绪原因 |
| `host.chat@1` | `svc:chat` | `POST /host/v1/deployments/{id}/chat/completions`，发送 OpenAI Chat Completions 请求 |

推理请求携带 `Gwx-Instance` 和 `X-Gpuworks-Instance-Epoch`。宿主校验包身份、批准权限、平台限制和部署范围。网关按精确实例读回所属部署、当前代次、就绪状态以及推理契约，然后使用现有转发和计量。遇到下线、实例替换、未知上下文、PD 或分布式拓扑时拒绝该绑定。目录中的输出预算由已配置上下文推导。实例启动配置未知时不会从模型理论最大窗口推断服务上下文。

## 维护预检

需要 `lifecycle.maintenance@1` 的插件实现 `POST /gwx/v1/maintenance`。插件在确认可以停机后返回 204。宿主在在线停用、重启、卸载、升级和手工回滚前调用。插件仍运行但未确认时，对管理操作返回 409 `PLUGIN_MAINTENANCE_BLOCKED`。崩溃和强制退出由插件的恢复逻辑处理。

插件在返回 204 前必须封闭新任务入口、确认队列和执行结果，并保存外部运行时。GPUWorks 插件快照仅覆盖插件数据目录。控制面升级需要协调外部执行节点的快照和数据备份。

声明维护能力的插件在握手前可读取宿主设置的 `GWX_STARTUP_MODE`。值为 `installed` 时，已有配置无效可进入管理员修复模式；值为 `upgrade` 时，候选版本应在握手时报告配置加载失败，以便回滚。旧宿主可能省略此变量，插件应保守处理。此变量只描述启动时的状态。

新版本在升级健康门期间保持任务入口关闭。插件通过 `GET /host/v1/maintenance/ready` 查询本代实例是否已获准接受新任务。返回 `{"ready":false}` 时只响应健康探测，不启动后台任务执行器。

纯 Go SQLite 依赖在进程初始化期间读取静态协议和服务数据库。Linux 插件沙箱允许只读访问 `/etc/protocols` 和 `/etc/services`。
