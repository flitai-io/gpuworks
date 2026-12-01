# 安装应用并运行实例

应用（app）是平台自己不做、交给第三方工具的功能，例如评测界面、数据处理工具。一个应用就是一份 compose 文件，格式见[应用格式](../reference/app-format.md)。管理员把它安装到平台上，再为它的常驻服务创建实例：平台选节点、分端口、在节点上以容器运行它，并让它用自己的 API key 访问已部署的模型。

本页描述现在能做的事：安装与卸载应用、创建实例、启停与删除实例、查看与重置实例的网关 key、在控制台里打开实例的网页。这些操作都可以在控制台的「应用」页完成（见[在控制台中操作](#在控制台中操作)），也可以调用 API。**任务（Job）还不能运行**：只有任务的应用可以安装，但不能创建实例。下文的操作都只对管理员开放，接口见 [API 参考的 Apps 一节](../reference/api.md#apps应用)。

## 在控制台中操作

侧边栏「推理服务」分组下的「应用」页有两个页签：

- **已安装的应用**：每个应用一张卡片，显示控制台语言下的标题与说明、来源（内置或导入）、是否信任、网页的打开方式（在控制台中打开、通过独立端口打开、没有网页）、需要的能力、任务数和实例数。点实例数会切到实例页签并只列这个应用的实例；「详情」列出应用的界面（views）和任务，以及每个任务占用的 GPU 和参数；「删除」在还有实例时被拒绝，确认框里显示原因。
- **实例**：列出全部实例的名称、应用、节点、存储和状态，失败时显示失败码对应的说明；可以按应用筛选。每行可以打开网页（实例有入口时）、启动或停止、重启和删除，停止、重启和删除都要确认。点名称打开详情：状态、网页入口、网关地址与 key（可以显示和重置）、数据目录（可以到存储页浏览）、代码沙箱和节点上的端口。

**导入应用**：页面右上角「导入应用」，选择 compose 文件或直接粘贴内容。「信任这个应用」默认不勾选：被信任的应用的页面放在控制台同源下，能以当前登录的管理员身份操作平台，只信任代码经过审查的应用。文件有问题时什么都不安装，对话框逐条列出问题的位置（路径、行、列）和说明，改好后再导入。

**创建实例**：在应用卡片上点「创建实例」。实例名可以留空（用应用名，被占用时加序号）；应用要存数据时选择存储；节点可以留给平台自动选择。名称、存储或节点不被接受时，对话框显示原因。

**打开网页**：实例运行后，在实例行或详情里点「打开」，网页嵌在控制台里，可以重新加载、在新标签页打开、查看详情；应用有多个界面时可以切换，控制台在本浏览器里记住选择。入口方式为 `path` 的实例直接在控制台同源的 `/app/<实例名>/` 下打开，用控制台的登录会话；入口方式为 `port` 的实例每次打开都先向 server 取一张一次性 ticket，再经入口端口打开。入口方式为 `port` 但还没有分配入口端口时，控制台提示没有网页入口，请管理员在 server 上开启应用入口端口；入口方式为 `none` 的应用没有网页。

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
- 只有任务、没有常驻服务的应用不能创建实例，返回 409 `APP_JOBS_ONLY`。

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
- `node_offline`：节点离线，实例留在原节点上（数据可能就在那里），节点回来后回到 `pending`；
- 节点报告的 `pulling`（拉镜像，`progress` 为 0 到 1）、`starting`、`running`、`stopped`、`failed`、`removing`。

`failed` 时 `code` 是稳定的码，`message` 是英文细节：`APP_IMAGE_PULL_FAILED`、`APP_MOUNT_FAILED`、`APP_PORT_IN_USE`、`APP_START_FAILED`、`APP_UNHEALTHY`、`APP_RUNTIME_UNSUPPORTED` 由节点报告；`APP_SPEC_UNRESOLVED`（应用文件无法转换为节点要运行的内容）由平台设置。单个实例的详情另有 `access`（网关地址与打码的 key）和 `data_dirs`（挂进容器的存储目录）。

## 启动、停止、重启与删除

- `POST /api/v1/app-instances/{id}/stop`：停掉容器，实例保留端口、key 与数据。
- `POST /api/v1/app-instances/{id}/start`：启动；从停止状态启动是新的一代。
- `POST /api/v1/app-instances/{id}/restart`：重建容器（新的一代），停止的实例也会启动。
- `DELETE /api/v1/app-instances/{id}`：删除实例并吊销它的网关 key，通知节点删除容器；节点离线时，它回来后收到的完整期望状态里已没有这个实例，同样会删除容器。存储上的数据目录保留。

有应用实例的节点不能删除，返回 409 `NODE_DELETE_HAS_APPS`，先删除实例。

## 网关 key

每个实例有自己的网关 key，属于创建它的管理员，名字是 `app:<实例名>`，用量与请求记录按这个名字归属。它随实例管理：不出现在 API key 列表里，不能在那里吊销；只要还有实例，它也不算作「已配置的 key」，不会让原本无需 key 的网关开始要求 key。

- `POST /api/v1/app-instances/{id}/gateway-key/reveal` 返回明文 key。
- `POST /api/v1/app-instances/{id}/gateway-key/reset` 换一个新 key：旧 key 立即失效，容器以新 key 重建。

应用通过节点回环地址上的网关端口访问模型：agent 在那里监听，每个连接经 agent 与 server 之间的连接（有数据通道时走数据通道）送到 server 的 `/v1` 网关，与其他客户端一样按 key 鉴权，并且只认这个实例自己的 key、只认来自它所在节点的连接。
