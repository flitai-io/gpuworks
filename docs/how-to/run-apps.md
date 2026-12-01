# 安装应用并运行实例

应用（app）是平台自己不做、交给第三方工具的功能，例如评测界面、数据处理工具。一个应用就是一份 compose 文件，格式见[应用格式](../reference/app-format.md)。管理员把它安装到平台上，再为它的常驻服务创建实例：平台选节点、分端口、在节点上以容器运行它，并让它用自己的 API key 访问已部署的模型。

本页描述现在能做的事：安装与卸载应用、创建实例、启停与删除实例、查看与重置实例的网关 key、在空闲的 GPU 上运行应用的任务。**应用的网页入口还没有实现**：实例的网页端口只在它所在节点的回环地址上，控制台还不能打开它。下文的操作都只对管理员开放，接口见 [API 参考的 Apps 一节](../reference/api.md#apps应用)。

## 安装应用

`POST /api/v1/app-catalog`，请求体 `{"compose": "<compose 文件全文>", "trusted": false}`：

- 文件按[应用格式](../reference/app-format.md)检查，与 `gpuworks app lint` 用的是同一份检查。有问题时什么都不安装，返回 422 `APP_FILE_INVALID`，`problems` 列出每一处问题的位置（`path`、`line`、`column`）、稳定的码（如 `APP_SCHEMA_UNSUPPORTED`）、参数和英文说明。
- 应用以文件里的 `name` 安装；同名的、管理员导入的应用被替换。替换后内容有变化时，这个应用的每个实例都换一代（`generation` 加一），节点按新内容重建容器——改了文件就再导入一次，这是开发应用时的循环。内容没变的导入什么都不做。
- `trusted` 表示信任这个应用：只有被信任、且常驻服务声明了 `web.base_path: true` 的应用，网页才会放在控制台同源的路径下（入口方式 `path`）；其他有网页的应用各用一个独立端口（入口方式 `port`）。入口方式由平台算出，不存储，见应用列表的 `entry_mode`。
- 随平台提供的内置应用（`source: builtin`）不能替换也不能删除，同名导入返回 409 `APP_BUILTIN`；请换一个名字导入你的版本。

`GET /api/v1/app-catalog` 列出已安装的应用：名称、中英文标题与说明、来源、是否信任、是否有常驻服务、入口方式、需要的能力（模型网关、代码沙箱、数据存储）、它的任务及其参数，以及实例数。`DELETE /api/v1/app-catalog/{name}` 卸载一个导入的应用；还有实例时返回 409 `APP_IN_USE`。

## 创建实例

`POST /api/v1/app-instances`，请求体 `{"app": "<应用名>", "name": "", "node_uuid": "", "storage_id": 0}`：

- `name` 可省略：默认是应用名，被占用时依次用 `<应用名>-2`、`-3`……；自己指定时须以小写字母开头，后接至多 39 个小写字母、数字或连字符，且不能与已有实例重名。同一个应用可以有多个实例。
- `node_uuid` 可省略：平台在在线、agent 能运行应用（使用容器运行时，而不是主机进程运行时）的节点中选实例最少的一个。指定的节点不能运行时返回 409 `APP_NODE_UNSUPPORTED`，`reason` 说明原因（`offline`、`agent`、`storage`、`missing`）。
- 应用要存数据（compose 文件有 `x-gpuworks.data`）时必须给 `storage_id`：存储要已启用；应用不接受本地存储时必须是共享存储（`nfs`、`nfs_cache`、`shared_dir`）；节点必须是存储在其上就绪且可写的节点。应用不存数据时不能给存储。不满足时返回 400 `APP_STORAGE_UNAVAILABLE`。数据放在存储根下的 `.gpuworks/apps/<应用名>/`（应用共享）与其下 `<实例 ID>/`（每个实例），删除实例不删数据。
- 只有任务、没有常驻服务的应用也能创建实例：实例不运行容器，没有端口和入口，状态一直是 `jobs_only`，它就是一个有名字的数据位置，任务在它的数据目录上运行（见[运行任务](#运行任务)）。它没有可以启动、停止或重启的东西，这三个操作返回 409 `APP_JOBS_ONLY`。

实例的网页端口和网关端口由平台在 28200–28999 内为每个节点分配，与推理引擎的端口段分开。容器在节点的主机网络里运行，平台把这些值和数据目录代入 compose 文件里的 `${GPUWORKS_*}` 变量，并注入：

| 变量 | 值 |
|---|---|
| `GPUWORKS_WEB_HOST` | `127.0.0.1` |
| `GPUWORKS_WEB_PORT` | 实例的网页端口 |
| `GPUWORKS_BASE_PATH` | 入口方式为 `path` 时是 `/app/<实例名>/`，否则是 `/` |
| `GPUWORKS_GATEWAY_URL`、`OPENAI_BASE_URL` | `http://127.0.0.1:<网关端口>/v1` |
| `GPUWORKS_GATEWAY_KEY`、`OPENAI_API_KEY` | 实例的网关 key |
| `GPUWORKS_APP_DATA`、`GPUWORKS_INSTANCE_DATA` | 上面两个数据目录 |

agent 另外设置节点的代理（`HTTP_PROXY` 等，`NO_PROXY` 总含回环地址）、`TZ`，以及有代码沙箱时的 `DOCKER_HOST`。

## 实例的状态

`GET /api/v1/app-instances` 与 `GET /api/v1/app-instances/{id}` 返回实例。`state` 是：

- `pending`：当前这一代还没有收到节点的报告；
- `jobs_only`：应用只有任务，实例不运行容器；
- `node_offline`：节点离线，实例留在原节点上（数据可能就在那里），节点回来后回到 `pending`；
- 节点报告的 `pulling`（拉镜像，`progress` 为 0 到 1）、`starting`、`running`、`stopped`、`failed`、`removing`。

`failed` 时 `code` 是稳定的码，`message` 是英文细节：`APP_IMAGE_PULL_FAILED`、`APP_MOUNT_FAILED`、`APP_PORT_IN_USE`、`APP_START_FAILED`、`APP_UNHEALTHY`、`APP_RUNTIME_UNSUPPORTED` 由节点报告；`APP_SPEC_UNRESOLVED`（应用文件无法转换为节点要运行的内容）由平台设置。单个实例的详情另有 `access`（网关地址与打码的 key）和 `data_dirs`（挂进容器的存储目录）。

## 启动、停止、重启与删除

- `POST /api/v1/app-instances/{id}/stop`：停掉容器，实例保留端口、key 与数据。
- `POST /api/v1/app-instances/{id}/start`：启动；从停止状态启动是新的一代。
- `POST /api/v1/app-instances/{id}/restart`：重建容器（新的一代），停止的实例也会启动。
- `DELETE /api/v1/app-instances/{id}`：删除实例并吊销它的网关 key，通知节点删除容器；节点离线时，它回来后收到的完整期望状态里已没有这个实例，同样会删除容器。实例已结束的任务执行随之删除（连同它们的容器与日志）；还有没结束的任务执行时拒绝删除，返回 409 `APP_INSTANCE_HAS_ACTIVE_RUNS`，先取消它们。存储上的数据目录保留。

停止、重启实例不影响它的任务执行。

有应用实例的节点不能删除，返回 409 `NODE_DELETE_HAS_APPS`，先删除实例。

## 网关 key

每个实例有自己的网关 key，属于创建它的管理员，名字是 `app:<实例名>`，用量与请求记录按这个名字归属。它随实例管理：不出现在 API key 列表里，不能在那里吊销；只要还有实例，它也不算作「已配置的 key」，不会让原本无需 key 的网关开始要求 key。

- `POST /api/v1/app-instances/{id}/gateway-key/reveal` 返回明文 key。
- `POST /api/v1/app-instances/{id}/gateway-key/reset` 换一个新 key：旧 key 立即失效，容器以新 key 重建。

应用通过节点回环地址上的网关端口访问模型：agent 在那里监听，每个连接经 agent 与 server 之间的连接（有数据通道时走数据通道）送到 server 的 `/v1` 网关，与其他客户端一样按 key 鉴权，并且只认这个实例自己的 key、只认来自它所在节点的连接。

## 运行任务

任务是应用里运行到结束的服务（见[应用格式](../reference/app-format.md#常驻服务与任务)）。管理员对一个实例发起一次**任务执行**：平台在选定节点的空闲 GPU 上建一个容器运行它一次，结果是它的退出码。任务执行属于这个实例，用这个实例的数据目录——`${GPUWORKS_APP_DATA}`、`${GPUWORKS_INSTANCE_DATA}` 与常驻服务绑定的是同一个目录，所以任务写进去的结果由应用自己的页面展示。平台只记录退出码和日志。

### 选节点与卡

`GET /api/v1/app-instances/{id}/job-options?job=<任务名>` 返回表单要的一切，都由平台算好：

- `job`：任务与它的参数（与应用列表里的一样）；
- `nodes`：能拿到实例数据的每个节点——应用不存数据时是所有在线节点，实例数据在本地存储上时只有实例所在的节点，在共享存储上时是存储在其上就绪且可写的节点。每个节点给出它的空闲卡（`index`、型号 `name`、`memory_bytes`）；不能执行时 `eligible` 为 `false`，`reason` 说明原因：`offline`（节点离线）、`agent`（节点的 agent 不能运行任务，升级它）、`storage`（实例的存储在该节点上没有就绪）、`local`（实例数据在另一个节点的本地存储上）、`cards`（空闲卡少于任务的 `gpus.min`）。

**空闲卡**是任务唯一能用的卡：属于这个节点、能接受工作（健康、没有被运维停用）、没有平台之外的进程在用，也没有任何实例占着它（醒着或休眠的都算）、没有别的任务执行占着它。任务独占它的卡，不抢占任何部署，也不和推理共享。

### 发起

`POST /api/v1/app-instances/{id}/job-runs`，请求体 `{"job": "burn", "params": {"DURATION": "600"}, "node_uuid": "", "gpu_indexes": [0, 1]}`，成功返回 201 和这次任务执行：

- `params` 按名字给参数，值一律是字符串；没给的取声明的默认值。平台按任务的声明检查每个值（类型、`min`/`max`、`enum` 选项、必填），并拒绝没有声明的名字；有问题时返回 422 `APP_JOB_PARAMS_INVALID`，`problems` 逐条列出 `path`（`params.<名字>`）和码（`APP_PARAM_VALUE`、`APP_PARAM_VALUE_RANGE`、`APP_PARAM_VALUE_OPTION`、`APP_PARAM_REQUIRED`、`APP_PARAM_UNKNOWN`）。
- `node_uuid` 省略时用实例所在的节点；节点不能执行时返回 409 `APP_JOB_NODE_INELIGIBLE`，`reason` 同上。
- `gpu_indexes` 是该节点上要用的卡，至少 `gpus.min` 张、不能重复（否则 400 `APP_JOB_GPUS_INVALID`）；只用 CPU 的任务给 `[]`。卡在提交的那一刻、在占用它们的同一个事务里再检查一次：已不空闲时返回 409 `APP_JOB_CARD_BUSY`，参数里有卡号和原因（`instance`、`job`、`foreign`、`unusable`、`missing`）。同时对同一张卡的两个请求只有一个成功。
- 要访问已部署模型的任务（`x-gpuworks.gateway: true`）暂不能运行，返回 409 `APP_JOB_GATEWAY_UNSUPPORTED`。

任务执行占着的卡，推理放置看不到；任务执行一结束（成功、失败、取消），卡立即释放。

### 状态与结果

`GET /api/v1/app-instances/{id}/job-runs` 按时间倒序列出实例的任务执行（`?limit=` 1–200，默认 50；`?before=<任务执行 ID>` 取下一页），`GET /api/v1/app-job-runs/{id}` 返回一个。`state` 是：

| 状态 | 含义 |
|---|---|
| `pending` | 节点还没有接手（节点离线时一直停在这里） |
| `pulling` | 节点在拉镜像，`progress` 为 0 到 1 |
| `running` | 容器在运行，`started_at` 是第一次看到它运行的时间 |
| `canceling` | 已要求取消，节点正在停它 |
| `succeeded` | 退出码为 0 |
| `failed` | 失败，`failure` 给出码、参数与英文说明 |
| `canceled` | 被取消，`exit_code` 是容器的退出码（被 SIGTERM 结束通常是 143，被杀是 137） |

`exit_code` 在容器退出前为 `null`。`failed` 的码：`APP_JOB_EXITED`（非零退出，参数 `exit_code`）、`APP_JOB_OOM_KILLED`（内存超限被杀）、`APP_IMAGE_PULL_FAILED`、`APP_MOUNT_FAILED`、`APP_JOB_DEVICES_FAILED`（节点无法分配卡）、`APP_JOB_START_FAILED`（运行时无法创建容器）、`APP_JOB_CONTAINER_LOST`（容器在看到退出码之前消失）、`APP_JOB_NODE_LOST`（节点离线超过 10 分钟或被删除，参数 `node`）、`APP_JOB_CONTENT_CHANGED`（还没启动时应用被重新导入且内容有变）。`params` 是这次用的全部参数值（含默认值），`image` 与 `content_digest`（当时 compose 文件的 sha256）说明运行的是什么。`cancelable`、`deletable` 由平台给出，控制台据此显示操作。

结果留在应用的数据目录里，由应用自己的页面展示；平台只有退出码和日志。

### 日志

`GET /api/v1/app-job-runs/{id}/logs` 以 SSE 推送容器日志：先是最后 200 行，运行中则继续跟随到容器退出。它与实例日志走同一条节点日志流。任务结束后容器保留在节点上，日志一直可读，直到任务执行被删除或被保留规则淘汰。

### 取消与删除

- `POST /api/v1/app-job-runs/{id}/cancel`：要求取消。节点向容器发 SIGTERM，等宽限期（30 秒）后 SIGKILL，任务执行以 `canceled` 结束。重复取消没有副作用；已结束的任务执行原样返回。节点还没接手（离线、或 agent 不能运行任务）时立即取消。
- `DELETE /api/v1/app-job-runs/{id}`：删除已结束的任务执行，节点删掉它的容器与日志。没结束的返回 409 `APP_JOB_RUN_ACTIVE`，先取消。

每个实例最多保留最近 200 个已结束的任务执行，发起新的时更早的连同容器一起删除。

### 节点离线、重启与重新导入

- 节点离线时任务执行不迁移。节点 10 分钟内回来，任务照常结束并上报；超过 10 分钟没回来（或节点被删除），任务执行以 `APP_JOB_NODE_LOST` 失败并释放卡。server 自己重启时，这 10 分钟从它重新开始观察算起。
- agent 重启后按容器名（`gwjob-<任务执行 ID>`）认回它的任务：还在运行的接着等它结束，已经退出的上报退出码；一个已经建过容器的任务执行找不到容器时以 `APP_JOB_CONTAINER_LOST` 失败。同一个任务执行在节点上只建一次容器，绝不悄悄重跑。
- 重新导入应用不影响已经在运行的任务执行；还没启动的以 `APP_JOB_CONTENT_CHANGED` 失败，请重新发起。
