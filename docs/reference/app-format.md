# 应用格式

应用（app）是一个目录：里面一份标准的 compose 文件，加上它用到的镜像。不经过平台，`docker compose up` 就能运行它；在平台上，平台读 compose 文件里的 `x-gpuworks` 扩展，为它分配 GPU、开 Web 入口、提供模型网关和数据目录。一份 compose 文件里可以有一个长期运行的**常驻服务**，以及任意个运行到结束的**任务**（Job）。

本页描述这个格式和检查它的命令 `gpuworks app lint`。平台能安装应用、为它的常驻服务创建并运行实例、在空闲 GPU 上运行它的任务、在控制台里打开它的网页，见[安装应用并运行实例](../how-to/run-apps.md)。读这个格式的代码在 `internal/appspec`，本页与代码不一致时以代码为准。

第一次写应用？先跟着[构建并打包你的第一个应用](../tutorials/build-an-app.md)做一遍：它从零做出一个应用，并逐步说明每个字段为什么这样写。

## 目录与文件

- 应用目录里放 `compose.yaml`（也接受 `compose.yml`，两个同时存在时报错，因为 compose 只会读其中一个）。
- 文件必须是 compose 本身能接受的合法文件：`docker compose -f compose.yaml config` 能解析。平台只接受 compose 的一个子集，子集之外的键都会被拒绝并说明原因，不会被悄悄忽略。
- 一个文件只有一个 YAML 文档；不支持 YAML 锚点、别名和合并键 `<<`；同一个映射里的键不能重复。
- 当前格式版本是 `x-gpuworks.schema: 2`。

## 常驻服务与任务

| | 常驻服务 | 任务 |
|---|---|---|
| 怎么认出来 | 没有 `profiles` 的服务 | 有 `profiles` **且**有 `x-gpuworks.job` 的服务 |
| 数量 | 0 或 1 个（只有任务的应用也可以） | 任意个 |
| 不经平台 | `docker compose up` 启动它 | `docker compose up` 不启动它；`docker compose run --rm <服务名>` 运行一次 |
| 在平台上 | 长期运行，可以有 Web 界面与模型网关 | 平台在分配给它的 GPU 上运行一次，结果是它的退出码 |
| GPU | 不分配 GPU | 按 `x-gpuworks.job.gpus` 独占分配 |

第二个常驻服务会报 `APP_RESIDENT_EXTRA`：一个应用多个常驻服务暂不支持，把它改成任务，或拆到另一个应用里。

## 顶层

顶层只允许三个键：

| 键 | 说明 |
|---|---|
| `name` | 必填。应用名，同时是 compose 的项目名，匹配 `[a-z][a-z0-9-]{0,39}` |
| `services` | 必填，至少一个服务；服务名同样匹配 `[a-z][a-z0-9-]{0,39}` |
| `x-gpuworks` | 必填，应用元数据，见下表 |

顶层 `x-gpuworks`：

| 字段 | 说明 |
|---|---|
| `schema` | 必填，整数 `2`。其他值报 `APP_SCHEMA_UNSUPPORTED`，不会按别的版本猜着读 |
| `title`、`description` | 必填，`{en: ..., zh: ...}`，两种语言都要写且不能为空 |
| `version` | 可选，应用的[版本](#版本)，加引号的语义化版本（`"1.2.0"`）；进[应用索引](app-index.md)的文件必须写 |
| `requires` | 可选，`{platform: ">=26.12"}`：对平台版本的要求，见[版本](#版本) |
| `image_sources` | 可选，应用所用镜像在其他仓库里的副本（字符串列表），见[镜像的其他拉取地址](#镜像的其他拉取地址) |
| `data` | `{prefer: shared \| local, allow_local: bool, downgrade: allowed \| refused, shared_across_versions: bool}`：应用的数据放在哪类存储上，以及数据与[版本](#版本)的关系。有服务绑定数据目录时必填，没有时不得出现 |

### 版本

`x-gpuworks.version` 是应用自己的版本号，与镜像的 tag 无关，按[语义化版本 2.0.0](https://semver.org/lang/zh-CN/) 比较先后（`1.0.0-rc.1` 低于 `1.0.0`，构建元数据 `+…` 不参与比较）；写成加引号的字符串，否则报 `APP_VERSION_INVALID`。手工导入的文件可以不写，这时平台只知道「未标版本」，不判断升级还是降级；进应用索引的文件必须写，已发布的版本不能换内容，改了文件就换版本号。

`x-gpuworks.requires.platform` 是对平台版本的要求：一个或几个用逗号连接的比较，每个是 `>=`、`>`、`<=`、`<` 或 `=` 加 `年.月` 或 `年.月.补丁`（`>=26.12`、`>=26.12.1, <27.1`），都成立才算满足，写错报 `APP_REQUIRES_PLATFORM`。平台的版本取 server 版本串开头的数字（`v26.12.0`、`v26.12.0-rc.1`、`v26.12.0+ee` 都读作 26.12.0）。开发构建满足一切要求，server 日志里记一行：读不出发行号的，以及在标签之后的提交或有未提交改动时构建的（`git describe` 加的 `-5-gabc1234`、`-dirty`）。不满足时导入、预览与安装都被拒绝（`APP_NEEDS_NEWER_PLATFORM`），什么都不装。它和服务上的 `x-gpuworks.platform: [jobs]`（使用平台 API）是两回事。

`data` 的两个与版本有关的字段：

| 字段 | 说明 |
|---|---|
| `downgrade` | `allowed`（默认）或 `refused`。写 `refused` 的版本装着时，换到比它低的版本（导入、从仓库安装、回滚）被拒绝（`APP_DOWNGRADE_REFUSED`），除非管理员强制；平台不转换数据。其他值报 `APP_DATA_DOWNGRADE` |
| `shared_across_versions` | 默认 false。为 true 表示不同版本的实例可以共用应用的数据目录（`GPUWORKS_APP_DATA`），于是可以只把一个实例换到另一个版本；不写时只能整个应用一起换 |

升级、回滚与保留哪些版本见[运行应用](../how-to/run-apps.md#版本升级与回滚)。

被拒绝的顶层键：

| 键 | 原因 |
|---|---|
| `version` | compose 已废弃这个键，删掉即可（应用的版本写在 `x-gpuworks.version`） |
| `volumes` | 数据目录由平台提供；在服务的 `volumes` 里绑定 `${GPUWORKS_APP_DATA:-...}` 或 `${GPUWORKS_INSTANCE_DATA:-...}` |
| `networks` | 在平台上应用运行在主机网络里，网络由平台决定 |
| `configs` | 不支持；把文件放进应用的数据目录 |
| `secrets` | 不支持；网关 key 由平台注入 |
| `include` | 一个应用是一个自包含的文件 |
| 其他键（包括别的 `x-*` 扩展） | 顶层只允许 `name`、`services`、`x-gpuworks` |

### 镜像的其他拉取地址

`x-gpuworks.image_sources` 列出应用所用镜像在其他仓库里的副本（[ADR 0038](../adr/0038-template-image-sources.md)），节点拉取时先试这些地址，再试镜像本身的地址，仍受站点拉取源规则约束。一个地址只是某一个镜像的副本，不是文件里所有镜像的副本：对每个镜像，平台只取**指向它**的地址，两者去掉仓库主机后的仓库路径相同、标签（或摘要）也相同才算：

```yaml
x-gpuworks:
  image_sources:
    - swr.cn-southwest-2.myhuaweicloud.com/gpuworks/app-finetune:0.3.3
    - quay.io/gpuworks/app-finetune:0.3.3
    - swr.cn-southwest-2.myhuaweicloud.com/gpuworks/app-finetune-trainer:0.3.3
    - quay.io/gpuworks/app-finetune-trainer:0.3.3
services:
  web:
    image: gpuworks/app-finetune:0.3.3            # 只用前两个地址
  train:
    image: gpuworks/app-finetune-trainer:0.3.3    # 只用后两个地址
```

- 仓库路径是主机之后的整段路径，按小写比较（仓库名本身就是小写）：在前面多加一级项目的镜像站（`registry.example.com/mirror/gpuworks/app-finetune:0.3.3`）不算副本，这类站点用拉取源规则配置。Docker Hub 上只有一段的名字按 `library/<名字>` 算（`nginx:1.27` 的副本是 `mirror.example/library/nginx:1.27`）。
- 标签按原样比较；既没有标签也没有摘要的地址按 `latest` 算，只对应不写标签或写 `latest` 的镜像。
- 带摘要（`@sha256:…`）的地址只对应带同一摘要的镜像（镜像可以同时写标签）；只写标签的地址对应同一标签的镜像，不对应只写摘要的镜像。

这一规则同样用于[应用索引](app-index.md)里各镜像的 `sources`、把应用镜像登记进镜像目录，以及应用创建的[工作空间](#工作空间)：工作空间的镜像不是服务的镜像，应用可以把它的副本也写进 `image_sources`（例如模板的镜像），平台按工作空间的镜像挑出指向它的地址。

`gpuworks app lint`、导入与索引都拒绝与某个服务的镜像同一仓库、但标签或摘要不同的地址（`APP_IMAGE_SOURCE_MISMATCH`）：这几乎总是镜像换了 tag 而地址没跟着换。与所有服务镜像都不同仓库的地址可以写（它可能是工作空间镜像的副本），`gpuworks app lint` 为它打印一条 `note:`。

## 服务字段

| 键 | 常驻服务 | 任务 | 说明 |
|---|---|---|---|
| `image` | 必填 | 必填 | 字面值，不能含变量或空白。节点上已有这个 tag 时不再拉取，所以每次构建换一个 tag（如 `:0.1.1`）；`latest` 这类会被覆盖的 tag 不会被重新拉取，同一个 tag 重建后，只有本机已重建的节点在实例重启后用上它 |
| `command`、`entrypoint` | 可选 | 可选 | 列表或单个字符串。字符串按 compose 的规则分词（不经过 shell）：单引号原样、双引号成组、反斜杠转义下一个字符；未加引号的 `;`、`&`、`\|`、`<`、`>`、`` ` ``、`(`、`)` 报错，需要 shell 就写 `["sh", "-c", "..."]` |
| `environment` | 可选 | 可选 | 映射或 `NAME=value` 列表；每个变量都要有值（平台不透传宿主机环境），名字不能重复，不能设平台注入的 `OPENAI_BASE_URL`、`OPENAI_API_KEY`、`DOCKER_HOST` 和代理变量 |
| `volumes` | 可选 | 可选 | 只能绑定平台数据目录，见[数据目录](#数据目录) |
| `shm_size` | 可选 | 可选 | 容器 `/dev/shm` 的大小，见 [shm_size](#shm_size) |
| `privileged` | 可选 | 可选 | 布尔，`true` 时以特权容器运行，需要管理员授权，见[特权容器](#特权容器) |
| `profiles` | 不能有 | 必填 | 非空字符串列表，标出任务 |
| `ports` | 有 `web` 时可选 | 拒绝 | 平台忽略，见 [ports](#ports) |
| `build` | 可选 | 可选 | 平台忽略：平台运行发布好的镜像，`build` 留给开发时 `docker compose build`；`image` 仍然必填 |
| `deploy`、`gpus`、`devices`、`runtime` | 拒绝 | 可选 | 平台忽略，见[设备声明](#设备声明) |
| `x-gpuworks` | 可选 | 必填 | 平台能力，见[服务的 x-gpuworks](#服务的-x-gpuworks) |

被平台忽略的键（`ports`、`build`、设备声明）会记在解析结果的 `IgnoredOnPlatform` 里，`gpuworks app lint` 逐条打印说明。

被拒绝的服务键：

| 键 | 原因 |
|---|---|
| `expose` | 端口由平台分配；用 `${GPUWORKS_WEB_PORT:-...}` |
| `networks`、`network_mode` | 在平台上应用运行在主机网络里，网络由平台决定 |
| `depends_on` | 平台自己启动常驻服务、运行每个任务 |
| `links` | 服务之间经主机网络互相访问 |
| `healthcheck` | 写 `x-gpuworks.web.health_path`，由平台探测 |
| `restart` | 平台自己重启常驻服务 |
| `container_name` | 容器名由平台决定 |
| `env_file` | 把变量写在 `environment` 里 |
| `extends` | 一个应用是一个自包含的文件 |
| `labels` | 容器标签由平台打 |
| `ipc` | 平台不共享宿主机的 IPC 命名空间；要更大的 `/dev/shm` 就设 `shm_size`（NCCL 的共享内存传输需要它） |
| 其他键 | 服务只接受上一张表里的键 |

### ports

在平台上容器使用主机网络，`ports` 不起作用；它的唯一用途是让不经平台运行时能从宿主机访问常驻服务的 Web 界面。所以只接受常驻服务、且声明了 `x-gpuworks.web` 时的这一种写法：恰好一项，两侧是同一个带默认值的 Web 端口变量，可以加 `127.0.0.1:` 前缀：

```yaml
ports:
  - "127.0.0.1:${GPUWORKS_WEB_PORT:-8080}:${GPUWORKS_WEB_PORT:-8080}"
```

固定端口（`"8080:8080"`）、两侧默认值不同、多项、长语法、写在任务上（`APP_PORTS_NOT_RESIDENT`）或常驻服务没有 `web`（`APP_PORTS_WITHOUT_WEB`）都会报错。

Web 服务在容器里要监听 `${GPUWORKS_WEB_HOST:-0.0.0.0}`：不经平台时容器在 compose 的网络里，必须监听所有地址端口映射才能转发进来；在平台上这个变量取 `127.0.0.1`，Web 界面只经平台入口访问。

### 设备声明

任务可以带 `deploy.resources.reservations.devices`、`gpus`、`devices` 或 `runtime`，让 `docker compose run` 时容器拿到 GPU；在平台上设备由调度器按 `x-gpuworks.job.gpus` 分配，这些声明被忽略。`deploy` 里只允许 `resources.reservations.devices`，其他内容（`replicas`、`resources.limits` 等）报 `APP_DEPLOY_UNSUPPORTED`。常驻服务不分配 GPU，带任何一种设备声明都报 `APP_DEVICES_ON_RESIDENT`。

### shm_size

容器的 `/dev/shm` 默认只有运行时给的很小一块（Docker 为 64 MiB），NCCL 的共享内存传输等会因此失败。常驻服务和任务都可以写 `shm_size`，写法与 compose 一致：整数（字节），或字符串 `<数字>[单位]`，单位是 `b`、`k`、`m`、`g`、`kb`、`mb`、`gb` 之一（不分大小写，按 1024 进位，如 `1g`、`512m`），不接受小数。大小必须大于 0 且不超过 64 GiB（`APP_SHM_SIZE_RANGE`，参数 `value`、`max`）；写法不对报 `APP_SHM_SIZE_INVALID`（参数 `value`）。这个值不做插值，写变量报 `APP_VARIABLE_FORBIDDEN`。不写就用运行时的默认值。不经平台时 compose 照样按它设置 `/dev/shm`。

`ipc` 一律拒绝（`APP_KEY_UNSUPPORTED`，说明见上面的表）：平台不让应用共享宿主机的 IPC 命名空间，需要更大的共享内存就用 `shm_size`。

### 数据目录

`volumes` 只接受短语法 `源:容器路径[:ro]`：

- 源必须是 `${GPUWORKS_APP_DATA:-默认目录}` 或 `${GPUWORKS_INSTANCE_DATA:-默认目录}`，后面可以跟 `/子路径`（干净的相对路径，不能用 `..` 走出去）；默认目录不能为空，不经平台时 compose 绑定的就是它。不允许宿主机路径。
- 容器路径是干净的绝对路径，不能是 `/`，同一个服务里不能重复；模式只认 `ro`（默认读写）。
- 有服务绑定数据目录时，顶层必须有 `x-gpuworks.data`；反过来也一样。

`${GPUWORKS_APP_DATA}` 是应用的所有实例共用的目录，`${GPUWORKS_INSTANCE_DATA}` 是每个实例自己的目录。这两个变量只能出现在 `volumes` 的源里；`command`、`environment` 里写容器内的路径。

这些目录归平台所有：节点在启动容器前创建还不存在的目录（连同绑定的子路径，权限 0775），只读绑定（`:ro`）也一样，所以全新的存储上不需要手工建目录。存储在节点上只读时无法创建，目录不存在就以 `APP_MOUNT_FAILED` 失败；节点只绑定这个应用自己数据目录里的路径。

## 服务的 x-gpuworks

| 字段 | 常驻服务 | 任务 | 说明 |
|---|---|---|---|
| `web` | 可选 | 拒绝 | 服务提供 Web 界面，平台在它前面开入口。`health_path`：用 HTTP GET 探测的路径（以 `/` 开头；不写则 TCP 连得上就算健康），节点在网页端口的根上探测它，不加 `GPUWORKS_BASE_PATH`、不带身份头，状态码小于 400 算健康，等待期间实例的状态是 `starting`，步骤是「等待应用回答健康检查」并带上探测最近一次看到的结果（HTTP 状态码或连接错误的类别），新容器 10 分钟内不健康以 `APP_UNHEALTHY` 失败，失败里带着最后一次的探测结果；`views`：2–8 个界面 `{key, path, label}`，第一个为默认；`base_path`：布尔，`true` 表示界面能挂在入口的子路径下工作，需要知道子路径时从 `${GPUWORKS_BASE_PATH:-/}` 读；`pages`：可带参数打开的页面，见 [web.pages](#webpages) |
| `gateway` | 可选 | 可选 | `true` 时平台给服务一个模型网关地址和 key（`GPUWORKS_GATEWAY_*` 变量）；任务的每次执行得到自己的，见[任务的节点本地端点](#任务的节点本地端点) |
| `api` | 可选 | 拒绝 | 服务给其他应用调用的 HTTP API，需要 `web`，见 [api](#api) |
| `calls` | 可选 | 可选 | `true` 时服务可以经平台调用其他应用的 API（`GPUWORKS_APPS_*` 变量），见 [calls](#calls) |
| `sandbox` | 可选 | 拒绝 | 只认 `docker`：服务可以经受限的 Docker API 启动沙箱容器 |
| `platform` | 可选 | 可选 | 服务使用的平台 API 列表：`jobs`、`models`（`GPUWORKS_PLATFORM_*` 变量），见[平台 API](#平台-api) |
| `volume_labels` | 可选 | 可选 | `{容器路径: {en, zh}}`，说明每个数据目录的用途；键必须是本服务某个 volume 的容器路径 |
| `job` | 不能有 | 必填 | 见下一节 |

`x-gpuworks` 里任何位置出现未知的键都报 `APP_EXTENSION_KEY_UNKNOWN`，不会被忽略。

## 权限

一份应用文件要平台给它的东西，平台从文件里读成一张封闭的**权限**清单（代码里的 `appspec.Capabilities`，`gpuworks app lint`、导入前的预览与导入都用它）。**需要授权**的权限由管理员在导入时逐项授予；**仅供了解**的列出来让管理员知道应用做什么，不用批准。应用运行时拿到的是它声明并且被授予的：声明了需要授权的权限而导入时没有授予（`console_origin` 除外），导入失败（`APP_GRANTS_MISSING`），要么授予，要么从文件里去掉。再次导入多出了需要授权的权限时要重新授权；随平台提供的内置应用由平台授予它声明的全部权限。用法与每项的风险见[批准应用的权限](../how-to/run-apps.md#批准应用的权限)，设计见 [ADR 0150](../adr/0150-app-permissions-and-the-platform-api.md)。

| 权限 | 需要授权 | 从文件里怎么读出来 |
|---|---|---|
| `console_origin` | 是 | 常驻服务声明 `web.base_path: true`。授予时页面在控制台同源的 `/app/<实例名>/` 下（入口方式 `path`）；不授予时用独立的入口端口（`port`），导入不失败 |
| `gateway` | 是 | 有服务（常驻服务或任务）声明 `x-gpuworks.gateway: true` |
| `calls` | 是 | 有服务声明 `x-gpuworks.calls: true` |
| `sandbox` | 是 | 常驻服务声明 `x-gpuworks.sandbox: docker` |
| `platform.jobs` | 是 | 有服务声明 `x-gpuworks.platform` 含 `jobs`，见[平台 API](#平台-api) |
| `privileged` | 是 | 有服务写了 `privileged: true`，见[特权容器](#特权容器) |
| `platform.models` | 是 | 有服务声明 `x-gpuworks.platform` 含 `models`：把自己数据里的目录登记为平台模型，之后任何人都能部署它，见[登记模型](#登记模型) |
| `rdma` | 是 | 有任务写了 `x-gpuworks.job.rdma: true`：容器拿到节点的 RDMA 设备、不受限的锁定内存和 `IPC_LOCK`，见[RDMA](#rdma) |
| `platform.workspaces` | 是 | 有服务声明 `x-gpuworks.platform` 含 `workspaces`：在空闲卡上长期运行任意镜像的容器，端口经平台可达，见[工作空间](#工作空间)；授予时可以另外给出[存储挂载授权](#存储挂载授权) |
| `platform.deployments` | 是 | 有服务声明 `x-gpuworks.platform` 含 `deployments`：在空闲卡上部署平台模型，并停止、启动、删除自己创建的部署 |
| `platform.benchmarks` | 是 | 有服务声明 `x-gpuworks.platform` 含 `benchmarks`：对任何部署发起性能压测（向它发送负载），查看、取消自己发起的 |
| `platform.read` | 是 | 有服务声明 `x-gpuworks.platform` 含 `read`：读取整个平台的模型与部署的 ID、名称与状态 |
| `data` | 否 | 顶层有 `x-gpuworks.data` |
| `gpus` | 否 | 有任务（任务执行独占它拿到的卡） |
| `multi_node` | 否 | 有任务的 `nodes.max` 大于 1 |
| `host_network` | 否 | 有任务在主机网络里运行：写了 `network: host`，或声明了 `gateway`、`calls`、`platform`（见[任务的节点本地端点](#任务的节点本地端点)；常驻服务总在主机网络里） |
| `api` | 否 | 常驻服务声明 `x-gpuworks.api` |
| `pages` | 否 | 常驻服务声明 `x-gpuworks.web.pages` |

## 平台 API

服务写 `x-gpuworks.platform`，就能经平台 API 为**自己的实例**做事。列表的成员：

| 成员 | 权限 | 能做什么 |
|---|---|---|
| `jobs` | `platform.jobs` | 发起、查看和取消自己实例的任务执行：套件、预设、阈值、「全部运行」和报告都在应用自己里，平台只给它运行任务的接口 |
| `models` | `platform.models` | 把自己实例（或应用）数据目录里的目录登记为平台模型，列出与删除自己登记的，见[登记模型](#登记模型) |
| `workspaces` | `platform.workspaces` | 创建并管理自己实例的工作空间：长期运行的容器，停止时保留文件、释放卡，见[工作空间](#工作空间) |
| `deployments` | `platform.deployments` | 把平台模型部署成推理服务（请求与控制台的创建相同），查看、停止、启动、删除自己创建的部署，见[应用的平台 API：部署](app-platform-api.md#部署deployments) |
| `benchmarks` | `platform.benchmarks` | 对部署发起性能压测，查看、取消自己发起的，见[应用的平台 API：压测](app-platform-api.md#压测benchmarks) |
| `read` | `platform.read` | 读取平台上模型与部署的目录（有界），见[应用的平台 API：目录](app-platform-api.md#目录read) |

别的值报 `APP_PLATFORM_MEMBER_UNKNOWN`（参数 `member`、`allowed`），重复报 `APP_PLATFORM_MEMBER_DUPLICATE`，空列表报 `APP_PLATFORM_EMPTY`。常驻服务与任务都可以写；任务的每次执行得到自己的端点与 token，见[任务的节点本地端点](#任务的节点本地端点)。每个成员需要管理员授予对应的权限。

服务得到平台变量 `GPUWORKS_PLATFORM_URL`（节点本地端点下的 `http://127.0.0.1:<端口>/platform`，与 `GPUWORKS_APPS_URL` 同一个端点）和 `GPUWORKS_PLATFORM_TOKEN`（`gwplat_` 加 64 位十六进制；常驻服务的每个实例每一代一个，派生方式同 apps token、换一个标签；任务的每次执行一个，执行结束即失效），不经平台时都为空。请求只能用到服务声明并被授予的成员：没声明回 403 `APP_PLATFORM_NOT_PERMITTED`（`jobs`）、`APP_PLATFORM_MODELS_NOT_PERMITTED`（`models`）、`APP_PLATFORM_WORKSPACES_NOT_PERMITTED`（`workspaces`）或 `APP_PLATFORM_MEMBER_NOT_PERMITTED`（`deployments`、`benchmarks`、`read`，参数 `name`、`member`），声明了没授予回 403 `APP_GRANT_MISSING`。全部接口的完整参考见[应用的平台 API](app-platform-api.md)。请求带 `Authorization: Bearer $GPUWORKS_PLATFORM_TOKEN`；这个 token 只在 `/platform` 下有效，`/v1` 与 `/apps` 不认它，apps token 与网关 key 在 `/platform` 下也无效。错误体与管理 API 相同（`{error, code, params}`）。

接口都在 `$GPUWORKS_PLATFORM_URL/v1/` 下，只作用于调用方自己的实例和它的任务执行：别的实例的执行一律当作不存在（`APP_JOB_RUN_NOT_FOUND`）。

| 方法与路径 | 说明 |
|---|---|
| `GET nodes` | 这个实例的任务能跑的节点：`{items:[{node_uuid,node_name,online,accelerator_vendor,gpus:[{index,name,memory_bytes,idle}],network_groups}]}` |
| `GET job-options?job=<任务>&model=<参数>:<模型 ID>` | 与控制台的发起表单同一份字典（`model` 可选，选了模型时标出读不到它的节点） |
| `POST job-runs` | 发起，请求体与控制台的相同，包括 `gpus` 规则、`group` 与 `wait`（等卡，见[等卡](#等卡)）；返回任务执行 |
| `GET job-runs?group=&state=&limit=&before=&include=result` | 自己实例的任务执行，新的在前；`include=result` 时每项带完整的结果文件（含检查），一页至多 50 个 |
| `GET job-runs/{id}`、`POST job-runs/{id}/cancel`、`DELETE job-runs/{id}` | 查看、取消、删除一个执行 |
| `GET job-run-groups/{group}?wait_seconds=&since=`、`POST job-run-groups/{group}/cancel` | 一个执行分组的概况（带 `marker`）、整组取消；带 `since=<上次的 marker>` 与 `wait_seconds`（1–60）时是长轮询：概况的 `marker` 与 `since` 不同时立即回答，否则等到它变了或等满 `wait_seconds` 再回答（服务端按执行的变化事件醒来，不轮询） |
| `GET job-runs/{id}/logs?rank=&tail=` | 一个 rank 容器日志的最后几行（纯文本，`tail` 1–200，默认 200），不跟随；已结束的执行读节点存下的日志；实时日志请链接到控制台 |
| `GET models?mine=true` | 这个实例登记的模型 `{items:[{id,name,source_id,job_run_id,created_at,console_path,deploy_path}]}`，新的在前（`models` 成员） |
| `POST models` | 登记一个目录为模型，见[登记模型](#登记模型)（`models` 成员） |
| `DELETE models/{id}` | 删除自己登记的模型（目录里的文件不动）；别人的或不存在的回 404 `APP_MODEL_NOT_FOUND`，有部署在用回 409 `APP_MODEL_IN_USE`（`id`、`count`）（`models` 成员） |

**代表谁。** 应用发起的执行记为 `created_via: "app"`。应用在为某个登录用户办事时，可以把它收到的 `X-GPUWorks-Identity` 原样放进请求头 `X-GPUWorks-On-Behalf-Of`：平台用这个实例的身份密钥校验它（签发后 10 分钟内有效，比身份头自己的 60 秒长，应用可以稍作停留再发起），校验通过就把那个用户记为 `created_by`；不合格回 400 `APP_ON_BEHALF_OF_INVALID`（`reason`：`signature`、`expired`、`instance`、`subject`）。不带这个头时执行不记用户，只有一个例外：执行在一个执行分组里，而这个分组的第一个执行是同一个实例经平台 API、带着合格的代表身份发起的，并且是 7 天之内，执行就记为那个用户。这样一套跑上几个小时的测试，后面的执行不会因为身份头过期而丢掉用户；分组的第一个执行就是记录（没有另存的分组行）。任务执行经自己的端点调用平台 API 时，同样以它的实例的身份发起。

**限制。** 每个实例每秒至多 20 个请求（突发 40，超过回 429 `APP_PLATFORM_BUSY`，带 `Retry-After`）；经平台 API 发起、还没结束的执行至多 64 个（`APP_PLATFORM_RUNS_LIMIT`）；请求体至多 256 KiB。每个请求记一行访问日志（实例、路由、状态、耗时），不记 token、查询和请求体。卡忙时不带 `wait` 的请求照样 409，带 `wait` 的进入等待，见[等卡](#等卡)。

### 登记模型

`POST $GPUWORKS_PLATFORM_URL/v1/models`，请求体：

| 字段 | 说明 |
|---|---|
| `name` | 必填，模型名，1–255 字节 |
| `source_path` | 必填，要登记的目录，相对于数据目录的干净相对路径（不能是绝对路径、不能用 `..` 走出去） |
| `base` | 可选，`instance`（默认：相对于实例自己的数据目录 `${GPUWORKS_INSTANCE_DATA}`）或 `app`（相对于应用共用的数据目录 `${GPUWORKS_APP_DATA}`） |
| `job_run_id` | 可选，产出这个目录的任务执行（必须是这个实例的） |
| `description` | 可选，至多 512 字节，目录里没有 README 时作为模型的说明 |

平台在持有这份数据的节点上（本地存储是实例所在节点；共享存储优先用 `job_run_id` 那个执行 rank 0 的节点，再是实例的节点，再是任何挂着这个存储的在线节点）读这个目录：与控制台「登记节点已有路径」是同一条路径，目录必须恰好是一个完整的模型（有 `.part` 未完成文件、没有模型文件、父目录等都会被拒绝），解析符号链接后必须仍在数据目录之内。数据目录在存储的 `.gpuworks/apps/...` 下，存储扫描会跳过以点开头的目录，但按路径登记不受影响。成功时回 201 `{id,name,source_id,job_run_id,created_at,console_path,deploy_path}`：模型的来源是 `local`、来源 ID 为 `app:<实例 ID>/<name>`（同一实例再登记同名会更新同一个模型），落在应用数据所在的存储上，并记下登记它的实例与执行；`console_path` 是控制台里这个模型的地址（`/models?detail=<id>`），`deploy_path` 是选好这个模型的部署表单（`/deploy?model=<id>`），应用可以拿它们拼上 `GPUWORKS_CONSOLE_URL` 做链接。之后它出现在控制台的模型列表里，可以像别的模型一样部署。

错误：`source_path` 不合规则 400 `APP_MODEL_SOURCE_INVALID`（`reason`：`empty`、`absolute`、`outside`、`base`、`no_data`：应用没有数据目录、`no_node`：没有在线的节点持有这份数据）；节点不接受这个目录 409 `APP_MODEL_REJECTED`（`reason`：`invalid`、`unavailable`，`path`）；`job_run_id` 不是这个实例的执行 404 `APP_JOB_RUN_NOT_FOUND`。

### 任务的节点本地端点

声明了 `gateway`、`calls` 或 `platform` 的任务，每次执行在它的每个 rank 的节点上得到一个自己的节点本地端点：端口从应用端口范围里为这次执行分配，执行（那个 rank）结束即释放。执行得到的变量与常驻服务的同名同义：`GPUWORKS_GATEWAY_URL`、`GPUWORKS_GATEWAY_KEY`、`GPUWORKS_GATEWAY_PORT`（以及 `OPENAI_BASE_URL`、`OPENAI_API_KEY`）、`GPUWORKS_APPS_URL`、`GPUWORKS_APPS_TOKEN`、`GPUWORKS_PLATFORM_URL`、`GPUWORKS_PLATFORM_TOKEN`，各在声明了对应能力时才有值。token 与网关 key 都从服务器的主密钥按执行 ID 派生（网关 key 以 `sk-gwjob-` 开头），只在这次执行没结束、请求来自它某个 rank 所在的节点时有效，执行结束后立即失效。端点监听在节点的回环地址上（`http://127.0.0.1:<端口>`），只有主机网络里的容器连得到，所以平台总在主机网络里运行这样的任务，不论文件写没写 `network: host`；`gpuworks app lint` 对没写的任务打印一条说明（`note:`），不算问题。执行以它的实例的身份行事：调用模型用实例的网关 key 记用量（与常驻服务一样记为 `app:<实例名>`），调用平台 API 只作用于实例自己。节点的 agent 不支持（没有 `apps.jobs.endpoint` 能力）时，这样的任务不能放在那个节点上（`APP_JOB_NODE_INELIGIBLE`，`reason` `agent`）。

### 等卡

发起请求带 `wait: {"timeout_seconds": N}`（1–86400）时，卡现在拿不到（被占、空闲卡不够、各 rank 规则选出的卡数不同）的执行不会被拒，而是以状态 `waiting` 存下来：它什么都不占（没有卡、端口、模型），不发给任何节点。平台在可能有卡被释放时（任务执行结束、推理实例变化，合并成至多每秒一轮）以及每 15 秒，按创建顺序为等待中的执行占卡，每一轮至多尝试 64 个；占卡走与发起同一个事务，成功后执行变成 `pending` 并发给它的节点。规则：

- **每张卡先到先得。** 一张卡如果有更早的等待中的执行要它，对之后的每个占卡请求（不论带不带 `wait`）都算忙（`reason` `queued`），所以后来的、小一点的执行不会抢在更早等待的执行前面拿走它要的卡；要别的卡的执行不受影响。指名卡的 rank 要的就是这些卡；按规则选卡的 rank（`all_idle`、`count`）要的是它节点上的**每一张**卡。
- **`all_idle` 不等全部卡空闲。** 它在至少有任务的 `gpus.min` 张卡空闲时就占下当时全部空闲的卡。
- **多节点执行一起占。** 所有 rank 都能在同一个事务里占到卡时才占，否则继续等。
- **没有优先级、没有抢占、没有预留。** 推理部署的放置不受影响、也从不为任务等待：部署可以拿走等待中的执行想要的空闲卡。
- **有限。** 每个实例至多 32 个、全平台至多 1000 个等待中的执行（再多回 409 `APP_JOB_WAIT_LIMIT`）；到期还没拿到卡的执行以 `APP_JOB_WAIT_TIMEOUT` 失败；等待中的执行可以随时取消（立即结束）。卡不存在、任务用不了的卡、节点不能执行仍然直接拒绝。
- 执行的 `waiting_since`、`wait_deadline`、`wait_reason` 说明它从什么时候等、等到什么时候、现在为什么拿不到（码与卡、节点），发起表单的 `wait` 给出界限与现在等待的个数。

### 工作空间

`workspaces` 成员让应用为自己的实例创建**工作空间**：在一个节点上长期运行的容器，镜像任意，运行时独占 0 到多张整卡，停止时保留容器与它的可写层、释放卡，可以再启动（卡可能被别人占了，这时可以不带卡启动或等卡），http 端口经平台的入口端口打开、tcp 端口（SSH 等）经平台的隧道连接，可以把容器保存为镜像（快照）。接口在 `$GPUWORKS_PLATFORM_URL/v1/workspaces` 下，请求与回答的每个字段、状态、码见[应用的平台 API：工作空间](app-platform-api.md#工作空间workspaces)。工作空间的卡与任务执行的卡是同一张占卡表里的行，等卡规则相同。平台只提供机制：模板、界面、闲置策略都是应用自己的事。下面节选自第一方应用「算力容器」（`workspaces`）的常驻服务：

```yaml
services:
  web:
    image: gpuworks/app-workspaces:0.1.4
    command: ["workspaces-app", "serve", "--data", "/data", "--appdata", "/appdata"]
    environment:
      GPUWORKS_WEB_PORT: ${GPUWORKS_WEB_PORT:-8080}
      GPUWORKS_PLATFORM_URL: ${GPUWORKS_PLATFORM_URL:-}
      GPUWORKS_PLATFORM_TOKEN: ${GPUWORKS_PLATFORM_TOKEN:-}
    x-gpuworks:
      web:
        health_path: /healthz
        base_path: true
      platform: [workspaces]
```

### 存储挂载授权

工作空间总能挂载实例与应用自己的数据目录和平台模型（只读）。要挂载平台存储上的其他路径，管理员要在授予 `platform.workspaces` 时（导入、或「修改权限」）为这个应用给出**存储挂载授权**：导入请求 `POST /api/v1/app-catalog` 与修改权限请求 `PUT /api/v1/app-catalog/{name}/grants` 的请求体可以带

```json
{"storage_mounts": [{"storage_id": 3, "path_prefix": "datasets", "read_only": true}, {"storage_id": 5, "path_prefix": "", "read_only": false}]}
```

每项是一个存储（`storage_id`）、其中一个相对于存储根的干净前缀（`path_prefix`，`""` 表示整个存储中平台保留之外的部分）以及是否只读（`read_only`；不写即 `false`，允许读写）。平台在存储上保留的路径不在任何授权之内：`.gpuworks/` 目录（各应用的数据、暂存与回收区）、模型目录旁以 `.gpuworks` 命名的隐藏目录，以及模型目录本身（模型按 `model` 挂载，只读）；工作空间的 `storage` 挂载不能是存储根、这些路径，也不能是含模型目录的目录。给出时整体替换这个应用的授权，省略时保留原来的，`[]` 清空。工作空间的 `storage` 挂载必须落在某条授权之内，授权是只读的挂载就必须只读。每一行都会检查，有问题回 400 `APP_STORAGE_GRANT_INVALID`：错误本身说的是第一处问题，`problems` 逐条列出每一处，每条的参数是 `row`（第几行，从 1 开始）、`field`（`storage_id` 或 `path_prefix`）和 `reason`：`required`（没选存储）、`unknown_storage`（存储不存在，带 `storage_id`）、`path_absolute`（前缀以 `/` 开头）、`path_outside`（前缀用 `..` 跳出存储）、`path_too_long`（超过 `max` 字节）、`path_invalid`（含 NUL）、`path_reserved`（前缀落在平台保留的路径里：`.gpuworks` 目录或共享存储上的模型目录）。应用没有声明 `platform.workspaces` 时 `reason` 是 `capability`（带 `app`，没有行）。同一存储路径写了两行只记一次。应用目录的每个应用带 `storage_mounts` 列出当前的授权。收窄或移除授权不动正在运行的工作空间，但它们每次启动都按当时的授权重新检查挂载（不再允许的回 409 `WORKSPACE_MOUNT_REVOKED`，见[平台 API：挂载](app-platform-api.md#挂载)）；保存授权的返回在 `ungranted_workspaces` 里列出受影响的已有工作空间。授权存在带类型的表里，按应用记录。

## 特权容器

服务（常驻服务或任务）写 `privileged: true`，平台在管理员授予 `privileged` 时以特权模式运行它的容器（docker、nerdctl 的 `--privileged`）；其他运行时以 `APP_PRIVILEGED_UNSUPPORTED` 失败。特权容器能看到宿主机的全部设备、能改动宿主机：授予它等于把这台主机交给这个应用。任务的卡照常按平台的分配占用（特权任务也只**占**分给它的卡），但容器技术上看得到别的卡。所以特权任务的卡可见性变量（如 `CUDA_VISIBLE_DEVICES`、`ASCEND_RT_VISIBLE_DEVICES`）给的是分给它的卡**在宿主机上的**编号或标识，而不是从 0 重新编号：容器里的库数的是宿主机的全部卡，从 0 编号会让工具用错卡。这经过与其他设备注入相同的厂商无关路径（容器看得到宿主机设备时各厂商的写法）；某个厂商算不出宿主机的写法时保留普通的写法。只需要 RDMA 的任务不必特权，见[RDMA](#rdma)。`pid: host`、`cap_add` 仍然拒绝。

## 给其他应用用的 API、页面与调用

应用之间从不直接通信：一个应用调用另一个实例声明的 API、或控制台打开另一个应用声明的页面，都经过平台。平台认出调用方、核对目标声明了这个 API、原样转发请求（不解析请求体），并用签名的[身份头](#身份头)告诉目标是谁在调用。用法见[调用另一个应用](../how-to/run-apps.md#调用另一个应用)与[打开应用的页面](../how-to/run-apps.md#打开应用的页面)，设计取舍见 [ADR 0148](../adr/0148-apps-call-apps-through-the-platform.md)。

```yaml
services:
  web:
    image: gpuworks/app-acceptance:0.4.0
    environment:
      GPUWORKS_IDENTITY_SECRET: ${GPUWORKS_IDENTITY_SECRET:-}
    x-gpuworks:
      web:
        base_path: true
        pages:
          - key: run
            path: /run
            title: {en: "Acceptance test run", zh: "验收测试运行"}
            params:
              - {name: id, type: string, required: true}
      api:
        - name: runs
          path: /api/runs
          methods: [GET, HEAD]
          title: {en: "Acceptance test runs", zh: "验收测试运行记录"}
  flows:
    image: example/flows:1
    environment:
      GPUWORKS_APPS_URL: ${GPUWORKS_APPS_URL:-}
      GPUWORKS_APPS_TOKEN: ${GPUWORKS_APPS_TOKEN:-}
    x-gpuworks:
      calls: true
```

（为了同时展示两边，这个片段把两个常驻服务写在一起；实际上它们属于两个应用，一个应用至多一个常驻服务。）

### api

常驻服务的 `x-gpuworks.api` 是 1–32 个 API，每项：

| 字段 | 说明 |
|---|---|
| `name` | 必填，`[a-z][a-z0-9_-]{0,31}`，同一个服务里不重复（`APP_API_NAME`、`APP_API_NAME_DUPLICATE`） |
| `path` | 必填，路径前缀：以 `/` 开头的干净路径，不带查询、片段、`%` 转义、反斜杠、空段与 `.`、`..` 段，除 `/` 本身外不以 `/` 结尾（`APP_API_PATH`，参数 `path`、`reason`）。它覆盖自己和按段在它之下的路径：`/api/runs` 覆盖 `/api/runs` 与 `/api/runs/7`，不覆盖 `/api/runsx`。两个 API 的路径不能互相覆盖（`APP_API_PATH_OVERLAP`，参数 `path`、`other`），所以一个请求至多属于一个 API |
| `methods` | 可选，`GET`、`HEAD`、`POST`、`PUT`、`PATCH`、`DELETE`、`OPTIONS` 中不重复的若干个，大写；不写即全部七种；空列表、未知或重复的方法报 `APP_API_METHOD` |
| `title` | 必填，`{en, zh}` |
| `description` | 可选，`{en, zh}` |

`api` 需要同一服务的 `web`（`APP_API_WITHOUT_WEB`）：平台把调用转发到实例的网页端口，入口方式为 `path` 的实例在 `/app/<实例名>` 之下。只有路径落在某个声明的 API 之下、方法也在它的 `methods` 里的请求才会被转发；其余由平台拒绝，不到达应用。任务上写 `api` 报 `APP_RESIDENT_ONLY`。

### web.pages

`x-gpuworks.web.pages` 是 1–32 个可以带参数打开的页面，每项：

| 字段 | 说明 |
|---|---|
| `key` | 必填，`[a-z][a-z0-9_-]{0,31}`，不重复（`APP_PAGE_KEY`、`APP_PAGE_KEY_DUPLICATE`） |
| `path` | 必填，入口下的绝对路径，规则同 `views` 的 `path`，自己不带查询参数（`APP_PAGE_PATH`） |
| `title` | 必填，`{en, zh}` |
| `description` | 可选，`{en, zh}` |
| `params` | 可选，至多 32 个参数（`APP_PAGE_PARAMS_COUNT`），声明与检查同[任务参数](#任务的-x-gpuworksjob)（`type`、`default`、`required`、`min`、`max`、`options`），只是名字是查询参数名 `[a-z][a-z0-9_]{0,31}`（`APP_PAGE_PARAM_NAME`），不能是控制台打开页面时自己加的 `lang`、`theme`、`tz`，也不能以 `gpuworks_` 开头（`APP_PAGE_PARAM_RESERVED`） |

参数作为查询串传给页面：平台按声明检查给的值、补上默认值，按声明顺序编码，没有值的参数不出现。控制台在 `/apps/open/<实例名>/<key>?<参数>` 打开它。

### 控制台给页面的提示参数

控制台嵌入或在新标签页打开实例的网页（入口、`views`、`web.pages`）时，在地址的查询串里加上三个提示参数，页面应当照着显示，但它们只是提示：

| 参数 | 值 |
|---|---|
| `lang` | 控制台的语言：`zh` 或 `en` |
| `theme` | 控制台的配色：`light` 或 `dark`（控制台目前只有浅色，总是 `light`） |
| `tz` | 浏览器的时区，IANA 名称，如 `Asia/Shanghai` |

地址里已经有同名参数时（例如页面自己声明了叫 `theme` 或 `tz` 的参数），控制台不覆盖它，也不再加一个。页面应当在没有这些参数时照常工作：不经控制台直接打开时它们不存在。

### calls

`x-gpuworks.calls: true` 让服务可以经平台调用其他应用：它得到平台变量 `GPUWORKS_APPS_URL` 与 `GPUWORKS_APPS_TOKEN`，引用它们需要 `calls`（否则 `APP_VARIABLE_NEEDS_CAPABILITY`）。`calls` 与 `gateway` 互相独立：只有 `calls` 的服务调不了 `/v1` 的模型，只有 `gateway` 的服务调不了其他应用。任务也可以写 `calls`，它的每次执行经自己的端点调用，见[任务的节点本地端点](#任务的节点本地端点)。这一版只能是布尔值，不列出要调用的应用：谁能被调用由目标声明的 `api` 决定，调用方能调用任何声明了 API 的实例。

## 任务的 x-gpuworks.job

| 字段 | 说明 |
|---|---|
| `title` | 必填，`{en, zh}` |
| `description` | 可选，`{en, zh}` |
| `gpus` | `{min: 整数, exclusive: true}`。`min` 默认 1，是一次执行（多节点时每个 rank）至少拿到的卡数；`0` 表示卡是可选的：不选卡就只用 CPU 运行，没有 GPU 的节点也能接，选了的卡照样独占；GPU 总是独占的，`exclusive` 可以不写，写了只能是 `true`（`false` 报 `APP_GPUS_SHARED`，共享 GPU 不支持）。可选 `vendors`：任务能用的加速卡厂商列表（平台定义的厂商名，如 `nvidia`、`ascend`；不认识、重复或空列表报 `APP_GPUS_VENDOR`），不写即不限；可选 `min_memory_gib`：每张卡至少的显存（GiB，整数，负数报 `APP_GPUS_MEMORY`）。不合要求的卡在发起表单里标为不可用（`vendor`、`memory`），指名它们的执行被拒绝 |
| `network` | 可选，只能是 `host`；`nodes.max` 大于 1 时必填 |
| `nodes` | 可选，`{min, max}`：一次运行可以跨多少个节点，见[多节点任务](#多节点任务)。不写等于 `{min: 1, max: 1}` |
| `params` | 可选，参数列表，见下表 |
| `cancel_grace_seconds` | 可选，整数 1–3600，默认 30：取消时 SIGTERM 到 SIGKILL 之间的秒数，超出范围报 `APP_JOB_CANCEL_GRACE_RANGE`（参数 `value`、`min`、`max`）。任务应当在这段时间里保存检查点并退出 |
| `rdma` | 可选，布尔，`true` 时容器拿到节点的 RDMA 设备，见[RDMA](#rdma)，需要管理员授予 `rdma` |
| `result_page` | 可选，常驻服务 [`web.pages`](#webpages) 里展示一次执行结果的页面的 `key`。这个页面必须恰好有一个参数，而且是必填的 `string`：平台把执行 ID（任务里的 `GPUWORKS_JOB_RUN_ID`）填进去，控制台的「查看结果」直接打开 `/apps/open/<实例名>/<key>?<参数>=<执行 ID>`。名字不是已声明的页面报 `APP_JOB_RESULT_PAGE_UNKNOWN`，页面参数不合要求报 `APP_JOB_RESULT_PAGE_PARAMS`。所以应用要按 `GPUWORKS_JOB_RUN_ID` 保存每次执行的结果 |

参数经同名的环境变量传给任务：

| 字段 | 说明 |
|---|---|
| `name` | 必填，环境变量名 `[A-Z][A-Z0-9_]*`，不能以 `GPUWORKS_` 开头，不能与[多节点任务的 rank 变量](#rank-变量)同名（`APP_PARAM_NAME_RANK_VARIABLE`，任何任务都一样），同一个任务里不能重复 |
| `type` | 必填，`string`、`int`、`number`、`bool`（`true`/`false`）、`enum` 或 `model`（平台模型，见[模型参数](#模型参数)；只用于任务的参数，页面参数写它报 `APP_PARAM_MODEL_PAGE`） |
| `default` | 可选，必须能按 `type` 解析，在 `min`/`max` 范围内，`enum` 时必须是 `options` 之一 |
| `required` | 可选，布尔。`true` 且没有默认值时，平台的表单必须填写 |
| `title`、`description` | 可选，`{en, zh}` |
| `min`、`max` | 可选，只用于 `int` 与 `number`，`min` 不能大于 `max` |
| `options` | `enum` 必填且只用于 `enum`：非空、不重复的字符串列表 |

### 模型参数

`type: model` 的参数让发起表单选一个平台模型，值是模型 ID（正整数）：

```yaml
environment:
  BASE_MODEL: ${BASE_MODEL_PATH:-./models/base}
x-gpuworks:
  job:
    params:
      - name: BASE
        type: model
        required: true
        title: {en: "Base model", zh: "基础模型"}
```

- 平台把模型的目录**只读**挂进容器的 `/gpuworks/models/<参数名>`（上例为 `/gpuworks/models/BASE`），并设置三个变量：`<参数名>`（模型 ID）、`<参数名>_PATH`（挂载路径）、`<参数名>_NAME`（模型名）。文件里可以引用其中任意一个（`${BASE_PATH:-./models/base}`），引用哪一个都算用到了这个参数，默认值随意写（只给不经平台的 `docker compose run` 用）；三个变量不论文件写没写都在容器的环境里。不选模型（非必填）时三个都为空，不挂载。
- 模型参数不能写 `default`（`APP_PARAM_MODEL_FIELD`）、`min`/`max`、`options`；另一个参数不能取 `<参数名>_PATH`、`<参数名>_NAME` 这两个名字（`APP_PARAM_MODEL_VARIABLE`）；字符串形式的命令里不能引用这些变量（`APP_COMMAND_PARAM`）。
- 执行的每个 rank 的节点都必须**已经**能读到模型的文件：在节点的本地存储里，或在节点挂着的共享存储上（nfs_cache 存储要已经在节点缓存里），判断规则与部署读模型的相同。读不到时回 409 `APP_JOB_MODEL_NOT_PRESENT`（`reason` 是模型库的位置原因），模型不存在 404 `APP_JOB_MODEL_NOT_FOUND`。**任务执行从不下载或复制模型**：请管理员先把模型放到那里。发起表单的 `model_params` 列出可选的模型（每个带 `id`、`name` 与 `source_id`：模型登记时的来源 ID，如 `Qwen/Qwen3-0.6B`，没有时为空串，应用凭它找到模板所基于的模型，不必从显示名猜），带上 `?model=<参数>:<ID>` 时标出读不到它的节点（`reason` `model`）。
- 执行记录它用的模型（每个 rank：模型 ID、当时的名字、节点上的路径、文件的修订），在执行的 `models` 里给出；模型之后被删除也不影响这条记录。节点上目录不在了时执行以 `APP_JOB_MODEL_MOUNT_FAILED` 失败。需要节点的 agent 有 `apps.jobs.models` 能力。

### RDMA

单节点任务要用 RDMA（例如测 IB 带宽）而不想要整个特权容器时，写 `x-gpuworks.job.rdma: true`：容器得到 `/dev/infiniband`、不受限的 memlock 和 `IPC_LOCK` 权限，与主机 RDMA 网络上多节点执行的 rank 得到的一样（同一份选项），不需要 `privileged`。它需要管理员授予 `rdma`。只有 docker 与 nerdctl 这样带这些选项的运行时生效。节点上没有 `/dev/infiniband`（没装 RDMA 内核模块）时，节点不把这个设备交给容器、其余选项照旧，任务照常启动：没有 RDMA 设备由应用自己发现并报告，而不是容器起不来。

## 多节点任务

`x-gpuworks.job.nodes` 说明一次运行可以跨多少个节点：

```yaml
x-gpuworks:
  job:
    network: host
    nodes:
      min: 1
      max: 64
```

| 字段 | 说明 |
|---|---|
| `min` | 整数，至少 1，默认 1。小于 1 报 `APP_NODES_MIN`（参数 `min`） |
| `max` | 整数，不小于 `min`，不超过 64，默认等于 `min`。小于 `min` 报 `APP_NODES_RANGE`（参数 `min`、`max`），超过 64 报 `APP_NODES_MAX`（参数 `max`、`limit`） |

`nodes` 里别的键报 `APP_EXTENSION_KEY_UNKNOWN`，值不是整数报 `APP_WRONG_TYPE`。`nodes.max` 大于 1 的任务必须写 `network: host`，让各个节点上的进程能互相连上，否则报 `APP_NODES_NEED_HOST_NETWORK`。不写 `nodes` 的任务是单节点任务。

在平台上，多节点运行从控制台或 API 发起，平台在每个节点上各运行一次这个任务（一个 **rank**），并给每一份设置 rank 变量。

### rank 变量

rank 变量是平台变量之外的第二类由平台提供的变量，只有 `nodes.max` 大于 1 的任务可以引用，名字与推理多机启动用的一致：

| 变量 | 含义 | 必须写的默认值 | 多节点运行里平台给的值 |
|---|---|---|---|
| `NNODES` | 这次运行的节点数 | `1` | rank 的个数 |
| `NODE_RANK` | 本节点的 rank | `0` | 从 0 开始的序号，rank 0 是主节点 |
| `NODE_ADDR` | 本节点的地址 | 任意 | 本节点在各 rank 共用的计算网络上的地址，没有共用网络时是它的管理地址 |
| `MASTER_ADDR` | 主节点的地址 | 任意 | rank 0 的节点的同一种地址 |
| `MASTER_PORT` | 汇合用的端口 | 任意 | 平台在 rank 0 的节点上从应用端口范围里为这次运行预留的端口，运行结束即释放 |

规则：

- 每次引用都必须带默认值（`${NNODES:-1}`），否则报 `APP_PLATFORM_DEFAULT_MISSING`；同一个变量在整个文件里的默认值必须一致，否则报 `APP_PLATFORM_DEFAULT_DIFFERS`。
- `NNODES` 的默认值必须是 `1`、`NODE_RANK` 的必须是 `0`，这样不经平台的 `docker compose run` 就是一次单节点运行；不是则报 `APP_RANK_DEFAULT`（参数 `variable`、`want`、`written`）。
- 只能用在 `environment`、`command`、`entrypoint` 的值里，不能作 `volumes` 的源。字符串形式的 `command`/`entrypoint` 里，默认值同样不能含空白、引号或反斜杠（`APP_COMMAND_DEFAULT`）。
- 常驻服务和 `nodes.max` 不大于 1 的任务引用它们报 `APP_RANK_VARIABLE_SINGLE_NODE`（参数 `variable`、`service`）。
- 任务参数不能取这些名字（`APP_PARAM_NAME_RANK_VARIABLE`），它们也不用声明。
- 单节点运行（`nodes.max` 大于 1 的任务只跑一个节点时也一样）不给 rank 值，每处引用取文件里写的默认值。

多节点运行时，平台还为每个节点上的容器设置下面这些环境变量，用来选网络。它们不做插值，文件自己的 `environment` 里写了同名变量就以文件的为准：

| 环境变量 | 值 |
|---|---|
| `NCCL_SOCKET_IFNAME`、`GLOO_SOCKET_IFNAME` | 各 rank 共用的计算网络的网卡 |
| `NCCL_IB_DISABLE` | 以太网时为 `1`，主机 RDMA 时为 `0` |
| `NCCL_NET`、`NCCL_IB_HCA`、`UCX_NET_DEVICES` | 只在主机 RDMA 时设置：`NCCL_NET=IB`，`NCCL_IB_HCA` 是用到的 rail，`UCX_NET_DEVICES` 同理 |

主机 RDMA 时容器还会得到 `/dev/infiniband`、不限制的 memlock 和 `IPC_LOCK` 权限。

## 变量

compose 文件里的变量只接受两种写法：`${NAME}` 和 `${NAME:-默认值}`；`$$` 是字面的 `$`。compose 的其他写法——`$NAME`、`${NAME-默认值}`、`${NAME:?错误}`、`${NAME:+替代}`、默认值里再嵌变量——都报错：它们在变量为空和未设置时表现不同，或者让整个文件失败，同一份文件在平台内外就会跑出不同的结果。变量只能出现在 `command`、`entrypoint`、`environment` 的值和 `volumes` 的源里（以及上面那种 `ports`）；`image`、容器路径和 `x-gpuworks` 里的元数据必须是字面值。

平台变量：

| 变量 | 平台上的值 | 需要 |
|---|---|---|
| `GPUWORKS_WEB_PORT` | 平台分配给 Web 界面的节点端口 | `web` |
| `GPUWORKS_WEB_HOST` | `127.0.0.1` | `web` |
| `GPUWORKS_BASE_PATH` | 入口给界面的子路径：入口方式 `path` 时为 `/app/<实例名>`（不带结尾的 `/`），否则为 `/` | `web.base_path: true` |
| `GPUWORKS_IDENTITY_SECRET` | 校验[身份头](#身份头)的密钥，每个实例一个（64 位十六进制）；不经平台时为空 | `web` |
| `GPUWORKS_GATEWAY_URL` | 模型网关地址（`.../v1`） | `gateway: true` |
| `GPUWORKS_GATEWAY_KEY` | 模型网关 key | `gateway: true` |
| `GPUWORKS_GATEWAY_PORT` | 模型网关在节点上的端口 | `gateway: true` |
| `GPUWORKS_APPS_URL` | 调用其他应用的地址：节点本地端点下的 `http://127.0.0.1:<端口>/apps`，没有结尾的 `/`；不经平台时为空（写 `${GPUWORKS_APPS_URL:-}`），表示没有平台、不调用 | `calls: true` |
| `GPUWORKS_APPS_TOKEN` | 调用其他应用用的 token（`gwapps_` 加 64 位十六进制），每个实例每一代一个；不经平台时为空 | `calls: true` |
| `GPUWORKS_PLATFORM_URL` | 平台 API：节点本地端点下的 `http://127.0.0.1:<端口>/platform`；不经平台时为空 | `platform` |
| `GPUWORKS_PLATFORM_TOKEN` | 平台 API 用的 token（`gwplat_` 加 64 位十六进制），常驻服务每个实例每一代一个，任务每次执行一个；不经平台时为空 | `platform` |
| `GPUWORKS_CONSOLE_URL` | 控制台的外部地址，以服务器所知为准：运行它的节点安装时记下的服务器地址（如 `https://gpu.example.com`，没有结尾的 `/`）；服务器不知道时（例如服务器拨入的节点）为空，不经平台时也为空。端口模式的应用可以用它链接到控制台的页面（如登记模型返回的 `deploy_path`）。值在容器创建时代入 | 无 |
| `GPUWORKS_APP_DATA` | 应用共用的数据目录 | 只能作 `volumes` 的源 |
| `GPUWORKS_INSTANCE_DATA` | 实例自己的数据目录 | 只能作 `volumes` 的源 |

规则：

- 每次引用平台变量都必须带默认值（`${GPUWORKS_APP_DATA:-./data}`；空默认值 `${GPUWORKS_GATEWAY_KEY:-}` 也可以）。这保证不经平台时 `docker compose up` 能直接运行；平台总是代入自己的值，不用默认值。
- 同一个平台变量在整个文件里的默认值必须一致，否则 compose 会用两个值运行（比如命令里一个端口、`ports` 里另一个）。
- 以 `GPUWORKS_` 开头的其他名字报 `APP_PLATFORM_VARIABLE_UNKNOWN`。
- 常驻服务只能用平台变量；其他变量报 `APP_VARIABLE_IN_RESIDENT`，请写字面值。多节点任务另外可以用 [rank 变量](#rank-变量)。
- 字符串形式的 `command`/`entrypoint` 里，变量的默认值不能含空白、引号或反斜杠（compose 先代入再分词，会分出不同的词），也不能引用任务参数；需要时写成列表。

## 身份头

平台的网页入口转发给应用的每个请求都带 `X-GPUWorks-Identity` 头，说明是哪个账号在访问；浏览器自己带来的同名头会被替换，所以应用可以据此识别用户，而不必自己做登录。值是两段 base64url（不带填充）用 `.` 连接：

```
<payload>.<signature>
payload   = base64url(JSON)
signature = base64url(HMAC-SHA256(key = the string of GPUWORKS_IDENTITY_SECRET as given, message = the ASCII text of <payload>))
```

JSON 的字段：

| 键 | 类型 | 含义 |
|---|---|---|
| `sub` | 字符串 | 调用方的种类：不出现时是登录的账号，`app` 是另一个应用实例经平台调用 |
| `uid` | 整数 | 账号的数字 ID（只在账号时出现） |
| `usr` | 字符串 | 用户名（只在账号时出现） |
| `role` | 字符串 | `admin` 或 `user`（只在账号时出现；这一版只有管理员能打开应用） |
| `app` | 字符串 | 调用方实例的应用名（只在 `sub` 为 `app` 时出现） |
| `ins_from` | 字符串 | 调用方的实例名（只在 `sub` 为 `app` 时出现） |
| `ins` | 字符串 | 请求访问的实例名 |
| `iat` | 整数 | 签发时间，Unix 秒 |
| `exp` | 整数 | 过期时间，Unix 秒（签发后 60 秒） |

经网页入口与 `/api/v1/apps/...` 来的请求是账号；应用调用应用（`$GPUWORKS_APPS_URL`）来的请求是 `sub: app`，例如 `{"ins":"notes","iat":1796126400,"exp":1796126460,"sub":"app","app":"flows","ins_from":"pipeline"}`。

**兼容规则。** 载荷只增不改：已有键的含义不变；校验方忽略不认识的键；新的调用方种类是新的 `sub` 值，校验方遇到不认识的 `sub` 必须拒绝；以后限定调用方范围的字段（如租户或项目）是新增的键，需要它的应用自己要求它出现。头的格式（两段 base64url）不变。所以在 `sub` 出现之前写的校验方看一次应用调用，要么因为缺账号的键而拒绝（如要求 `uid`、`usr`、`role` 的实现），要么看到一个没有账号、没有角色的请求，不会把它当成管理员；按 `role` 放行的应用照旧安全。

校验：用常量时间比较核对签名，再解码 JSON，当前时间不小于 `exp` 即拒绝。密钥每个实例一个，由平台的主密钥派生，同一实例在 server 重启后不变；它只能校验发给本实例的头，签不出发给其他实例的头。`GPUWORKS_IDENTITY_SECRET` 为空（不经平台运行）时没有可信的身份，应用不应相信任何身份头。第一方应用仓库的 `sdk/go/runkit` 有一个只用标准库的 Go 实现（`VerifyIdentity`）。平台的签名用一组固定的测试向量核对，它们在平台仓库的 `internal/server/appentry/testdata/identity_golden.json`，任何语言的实现都应该用它测：密钥 `6b1d4c9e0a7f3d2b8c5e1f4a9d7b3c6e2f8a1d5c9b4e7f0a3d6c2b8e5f1a4d7c`，身份 `{"uid":7,"usr":"alice","role":"admin","ins":"notes","iat":1796126400,"exp":1796126460}`，头的值是

```
eyJ1aWQiOjcsInVzciI6ImFsaWNlIiwicm9sZSI6ImFkbWluIiwiaW5zIjoibm90ZXMiLCJpYXQiOjE3OTYxMjY0MDAsImV4cCI6MTc5NjEyNjQ2MH0.9K4BAaXcG96E0F5TKy4RuDD_hmvZGMqgJ9Lf7FuWpGU
```

同一密钥下，应用调用的向量是上面那个 `sub: app` 的身份，头的值是（也在 `identity_golden.json` 的 `app_call` 里）：

```
eyJpbnMiOiJub3RlcyIsImlhdCI6MTc5NjEyNjQwMCwiZXhwIjoxNzk2MTI2NDYwLCJzdWIiOiJhcHAiLCJhcHAiOiJmbG93cyIsImluc19mcm9tIjoicGlwZWxpbmUifQ.yVCRV57KRKjqX-pDEuVV4whmKDI3WVe1m9ed_r9HVBg
```

**子路径。** 入口方式为 `path` 的实例（常驻服务声明 `web.base_path: true` 且应用被授予 `console_origin`）在控制台同源的 `/app/<实例名>/` 下打开，`GPUWORKS_BASE_PATH` 是 `/app/<实例名>`；平台原样转发路径，不去掉前缀，应用的每个页面、资源与接口都要在这个前缀下，`/app/<实例名>` 由平台跳到 `/app/<实例名>/`。请求里不会有控制台的 cookie 与 `Authorization` 头，应用设置的 cookie 只在它的前缀内有效（见[安装应用并运行实例](../how-to/run-apps.md#打开实例的网页)）。入口方式为 `port` 时应用在自己的源的根路径下，`GPUWORKS_BASE_PATH` 是 `/`。

**表单不能跳到别的源。** 入口方式为 `path` 时，应用 CSP 里的 `'self'` 是控制台的源；浏览器对表单提交后的重定向也检查 `form-action`，所以应用自己的 CSP 写了 `form-action 'self'`（或更严）时，提交到它路径下、再重定向到另一个源（它自己的入口端口、外部登录页等）的表单会被浏览器拦下。实际做法：表单只提交到应用自己的路径并在那里给出结果；要去另一个源，用链接在新窗口打开（`<a target="_blank" rel="noopener">`），不要靠表单提交后的重定向。

## 任务必须遵守的四条规则

1. **用 `profiles` 和 `x-gpuworks.job` 一起标出任务。** 只有 `profiles` 报 `APP_PROFILES_WITHOUT_JOB`，只有 `x-gpuworks.job` 报 `APP_JOB_WITHOUT_PROFILES`。`profiles` 让 `docker compose up` 不启动它，`x-gpuworks.job` 告诉平台它要什么。
2. **只用自己声明的参数，并且每个参数都要用到。** 任务里除平台变量（和多节点任务的 rank 变量）外的每个变量都必须是它声明的参数（否则 `APP_VARIABLE_UNDECLARED`）；每个声明的参数都要在本服务的 `environment`、`command` 或 `entrypoint` 里至少引用一次（否则 `APP_PARAM_UNREFERENCED`）。
3. **引用参数时写上声明的默认值。** 参数声明了默认值，引用就必须带同一个默认值（`${DURATION:-600}` 对应 `default: 600`）；没带报 `APP_PARAM_REFERENCE_NO_DEFAULT`，不一致（包括参数没声明默认值而引用带了）报 `APP_PARAM_DEFAULT_DIFFERS`。这样不经平台运行与在平台上用默认值运行，结果相同。
4. **GPU 由平台分配，并且独占。** GPU 需求只写在 `x-gpuworks.job.gpus` 里；设备声明只为不经平台运行，平台忽略；不能申请共享 GPU。任务也没有 Web 界面、沙箱和 `ports`。

## 任务在平台上怎样运行

平台每次运行任务（一次**任务执行**）都对应一个应用实例，在选定节点上建一个容器、运行一次：

- **数据目录**：`${GPUWORKS_APP_DATA}` 与 `${GPUWORKS_INSTANCE_DATA}` 取这个实例的值，与它的常驻服务绑定的是同一个目录，所以常驻服务能看到任务写下的结果。实例数据在本地存储上时，任务只能在实例所在的节点上运行。
- **参数**：表单给的值（没给的取声明的默认值）代入文件里的 `${参数名}`，并且每个参数都以同名环境变量出现在容器里，不论文件的 `environment` 有没有写它。
- **平台注入的环境变量**：`GPUWORKS_JOB_RUN_ID` 是这次任务执行的 ID，可用来给写进数据目录的结果命名；`GPUWORKS_GPU_INDEXES` 是分给它的卡在宿主机上的编号（逗号分隔，顺序就是容器里看到的顺序，所以应用能报出与控制台一致的卡号），`GPUWORKS_NODE_NAME` 是节点名，`GPUWORKS_CANCEL_GRACE_SECONDS` 是取消时从 SIGTERM 到 SIGKILL 的秒数（这次执行的 `cancel_grace_seconds`，见下面的「取消」），`GPUWORKS_RESULT_FILE` 是[结果文件](#结果文件)的路径，`GPUWORKS_PROGRESS_FILE` 是[进度文件](#进度文件)的路径（与结果文件在同一个每次执行、每个 rank 各自的目录 `/run/gpuworks-result` 里），模型参数各有 `<参数名>`、`<参数名>_PATH`、`<参数名>_NAME`；另有节点的代理（`HTTP_PROXY` 等，`NO_PROXY` 总含回环地址）与 `TZ`。卡的可见性变量（如 `CUDA_VISIBLE_DEVICES`、`ASCEND_VISIBLE_DEVICES`）由平台按厂商设置，容器里只看得到分给它的卡。
- **GPU**：平台把选定的空闲卡独占分给它，按节点厂商的方式注入设备。文件里的设备声明（`deploy.resources.reservations.devices`、`gpus`、`devices`、`runtime`）被忽略。任务只能使用分给它的卡。`gpus.min: 0` 的任务可以不选卡：这样的执行不占卡、不注入任何设备，也能在没有 GPU 的节点上运行；选了卡就照常独占。
- **网络**：`x-gpuworks.job.network: host` 时使用节点的主机网络，否则使用容器运行时的默认网络；声明了 `gateway`、`calls` 或 `platform` 的任务不论写没写 `network: host` 都使用主机网络，因为它的[节点本地端点](#任务的节点本地端点)在节点的回环地址上。
- **共享内存**：服务写了 `shm_size` 就按它设置容器的 `/dev/shm`。
- **多节点**：`nodes.max` 大于 1 的任务可以跨节点运行，见[多节点任务](#多节点任务)；每个节点上各运行一个容器，代入各自的 rank 值。
- **退出码**：退出码就是结果，0 为成功，其他为失败（`APP_JOB_EXITED`，带 `exit_code`）；因内存超限被杀是 `APP_JOB_OOM_KILLED`。没有健康检查，平台也不重启它。
- **取消**：平台向容器的主进程发 SIGTERM，等任务的 `cancel_grace_seconds`（默认 30 秒）后发 SIGKILL。要在取消时保存检查点，处理 SIGTERM 并在宽限期内退出（退出后执行为 `canceled`）；作为容器的 1 号进程，没有处理 SIGTERM 的程序不会因它退出，只能等到 SIGKILL。执行的 `cancel_grace_seconds` 给出它的宽限期（创建时的值），容器里的 `GPUWORKS_CANCEL_GRACE_SECONDS` 是同一个数，任务按它安排检查点，不必把数字抄进代码（不经平台时这个变量为空）。
- **等卡**：带 `wait` 发起的执行在卡拿不到时等待，见[等卡](#等卡)。
- **进度**：任务可以把进度写进 `$GPUWORKS_PROGRESS_FILE`，见[进度文件](#进度文件)。
- **模型**：`type: model` 的参数把选的模型只读挂进容器，见[模型参数](#模型参数)。
- **端点**：声明了 `gateway`、`calls`、`platform` 的任务每次执行有自己的节点本地端点，见[任务的节点本地端点](#任务的节点本地端点)。
- **日志**：容器退出后节点把它日志的最后 10 MiB 存进 agent 的状态目录、再删掉容器（退出的容器会钉住旧镜像），之后控制台与平台 API 的日志接口读存下的日志；存下的日志随执行删除。存日志失败时容器保留到执行删除。
- **结果**：详细结果写进数据目录，按 `GPUWORKS_JOB_RUN_ID` 命名，由应用自己的页面展示；任务声明了 `result_page` 时，控制台的「查看结果」直接打开展示这一次执行的页面。平台记录退出码、容器日志（日志在任务执行被删除之前一直可读），以及任务写的[结果文件](#结果文件)。
- **特权**：服务写了 `privileged: true` 且被授权时容器以特权模式运行，见[特权容器](#特权容器)。
- **控制台地址**：`${GPUWORKS_CONSOLE_URL}` 是控制台的外部地址（未知时为空），见[变量](#变量)。

## 进度文件

任务运行时可以把进度写进 `$GPUWORKS_PROGRESS_FILE`（与结果文件同一个目录里的 `progress.json`；不经平台时这个变量为空），每次**整个**重写（先写临时文件再改名）：

```json
{"schema": 1, "step": 120, "total": 1000, "eta_seconds": 340,
 "message": {"en": "Epoch 2 of 8", "zh": "第 2 轮，共 8 轮"},
 "metrics": [{"name": "loss", "value": 1.23, "unit": ""}]}
```

| 字段 | 说明 |
|---|---|
| `schema` | 必填，`1` |
| `step`、`total`、`eta_seconds` | 可选，非负整数：做到第几步、一共几步、估计还要几秒 |
| `message` | 可选，`{en, zh}`，`en` 必填 |
| `metrics` | 可选，至多 8 个 `{name, value, unit}`（`name`、`value` 必填） |

文件至多 4 KiB，每个字符串至多 128 字节，不认识的键一律拒绝；JSON Schema 见 [app-progress.schema.json](app-progress.schema.json)。节点在文件的修改时间变化时读它，至多每 5 秒一次，内容变了才上报；容器退出时再读最后一次，变了就随结束状态一起上报，所以退出前最后几秒写下的进度也不会丢；平台校验后只保留每个 rank **最近的一份**（不留历史：曲线请应用自己保存），在执行的 `progress_detail`（rank 0 的）与 `ranks[].progress_detail` 里给出，带 `updated_at`。不合格的文件被忽略，上一份保留；执行结束后不再更新。执行的 `progress` 字段仍然只是拉镜像的进度。

## 结果文件

任务退出前可以把结构化的结果写进 `$GPUWORKS_RESULT_FILE`（平台把一个每次执行、每个 rank 各自的目录挂进容器，文件是其中的 `result.json`；不经平台时这个变量为空，什么都不写）。节点在容器退出后读它，平台校验后存进带类型的表，控制台在执行旁边显示，节点页按卡汇总最近的检查。**退出码仍然决定成功与失败**：文件说明测到了什么、发现了什么。设计见 [ADR 0151](../adr/0151-structured-job-results.md)，JSON Schema 见 [app-result.schema.json](app-result.schema.json)。

```json
{
  "schema": 1,
  "verdict": "warn",
  "headline": {"label": {"en": "Avg bus bandwidth", "zh": "平均总线带宽"}, "value": 1.78, "unit": "GB/s"},
  "checks": [
    {"id": "busbw", "status": "pass", "entity": {"kind": "node"},
     "metrics": [{"name": "avg_busbw", "value": 1.78, "unit": "GB/s"}],
     "title": {"en": "Bus bandwidth", "zh": "总线带宽"}},
    {"id": "temperature", "status": "warn", "entity": {"kind": "gpu", "gpu_index": 1},
     "code": "GPU_TEMPERATURE_HIGH", "params": {"limit": "85"},
     "metrics": [{"name": "max_temperature", "value": 91, "unit": "C"}],
     "title": {"en": "Temperature", "zh": "温度"}}
  ]
}
```

| 字段 | 说明 |
|---|---|
| `schema` | 必填，`1` |
| `verdict` | 必填，`pass`、`warn` 或 `fail` |
| `headline` | 可选，这次执行最值得看的一个数：`label`（`{en, zh}`，`en` 必填）、`value`（数）、`unit` |
| `checks` | 可选，至多 256 项：`id`（必填）；`status`（必填，`pass`、`warn`、`fail`、`skip`、`na` 之一，`skip` 与 `na` 不算通过）；`entity`（可选，`{kind: node \| gpu \| link, gpu_index}`，`gpu` 必须带 `gpu_index`，`node` 不能带）；`code`（可选，应用自己的大写下划线码）与 `params`（至多 16 个字符串）；`metrics`（至多 16 个 `{name, value, unit}`）；`title`（`{en, zh}`） |

`gpu_index` 是**宿主机**上的卡号，与控制台显示的一致：容器里第 i 张卡是 `$GPUWORKS_GPU_INDEXES`（逗号分隔）的第 i 项。每个字符串至多 256 字节，文件至多 64 KiB，不认识的键一律拒绝。请原子地写（先写临时文件再改名）。

文件不合格（太大、不是 JSON、不合 schema、读不出来）时执行照样按退出码结束，另带一条 `APP_JOB_RESULT_INVALID` 警告（`reason`：`too_large`、`json`、`schema`、`unreadable`；`path` 是出错的字段）。结论与退出码不一致——退出 0 却写了 `fail`，或非 0 却写了 `pass`/`warn`——时结果照原样记录并标为不一致（`consistent: false`），执行的成败仍以退出码为准。跨节点执行每个 rank 各写各的，执行的结论取各 rank 最差的，headline 取 rank 0 的。结果随执行一起保留和删除。

## 完整示例

下面是一个烤机应用：常驻服务 `web` 用 Python 自带的 HTTP 服务列出历次运行的日志，任务 `burn` 在分配到的 GPU 上运行 gpu-burn，时长由参数 `DURATION` 决定，日志写进应用的数据目录。

```yaml
name: gpu-burn
x-gpuworks:
  schema: 2
  title:
    en: "GPU burn-in"
    zh: "GPU 烤机"
  description:
    en: "Run gpu-burn on the assigned GPUs and browse the logs of past runs."
    zh: "在分配到的 GPU 上运行 gpu-burn，并浏览历次运行的日志。"
  data:
    prefer: shared
    allow_local: true
services:
  web:
    image: python:3.12-slim
    command: ["python3", "-m", "http.server", "${GPUWORKS_WEB_PORT:-8080}", "--bind", "${GPUWORKS_WEB_HOST:-0.0.0.0}", "--directory", "/data"]
    ports:
      - "127.0.0.1:${GPUWORKS_WEB_PORT:-8080}:${GPUWORKS_WEB_PORT:-8080}"
    volumes:
      - ${GPUWORKS_APP_DATA:-./data}:/data:ro
    x-gpuworks:
      web:
        health_path: /
        base_path: true
  burn:
    image: oguzpastirmaci/gpu-burn:latest
    profiles: [job]
    entrypoint: ["sh", "-c", "./gpu_burn \"$$DURATION\" 2>&1 | tee \"/data/burn-$$(date +%Y%m%d-%H%M%S).log\""]
    environment:
      DURATION: ${DURATION:-600}
    volumes:
      - ${GPUWORKS_APP_DATA:-./data}:/data
    deploy:
      resources:
        reservations:
          devices:
            - driver: nvidia
              count: all
              capabilities: [gpu]
    x-gpuworks:
      job:
        title:
          en: "Burn in"
          zh: "烤机"
        description:
          en: "Load every assigned GPU for DURATION seconds and write the log to the app's data directory."
          zh: "让分配到的每张 GPU 满载 DURATION 秒，日志写进应用的数据目录。"
        gpus:
          min: 1
          exclusive: true
        params:
          - name: DURATION
            type: int
            default: 600
            min: 10
            title:
              en: "Duration (seconds)"
              zh: "时长（秒）"
```

`gpuworks app lint` 对它的输出：

```text
gpu-burn/compose.yaml: app gpu-burn is valid (resident service: web; jobs: burn)
note: services.web.ports: accepted, ignored on the platform: the platform runs containers in the host network and opens the web entry itself; ports only publishes the web port under plain compose
note: services.burn.deploy: accepted, ignored on the platform: the platform's scheduler assigns the job's devices; this stanza only gives the job GPUs under plain compose
```

## 不经平台运行

在应用目录里：

```bash
docker compose config                         # check the file
docker compose up -d                          # start the resident service: http://127.0.0.1:8080/
docker compose run --rm burn                  # run the job once with its defaults
DURATION=60 docker compose run --rm burn      # another value: compose substitutes ${DURATION:-600}
docker compose down
```

平台变量都取文件里写的默认值，数据目录就是 `./data`。在平台上，同一份文件的平台变量换成平台的值，任务参数来自平台表单（没填的取声明的默认值），设备声明与 `ports` 被忽略。

## 检查：gpuworks app lint

```bash
gpuworks app lint DIR
```

读 `DIR/compose.yaml`（或 `compose.yml`），一次列出所有问题，每行是 `文件:行:列: YAML 路径: 码: 说明`，按在文件里出现的顺序排列；文件有效时打印概要，并逐条说明（`note:`）被平台忽略的键、没写 `network: host` 而平台在主机网络里运行的任务，以及不指向任何服务镜像的 `image_sources` 地址。有效时以 0 退出，有问题时以 1 退出，目录不存在或里面没有 compose 文件时以 2 退出。见 [CLI 参考](cli.md#gpuworks-app)。

## 问题码

问题码是稳定的标识，说明文字只是英文的后备文本，不要按文字匹配。

| 码 | 含义 |
|---|---|
| `APP_YAML_INVALID`、`APP_FILE_EMPTY`、`APP_MULTIPLE_DOCUMENTS` | 不是合法 YAML、文件为空、多于一个 YAML 文档 |
| `APP_WRONG_TYPE` | 值的类型不对（参数 `want`：mapping、list、value、boolean、integer、number） |
| `APP_ANCHOR_UNSUPPORTED`、`APP_KEY_INVALID`、`APP_KEY_DUPLICATE` | 用了锚点或别名、合并键或非纯文本的键、重复的键 |
| `APP_FIELD_REQUIRED` | 缺少必填字段 |
| `APP_KEY_UNSUPPORTED` | 格式不接受的 compose 键（原因见上面的表） |
| `APP_EXTENSION_KEY_UNKNOWN` | `x-gpuworks` 里的未知字段 |
| `APP_NAME_INVALID`、`APP_SERVICE_NAME_INVALID` | 应用名、服务名不合规则 |
| `APP_SCHEMA_UNSUPPORTED` | `schema` 不是 2 |
| `APP_TEXT_INCOMPLETE`、`APP_TEXT_LANGUAGE` | 文本缺 `en` 或 `zh`、用了别的语言 |
| `APP_VARIABLE_FORBIDDEN` | 在不做插值的位置用了变量 |
| `APP_IMAGE_INVALID` | 镜像引用为空或含空白 |
| `APP_IMAGE_SOURCE_MISMATCH` | `image_sources` 里的地址与某个服务的镜像同一仓库，但标签或摘要不同（参数 `source`、`image`），见[镜像的其他拉取地址](#镜像的其他拉取地址) |
| `APP_DATA_PREFER`、`APP_DATA_MISSING`、`APP_DATA_UNUSED` | `data.prefer` 取值不对、绑定了数据目录却没有 `data`、有 `data` 却没有绑定 |
| `APP_DATA_DOWNGRADE` | `data.downgrade` 不是 `allowed` 或 `refused` |
| `APP_VERSION_INVALID`、`APP_REQUIRES_PLATFORM` | `version` 不是加引号的语义化版本、`requires.platform` 读不了（参数 `reason`） |
| `APP_SERVICES_MISSING` | 没有服务 |
| `APP_RESIDENT_EXTRA` | 第二个常驻服务 |
| `APP_PROFILES_WITHOUT_JOB`、`APP_JOB_WITHOUT_PROFILES`、`APP_PROFILES_INVALID` | 任务的两个标记只有一个、`profiles` 为空 |
| `APP_PORTS_NOT_RESIDENT`、`APP_PORTS_WITHOUT_WEB`、`APP_PORTS_SHAPE` | `ports` 写在任务上、常驻服务没有 `web`、不是唯一接受的写法 |
| `APP_DEVICES_ON_RESIDENT`、`APP_DEPLOY_UNSUPPORTED` | 常驻服务带设备声明、`deploy` 里有设备预留以外的内容 |
| `APP_RESIDENT_ONLY` | 任务上写了 `web`、`sandbox` 或 `api` |
| `APP_PLATFORM_EMPTY`、`APP_PLATFORM_MEMBER_UNKNOWN`、`APP_PLATFORM_MEMBER_DUPLICATE` | `platform` 为空列表、列了不认识的平台 API（参数 `member`、`allowed`）、列了两次 |
| `APP_COMMAND_EMPTY`、`APP_COMMAND_QUOTE`、`APP_COMMAND_BACKSLASH`、`APP_COMMAND_SHELL_OPERATOR` | 命令为空、引号未闭合、末尾是反斜杠、未加引号的 shell 运算符 |
| `APP_COMMAND_PARAM`、`APP_COMMAND_DEFAULT` | 字符串命令里引用了任务参数、变量默认值会被分词 |
| `APP_ENV_NAME_INVALID`、`APP_ENV_RESERVED`、`APP_ENV_DUPLICATE`、`APP_ENV_VALUE_MISSING` | 环境变量名不合法、由平台设置、重复、没有值 |
| `APP_VOLUME_SYNTAX`、`APP_VOLUME_SOURCE`、`APP_VOLUME_TARGET`、`APP_VOLUME_MODE`、`APP_VOLUME_DUPLICATE` | volume 的写法、源、容器路径、模式不对，或容器路径重复 |
| `APP_VOLUME_LABEL_TARGET`、`APP_VOLUME_LABELS_EMPTY` | `volume_labels` 的键不是本服务的 volume、`volume_labels` 为空 |
| `APP_HEALTH_PATH`、`APP_VIEWS_COUNT`、`APP_VIEW_KEY`、`APP_VIEW_KEY_DUPLICATE`、`APP_VIEW_PATH` | `web` 的健康检查路径与界面列表不合规则 |
| `APP_SANDBOX_UNSUPPORTED` | `sandbox` 不是 `docker` |
| `APP_API_COUNT`、`APP_API_NAME`、`APP_API_NAME_DUPLICATE`、`APP_API_PATH`、`APP_API_PATH_OVERLAP`、`APP_API_METHOD`、`APP_API_WITHOUT_WEB` | `api` 为空或多于 32 个、名称不合规则或重复、路径不合规则、两个路径互相覆盖、方法未知、重复或列表为空、服务没有 `web` |
| `APP_PAGES_COUNT`、`APP_PAGE_KEY`、`APP_PAGE_KEY_DUPLICATE`、`APP_PAGE_PATH`、`APP_PAGE_PARAMS_COUNT`、`APP_PAGE_PARAM_NAME`、`APP_PAGE_PARAM_RESERVED` | `pages` 为空或多于 32 个、key 不合规则或重复、路径不合规则、参数多于 32 个、参数名不是查询参数名、参数名是 `lang`、`theme`、`tz` 或以 `gpuworks_` 开头 |
| `APP_GPUS_MIN`、`APP_GPUS_SHARED`、`APP_NETWORK_UNSUPPORTED` | `gpus.min` 为负、申请共享 GPU、`network` 不是 `host` |
| `APP_GPUS_VENDOR`、`APP_GPUS_MEMORY` | `gpus.vendors` 列了不认识或重复的厂商、为空（参数 `vendor`、`reason`）；`gpus.min_memory_gib` 为负（参数 `value`） |
| `APP_NODES_MIN`、`APP_NODES_MAX`、`APP_NODES_RANGE` | `nodes.min` 小于 1、`nodes.max` 超过 64（参数 `max`、`limit`）、`nodes.max` 小于 `nodes.min` |
| `APP_NODES_NEED_HOST_NETWORK` | `nodes.max` 大于 1 却没有写 `network: host` |
| `APP_RANK_VARIABLE_SINGLE_NODE`、`APP_RANK_DEFAULT` | 常驻服务或单节点任务引用了 rank 变量；`NNODES` 的默认值不是 `1` 或 `NODE_RANK` 的不是 `0` |
| `APP_PARAM_NAME_RANK_VARIABLE` | 参数取了 rank 变量的名字 |
| `APP_JOB_CANCEL_GRACE_RANGE` | `cancel_grace_seconds` 不在 1–3600 之内（参数 `value`、`min`、`max`） |
| `APP_PARAM_MODEL_FIELD`、`APP_PARAM_MODEL_VARIABLE`、`APP_PARAM_MODEL_PAGE` | 模型参数写了 `default`（参数 `param`、`field`）、另一个参数取了模型参数派生的变量名（参数 `param`、`variable`）、页面参数写了 `type: model` |
| `APP_JOB_RESULT_PAGE_UNKNOWN`、`APP_JOB_RESULT_PAGE_PARAMS` | `result_page` 不是常驻服务 `web.pages` 里的页面、那个页面不是恰好一个必填的 `string` 参数（参数 `job`、`page`） |
| `APP_SHM_SIZE_INVALID`、`APP_SHM_SIZE_RANGE` | `shm_size` 不是 compose 的大小写法、为 0 或超过 64 GiB |
| `APP_PARAM_NAME`、`APP_PARAM_NAME_RESERVED`、`APP_PARAM_DUPLICATE`、`APP_PARAM_TYPE` | 参数名不合规则、以 `GPUWORKS_` 开头、重复，类型不对 |
| `APP_PARAM_DEFAULT`、`APP_PARAM_DEFAULT_RANGE`、`APP_PARAM_DEFAULT_OPTION` | 默认值不能按类型解析、超出范围、不在选项里 |
| `APP_PARAM_RANGE_TYPE`、`APP_PARAM_RANGE_INVALID`、`APP_PARAM_OPTIONS_MISSING`、`APP_PARAM_OPTIONS_TYPE`、`APP_PARAM_OPTION_DUPLICATE` | `min`/`max` 用在非数值类型上或 `min` 大于 `max`；`enum` 缺选项、选项用在非 `enum` 上、选项重复 |
| `APP_PARAM_UNREFERENCED`、`APP_PARAM_DEFAULT_DIFFERS`、`APP_PARAM_REFERENCE_NO_DEFAULT` | 参数没被引用、引用的默认值与声明不同、引用没带声明的默认值 |
| `APP_INTERPOLATION_INVALID`、`APP_INTERPOLATION_UNSUPPORTED` | 孤立的 `$` 或未闭合的 `${`、不支持的插值写法 |
| `APP_PLATFORM_VARIABLE_UNKNOWN`、`APP_PLATFORM_DEFAULT_MISSING`、`APP_PLATFORM_DEFAULT_DIFFERS` | 未知的 `GPUWORKS_*` 变量、平台变量没带默认值、同一平台变量的默认值不一致 |
| `APP_VARIABLE_NEEDS_CAPABILITY`、`APP_DATA_VARIABLE_PLACEMENT` | 平台变量缺它需要的能力、数据目录变量用在 `volumes` 的源以外 |
| `APP_VARIABLE_UNDECLARED`、`APP_VARIABLE_IN_RESIDENT` | 任务用了没声明的变量、常驻服务用了平台变量以外的变量 |

平台代入取值时（`Resolve`）另有：`APP_SERVICE_UNKNOWN`（没有这个服务）、`APP_PARAM_UNKNOWN`（没有这个参数；常驻服务不收参数）、`APP_PARAM_REQUIRED`（必填参数没给值）、`APP_PARAM_VALUE`、`APP_PARAM_VALUE_RANGE`、`APP_PARAM_VALUE_OPTION`（参数值不能按类型解析、超出范围、不在选项里；模型参数的值不是正整数 ID 也是 `APP_PARAM_VALUE`），以及 `APP_PLATFORM_VALUE_MISSING`（服务用到的平台变量没有值）。
