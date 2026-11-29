# 插件管理界面、模型调用与维护

这些能力使用现有 gwx/1 的能力协商、签名路由以及宿主连接。插件可以独立构建和发布。安装仍由 `.gwpkg` 签名、发布者信任和权限批准控制。

## 模型调用

管理员在 `server.yaml` 的 `plugins.model_deployments` 中为每个包 ID 配置 1–64 个部署 ID。包同时声明所用能力及相应权限。

| 能力 | 权限 | 接口 |
| --- | --- | --- |
| `host.model_catalog@1` | `read:model_catalog` | `GET /host/v1/models`，返回该包可用范围内的模型绑定及就绪原因 |
| `host.chat@1` | `svc:chat` | `POST /host/v1/deployments/{id}/chat/completions`，发送 OpenAI Chat Completions 请求 |

推理请求携带 `Gwx-Instance` 和 `X-Gpuworks-Instance-Epoch`。宿主校验包身份、批准权限、平台限制和部署范围。网关按精确实例读回所属部署、当前代次、就绪状态以及推理契约，然后使用现有转发和计量。遇到下线、实例替换、未知上下文、PD 或分布式拓扑时拒绝该绑定。目录中的输出预算由已配置上下文推导。实例启动配置未知时不会从模型理论最大窗口推断服务上下文。
