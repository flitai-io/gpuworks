# 应用的平台 API

应用的服务（常驻服务或任务）声明 `x-gpuworks.platform` 并被管理员授予对应权限后，就能经平台 API 为**自己的实例**做事：发起任务执行（`jobs`）、登记模型（`models`）、创建并管理工作空间（`workspaces`）、部署模型（`deployments`）、压测部署（`benchmarks`），以及读取模型与部署的目录（`read`）。本页是平台 API 的完整参考；声明与授权见[应用格式：平台 API](app-format.md#平台-api)，管理员怎样查看与操作见[安装应用并运行实例](../how-to/run-apps.md#工作空间)，设计见 [ADR 0150](../adr/0150-app-permissions-and-the-platform-api.md)、[ADR 0154](../adr/0154-workspaces-are-a-platform-mechanism-apps-drive.md) 与 [ADR 0155](../adr/0155-orchestration-is-an-app-over-the-platform-api.md)。

## 地址、token 与成员

服务得到两个平台变量：

| 变量 | 值 |
|---|---|
| `GPUWORKS_PLATFORM_URL` | `http://127.0.0.1:<端口>/platform`：节点本地端点，与 `GPUWORKS_APPS_URL` 同一个端点；不经平台运行时为空 |
| `GPUWORKS_PLATFORM_TOKEN` | `gwplat_` 加 64 位十六进制。常驻服务的每个实例每一代一个（实例换一代即失效），任务的每次执行一个（执行结束即失效） |

接口都在 `$GPUWORKS_PLATFORM_URL/v1/` 下，每个请求带 `Authorization: Bearer $GPUWORKS_PLATFORM_TOKEN`。token 只对来自实例所在节点的请求、只在 `/platform` 下有效；`/v1` 网关与 `/apps` 调用不认它，apps token 与网关 key 在 `/platform` 下也无效。缺 token 或 token 不对回 401 `APP_PLATFORM_TOKEN_INVALID`。

| 成员 | 权限（需要授权） | 路径 | 没声明时 |
|---|---|---|---|
| `jobs` | `platform.jobs` | `nodes`、`job-options`、`job-runs…`、`job-run-groups…` | 403 `APP_PLATFORM_NOT_PERMITTED` |
| `models` | `platform.models` | `models…` | 403 `APP_PLATFORM_MODELS_NOT_PERMITTED` |
| `workspaces` | `platform.workspaces` | `workspaces…` | 403 `APP_PLATFORM_WORKSPACES_NOT_PERMITTED` |
| `deployments` | `platform.deployments` | `deployments…` | 403 `APP_PLATFORM_MEMBER_NOT_PERMITTED`（`name`、`member`） |
| `benchmarks` | `platform.benchmarks` | `benchmarks…` | 同上 |
| `read` | `platform.read` | `directory/…` | 同上 |

声明了而管理员没有授予的成员回 403 `APP_GRANT_MISSING`（`app`、`capability`）。

## 共同规则

**只作用于自己的实例。** 每个请求都限定在调用方的实例上：别的实例的任务执行、模型、工作空间、部署和压测一律当作不存在（`APP_JOB_RUN_NOT_FOUND`、`APP_MODEL_NOT_FOUND`、`WORKSPACE_NOT_FOUND`、`APP_DEPLOYMENT_NOT_FOUND`、`APP_BENCHMARK_NOT_FOUND`）。只有目录（`read`）列出整个平台的模型和部署。

**代表谁。** 应用为某个登录用户办事时，把它收到的 `X-GPUWorks-Identity` 原样放进请求头 `X-GPUWorks-On-Behalf-Of`。平台用这个实例的身份密钥校验它（签发后 10 分钟内有效），通过就把那个账号记为对象的 `created_by`；不合格回 400 `APP_ON_BEHALF_OF_INVALID`（`reason`：`signature`、`expired`、`instance`、`subject`、`missing`，`minutes`）。不带这个头时对象记 `created_via: "app"`、不记用户。打开工作空间的 http 端口**必须**带这个头（入口按这个账号放行浏览器）。身份头的格式见[应用格式：身份头](app-format.md#身份头)。

**限制。** 每个实例每秒至多 20 个请求（突发 40，超过回 429 `APP_PLATFORM_BUSY`，带 `Retry-After`）；请求体至多 256 KiB（超过回 413 `REQUEST_TOO_LARGE`）；请求体里不认识的键回 400 `BAD_REQUEST`。每个请求记一行访问日志（实例、路由、状态、耗时），不记 token、查询串与请求体。

**错误体。** 与管理 API 相同：

```json
{"error": "workspace ws-3f2a9c0d1e4b is stopped, which does not allow restart", "code": "WORKSPACE_STATE_CONFLICT", "params": {"id": "ws-3f2a9c0d1e4b", "state": "stopped", "action": "restart"}}
```

`code` 是稳定的码，`params` 是插值参数，`error` 只是英文兜底；应用按 `code` 判断、按 `params` 自己组织文字。

## 任务执行（jobs）

| 方法与路径 | 说明 |
|---|---|
| `GET nodes` | 这个实例的任务能跑的节点与每张卡是否空闲 |
| `GET job-options?job=<任务>&model=<参数>:<模型 ID>` | 与控制台发起表单同一份字典 |
| `POST job-runs` | 发起；可按规则选卡、分组、等卡（`wait`）。返回 201 与任务执行 |
| `GET job-runs?group=&state=&limit=&before=&include=result` | 列出，新的在前 |
| `GET job-runs/{id}`、`POST job-runs/{id}/cancel`、`DELETE job-runs/{id}` | 查看、取消、删除 |
| `GET job-run-groups/{group}?wait_seconds=&since=`、`POST job-run-groups/{group}/cancel` | 分组概况（可长轮询）、整组取消 |
| `GET job-runs/{id}/logs?rank=&tail=` | 一个 rank 日志的最后几行（纯文本） |

请求与回答的字段、等卡规则与经平台 API 发起的执行上限（未结束的至多 64 个，`APP_PLATFORM_RUNS_LIMIT`）见[应用格式：平台 API](app-format.md#平台-api) 与[等卡](app-format.md#等卡)。

## 模型（models）

| 方法与路径 | 说明 |
|---|---|
| `GET models?mine=true` | 这个实例登记的模型 |
| `GET models/{id}` | 这个实例登记的一个模型 |
| `POST models` | 把数据目录里的一个目录登记为模型，回 201 |
| `DELETE models/{id}` | 删除自己登记、没有部署在用的模型（文件不动），回 204 |

字段与错误见[应用格式：登记模型](app-format.md#登记模型)。

## 部署（deployments）

应用把平台模型部署成推理服务，并管理**自己创建的**部署：部署与管理员在控制台创建的完全一样（同一个创建入口、同一套规则、同一个调度与放置），只是记下了创建它的实例。

| 方法与路径 | 说明 | 回答 |
|---|---|---|
| `POST deployments` | 创建，请求体是控制台的创建请求 | 201 与部署 |
| `GET deployments` | 这个实例创建的部署，新的在前，至多 64 个 | `{"items": [...]}` |
| `GET deployments/{id}` | 一个部署的状态 | 部署 |
| `POST deployments/{id}/stop`、`POST deployments/{id}/start` | 停止、启动（无请求体） | 部署 |
| `DELETE deployments/{id}` | 删除：节点先停掉它，之后记录消失（期间 `state` 为 `deleting`） | 204 |

### 创建

请求体与控制台「部署」表单提交的相同（[API 参考：部署与实例](api.md#deployments--instances部署与实例)），不认识的键回 400 `BAD_REQUEST`。只给模型时与控制台的「部署这个模型」一样，其余由服务端补默认值：

```json
{"model_id": 12}
```

```json
{
  "model_id": 12,
  "name": "qwen3-ft-0412",
  "served_name": "qwen3-ft-0412",
  "engine": "vllm",
  "replicas": 1,
  "quick_params": {"max_model_len": 8192},
  "node_requirements": {"pool": ["inference"]}
}
```

| 字段 | 省略时 |
|---|---|
| `model_id` | 必填（400 `FIELD_INVALID`） |
| `placement_mode` | 不指名节点（`node_uuid`、`node_uuids`）时为 `auto`：平台按控制台的自动放置选节点与卡 |
| `name` | `<实例名>-m<模型 ID>-<6 位十六进制>` |
| `served_name` | 等于 `name`；它就是经网关调用时的模型名 |
| `engine`、`image`、`template_id`… | 由控制台的创建入口按模型与模板补（默认引擎、自动选镜像） |

创建被拒绝时回答控制台的码与状态（例如 400 `REPLICAS_NEGATIVE`、409 `SERVED_NAME_IN_USE`、放置失败的码）。每个实例创建且未在删除中的部署至多 32 个（409 `APP_PLATFORM_DEPLOYMENTS_LIMIT`，`name`、`limit`）。带 `X-GPUWorks-On-Behalf-Of` 时部署记下那个账号（见[代表谁](#共同规则)）。

### 部署对象

```json
{
  "id": 7,
  "name": "qwen3-ft-0412",
  "served_name": "qwen3-ft-0412",
  "gateway_model": "qwen3-ft-0412",
  "model_id": 12,
  "model_name": "qwen3-ft",
  "state": "running",
  "desired_state": "active",
  "ready": true,
  "replicas": 1,
  "ready_replicas": 1,
  "console_path": "/deployments?deployment=7",
  "created_via": "app",
  "created_by": {"id": 1, "username": "admin"},
  "created_at": "2026-12-03T08:00:00Z"
}
```

| 字段 | 说明 |
|---|---|
| `state` | 控制台部署列表的状态：`pending`、`pulling`、`starting`、`running`、`offline`、`failed`、`stopped`、`deleting`、`sleeping`、`asleep` |
| `desired_state` | 要求的状态：`active`、`stopped`、`deleting` |
| `ready` | `state` 为 `running` 并且至少一个副本就绪：此时可以经网关调用它 |
| `gateway_model` | 经网关（`/v1`）调用它时请求里的 `model` |
| `console_path` | 控制台里这个部署的页面；拼上 `GPUWORKS_CONSOLE_URL` 做链接 |
| `created_by` | 代表的账号；没有时 `null` |

应用等待部署就绪时轮询 `GET deployments/{id}`（例如从 2 秒起按倍数退避到 30 秒）：平台不为部署提供长轮询或事件。`state` 为 `failed` 时控制台的部署页有原因。

## 压测（benchmarks）

应用对部署发起性能压测，并查看、取消**自己发起的**压测。压测与管理员在控制台发起的一样（同一个创建处理、同一个执行），只是记下了发起它的实例。可以压测任何部署（不只自己创建的）：目录里看得到它们。

| 方法与路径 | 说明 | 回答 |
|---|---|---|
| `POST benchmarks` | 发起 | 202 与压测 |
| `GET benchmarks` | 这个实例发起的压测，新的在前，至多 64 个 | `{"items": [...]}` |
| `GET benchmarks/{id}` | 状态与最好的测量点 | 压测 |
| `POST benchmarks/{id}/cancel` | 取消（已结束的原样返回） | 压测 |

请求体是控制台发起压测（[API 参考：评测](api.md#benchmarks评测)）对平台部署的那一部分：

```json
{
  "name": "qwen3-ft-0412-perf",
  "deployment_id": 7,
  "dataset": {"kind": "random", "input_tokens": 512, "output_tokens": 128},
  "mode": "grid",
  "search": {"concurrency": [1, 4, 16]}
}
```

| 字段 | 说明 |
|---|---|
| `name`、`deployment_id` | 必填 |
| `dataset`、`mode`、`search`、`keep_detail`、`detail_cap_mb`、`tokenizer_source`、`allow_conflict`、`instance_uuid` | 与控制台相同；省略时用控制台的默认值 |
| `tokenizer_ref` | 省略时与控制台相同（模型仓库的分词器）；模型没有仓库时（从节点上的目录登记的模型，例如应用登记的合并权重）用模型在发压节点上的目录里的 `tokenizer.json` |
| `load_origin` | 省略时平台从部署领头实例所在的节点**直接**测这个实例；也可以写一个节点的 UUID。`server`（经网关测）回 400 `FIELD_INVALID`：经网关要以一个登录账号调用网关，应用没有 |

外部地址、外部 key 和请求优先级类不在请求里（写了回 400 `BAD_REQUEST`）。部署没有在运行的领头实例时回 409 `BENCHMARK_LEADER_NOT_RUNNING`；其余拒绝回答控制台的码与状态。每个实例发起且未结束的压测至多 4 个（409 `APP_PLATFORM_BENCHMARKS_LIMIT`，`name`、`limit`）。

### 压测对象

```json
{
  "id": 3,
  "name": "qwen3-ft-0412-perf",
  "deployment_id": 7,
  "state": "done",
  "failure": null,
  "error": "",
  "mode": "grid",
  "points": 3,
  "best_point": {
    "seq": 3, "concurrency": 16, "request_rate": 0, "success": 160, "errors": 0,
    "request_tput": 5.2, "output_tput": 665.4, "total_tput": 3327.1,
    "p50_ttft": 210.5, "p99_ttft": 480.2, "p50_tpot": 21.3, "p99_tpot": 30.8,
    "p50_latency": 2930.0, "p99_latency": 4120.7
  },
  "console_path": "/evaluations/3",
  "created_via": "app",
  "created_by": null,
  "created_at": "2026-12-03T08:05:00Z",
  "started_at": "2026-12-03T08:05:01Z",
  "ended_at": "2026-12-03T08:07:40Z"
}
```

`state` 为 `done`、`failed`、`canceled` 时已结束。`failure` 是失败的码与参数（`{code, params, message}`，没有时 `null`），`error` 是英文兜底。`best_point` 是压测结论选出的测量点（还没有测量点时 `null`）：成功与失败的请求数，吞吐（请求/秒、输出与总 token/秒），时延以毫秒计（首 token、每个输出 token、端到端的 p50 与 p99）。每个测量点与报告在 `console_path` 那一页。

## 目录（read）

读取平台上的模型与部署，供应用给用户选择或引用（例如编排应用的表单）。目录列出管理员看得到的全部，不限于这个实例的。

| 方法与路径 | 说明 |
|---|---|
| `GET directory/models?q=&limit=` | 模型：`{"items": [{"id", "name", "source_id", "nodes": [{"uuid", "name"}]}], "total", "truncated"}`，`nodes` 是存有它文件的节点 |
| `GET directory/deployments?q=&limit=` | 部署，新的在前：`{"items": [{"id", "name", "served_name", "model_id", "state", "ready"}], "total", "truncated"}` |

`q` 与控制台列表的搜索相同（名称、服务名、模型名的子串，至多 128 字节）；`limit` 1–200，默认 100。`total` 是匹配的总数，`truncated` 表示有匹配的没列出来。

```json
{"items": [{"id": 12, "name": "qwen3-ft", "source_id": "app:app-5c1d0e9a7b23/qwen3-ft", "nodes": [{"uuid": "2f6c1a9e-6d0b-4c3e-9a51-0c7d2e8b4f10", "name": "gpu-a"}]}], "total": 1, "truncated": false}
```

## 审计

部署的创建、停止、启动、删除与压测的创建、取消，每次记一行带 `audit` 的 server 日志：实例、代表的账号、动作（如 `deployments.create`）、对象 ID、结果（`ok`、`refused`、`failed`）与码，不记请求体。

## 工作空间（workspaces）

工作空间是应用为它的实例创建的**长期运行的容器**：在一个节点上（文件系统在那台机器上，所以固定在那个节点），运行时独占 0 到多张整卡，停止时保留容器与它的可写层、释放卡。镜像任意，挂载、端口、命令由应用给出，平台逐项校验。没有安装用到它的应用的站点什么都看不到；控制台只给管理员查看和操作的入口。

### 状态

| `state` | 含义 |
|---|---|
| `waiting` | 启动在等卡（请求带了 `wait`）：什么都不占 |
| `pending` | 卡已占到，节点还没开始 |
| `pulling` | 节点在拉镜像 |
| `starting` | 节点在创建或启动容器（含换卡时的重新绑定，见下文） |
| `running` | 容器在运行 |
| `stopping` | 正在停止 |
| `stopped` | 已停止：容器与可写层都在，不占卡 |
| `failed` | 失败，见 `failure`；卡已释放 |
| `snapshotting` | 正在保存快照（容器原来在运行就仍在运行） |
| `deleting` | 正在删除 |

`desired` 是应用要求它处于的状态：`running`、`stopped` 或 `deleted`。节点断开时 `node.online` 为 `false`：`state` 是最后知道的状态，平台不改它，也不把工作空间迁到别处。

`actions` 是现在可以做的操作，由服务端算出（不要自己按状态推）。平台 API 只列出它有路由的操作：控制台的网页终端（管理 API 的 `terminal`）不在其中，应用要给用户终端就链接到控制台的实例页面。

| 动作 | 何时给出 |
|---|---|
| `stop` | 要求运行中（含等卡、拉镜像、启动中） |
| `start` | 要求停止（含仍在停止中）或失败，没有快照在进行；容器丢失（`WORKSPACE_CONTAINER_LOST`）时不给 |
| `restart` | 运行中 |
| `recreate` | 要求停止（含仍在停止中）或失败，没有快照在进行 |
| `snapshot` | 容器已创建、状态是 `running` 或 `stopped`、没有快照在进行、节点在线 |
| `open_port` | 运行中、节点在线、有 http 端口 |
| `delete` | 除删除中以外总有 |

### 停止、启动、重建与删除：各丢什么

| 操作 | 可写层（挂载之外写入的文件） | 挂载上的数据 | 卡 | 端口 |
|---|---|---|---|---|
| 停止 | 保留 | 保留 | 释放 | 主机端口保留；入口端口释放 |
| 启动 | 保留 | 保留 | 重新占（可能占不到） | 不变 |
| 换卡的启动（重新绑定） | 保留 | 保留 | 占新的卡 | 不变 |
| 重建（`recreate`） | **丢弃** | 保留 | — | 按新的声明重新分配 |
| 删除 | **丢弃** | 保留 | 释放 | 释放 |

**重新绑定。** 容器的设备与环境变量在创建时就定下了，停掉再 `start` 只能用原来那几张卡。所以启动时占到的卡与容器创建时的不同（换了卡，或 `without_gpus`，或原来没卡现在要卡），节点会先把停止的容器的可写层提交成一个本地镜像 `gpuworks.local/workspace-binding:<工作空间 ID>-b<序号>`，用它和新的卡重新创建容器，再删掉旧容器与上一个绑定镜像：文件都在，进程从头开始。这一步的耗时与可写层的大小成正比；失败时旧容器保持原样（`WORKSPACE_REBIND_FAILED`）。镜像自己声明的 `VOLUME` 匿名卷不会跟到新容器里，需要保留的数据请放在挂载上。

**容器丢失。** 已经创建过的容器在节点上找不到了（被人手工删掉），工作空间以 `WORKSPACE_CONTAINER_LOST` 失败，平台**绝不**悄悄再建一个（用户的文件在旧容器里）。agent 重启会接管还在的容器；节点上没有任何工作空间描述的 `gwws-` 容器也不会被清理。

### 创建

`POST workspaces`，回 201 与工作空间。

```json
{
  "name": "alice-dev",
  "description": "PyTorch notebook for Alice",
  "image": "quay.io/jupyter/pytorch-notebook:cuda12-2024-12-02",
  "command": ["start-notebook.py"],
  "args": ["--IdentityProvider.token=", "--ServerApp.base_url=/"],
  "env": {"TZ": "Asia/Shanghai"},
  "node_uuid": "2f6c1a9e-6d0b-4c3e-9a51-0c7d2e8b4f10",
  "gpus": {"rule": "count", "count": 1},
  "wait": {"timeout_seconds": 600},
  "shm_size": "8g",
  "mounts": [
    {"kind": "data", "source_path": "users/alice", "target": "/home/jovyan/work", "read_only": false},
    {"kind": "model", "model_id": 12, "target": "/models/qwen", "read_only": true},
    {"kind": "storage", "storage_id": 3, "source_path": "datasets/imagenet", "target": "/data/imagenet", "read_only": true}
  ],
  "ports": [
    {"name": "jupyter", "port": 8888, "protocol": "http"},
    {"name": "ssh", "port": 22, "protocol": "tcp"}
  ],
  "user": "1000:100",
  "working_dir": "/home/jovyan",
  "labels": {"owner": "alice", "template": "pytorch"},
  "max_lifetime_seconds": 86400,
  "ssh_user": "jovyan"
}
```

| 字段 | 必填 | 规则 |
|---|---|---|
| `name` | 是 | 小写字母、数字和 `-`，以字母或数字开头，1–63 个字符；在实例内唯一（重名 409 `WORKSPACE_NAME_TAKEN`，格式不对 400 `WORKSPACE_NAME_INVALID`） |
| `description` | 否 | 至多 512 字节 |
| `image` | 是 | 任意镜像地址（不带摘要），至多 512 字节（400 `WORKSPACE_IMAGE_INVALID`）。节点按站点的拉取源规则与仓库登录拉取，私有仓库与推理镜像一样可用；应用 `x-gpuworks.image_sources` 里指向这个镜像的地址（见[镜像的其他拉取地址](app-format.md#镜像的其他拉取地址)）是它的副本，节点先试它们；镜像连同这些副本登记进镜像目录（用途 `workspace`），目录里的「被谁使用」把工作空间（包括停止的）算进去 |
| `command` | 否 | 替换镜像的 entrypoint；省略时用镜像的 |
| `args` | 否 | 参数；省略时用镜像的 |
| `env` | 否 | 变量名 `^[A-Za-z_][A-Za-z0-9_]*$`，不能以 `GPUWORKS_` 开头（`reason` `reserved`），值至多 4096 字节，至多 128 个 |
| `node_uuid` | 否 | 运行的节点；省略时是实例所在的节点。节点必须在线、agent 支持工作空间、挂载用到的存储在那里就绪（409 `WORKSPACE_NODE_INELIGIBLE`，`reason`：`missing`、`offline`、`agent`、`storage`、`local`） |
| `gpus` | 否 | 启动时要的整卡：`{"indexes":[0,1]}` 指名，或 `{"rule":"count","count":2}`，或 `{"rule":"all_idle"}`（当时全部空闲的卡，至少一张）；省略或 `{}` 表示不要卡。只占空闲的卡：不被任何推理实例、任务执行或其他工作空间占着、没有平台之外的进程、能接受工作 |
| `wait` | 否 | `{"timeout_seconds": N}`（1–86400）：卡忙时进入 `waiting` 而不是直接回 409，规则见[等卡](#等卡) |
| `shm_size` | 否 | `/dev/shm` 大小，compose 写法（`"512m"`、`"8g"`）；省略用运行时默认 |
| `mounts` | 否 | 至多 32 个，见[挂载](#挂载) |
| `ports` | 否 | 至多 16 个，见[端口](#端口) |
| `user` | 否 | `uid` 或 `uid:gid`（数字）；省略用镜像的 |
| `working_dir` | 否 | 容器内的绝对路径；省略用镜像的 |
| `ssh_user` | 否 | `connect.ssh_command` 登录用的用户名；省略为 `root`。POSIX 用户名：字母、数字、`.`、`_`、`-`，不以 `-` 开头、不全是数字、1–32 个字符（否则 400 `WORKSPACE_SSH_USER_INVALID`，参数 `ssh_user`）。平台只把它写进命令，镜像里的 SSH 服务是否接受这个用户由镜像决定；创建后不能改 |
| `labels` | 否 | 应用自己的元数据，键是小写的 `[a-z0-9._/-]`（至多 63 字符），值至多 255 字节，至多 32 个；平台不读它们，`PATCH` 可改 |
| `max_lifetime_seconds` | 否 | 从最近一次启动算起运行满这么久就由平台停止（停止原因 `WORKSPACE_LIFETIME_EXCEEDED`）；0 或省略表示不限，上限 30 天 |

列表与字符串的长度超限、格式不对回 400 `WORKSPACE_REQUEST_INVALID`（`field`、`reason`）。平台没有给特权、主机网络、主机 PID/IPC、设备或主机路径的字段：工作空间在容器运行时的桥接网络里运行，端口发布到节点的回环地址。

创建后它立即开始启动（`desired: running`）；卡占不到时不带 `wait` 回 409 `WORKSPACE_CARDS_BUSY`，什么都不创建。每个实例至多 16 个工作空间（`WORKSPACE_LIMIT`），一个实例的工作空间同时至多占 16 张卡（`WORKSPACE_CARD_LIMIT`），参数 `name`、`limit`。

### 创建表单的选项

`GET workspaces/options?model=<模型 ID>`（`model` 可选，可重复或逗号分隔，至多 8 个）回答创建表单要的东西，应用不需要 `jobs` 成员：

```json
{
  "nodes": [
    {"node_uuid": "2f6c1a9e-6d0b-4c3e-9a51-0c7d2e8b4f10", "node_name": "gpu-a", "reason": "", "instance_data": true, "missing_models": [],
     "accelerator_vendor": "nvidia", "gpus": [{"index": 0, "name": "NVIDIA A100-SXM4-80GB", "memory_bytes": 85899345920, "idle": true}]}
  ],
  "models": [{"id": 12, "name": "Qwen3-8B", "source_id": "Qwen/Qwen3-8B"}],
  "storage_mounts": [{"storage_id": 3, "storage_name": "team-nfs", "path_prefix": "datasets", "read_only": true}],
  "limits": {"workspaces": 16, "cards": 16, "snapshot_max_bytes": 53687091200}
}
```

| 字段 | 说明 |
|---|---|
| `nodes` | 每个已连接的节点：`reason` 是它为什么放不了工作空间（`agent`：agent 不支持工作空间；空串表示可以），`instance_data` 表示实例的数据目录在那里可读（`data` 挂载需要），`missing_models` 是查询里给出的模型中它读不到的，`gpus` 是每张卡与它现在是否空闲（不可放置的节点为 `[]`） |
| `models` | 可以挂载的平台模型（至多 200 个），与任务发起表单的模型列表相同 |
| `storage_mounts` | 管理员给这个应用的[存储挂载授权](app-format.md#存储挂载授权)，带存储名；没有授权时为 `[]` |
| `limits` | 每个实例至多几个工作空间、同时至多占几张卡、快照镜像的大小上限 |

### 挂载

| `kind` | 字段 | 规则 |
|---|---|---|
| `data` | `source_path`、`target`、`read_only` | 实例数据目录（`${GPUWORKS_INSTANCE_DATA}` 那个目录）里的干净相对路径，`""` 表示整个目录；应用没有数据目录时拒绝 |
| `model` | `model_id`、`target` | 平台模型，只读（`read_only` 被强制为 `true`）；模型的文件必须在工作空间的节点上可读（与任务的模型参数同一条规则），平台不触发下载；启动时不可读（包括创建后模型被删）的以 `WORKSPACE_MODEL_UNAVAILABLE` 失败 |
| `storage` | `storage_id`、`source_path`、`target`、`read_only` | 平台存储里相对于存储根的干净相对路径，必须落在管理员为这个应用授予的某条[存储挂载授权](app-format.md#存储挂载授权)之内；那条授权是只读的，挂载就必须 `read_only: true`（否则 `reason` `read_only`）。不论授权怎么写，都不能是存储根、平台保留的路径（`.gpuworks/` 目录，其中有各应用的数据、暂存与回收区，以及模型目录旁以 `.gpuworks` 命名的隐藏目录），也不能是模型目录或含模型目录的目录（`reason` `path_reserved`）：模型按 `model` 挂载 |

`target` 是容器内的绝对路径，干净、不是 `/`、不在 `/proc`、`/sys`、`/dev`、`/run/gpuworks-result` 之下、不重复。节点在挂载前解析符号链接，路径解析后必须仍在数据目录或存储之内，否则工作空间以 `APP_MOUNT_FAILED` 失败。不合规则回 400 `WORKSPACE_MOUNT_INVALID`（`target`、`reason`：`kind`、`target`、`duplicate`、`path`、`storage`、`model`、`not_granted`、`read_only`、`path_reserved`、`limit`）。

授权之后可能被管理员收窄或移除。`storage` 挂载在每次启动时按应用当时的授权与保留路径重新检查（启动、重启、保留原挂载的重建，以及等卡后轮到的启动）：不再被允许的，启动被拒绝，回 409 `WORKSPACE_MOUNT_REVOKED`（`target`、`storage_id`、`path`、`reason`：`not_granted`、`read_only`、`path_reserved`），工作空间保持停止并把它记作 `failure`（等卡后轮到的启动以 `failed` 结束）；正在运行的不受影响，直到下次启动。去掉这个挂载重建，或请管理员重新授权后再启动。

### 端口

`ports` 每项 `{name, port, protocol}`：`name` 同工作空间名的规则、在工作空间内唯一，`port` 1–65535、不重复，`protocol` 为 `http` 或 `tcp`（400 `WORKSPACE_PORT_INVALID`，`name`、`reason`：`name`、`port`、`protocol`、`duplicate`、`limit`）。每个端口由平台从应用端口范围里分配一个节点回环地址上的主机端口（`host_port`），发布为 `127.0.0.1:<host_port> → <port>`；工作空间存在期间（包括停止时）一直保留。节点没有空闲端口回 409 `WORKSPACE_PORTS_EXHAUSTED`（`node`、`start`、`end`）。节点的容器运行时不能发布端口时以 `WORKSPACE_PORTS_UNSUPPORTED` 失败。

- **http** 端口经平台的**入口端口**访问（server.yaml 的 `apps_listen` 端口池，与以端口为入口的应用实例共用）：[打开端口](#打开-http-端口)时分配一个，停止或删除时释放。入口端口与控制台是不同的源：工作空间的页面是任意用户内容，平台从不把它放在控制台的源上。请求经 hub 的隧道转发到节点的 `127.0.0.1:<host_port>`，不缓冲、没有响应超时，WebSocket 可用（Jupyter、code-server）。
- **tcp** 端口（SSH 等）经平台的[隧道](#tcp-隧道)访问，节点外部不开任何端口。

### 容器里的变量

除 `env` 外平台还设置：

| 变量 | 值 |
|---|---|
| `GPUWORKS_WORKSPACE_ID` | 工作空间 ID，如 `ws-3f2a9c0d1e4b` |
| `GPUWORKS_WORKSPACE_NAME` | 工作空间名 |
| `GPUWORKS_GPU_INDEXES` | 占用的卡在宿主机上的编号，逗号分隔（`"0,1"`；没卡为空）。容器里的厂商可见性变量（如 `CUDA_VISIBLE_DEVICES`）照常由设备注入设置 |
| `GPUWORKS_PORT_<NAME>` | 每个端口的主机端口；`<NAME>` 是端口名大写、`-` 写成 `_`，如 `GPUWORKS_PORT_JUPYTER=28305` |

变量在容器创建时写入；换卡的启动（重新绑定）会按新的卡重新写入。

### 工作空间对象

`GET workspaces/{id}` 与所有改变状态的请求回答同一个对象：

```json
{
  "id": "ws-3f2a9c0d1e4b",
  "instance_id": "app-5c1d0e9a7b23",
  "instance_name": "compute",
  "app": "compute-containers",
  "name": "alice-dev",
  "description": "PyTorch notebook for Alice",
  "state": "running",
  "desired": "running",
  "failure": null,
  "node": {"uuid": "2f6c1a9e-6d0b-4c3e-9a51-0c7d2e8b4f10", "name": "gpu-a", "online": true},
  "image": "quay.io/jupyter/pytorch-notebook:cuda12-2024-12-02",
  "command": ["start-notebook.py"],
  "args": ["--IdentityProvider.token=", "--ServerApp.base_url=/"],
  "env": {"TZ": "Asia/Shanghai"},
  "labels": {"owner": "alice", "template": "pytorch"},
  "mounts": [
    {"kind": "data", "source_path": "users/alice", "target": "/home/jovyan/work", "read_only": false},
    {"kind": "model", "model_id": 12, "target": "/models/qwen", "read_only": true}
  ],
  "ports": [
    {"name": "jupyter", "port": 8888, "protocol": "http", "host_port": 28305, "entry_port": 0},
    {"name": "ssh", "port": 22, "protocol": "tcp", "host_port": 28306, "entry_port": 0}
  ],
  "gpus": {"rule": "count", "count": 1},
  "gpu_indexes": [2],
  "last_gpu_indexes": [2],
  "shm_bytes": 8589934592,
  "user": "1000:100",
  "working_dir": "/home/jovyan",
  "ssh_user": "jovyan",
  "wait": null,
  "max_lifetime_seconds": 86400,
  "stops_at": "2026-12-03T09:14:05Z",
  "created_via": "app",
  "created_by": {"id": 4, "username": "alice"},
  "created_at": "2026-12-02T09:13:51Z",
  "updated_at": "2026-12-02T09:14:05Z",
  "started_at": "2026-12-02T09:14:05Z",
  "stopped_at": null,
  "activity": {"last_terminal_at": null, "last_tunnel_at": "2026-12-02T10:02:00Z", "last_http_at": "2026-12-02T10:05:00Z"},
  "snapshot": null,
  "connect": {
    "ssh_command": "ssh -o ProxyCommand='gpuworks workspace proxy --server https://gpuworks.example.com:8800 ws-3f2a9c0d1e4b ssh' jovyan@ws-3f2a9c0d1e4b",
    "forward_commands": [
      {"port": "ssh", "command": "gpuworks workspace forward --server https://gpuworks.example.com:8800 ws-3f2a9c0d1e4b ssh 28306"}
    ]
  },
  "actions": ["stop", "restart", "delete", "snapshot", "open_port"]
}
```

| 字段 | 说明 |
|---|---|
| `failure` | `state` 为 `failed` 时的失败（`{code, params, message}`），以及有原因的停止（平台在最长运行时间到时停止：`WORKSPACE_LIFETIME_EXCEEDED`；等卡超时：`WORKSPACE_WAIT_TIMEOUT`）；否则 `null` |
| `gpus` | 它要卡的方式（最近一次请求的） |
| `gpu_indexes` | 现在占着的卡（停止时 `[]`） |
| `last_gpu_indexes` | 上次占的卡：再次启动时按规则选卡会优先选它们，没有变化就不用重新绑定 |
| `wait` | 等卡时 `{since, deadline, reason}`，`reason` 是现在为什么占不到（读时算出，`code` 为 `WORKSPACE_CARDS_BUSY`）；否则 `null` |
| `stops_at` | 有 `max_lifetime_seconds` 且在运行时，平台将停止它的时刻 |
| `ssh_user` | `connect.ssh_command` 登录用的用户名（创建时给出的，省略为 `root`；之前创建的工作空间都是 `root`） |
| `created_by` | 代表的账号（见[代表谁](#共同规则)）；没有时 `null` |
| `activity` | 经平台的最近使用：终端、tcp 隧道、http 入口，各至多 1 分钟的误差，从未用过为 `null`。应用据此实现自己的闲置策略 |
| `snapshot` | 最近一次快照，见[快照](#快照)；从未拍过为 `null` |
| `connect` | 由服务端按服务器地址（节点安装时记下的地址）算好的命令：有名为 `ssh` 的 tcp 端口（或只有一个 tcp 端口）时给 `ssh_command`，每个 tcp 端口一条 `forward_commands`。命令里不带令牌：`gpuworks workspace` 从环境变量 `GPUWORKS_TOKEN` 读管理员的读写[平台 API 令牌](api.md#platform-tokens平台-api-令牌)（`gwp_` 开头，在控制台的「API 令牌」页创建；不是应用实例的平台令牌），这样令牌不会留在 shell 历史和进程列表里 |

### 列表、查看与修改

| 方法与路径 | 说明 | 回答 |
|---|---|---|
| `GET workspaces` | 这个实例的工作空间，旧的在前 | `{"items": [...], "total": N}` |
| `GET workspaces/{id}` | 一个工作空间 | 工作空间 |
| `GET workspaces/options` | 创建表单的选项，见[上文](#创建表单的选项) | 选项 |
| `PATCH workspaces/{id}` | 改不需要新容器的：`{"description": "...", "labels": {...}}`（`labels` 给出时整体替换） | 工作空间 |

### 停止与启动

`POST workspaces/{id}/stop`（无请求体）：停止容器、保留容器与可写层，在同一个事务里释放卡与入口端口；等卡中的停止立即生效。回答工作空间（`desired: stopped`，`state` 先为 `stopping`）。

`POST workspaces/{id}/start`，请求体可省略：

```json
{"gpus": {"indexes": [0]}, "wait": {"timeout_seconds": 300}}
```

```json
{"without_gpus": true}
```

| 字段 | 说明 |
|---|---|
| `gpus` | 这次要的卡；省略时按它上次要的方式（按规则选卡时优先上次那几张） |
| `without_gpus` | 不带卡启动（不能与 `gpus` 同时给，`reason` `without_gpus`） |
| `wait` | 卡忙时等待 |

要求停止的（`desired` 为 `stopped`，包括节点还在停止它、`state` 仍是 `stopping` 的）或 `failed` 的工作空间能启动，否则 409 `WORKSPACE_STATE_CONFLICT`（`id`、`state`、`action`）；快照进行中回 409 `WORKSPACE_SNAPSHOT_RUNNING`。**以最后一次要求为准**：停止后立即启动不必等节点报告 `stopped`，平台记下新的要求，节点停完再启动。每次启动都会送到节点（失败后的启动、合并在一起的停止与启动也一样），容器还在运行时节点先停止它再启动，相当于重启。容器丢失（`WORKSPACE_CONTAINER_LOST`）的不能启动，只能重建。卡占不到且不等：409 `WORKSPACE_CARDS_BUSY`（`node`、`reason`；指名的卡有 `gpu_index`，按规则选卡有 `want`、`idle`），工作空间保持停止；应用可以提示用户「不带 GPU 启动」或「等待」。卡与容器创建时的不同时，启动先经过[重新绑定](#停止启动重建与删除各丢什么)。

`POST workspaces/{id}/restart`（无请求体）：运行中的工作空间用同样的卡重启容器，文件保留。

### 等卡

带 `wait` 的创建或启动在卡忙时进入 `waiting`：不占卡，平台在可能有卡释放时（任务执行或推理实例变化，至多每秒一轮）以及每 15 秒为它重试。与任务执行**共用一条先到先得的规则**：一张卡如果有更早的等待者（任务执行或工作空间）要它，对之后的每个占卡请求都算忙（`reason` `queued`）；按规则选卡的等待者要的是它节点上的每张卡。到期还没占到时工作空间回到 `stopped`，`failure` 为 `WORKSPACE_WAIT_TIMEOUT`（`seconds`）。等待中可以 `stop`。等待中的工作空间与任务执行的上限数值相同、分开计数：全平台至多 1000 个、每个实例至多 32 个（`APP_JOB_WAIT_LIMIT`，`scope`、`limit`）。

### 重建

`POST workspaces/{id}/recreate`：替换需要新容器的设置。**容器和它的可写层被丢弃**，请求必须写 `"discard_changes": true`，否则 400 `WORKSPACE_DISCARD_REQUIRED`。只对要求停止的（包括仍在停止中的）或 `failed` 的工作空间，快照进行中回 409 `WORKSPACE_SNAPSHOT_RUNNING`：停止后立即重建会被接受，节点停完旧容器再丢弃它，期间 `state` 仍是 `stopping`。重建后仍是停止的，再 `start`。省略的字段保留原值，给出的字段整体替换：

```json
{
  "discard_changes": true,
  "image": "quay.io/jupyter/pytorch-notebook:cuda12-2025-01-06",
  "env": {"TZ": "Asia/Shanghai", "PIP_INDEX_URL": "https://mirrors.example.com/pypi/simple"},
  "ports": [{"name": "jupyter", "port": 8888, "protocol": "http"}]
}
```

可替换的字段：`image`、`command`、`args`、`env`、`mounts`、`ports`、`shm_size`、`user`、`working_dir`，校验规则与创建相同。端口改变时主机端口重新分配。

### 删除

`DELETE workspaces/{id}`，任何状态（包括启动中、停止中）都可以，回 204：节点删除容器与它的可写层（以及换卡留下的绑定镜像），挂载上的数据不动；卡与端口释放，节点确认后记录消失（期间 `state` 为 `deleting`）。节点已被删除时立即删除记录。删除工作空间之前不能删除它的实例（`APP_INSTANCE_HAS_WORKSPACES`）；节点上有工作空间时删除节点被拒（`NODE_HAS_WORKSPACES`），管理员强制删除节点后，这些工作空间以 `WORKSPACE_NODE_LOST` 失败：`node` 为空、卡与端口都已释放、`actions` 只有 `delete`；记录保留 7 天让应用得知结果（应用可以先删），之后由平台删除。

### 快照

`POST workspaces/{id}/snapshot`，回 202 与工作空间（`state` 变为 `snapshotting`，`snapshot.state` 为 `running`）：

```json
{"name": "alice-dev-before-upgrade", "description": "before the CUDA upgrade", "exclude": ["/home/jovyan/.cache"]}
```

| 字段 | 说明 |
|---|---|
| `name` | 必填，镜像在镜像目录里的显示名，至多 128 字节 |
| `description` | 可选，至多 512 字节 |
| `exclude` | 可选，至多 32 个容器内的绝对路径，除挂载外再不包含它们 |

节点把容器提交成本节点上的镜像 `gpuworks.local/workspace-snapshot:<工作空间 ID>-<序号>`（`snapshot.ref`；`<序号>` 是这个工作空间的快照序号 `snapshot.seq`，从 1 起），从不推送到任何仓库。运行中的容器在提交期间短暂暂停；挂载的路径从不进入镜像。`exclude` 只对**停止的**工作空间、并且运行时能给出可写层目录（docker 的 overlay2）时生效：节点把这些路径在可写层里暂时移开、提交、再移回（失败也会移回）；运行中或运行时不支持时以 `WORKSPACE_SNAPSHOT_EXCLUDE_UNSUPPORTED` 失败（`message` 说明是还在运行还是运行时不支持）。

**大小上限。** 镜像大小上限默认 50 GiB（`snapshot.max_bytes`）：提交前可写层加镜像已超过上限就不提交，提交后超过就删掉结果，都以 `WORKSPACE_SNAPSHOT_TOO_LARGE`（`size_bytes`、`max_bytes`）失败。运行时报不出镜像大小的（nerdctl）按提交前得到的大小检查（nerdctl 也报不出基础镜像的大小，只算可写层），`size_bytes` 是那个值；什么大小都得不到时删掉结果，以 `WORKSPACE_SNAPSHOT_FAILED` 失败。运行时不能提交容器时以 `WORKSPACE_SNAPSHOT_UNSUPPORTED` 失败，其他失败为 `WORKSPACE_SNAPSHOT_FAILED`。快照进行中再请求回 409 `WORKSPACE_SNAPSHOT_RUNNING`。

成功后 `snapshot` 为：

```json
{
  "seq": 2,
  "name": "alice-dev-before-upgrade",
  "description": "before the CUDA upgrade",
  "ref": "gpuworks.local/workspace-snapshot:ws-3f2a9c0d1e4b-2",
  "exclude": ["/home/jovyan/.cache"],
  "state": "succeeded",
  "failure": null,
  "max_bytes": 53687091200,
  "size_bytes": 18253611008,
  "image_id": 87,
  "started_at": "2026-12-02T11:00:00Z",
  "finished_at": "2026-12-02T11:03:12Z"
}
```

镜像登记进镜像目录（`image_id`），来源标记为 `snapshot`，只在这个节点上存在；可以用镜像目录已有的同步把它传到别的节点，没人使用时可以删除。用它创建新的工作空间时把 `ref` 写进 `image`，并把 `node_uuid` 设为镜像所在的节点（或先同步过去）。快照列在任务中心的平台操作里。

### 打开 http 端口

`POST workspaces/{id}/ports/{name}/open`，**必须**带 `X-GPUWorks-On-Behalf-Of`（缺失时 400 `APP_ON_BEHALF_OF_INVALID`，`reason` `missing`）：

```json
{"url": "https://gpuworks.example.com:28820/?gpuworks_ticket=Zm9v...", "entry_port": 28820}
```

`url` 是一次性地址（60 秒内有效、用后即失效），浏览器打开后换成只属于这个入口端口的 cookie，之后每个请求都核对那个账号仍然存在并且仍是管理员（缓存 10 秒）。地址的主机是工作空间所在节点安装时记下的服务器地址，节点没有记下时回 409 `APP_ENTRY_NOT_CONFIGURED`。工作空间必须在运行（409 `WORKSPACE_NOT_RUNNING`），端口必须是 http（400 `WORKSPACE_PORT_PROTOCOL`，`name`、`protocol`、`want`）；没有这个端口 404 `WORKSPACE_PORT_NOT_FOUND`；服务器没有配置入口端口池 409 `APP_ENTRY_NOT_CONFIGURED`，池满 503 `APP_ENTRY_PORTS_EXHAUSTED`；节点不在线 503 `WORKSPACE_NODE_OFFLINE`。

页面在入口端口的根路径下提供（不加路径前缀）：Jupyter 用 `--ServerApp.base_url=/`，code-server 不需要额外设置。转发的请求不带平台的 cookie，也**不带任何身份头**：工作空间里是任意用户内容，一个用实例的身份密钥签名的 `X-GPUWorks-Identity` 会被它原样转给实例自己的页面或接口，冒充正在浏览的管理员；客户端自己带的 `X-GPUWorks-Identity` 同样被去掉。`Authorization` 等其余请求头原样转发（它们属于工作空间里的服务，例如 Jupyter 的 token）。模板需要知道用户是谁时，应用在创建时经 `env` 传进去（例如用户名）。

### TCP 隧道

`GET workspaces/{id}/ports/{name}/tunnel` 升级为 WebSocket：二进制消息就是这个 tcp 端口的原始字节，两个方向都是。供应用自己的服务端代码使用；终端用户用控制台的同一条隧道（管理 API 的 `GET /api/v1/app-workspaces/{id}/tunnel/{name}`，管理员的登录会话或平台 API 令牌）与 `gpuworks workspace proxy|forward`，见 [CLI 参考](cli.md#gpuworks-workspace)。

- 每个工作空间同时至多 8 条隧道连接（429 `WORKSPACE_TUNNEL_LIMIT`，`id`、`limit`）。
- 两个方向都 30 分钟没有字节时平台关闭连接。
- 每条连接结束时记一行审计日志：工作空间、端口、谁（实例或用户）、两个方向的字节数、时长。
- 工作空间必须在运行、端口必须是 tcp、节点在线，否则在升级之前以上文的码拒绝。

### 日志与统计

`GET workspaces/{id}/logs?tail=N`：容器日志的最后 `N` 行（1–200，默认 200），纯文本，不跟随。没有容器时 404 `APP_JOB_LOGS_NONE`，节点读不到时 503 `APP_JOB_LOGS_UNAVAILABLE`。

`GET workspaces/{id}/stats`：

```json
{
  "id": "ws-3f2a9c0d1e4b",
  "state": "running",
  "gpus": [
    {"index": 2, "utilization_percent": 0, "memory_used_bytes": 1073741824, "memory_total_bytes": 85899345920, "sampled_at": "2026-12-02T10:06:10Z"}
  ],
  "cpu_percent": 1.5,
  "cpu_cores": 64,
  "memory_bytes": 734003200,
  "sampled_at": "2026-12-02T10:06:00Z",
  "activity": {"last_terminal_at": null, "last_tunnel_at": "2026-12-02T10:02:00Z", "last_http_at": "2026-12-02T10:05:00Z"}
}
```

`gpus` 是每张占着的卡最新的遥测（还没有样本时各值为 `null`）；`cpu_percent`、`memory_bytes` 是容器的最新值，节点约每分钟报告一次，运行时报告不了时为 `null`。`cpu_percent` 与 `docker stats` 的口径相同（取自容器运行时的 stats）：100 表示占满一个逻辑 CPU，多核忙时会超过 100，最大约为 `cpu_cores` × 100；要换算成占整机的比例，除以 `cpu_cores`。`cpu_cores` 是节点的逻辑 CPU 数（agent 上报的），工作空间不设 CPU 上限，所以这就是它能用到的上限；节点没报告时为 `null`。`activity` 同工作空间对象。平台这一版不按闲置自动停止工作空间，只提供这些数据和 `max_lifetime_seconds`。

### 码

节点报告的失败（`failure.code`、`snapshot.failure.code`）：

| 码 | 参数 | 含义 |
|---|---|---|
| `WORKSPACE_CONTAINER_LOST` | — | 创建过的容器不见了，平台不会再建 |
| `WORKSPACE_START_FAILED` | — | 容器无法创建或启动，运行时没说出下面几种原因；`message` 是运行时自己的输出 |
| `APP_GPU_DRIVER_MISMATCH`、`APP_GPU_RUNTIME_MISSING`、`APP_DISK_FULL`、`APP_PORT_IN_USE`、`APP_IMAGE_PULL_FAILED` | — | 运行时拒绝创建或启动容器，并说出了原因：节点的 NVIDIA 驱动库与已加载的内核模块版本不一致（库升级了、模块没重新加载，重启节点或重新加载 nvidia 模块）、NVIDIA 容器运行时缺失或无法初始化、磁盘满、要发布的端口被占用、镜像不存在或仓库拒绝拉取；`message` 是运行时自己的输出 |
| `WORKSPACE_DEVICES_FAILED` | — | 卡无法授予 |
| `WORKSPACE_EXITED` | — | 容器在要求运行时自己退出（`message` 里有退出码）；文件保留，可以再启动（平台不自动重启） |
| `WORKSPACE_MODEL_UNAVAILABLE` | — | 挂载的平台模型在节点上不可读（不在、未就绪或目录不见了）：启动失败，不绑定不存在的路径；模型就绪后再启动 |
| `WORKSPACE_MOUNT_REVOKED` | — | 某个 `storage` 挂载已不被应用的存储挂载授权允许（见[挂载](#挂载)）：启动被拒绝，工作空间保持停止；`message` 说明是哪个挂载、为什么 |
| `WORKSPACE_REBIND_FAILED` | — | 换卡时提交停止的容器失败，容器保持原样 |
| `WORKSPACE_PORTS_UNSUPPORTED` | — | 运行时不能发布端口 |
| `APP_IMAGE_PULL_FAILED`、`APP_MOUNT_FAILED`、`APP_RUNTIME_UNSUPPORTED` | — | 拉镜像、挂载（含符号链接越界）、运行时不支持 |
| `WORKSPACE_SNAPSHOT_UNSUPPORTED`、`WORKSPACE_SNAPSHOT_TOO_LARGE`、`WORKSPACE_SNAPSHOT_EXCLUDE_UNSUPPORTED`、`WORKSPACE_SNAPSHOT_FAILED` | 见[快照](#快照) | 快照失败 |
| `WORKSPACE_NODE_LOST` | — | 节点被强制删除，容器与可写层随节点而去；记录保留 7 天，只能删除 |
| `WORKSPACE_WAIT_TIMEOUT`、`WORKSPACE_LIFETIME_EXCEEDED` | `seconds`（前者） | 停止的原因（状态是 `stopped`） |

请求的拒绝：

| 码 | HTTP | 参数 |
|---|---|---|
| `WORKSPACE_NOT_FOUND` | 404 | `id` |
| `WORKSPACE_NAME_INVALID` | 400 | `name` |
| `WORKSPACE_NAME_TAKEN` | 409 | `name` |
| `WORKSPACE_SSH_USER_INVALID` | 400 | `ssh_user` |
| `WORKSPACE_REQUEST_INVALID` | 400 | `field`、`reason` |
| `WORKSPACE_IMAGE_INVALID` | 400 | `image` |
| `WORKSPACE_MOUNT_INVALID` | 400 | `target`、`reason` |
| `WORKSPACE_MOUNT_REVOKED` | 409 | `target`、`storage_id`、`path`、`reason` |
| `WORKSPACE_PORT_INVALID` | 400 | `name`、`reason` |
| `WORKSPACE_STATE_CONFLICT` | 409 | `id`、`state`、`action` |
| `WORKSPACE_DISCARD_REQUIRED` | 400 | — |
| `WORKSPACE_LIMIT`、`WORKSPACE_CARD_LIMIT` | 409 | `name`、`limit` |
| `WORKSPACE_NODE_INELIGIBLE` | 409 | `node`、`reason` |
| `WORKSPACE_CARDS_BUSY` | 409 | `node`、`reason`，`gpu_index` 或 `want`、`idle` |
| `WORKSPACE_PORTS_EXHAUSTED` | 409 | `node`、`start`、`end` |
| `WORKSPACE_PORT_NOT_FOUND` | 404 | `name` |
| `WORKSPACE_PORT_PROTOCOL` | 400 | `name`、`protocol`、`want` |
| `WORKSPACE_NOT_RUNNING` | 409 | `id`、`state` |
| `WORKSPACE_NODE_OFFLINE` | 503 | `id`、`node` |
| `WORKSPACE_TUNNEL_LIMIT` | 429 | `id`、`limit` |
| `WORKSPACE_SNAPSHOT_RUNNING` | 409 | `id` |
| `APP_JOB_WAIT_INVALID`、`APP_JOB_WAIT_LIMIT` | 400、409 | 见[等卡](app-format.md#等卡) |
| `APP_ENTRY_NOT_CONFIGURED`、`APP_ENTRY_PORTS_EXHAUSTED` | 409、503 | — / `ports` |
| `APP_ON_BEHALF_OF_INVALID` | 400 | `reason`、`minutes` |
| `APP_PLATFORM_WORKSPACES_NOT_PERMITTED`、`APP_GRANT_MISSING` | 403 | `name` / `app`、`capability` |

**第一方应用怎样显示码。** 第一方应用对上面的码和任务执行的失败码（见[运行任务](../how-to/run-apps.md#运行任务)）都这样显示，你的应用也可以照做：按 `code` 和参数用页面的语言写出自己的说明，`reason`、`state` 这类取值固定的参数也一并翻译；平台的英文 `message`（失败里常是容器运行时自己的输出）从不丢掉，放在说明旁边：短的（一行、不超过约 120 个字符）直接跟在说明后面，更长或多行的折叠在「详情」下、可以复制；说明与 `message` 相同时只显示一次。页面不认识的码显示平台的 `message` 加上码，不只显示一个码。哪些码要有说明不靠手抄：第一方应用仓库里的 `platformcodes` 契约从平台源码生成平台给出的工作空间与任务执行的码和 `reason`，各应用的测试核对每个码都有两种语言的说明，平台新增一个码，这些测试在更新契约后就会失败。

### 这一版没有的

多租户与配额（每个对象都记了创建者，以后可以按它划分）、分数卡与 dGPU、按闲置自动停止、多个工作空间组成的集群、跨节点迁移、把快照推送到镜像仓库。理由见 [ADR 0154](../adr/0154-workspaces-are-a-platform-mechanism-apps-drive.md)。
