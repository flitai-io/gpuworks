# 安装应用并运行实例

应用（app）是平台自己不做、交给第三方工具的功能，例如评测界面、数据处理工具。一个应用就是一份 compose 文件，格式见[应用格式](../reference/app-format.md)。管理员把它安装到平台上，再为它的常驻服务创建实例：平台选节点、分端口、在节点上以容器运行它，并让它用自己的 API key 访问已部署的模型。

本页描述现在能做的事：安装与卸载应用、创建实例、启停与删除实例、查看与重置实例的网关 key、在控制台里打开实例的网页、让应用经平台调用另一个应用声明的 API（见[调用另一个应用](#调用另一个应用)）、按名字打开应用声明的页面（见[打开应用的页面](#打开应用的页面)）、在空闲的 GPU 上运行应用的任务（见[运行任务](#运行任务)）。这些操作都可以在控制台的「应用中心」与「我的应用」页完成（见[在控制台中操作](#在控制台中操作)），也可以调用 API。下文的操作都只对管理员开放，接口见 [API 参考的 Apps 一节](../reference/api.md#apps应用)。

第一次写应用？先跟着[构建并打包你的第一个应用](../tutorials/build-an-app.md)做一遍，再回来查这里。

## 在控制台中操作

侧边栏的「应用」分组有两项：「应用中心」（`/apps/catalog`）和「我的应用」（`/apps/instances`）。应用里的任务执行和平台上的其他任务一起列在「监控与分析」下的「任务中心」（`/tasks`，见[在任务中心查看所有任务](task-center.md)）。旧地址 `/apps?...` 会跳到对应的新页面。

**应用中心**：每个已安装的应用一张卡片：图标（应用没有图标时用标题首字）、控制台语言下的标题和一行说明，以及几项要点（运行中的实例数与实例总数、任务数、是否需要 GPU、来源）。有可以打开的实例时卡片上有「打开」，进入实例的页面；「创建实例」打开创建对话框；「详情」打开抽屉：应用要的权限（每项一句风险说明，需要授权的标出是否已授予）、界面、给其他应用的 API 与页面、任务及其参数和 GPU 需求（卡数、厂商、显存、是否特权），「高级」里是内容摘要等；详情里有「修改授权」（见[批准应用的权限](#批准应用的权限)）：导入的应用可以改需要授权的权限，声明了 `platform.workspaces` 的应用（内置的也一样）可以改工作空间可挂载的存储路径，哪些部分能改由 server 在目录里给出；「删除」在详情里，还有实例时被拒绝。页面只在有实例正在拉取、启动或删除时自动刷新，打开抽屉或对话框时不刷新。

**导入应用**：应用中心右上角「导入应用」，选择 compose 文件或粘贴内容（编辑框带行号，旁边有格式文档的链接）。先「校验」：文件有问题时什么都不安装，逐条列出位置和说明，点一条跳到对应的行；没有问题时显示预览：应用名称与说明、是新应用还是替换已有的、哪些实例会重启、哪些因缺少条件不能继续，以及应用要的权限。需要授权的权限每项写着名称和一句风险；同名应用现在已有的授权保持勾选，文件新要的默认不勾选，勾选才会授予（`console_origin` 让页面放在控制台同源下、能以当前登录的管理员身份操作平台，只授予代码经过审查的应用；不勾选时应用改用独立的入口端口）；仅供了解的只列出来。确认后才真正安装。内置应用不能用文件替换，预览直接说明原因；它们在仓库提供的版本之间移动。

**可安装的应用与版本**：应用中心右上角「可安装的应用」列出各[应用仓库](#可安装的应用与应用仓库)提供的应用、能在本平台安装的最新版本和同名已安装的版本，按平台判定给出「安装」或「升级到 x」；卡片上写着当前版本，有更新时带「可更新到 x」和「升级」。安装与升级走和导入一样的预览：版本从哪个到哪个、这个版本的更新说明、哪些实例重启、要授予的权限（多出的需要授权的权限默认不勾选）；应用的数据拒绝的降级要勾选「仍然安装」。「详情」里的「版本」列出保留的版本，可以切换或回滚。「应用仓库」管理仓库：检查更新、上传离线索引包、添加与删除仓库；设置的「通用」里有入口。

**创建实例**：在应用卡片上点「创建实例」。实例名可以留空（用应用名，被占用时依次加 `-2`、`-3`）；应用要存数据时选择存储；节点可以留给平台自动选择。可选的存储和节点由平台按创建时的同一套规则算好（`GET /api/v1/app-catalog/{name}/placement`）：不能用的写着原因，换存储后节点重新计算。名称不被接受时，原因显示在名称下方。创建后进入实例的页面。

**我的应用**：全部实例的表格：名称、应用、节点、存储和状态，可以搜索、按应用筛选（条件写在地址里）。名称打开实例的页面；每行的「⋮」只列平台允许的操作（实例的 `actions`）：详情（一个小抽屉，状态与入口，链接到实例页面）、打开、运行任务、启动或停止、重启和删除，删除在最后，停止、重启和删除都要确认。窄屏上每个实例显示为一张卡片。

**实例的页面**（`/apps/instances/<实例 ID>`）：顶部是应用图标、实例名和状态，有界面切换（应用有多个界面时）、「运行任务」（应用的任务）、「新标签页」、「全屏」和「⋮」（重启、停止、删除），窄屏上这些都收进「⋮」。下面几个页签，页签写在地址里（`?tab=`）：

- **应用**：嵌入的网页，占满页面剩下的高度。入口方式为 `path` 的实例直接在控制台同源的 `/app/<实例名>/` 下打开；`port` 的实例每次打开先取一张一次性 ticket。还没有入口端口时提示请管理员在 server 上开启应用入口端口；入口方式为 `none` 的应用没有这个页签。控制台给网页的地址加上 `lang`、`theme` 和 `tz` 三个提示参数（见[应用格式](../reference/app-format.md#控制台给页面的提示参数)）。
- **任务**：应用的任务，每个旁边有「运行」。
- **执行记录**：这个实例的任务执行：状态、任务、GPU（节点与卡）、结果（应用给出结论时的结论与要点）、创建者、创建时间和时长，点任务名打开它的页面。同一个[执行分组](#执行分组)的执行收在一行里，显示分组名和各状态的个数，展开列出组里的执行；组里还有没结束的执行时可以「停止整组」。
- **工作空间**（应用声明了平台 API 的 `workspaces` 时才有）：应用为这个实例创建的工作空间，见[工作空间](#工作空间)。
- **日志**：实例容器的日志。
- **设置**：网关地址与 key（可以显示和重置）、数据目录（可以到存储页浏览）、代码沙箱，「高级」里是节点上的端口和代数。

`/apps/open/<实例名>/<页面>` 按名字打开应用声明的页面：平台检查名字、页面和参数后跳到实例的页面并切到这个界面（见[打开应用的页面](#打开应用的页面)）。只有任务的应用的实例不运行容器，没有「应用」页签，也没有打开、启动、停止和重启。

**运行任务**：在实例页面的「运行任务」或「任务」页签打开表单。表单完全由平台给的选项生成：参数按类型显示（文本、整数、数值、是/否、选项），带应用写的中英文标题与说明；有默认值的参数不标必填，改过的可以「恢复默认」。节点列出能拿到实例数据的节点，不能执行的写着原因（包括没有任务支持的厂商的卡、显存不够）。卡默认是「节点上所有空闲卡」，也可以「按数量」，「指定卡」在高级里，列出所选节点的每张空闲卡（序号、型号、显存，任务用不了的写着原因）；卡由平台在占卡时按规则选，执行页显示实际拿到的卡。平台拒绝时，错误显示在对应的位置。能跨多个节点运行的任务（`nodes_max` 大于 1，见[跨多个节点运行](#跨多个节点运行)）用「节点」一栏按顺序列出各 rank，rank 0 是 master，每个 rank 选一个节点和它的卡。也可以在应用中心「详情」的任务旁点「运行」：应用只有一个实例时直接打开表单，有多个时先选实例。

**任务执行的页面**（`/tasks/job-runs/<ID>`）：状态、任务、实例、节点与卡、时间、创建者与分组（有时）、提交时的参数（折叠）、应用给出的结果（结论、要点和逐项检查）、跨节点执行各 rank 的表，以及占满剩下高度的日志，可以选看哪个 rank；「暂停滚动」只是不再跟到最新一行，日志照常接收。操作有「查看结果」（应用为这个任务声明了结果页时）、「再次执行」（用同样的参数打开表单）、「停止执行」（还没结束时，要确认）和「删除」（已结束时）。

## 安装应用

`POST /api/v1/app-catalog`，请求体 `{"compose": "<compose 文件全文>", "grants": ["gateway"]}`：

- 文件按[应用格式](../reference/app-format.md)检查，与 `gpuworks app lint` 用的是同一份检查。有问题时什么都不安装，返回 422 `APP_FILE_INVALID`，`problems` 列出每一处问题的位置（`path`、`line`、`column`）、稳定的码（如 `APP_SCHEMA_UNSUPPORTED`）、参数和英文说明。
- 应用以文件里的 `name` 安装；同名的、管理员导入的应用被替换。替换后内容有变化时，这个应用的每个实例都换一代（`generation` 加一），节点按新内容重建容器——改了文件就再导入一次，这是开发应用时的循环。响应的 `recreated_instances` 按名字列出换代的实例。
- 新内容要的东西，平台能自己给的就在同一个事务里给已有实例：新声明了 `web`、`gateway` 或 `calls` 而实例还没有对应的端口时，按创建实例的同一套规则在它的节点上分配网页端口或节点本地端点端口，`recreated_instances[].assigned` 写明给了什么（`web_port`、`endpoint_port`）；网关 key 每个实例创建时就有。平台给不了的就拒绝导入：新内容要存数据（`x-gpuworks.data`）而有实例创建时没选存储，返回 409 `APP_INSTANCES_LACK_STORAGE`，`instances` 列出每个缺存储的实例，什么都不安装——删除这些实例后选存储重建，或者保留原来的声明。去掉 `data`、`gateway`、`calls` 不需要什么，实例保留它已有的存储和端口。
- 内容没变的导入什么都不做，也不重启实例：响应带 `notice`（码 `APP_IMPORT_UNCHANGED`）和 `restart_instances`（重启会重建的实例）。节点上已有镜像的 tag 就不会重新拉取，所以同一个 tag 重建的镜像只有在实例重启后才会用上，而且只在本机已重建过的节点上；控制台的导入对话框据此提供「重启实例」。发给别人用的镜像每次构建都换 tag。
- `grants` 是你授予的权限，文件声明的需要授权的权限都要在里面（`console_origin` 除外），见[批准应用的权限](#批准应用的权限)。只有被授予 `console_origin`（常驻服务声明了 `web.base_path: true`）的应用，网页才会放在控制台同源的路径下（入口方式 `path`）；其他有网页的应用各用一个独立端口（入口方式 `port`）。入口方式由平台算出，不存储，见应用列表的 `entry_mode`。
- 内置应用（`source: builtin`）不能用文件替换，同名导入返回 409 `APP_BUILTIN`；它们经[应用仓库](#可安装的应用与应用仓库)换版本，或先卸载再导入你的版本。
- 文件写了 `x-gpuworks.requires.platform` 而本平台不满足时返回 409 `APP_NEEDS_NEWER_PLATFORM`，什么都不安装；版本的规则见[版本升级与回滚](#版本升级与回滚)。

`GET /api/v1/app-catalog` 列出已安装的应用：名称、中英文标题与说明、来源、权限及其授权（`capabilities`；`trusted` 已弃用，等于 `console_origin` 已授予）、是否有常驻服务、入口方式、需要的能力（模型网关、代码沙箱、数据存储）、它的任务及其参数、实例数、当前版本及其来处（`version`、`origin`、`repository`）、保留的版本数（`versions_kept`）和可用的更新（`update_available`）。`DELETE /api/v1/app-catalog/{name}` 卸载一个应用及其保留的版本；还有实例时返回 409 `APP_IN_USE`。

## 版本升级与回滚

应用在 compose 文件的 `x-gpuworks.version` 里写自己的版本（语义化版本，见[应用格式](../reference/app-format.md#版本)）。平台为每个已安装的应用保留版本：当前版本、实例在运行的版本、未结束的任务执行创建时的版本，以及最近安装的另外 5 个；每个版本是它的 compose 原文、摘要和来处（`builtin` 内嵌索引、`index` 某个仓库、`import` 手工导入）。

- **升级**就是安装更高的版本：导入新文件，或从仓库安装（`POST /api/v1/app-catalog/install`）。默认整个应用一起换：每个实例换一代、按新版本重建容器。新版本多声明的需要授权的权限要重新授予，预览的 `capabilities_added` 列出它们。
- **回滚**是再安装一个保留的版本：`POST /api/v1/app-catalog/{name}/rollback`，`{"version": "1.0.0"}` 或 `{"id": 7}`；不给 `grants` 时保留应用对这个版本声明的权限的授权，版本要的权限应用没被授予时返回 409 `APP_GRANTS_MISSING`，在 `grants` 里授予。`GET /api/v1/app-catalog/{name}/versions` 列出保留的版本，最近安装的在前。
- **降级**：当前版本声明了 `x-gpuworks.data.downgrade: refused` 时，换到比它低的版本（导入、安装或回滚）返回 409 `APP_DOWNGRADE_REFUSED`；请求里加 `"force": true` 照装，server 日志记一条带 `audit` 的行（谁、从哪个版本到哪个版本）。平台不转换数据，也从不动数据目录：回滚不回滚数据。
- **只换一个实例**：请求里加 `"instance": "<实例 ID>"`，只把这个实例换到这个版本，应用的当前版本和其他实例不动。实例共用应用的数据目录，所以当前版本与目标版本都要不存数据或都声明 `x-gpuworks.data.shared_across_versions: true`，否则返回 409 `APP_VERSION_PIN_REFUSED`；授权是应用的，目标版本要的授权超出应用已有的也被拒绝。之后整个应用的升级或回滚会把所有实例（包括这个）一起换。
- **任务执行**按创建时的内容运行：正在运行的照常结束；还没启动的按它创建时的版本启动；那个版本已不再保留时以 `APP_JOB_CONTENT_CHANGED` 失败。
- 没写版本的文件算「未标版本」：平台不判断升级还是降级（`changes.version.kind` 为 `unversioned`），也不提示更新。

## 可安装的应用与应用仓库

平台从[应用索引](../reference/app-index.md)读可安装的应用，索引来自三类仓库（`GET /api/v1/app-repositories`）：

- `builtin`：server 内嵌的索引，含平台发布时钉住的内置应用版本。验收测试（`acceptance`）与模型评测（`evalscope`）预装；模型微调（`finetune`）只列为可安装，需要的站点自己装（见[内嵌索引](../reference/app-index.md)的 `preinstall`）。
- `official`：官方仓库。「检查更新」（`POST /api/v1/app-repositories/official/refresh`）经发布渠道读它发布的索引包，与镜像目录、模板目录一样遵循代理与离线设置；离线站点用 `POST /api/v1/app-repositories/official/upload` 上传索引包（见[离线部署](deploy-offline.md#应用)）。
- 管理员添加的仓库：`POST /api/v1/app-repositories`，`{"name": "lab", "url": "https://apps.example.com/index.json"}`，经平台的出站代理读取（内网地址要在 `server.yaml` 的出站私有地址里放行）；`POST /api/v1/app-repositories/{name}/refresh` 再读一次，`DELETE` 删除仓库（从它装的应用照旧）。

读仓库只更新可安装的应用，从不安装或升级任何东西。索引与它列出的每个文件都先校验（摘要、格式、与 compose 文件一致），不通过时保留已有的索引并在仓库的 `error` 里记下原因；比已有序号低的索引不采用。`GET /api/v1/app-catalog/available` 列出各仓库提供的应用与版本、本平台能不能安装（不能时带原因，如 `APP_NEEDS_NEWER_PLATFORM`）以及平台给的动作（`install`、`upgrade`、`none`）。添加的仓库里的应用从不被自动授权，安装时和导入一样逐项批准。

安装或升级时，版本用到的镜像登记到镜像目录（系列 `app: <应用>`），在镜像页可见、按节点记录存在情况、按拉取规则拉取，也能预拉与传输；被应用实例或未结束的任务执行用着的镜像不会被目录删除。

### 内置应用

server 预装第一方应用 `acceptance`（验收测试：DCGM 诊断、GPU 烤机、显存拷贝带宽、节点内/经网卡/跨节点 NCCL、存储与 CPU/内存各是一个任务，页面以套件的方式一次对多个节点运行它们，见[验收套件](#验收套件)）与 `evalscope`（EvalScope 模型评测，见下文[示例](#打开实例的网页)）。它们的源码在单独的第一方应用仓库里；平台发布时把它们的一个版本钉在 `apps.lock` 里，作为内嵌索引编进 server。server 每次启动时按内嵌索引预装：来源 `builtin`、被授予它们声明的全部权限。平台升级带来新的内嵌版本时，把内置应用提升到这个版本（实例换一代、按新内容重建），管理员已经换到更高版本的不动；内嵌版本没变时什么都不做，管理员回滚到的版本也保持不动。管理员导入过同名应用时，内置应用不覆盖它，server 日志里记一条跳过。

内置应用没有实例时可以卸载；卸载后下次启动不再装回，要再装就在「可安装的应用」里从 `builtin` 安装。新版 server 不再自带某个内置应用时：它没有实例就被卸载；还有实例就保留下来，实例照常运行，删除全部实例后可以卸载。

有些第一方应用随平台内嵌但不预装（`apps.lock` 里写着 `"preinstall": false`，见[应用索引](../reference/app-index.md#内嵌快照与-appslock)），比如微调应用 `finetune`：新装与升级的 server 都不自动装它，它只出现在「可安装的应用」的 `builtin` 里；从那里装上后它就是内置应用，按上面的规则随平台升级、可以卸载。

内置应用的镜像（`gpuworks/app-acceptance:<版本>`、`gpuworks/app-evalscope:<版本>`）要能从节点拉取，拉取失败时实例或任务执行以 `APP_IMAGE_PULL_FAILED` 失败；离线环境请先在拉取设置里配置能拿到这些镜像的来源。

### 验收套件

`acceptance` 的页面（视图「套件」）一次对多个节点运行多项验收测试，称为一个**套件**：选一个预设（`quick` 约五分钟：DCGM 1 级、60 秒烤机、节点内 NCCL；`standard`：DCGM 2 级、十分钟烤机、拷贝带宽、节点内与经网卡的 NCCL、存储、CPU/内存，再在通过的节点之间跑跨节点 NCCL；`full`：更长的全部测试），或选「自定义」勾选测试；按需修改参数与阈值（表单的参数说明、默认值和范围与控制台的任务表单是同一份字典），勾选目标节点，点「开始套件」。

- 逐节点的测试在各节点上并行、在同一节点上依次运行，每次占用节点的全部空闲卡（存储与 CPU 测试不占卡）；某一步失败且设了「失败时停止该节点后续测试」时，该节点后续的测试跳过。跨节点的 `nccl-multi` 在所有逐节点测试结束后，于满足条件的节点（至少两个）之间运行，各节点卡数不同时按最少的对齐并在报告里注明。
- 卡被占用时（平台回 409）按退避重试，超过表单上的等待时间就在该节点跳过这一步。
- 一个套件是平台上的一个执行分组（分组名即套件 ID），「取消套件」整组取消；应用重启后从分组的执行状态继续未完成的套件，不会重复发起。
- 报告给出节点 × 测试矩阵、失败与警告清单（节点、宿主机卡号、检查项、测得值与阈值、代码，链接到应用的运行记录和控制台的任务执行页），每个节点按 GPU 列出全部检查，可导出 JSON 和可打印的自包含 HTML。其他应用经 `GET /api/suites`、`GET /api/suites/{id}` 读取套件。

预设是数据：应用首次启动时把 `presets.json` 复制到应用的数据目录，管理员可以编辑（例如按硬件类别设置 `MIN_BUSBW_GBS` 等阈值）。`dcgm-diag` 首次运行时从 NVIDIA 的软件源获取固定版本的 DCGM（其二进制许可不允许随镜像分发），离线环境需要用参数 `DCGM_REPO` 指向镜像源。`nccl-nic` 声明 `rdma: true`，需要 `rdma` 权限（容器得到节点的 RDMA 设备、不受限的锁定内存和 `IPC_LOCK`，不必特权），内置应用自动获得；节点没有 RDMA 设备时任务照常启动，由测试报告没有 RDMA 网卡。这个应用的任务都不以特权方式运行。各项测试、参数与判定见应用目录里的 `README.md`。

## 批准应用的权限

导入一个应用（或者导入它的新版本）就是批准它要的东西。平台从文件里读出应用声明的权限（完整列表与读法见[应用格式](../reference/app-format.md#权限)），其中需要授权的由你逐项授予，仅供了解的只是告诉你应用做什么：

| 权限 | 是什么 | 风险 |
|---|---|---|
| `console_origin` | 页面放在控制台同源的 `/app/<实例名>/` 下 | 页面的脚本能以当前登录的管理员身份调用控制台接口。不授予时应用改用独立的入口端口，照样能用 |
| `gateway` | 经网关调用已部署的模型 | 以创建实例的管理员身份调用模型、读该用户的批处理，产生用量 |
| `calls` | 调用其他应用实例声明的 API | 能读写其他应用经 API 公开的数据 |
| `sandbox` | 经受限的 Docker API 在节点上启动沙箱容器 | 在节点上运行任意镜像（有资源上限） |
| `platform.jobs` | 自己发起、取消本实例的任务执行 | 能在空闲卡上自动跑任务，占用 GPU |
| `privileged` | 以特权容器运行 | 容器能看到宿主机的全部设备、能改动宿主机：等于把这台主机交给应用 |
| `platform.workspaces` | 自己创建、启停本实例的工作空间 | 在空闲卡上长期运行任意镜像的容器、占用 GPU，端口经平台可达；能挂载你另外授予的存储路径 |
| `platform.deployments` | 部署平台模型，管理自己创建的部署 | 在空闲卡上运行推理服务、占用 GPU，经网关对外提供 |
| `platform.benchmarks` | 对部署发起性能压测 | 能向任何部署发送负载，影响正在服务的请求 |
| `platform.read` | 读取模型与部署的目录 | 应用的代码能看到整个平台的模型与部署的名称与状态 |
| `data`、`gpus`、`multi_node`、`host_network`、`api`、`pages` | 仅供了解：存数据、任务占卡、跨节点、主机网络、提供 API、提供页面 | 不需要批准 |

导入前先预览：`POST /api/v1/app-catalog/preview`，请求体 `{"compose": "<文件全文>"}`，什么都不改，返回文件的问题（同导入的）、应用的名称与标题、每个权限 `{name, risky, granted}`（`granted` 是同名已安装应用现在的授权），以及导入会带来的变化：是不是新应用、文件是否没变、`capabilities_added`（需要授权而现在没有授予的）、每个实例的结果 `effect`（`restart` 重建容器、`none`、`blocked` 缺 `lacks` 里的东西、导入会被拒绝）。控制台的导入对话框据此让你逐项勾选。

导入时在 `grants` 里列出你授予的权限名。文件声明的每个需要授权的权限都要授予，否则导入失败（409 `APP_GRANTS_MISSING`，`missing` 列出缺的）；只有 `console_origin` 可以不授予，这时应用用独立的入口端口。授权按应用记录，导入时整体替换成你这次授予且文件声明的那些。新版本多声明了需要授权的权限，就要重新授予；同一份文件换了授权（比如收回 `console_origin`）也算变化，实例换一代、按新的入口方式重建。随平台提供的内置应用由平台授予它声明的全部权限，升级带来的新权限也一样。

不改文件也能改授权：`PUT /api/v1/app-catalog/{name}/grants`，请求体 `{"grants": [...]}`，等于把平台存着的那份文件连同这些授权再导入一次，检查与结果都与导入相同（缺了需要授权的权限照样 409 `APP_GRANTS_MISSING`），所以实际能收回的只有 `console_origin`，其他的要收回就得导入一个不再声明它的版本。控制台在应用中心「详情」里的「修改授权」用它。

内置应用保留平台授予它的需要授权的权限，不能在这里改：请求里的 `grants` 要恰好是它现在被授予的那些，否则 409 `APP_BUILTIN_GRANTS_FIXED`。存储挂载授权（`storage_mounts`，见[授权与存储挂载](#授权与存储挂载)）因站点而异，内置与导入的应用都由管理员在这里改。控制台按目录里的 `grants_editable`、`storage_mounts_editable` 决定对话框里哪部分可以改：内置应用的权限只读列出，存储路径一组可以编辑。请求的每一部分都先校验再写：存储挂载授权被拒绝时，权限的改动也不生效。

平台在每一处都按授权放行：入口方式、模型网关、调用其他应用、沙箱、平台 API 和特权容器。声明了却没有授权的（例如从旧版本升级、文件读不出时只保留了 `console_origin`），对应的请求被拒绝，实例以 `APP_GRANT_MISSING` 失败，重新导入并授权即可。旧版本里的「信任」在升级时变成 `console_origin` 授权，应用声明的其他需要授权的权限一并授予（它们当初是管理员按旧规则安装的）。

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
| `GPUWORKS_BASE_PATH` | 入口方式为 `path` 时是 `/app/<实例名>`，否则是 `/` |
| `GPUWORKS_IDENTITY_SECRET` | 实例的身份密钥，用来校验 `X-GPUWorks-Identity` 头（见下文） |
| `GPUWORKS_GATEWAY_URL`、`OPENAI_BASE_URL` | `http://127.0.0.1:<网关端口>/v1` |
| `GPUWORKS_GATEWAY_KEY`、`OPENAI_API_KEY` | 实例的网关 key |
| `GPUWORKS_APP_DATA`、`GPUWORKS_INSTANCE_DATA` | 上面两个数据目录 |
| `GPUWORKS_APPS_URL`、`GPUWORKS_APPS_TOKEN` | 声明了 `calls: true` 时：`http://127.0.0.1:<网关端口>/apps` 与调用其他应用的 token（见[调用另一个应用](#调用另一个应用)） |

agent 另外设置节点的代理（`HTTP_PROXY` 等，`NO_PROXY` 总含回环地址）、`TZ`，以及有代码沙箱时的 `DOCKER_HOST`。

## 打开实例的网页

有网页的实例按入口方式打开，列表与详情里的 `entry_mode` 给出方式，`entry_path`、`entry_port` 给出地址。

**入口方式 `path`：控制台同源的 `/app/<实例名>/`。** 只有被授予 `console_origin`（常驻服务声明了 `web.base_path: true`）的应用用这种方式。实例以 `GPUWORKS_BASE_PATH=/app/<实例名>` 启动，自己在这个前缀下提供页面；平台原样转发路径，不去掉前缀。打开它要用控制台的登录会话（会话 cookie），这一版只对管理员开放：没登录的浏览器被带到登录页（`/login?next=<原路径>`），非管理员回 403。`/app/<实例名>` 会 308 到 `/app/<实例名>/`；实例没在运行时是一个简短的 503 页面。

**授予 `console_origin` 意味着什么。** 同源的页面与控制台共享一个源：它的脚本能以当前管理员的身份调用控制台的接口（浏览器会带上会话 cookie，HttpOnly 只挡住脚本读取 cookie 本身）。所以只有你信任它的代码时才授予 `console_origin`。平台转发时去掉了它能直接拿到的凭据：请求里的平台 cookie（会话 cookie 及所有 `gpuworks_` 开头的 cookie）和 `Authorization` 头不会到达应用；应用只能为自己的前缀设置 cookie（不带路径的补上 `/app/<实例名>/`，路径在前缀外、带 `Domain`、或与平台 cookie 同名的都丢弃），`Service-Worker-Allowed` 与 `Clear-Site-Data` 响应头被去掉。设计取舍见 [ADR 0145](../adr/0145-app-web-entries.md)。

**入口方式 `port`：每个实例一个入口端口、一个独立的源。** 没有被授予 `console_origin`、或不支持子路径的应用用这种方式，页面拿不到控制台的会话。入口端口池默认关闭，在 server.yaml 里用 `apps_listen` 打开（见[配置参考](../reference/configuration.md)），例如：

```yaml
apps_listen: ["0.0.0.0:28801-28810"]
```

每项是 `IP:端口` 或 `IP:起-止`，端口不小于 1024、合计至多 100 个，不能与 `listen` 用到的端口重复；改动后重启 server 生效。实例创建时从池里拿一个空闲端口，池满或没有开时实例没有入口端口（`entry_port` 为 0，控制台显示没有网页入口），等有端口空出来后打开它时再分配。控制台打开实例时调用 `POST /api/v1/app-instances/{id}/ticket`，得到带一次性票据的地址；浏览器访问它时，入口用票据换一个只属于这个端口的 cookie，并跳回去掉票据的地址。之后只要 cookie 有效、发起的登录会话还在、而且还是同一个管理员，就能访问；实例重建（换代）后要重新打开。入口端口需要从浏览器可达：有防火墙或反向代理时要一并放行。

**应用怎么知道是谁。** 两种方式下，平台转发的每个请求都带 `X-GPUWorks-Identity` 头，说明发起请求的账号，用实例自己的密钥（`GPUWORKS_IDENTITY_SECRET`）签名，有效 60 秒；浏览器自己带来的同名头会被替换。格式与校验方法见[应用格式](../reference/app-format.md#身份头)。

**示例：模型评测应用。** 内置应用 `evalscope`（源码在第一方应用仓库的 `evalscope/`）是一个完整的例子：常驻服务带两个界面（Eval Studio 与 EvalScope 原版界面）、模型网关、代码沙箱和数据目录，声明 `web.base_path: true`，作为内置应用被授予 `console_origin`，所以在 `/app/<实例名>/` 下打开（入口方式 `path`）；它没有任务，不需要 GPU。它在有 `GPUWORKS_IDENTITY_SECRET` 时对健康检查以外的每个请求校验身份头、拒绝跨源的写请求，并把生成的报告等 HTML 放在沙箱 CSP 下，避免它们在控制台的源里执行脚本。不经平台时在它的目录里 `docker compose up` 即可运行。

## 实例的状态

`GET /api/v1/app-instances` 与 `GET /api/v1/app-instances/{id}` 返回实例。`state` 是：

- `pending`：当前这一代还没有收到节点的报告；
- `jobs_only`：应用只有任务，实例不运行容器；
- `node_offline`：节点离线，实例留在原节点上（数据可能就在那里），节点回来后回到 `pending`；
- 节点报告的 `pulling`（拉镜像，`progress` 为 0 到 1）、`starting`、`running`、`stopped`、`failed`、`removing`。

`starting` 时 `step` 说明节点在做什么：`creating_container`（创建容器），或 `awaiting_health`（容器在运行，节点在网页端口的根上探测 `health_path`，不加子路径、不带身份头）。等待健康检查时 `probe` 是 `{port, path, status, error, hint}`：`status` 是最近一次回答的 HTTP 状态码，没有回答时 `error` 是连接错误的类别（`connection_refused`、`connection_reset`、`timeout`、`other`）；`hint` 是平台对它的解读，控制台据此提示：`identity`（401/403：健康检查路径要求身份，而探测不带身份）、`base_path`（404：健康检查只在子路径下回答）、`listen`（连接被拒：网页端口上没有监听，应用监听的端口或地址不对）、`slow`（超时）。

`failed` 时 `code` 是稳定的码，`message` 是英文细节：`APP_IMAGE_PULL_FAILED`、`APP_MOUNT_FAILED`、`APP_PORT_IN_USE`、`APP_START_FAILED`、`APP_UNHEALTHY`、`APP_RUNTIME_UNSUPPORTED` 由节点报告，运行时拒绝创建容器并说出原因时节点报告 `APP_GPU_DRIVER_MISMATCH`（NVIDIA 驱动库与已加载的内核模块版本不一致：重启节点或重新加载 nvidia 内核模块）、`APP_GPU_RUNTIME_MISSING`（NVIDIA 容器运行时缺失或无法初始化）、`APP_DISK_FULL`（磁盘满），`message` 是运行时自己的输出；`APP_SPEC_UNRESOLVED`（应用文件无法转换为节点要运行的内容）由平台设置。`APP_UNHEALTHY`（10 分钟内没通过健康检查）带着最后一次的 `probe`。单个实例的详情另有 `access`（网关地址与打码的 key）和 `data_dirs`（挂进容器的存储目录）。

失败的容器留在节点上，好让人读它的日志：节点在退避之后再试一次时、重启时会替换它，停止或删除实例时删除它。

### 实例日志

`GET /api/v1/app-instances/{id}/logs` 以 SSE 推送实例容器的日志：先是最后 200 行，然后继续跟随到容器退出，与任务执行的日志走同一条节点日志流。容器在节点上不存在时（还在拉镜像、没拉下来，或实例已停止）回 404 `APP_INSTANCE_LOGS_NONE`，控制台显示没有日志；节点读不到日志时回 503 `APP_INSTANCE_LOGS_UNAVAILABLE`；节点不在线回 503。控制台在实例详情的「日志」页签里显示它。

## 启动、停止、重启与删除

- `POST /api/v1/app-instances/{id}/stop`：停掉容器，实例保留端口、key 与数据。
- `POST /api/v1/app-instances/{id}/start`：启动；从停止状态启动是新的一代。
- `POST /api/v1/app-instances/{id}/restart`：重建容器（新的一代），停止的实例也会启动。新容器按节点上这个 tag 现在指向的镜像创建：在节点上同一个 tag 重建了镜像，重启后就用上它。
- `DELETE /api/v1/app-instances/{id}`：删除实例并吊销它的网关 key，通知节点删除容器；节点离线时，它回来后收到的完整期望状态里已没有这个实例，同样会删除容器。实例已结束的任务执行随之删除（连同它们的容器与日志）；还有没结束的任务执行时拒绝删除，返回 409 `APP_INSTANCE_HAS_ACTIVE_RUNS`，先取消它们。存储上的数据目录保留。

停止、重启实例不影响它的任务执行。

有应用实例的节点不能删除，返回 409 `NODE_DELETE_HAS_APPS`，先删除实例。

## 网关 key

每个实例有自己的网关 key，属于创建它的管理员，名字是 `app:<实例名>`，用量与请求记录按这个名字归属。它随实例管理：不出现在 API key 列表里，不能在那里吊销；只要还有实例，它也不算作「已配置的 key」，不会让原本无需 key 的网关开始要求 key。

- `POST /api/v1/app-instances/{id}/gateway-key/reveal` 返回明文 key。
- `POST /api/v1/app-instances/{id}/gateway-key/reset` 换一个新 key：旧 key 立即失效，容器以新 key 重建。

应用通过节点回环地址上的网关端口访问模型：agent 在那里监听，每个连接经 agent 与 server 之间的连接（有数据通道时走数据通道）送到 server 的 `/v1` 网关，与其他客户端一样按 key 鉴权，并且只认这个实例自己的 key、只认来自它所在节点的连接。

## 调用另一个应用

应用之间不直接通信。一个应用要用另一个应用的数据或功能时，调用对方实例声明的 API，请求经过平台：平台认出调用方是哪个实例，核对目标在运行、并声明了覆盖这个路径与方法的 API，再把请求原样转给目标（不解析请求体），并在 `X-GPUWorks-Identity` 头里签上调用方是谁。就像手机上一个应用经系统打开或调用另一个应用。设计取舍见 [ADR 0148](../adr/0148-apps-call-apps-through-the-platform.md)。

### 提供 API

在常驻服务的 `x-gpuworks.api` 里声明给其他应用的 API：名字、路径前缀、可选的方法与中英文标题（格式见[应用格式](../reference/app-format.md#api)）。只有落在声明的路径之下、方法也被接受的请求才会到达应用；应用其余的页面与接口，别的应用调不到。

请求到达时没有调用方的 `Authorization` 与 cookie（平台去掉它们），路径与查询串原样保留（入口方式 `path` 的实例在 `/app/<实例名>` 之下），带 `X-GPUWorks-Identity`：应用调用时载荷是 `{"sub":"app","app":"<调用方的应用>","ins_from":"<调用方实例>","ins":"<本实例>",...}`，管理员经 `/api/v1/apps/...` 调用时是这个账号。用 `GPUWORKS_IDENTITY_SECRET` 校验它（见[身份头](../reference/app-format.md#身份头)），据 `sub`、`app`、`ins_from` 决定给不给看。响应原样流式返回给调用方，只去掉 `Set-Cookie`。

### 调用

调用方的常驻服务写 `x-gpuworks.calls: true`，并把两个平台变量交给自己的进程：

```yaml
services:
  worker:
    image: example/flows:1
    environment:
      GPUWORKS_APPS_URL: ${GPUWORKS_APPS_URL:-}
      GPUWORKS_APPS_TOKEN: ${GPUWORKS_APPS_TOKEN:-}
    x-gpuworks:
      calls: true
```

`GPUWORKS_APPS_URL` 是节点回环地址上与模型网关同一个端点下的 `/apps`，`GPUWORKS_APPS_TOKEN` 是这个实例调用其他应用的 token。请求 `$GPUWORKS_APPS_URL/<目标实例名>/<API 路径>`，带 `Authorization: Bearer $GPUWORKS_APPS_TOKEN`。在调用方的容器里：

```bash
# What may be called: instances whose app declares an API or a page
curl -s -H "Authorization: Bearer $GPUWORKS_APPS_TOKEN" "$GPUWORKS_APPS_URL/"

# Call the API runs of the instance named acceptance
curl -s -H "Authorization: Bearer $GPUWORKS_APPS_TOKEN" "$GPUWORKS_APPS_URL/acceptance/api/runs"
```

目录 `GET $GPUWORKS_APPS_URL/` 返回 `{items:[{name, app, state, running, apis:[{name,path,methods,title,description}], pages:[{key,title,params,open_url}], open_url}], total}`（`title`、`description` 是应用写的 `{en, zh}`，没写说明时为空），只列应用声明了 API 或页面的实例，按名称排序，至多 1000 个；它在应用变化后至多每 2 秒重建一次，状态可能晚几秒。实例按名字寻址：名字由管理员在创建实例时决定，调用方应当把目标名做成自己的配置项，而不是写死。

`GPUWORKS_APPS_URL` 为空表示不在平台上运行（`docker compose up`），应用应当把调用其他应用的功能关掉，而不是报错。端点端口在创建实例时分配；应用后来才加上 `calls` 时，再导入（或安装、升级到这样的版本）在同一个事务里给已有实例分配端点端口，实例换代后就有这两个变量，不需要重建实例（见[安装应用](#安装应用)）。

### 出错时

调用失败时平台回 JSON `{"error": "<英文说明>", "code": "<码>", "params": {...}}`，按 `code` 判断，不要匹配文字：

| 状态 | 码 | 何时 | 调用方怎么做 |
|---|---|---|---|
| 401 | `APP_CALL_TOKEN_INVALID` | 没带 token，或不是这个实例当前这一代的 token | 实例重建后会拿到新 token，用环境里当前的值 |
| 403 | `APP_CALL_NOT_PERMITTED` | 调用方没有声明 `calls` | 改应用文件 |
| 404 | `APP_INSTANCE_NAME_UNKNOWN` | 没有这个名字的实例 | 目标可能还没创建或已删除：降级，不要反复重试 |
| 404 | `APP_CALL_API_NOT_OFFERED` | 目标没有声明覆盖这个路径的 API | 目标的版本不同：降级 |
| 405 | `APP_CALL_METHOD_NOT_ALLOWED` | API 不接受这个方法，`Allow` 头列出接受的 | 改调用 |
| 400 | `APP_CALL_PATH_INVALID` | 路径含编码的 `/` 或 `\`、空段、`.` 或 `..` 段 | 改调用 |
| 503 | `APP_CALL_NOT_RUNNING` | 目标没有在运行（`params.state`），带 `Retry-After` | 稍后重试，或降级 |
| 503 | `APP_CALL_UNAVAILABLE` | 目标节点的数据通道正在重连 | 稍后重试 |
| 502 | `APP_CALL_UPSTREAM_FAILED` | 目标的网页端口不应答 | 稍后重试 |
| 504 | `APP_CALL_UPSTREAM_TIMEOUT` | 目标 120 秒内没有发出响应头 | 让目标先应答、再流式返回 |
| 413 | `APP_CALL_BODY_TOO_LARGE` | 请求体超过 32 MiB | 分批，或把大文件放进数据目录 |
| 429 | `APP_CALL_BUSY` | 调用方已有 16 个调用在进行，带 `Retry-After` | 少并发 |
| 508 | `APP_CALL_LOOP` | 调用链已经过 4 次转发 | 检查调用是否成环 |

目标声明的 API 本身返回的状态与内容原样到达调用方，平台不改写。

### 限制

- 每个调用方（实例，或经 `/api/v1/apps` 调用的账号）同时至多 16 个在途调用；请求体至多 32 MiB；目标须在 120 秒内发出响应头，之后的响应体不限时、不缓冲，SSE 与 WebSocket 升级照常转发（升级后的连接一直占着一个在途名额）。
- 平台给转发的请求加 `X-GPUWorks-Call-Depth`（第一次转发为 1），带着这个头来的调用再加一；到 4 的调用被拒绝。应用在处理一个调用时又去调用别的应用，应当把收到的这个头原样带上，否则平台数不出成环的调用（在途上限仍然挡着）。
- 每个调用在 server 的日志里记一行 `app call`：调用方、目标、API 名、方法、状态、字节数与耗时，不记查询串、请求体与 token。
- 应用可以调用自己声明的 API，与调用别人一样经过平台。

### token

`GPUWORKS_APPS_TOKEN` 不存储，由 server 的 master key、实例 ID 与它的代数派生；它只能调用其他应用，不能访问 `/v1` 的模型，网关 key 也不能当作它用。实例换代（重启、从停止状态启动、导入新内容、重置网关 key）时 token 随之更换，旧的立即失效。怀疑 token 泄露时重启实例即可。和网关 key 一样，能读容器环境的人能拿到它，那本就是节点 root 的可达范围。

### 管理员与工具

管理员与工具可以经主 API 调用同样的 API：`/api/v1/apps/<实例名>/<路径>`，用控制台的登录会话或平台 token（只读 token 只能 GET、HEAD、OPTIONS），目录在 `GET /api/v1/apps`。规则与错误码同上，目标收到的身份是这个账号；因为响应在控制台的源上，平台另加 `Content-Security-Policy: sandbox`，它不能当作控制台的页面运行。见 [API 参考](../reference/api.md#apps应用)。

```bash
curl -s -H "Authorization: Bearer $GPUWORKS_TOKEN" "https://gpuworks.example.com/api/v1/apps/acceptance/api/runs"
```

## 编排多个应用

平台不提供工作流引擎：把几个应用和平台自带的推理串成一条流程（例如微调 → 登记模型 → 部署 → 压测 → 停止部署，并定时开始、定时保存检查点再暂停），由一个**编排应用**来做。第一方应用仓库的「编排中心」（`pipelines`）就是这样的应用：它保存流水线与运行，按 cron 定时，经平台[调用其他应用](#调用另一个应用)声明的 API（例如微调应用的 `/api/jobs`），经平台 API 部署模型、压测部署、读取模型与部署的目录。它只在你安装它的站点存在。

它要的权限：`calls`（调用其他应用）、`platform.deployments`、`platform.benchmarks`、`platform.read`（见[批准应用的权限](#批准应用的权限)）。它创建的部署与压测在控制台里照常可见，并记着是哪个实例创建的；它只能停止、删除自己创建的部署。接口见[应用的平台 API](../reference/app-platform-api.md#部署deployments)，设计见 [ADR 0155](../adr/0155-orchestration-is-an-app-over-the-platform-api.md)。

## 打开应用的页面

应用可以在常驻服务的 `x-gpuworks.web.pages` 里声明能带参数打开的页面（格式见[应用格式](../reference/app-format.md#webpages)），例如 acceptance 的 `run` 页面带参数 `id`。控制台用一个稳定的地址打开它：

```text
/apps/open/<instance name>/<page key>?<parameters>
/apps/open/<instance name>
```

控制台先请 server 解析（`GET /api/v1/app-instances/open/<实例名>/<页面>?<参数>`）：server 按应用的声明检查实例、页面与参数，补上默认值，返回页面在入口下的路径与编码好的查询串；控制台再像打开实例的界面一样把页面嵌进来。不带页面时打开实例的默认界面。实例不存在、页面不存在、参数不对时，控制台显示原因、码与回到应用页的链接；实例没在运行时提示先启动它。

其他应用经目录拿到每个页面的 `open_url`（参数接在查询串里），可以在自己的页面上放链接。入口方式为 `path` 的应用与控制台同源，嵌在控制台里时用相对地址加 `target="_top"` 就能让整个控制台打开那个页面：

```html
<a href="/apps/open/acceptance/run?id=20261201T101500Z-0a1b2c3d" target="_top">Open the run</a>
```

入口方式为 `port` 的应用在另一个源上，相对地址会指向它自己的入口端口；这一版它拿不到控制台的地址，只能把 `open_url` 显示出来。

## 运行任务

任务是应用里运行到结束的服务（见[应用格式](../reference/app-format.md#常驻服务与任务)）。管理员对一个实例发起一次**任务执行**：平台在选定节点的空闲 GPU 上建一个容器运行它一次，结果是它的退出码。任务执行属于这个实例，用这个实例的数据目录——`${GPUWORKS_APP_DATA}`、`${GPUWORKS_INSTANCE_DATA}` 与常驻服务绑定的是同一个目录，所以任务写进去的结果由应用自己的页面展示。平台记录退出码、日志和任务写的[结果文件](#状态与结果)。

### 选节点与卡

`GET /api/v1/app-instances/{id}/job-options?job=<任务名>` 返回表单要的一切，都由平台算好：

- `job`：任务与它的参数（与应用列表里的一样）；
- `gpus_min`、`gpus_optional`、`gpus_default`：一次执行（每个 rank）至少拿几张卡，能不能一张都不拿，以及表单开始时选哪些卡（`all_idle` 全部空闲卡，卡可选的任务为 `none` 一张不选）。`gpus.min` 为 0 的任务卡是可选的：表单列出空闲卡供选择，不选也能发起，没有 GPU 的节点同样能执行；
- `nodes`：能拿到实例数据的每个节点——应用不存数据时是所有在线节点，实例数据在本地存储上时只有实例所在的节点，在共享存储上时是存储在其上就绪且可写的节点。每个节点给出它的空闲卡（`index`、型号 `name`、`memory_bytes`）；不能执行时 `eligible` 为 `false`，`reason` 说明原因：`offline`（节点离线）、`agent`（节点的 agent 不能运行任务，升级它）、`storage`（实例的存储在该节点上没有就绪）、`local`（实例数据在另一个节点的本地存储上）、`cards`（空闲卡少于任务的 `gpus.min`）。

**空闲卡**是任务唯一能用的卡：属于这个节点、能接受工作（健康、没有被运维停用）、没有平台之外的进程在用，也没有任何实例占着它（醒着或休眠的都算）、没有别的任务执行占着它。任务独占它的卡，不抢占任何部署，也不和推理共享。

### 发起

`POST /api/v1/app-instances/{id}/job-runs`，请求体 `{"job": "burn", "params": {"DURATION": "600"}, "node_uuid": "", "gpu_indexes": [0, 1]}`，成功返回 201 和这次任务执行：

- `params` 按名字给参数，值一律是字符串；没给的取声明的默认值。平台按任务的声明检查每个值（类型、`min`/`max`、`enum` 选项、必填），并拒绝没有声明的名字；有问题时返回 422 `APP_JOB_PARAMS_INVALID`，`problems` 逐条列出 `path`（`params.<名字>`）和码（`APP_PARAM_VALUE`、`APP_PARAM_VALUE_RANGE`、`APP_PARAM_VALUE_OPTION`、`APP_PARAM_REQUIRED`、`APP_PARAM_UNKNOWN`）。
- `node_uuid` 省略时用实例所在的节点；节点不能执行时返回 409 `APP_JOB_NODE_INELIGIBLE`，`reason` 同上。
- `gpu_indexes` 是该节点上要用的卡，至少 `gpus.min` 张、不能重复（否则 400 `APP_JOB_GPUS_INVALID`）；卡可选的任务可以给 `[]`（只用 CPU，不占卡、不注入设备），也可以给要用的卡。卡在提交的那一刻、在占用它们的同一个事务里再检查一次：已不空闲时返回 409 `APP_JOB_CARD_BUSY`，参数里有卡号和原因（`instance`、`job`、`foreign`、`unusable`、`missing`）。同时对同一张卡的两个请求只有一个成功。
- `wait: {"timeout_seconds": N}`（1–86400）让卡现在拿不到的执行等卡，而不是返回 409，见下面的[等卡](#等卡)。
- 任务有模型参数时，值是模型 ID，见[模型作为输入](#模型作为输入)。
- 声明了 `gateway`、`calls` 或 `platform` 的任务，每次执行在节点上得到自己的节点本地端点（模型网关、调用应用、平台 API），节点的 agent 要支持（否则 409 `APP_JOB_NODE_INELIGIBLE`，`reason` `agent`）。端点在节点的回环地址上，所以这样的任务总在主机网络里运行，不论文件写没写 `network: host`；它的权限清单里因此有 `host_network`。

任务执行占着的卡，推理放置看不到；任务执行一结束（成功、失败、取消），卡立即释放。

### 按规则选卡、厂商与显存

发起时可以不指名卡，而用 `gpus` 给一条规则，在占卡的同一个事务里从当时空闲的卡中选（不会出现先读后占的竞争）：`{"rule": "all_idle"}` 拿这个节点上任务能用的全部空闲卡（至少 `gpus.min` 张），`{"rule": "count", "count": N}` 拿编号最小的 N 张。`gpus` 与 `gpu_indexes` 同时给回 400 `APP_JOB_GPUS_INVALID`；空闲卡不够回 409 `APP_JOB_CARDS_SHORT`。跨节点执行时每个 rank 在自己的节点上选，然后照常要求各 rank 卡数相同（`APP_JOB_RANK_GPUS_MISMATCH` 指出哪个 rank）；`{"rule": "all_idle", "equalize": true}` 把每个 rank 截到最少的那个数（保留编号小的）。卡忙时不带 `wait` 的请求照样 409；带 `wait` 的等卡。执行显示实际拿到的卡。

任务可以在 `x-gpuworks.job.gpus` 里写 `vendors`（只用这些厂商的卡）和 `min_memory_gib`（每张卡至少的显存）。发起表单把不合要求的卡标为不可用（`reason` 为 `vendor` 或 `memory`），没有可用卡的节点也写着这两个原因；指名这样的卡回 409 `APP_JOB_CARD_INELIGIBLE`，规则会跳过它们。

### 等卡

发起时带 `"wait": {"timeout_seconds": 3600}`，卡现在拿不到（被占、空闲卡不够）的执行以状态 `waiting` 存下来，什么都不占、不发给节点；平台在卡可能被释放时（任务执行结束、推理实例变化）和每 15 秒，按创建顺序为等待中的执行占卡，占到后执行变成 `pending` 并照常运行。

- **先到先得，按卡算。** 更早等待的执行要的卡，之后的请求（带不带 `wait` 都一样）都拿不到（`APP_JOB_CARD_BUSY`，`reason` `queued`）；要别的卡的执行不受影响。指名卡的执行要的是那几张卡，按规则选卡的执行要的是它节点上的每一张卡；`all_idle` 不等全部卡空闲，有任务的 `gpus.min` 张空闲就占下当时空闲的全部。
- **推理不等任务。** 等卡不是预留：部署可以拿走等待中的执行想要的空闲卡，没有优先级，也不抢占任何东西。
- **期限与上限。** 到期还没拿到卡以 `APP_JOB_WAIT_TIMEOUT` 失败；每个实例至多 32 个、全平台至多 1000 个等待中的执行（再多回 409 `APP_JOB_WAIT_LIMIT`）。等待中的执行可以随时取消，立即结束。
- **看得见。** 执行的 `waiting_since`、`wait_deadline` 和 `wait_reason`（码与卡、节点，例如被别的任务执行占着，或排在更早的执行后面）说明它在等什么；发起表单的 `wait` 给出界限和现在等待的个数。

### 进度

任务运行时可以把进度写进 `$GPUWORKS_PROGRESS_FILE`（[进度文件](../reference/app-format.md#进度文件)：做到第几步、一共几步、估计还要多久、一句话和至多 8 个指标）。节点在文件变了时读它（至多每 5 秒一次），平台只保留每个 rank 最近的一份，在执行的 `progress_detail` 与 `ranks[].progress_detail` 里给出；完整的曲线请应用自己保存。`progress` 字段仍然只是拉镜像的进度。

### 模型作为输入

任务的 `type: model` 参数让表单选一个平台模型（`job-options` 的 `model_params` 列出可选的模型）。平台把模型的目录只读挂进容器的 `/gpuworks/models/<参数名>`，并设置 `<参数名>`、`<参数名>_PATH`、`<参数名>_NAME`。每个 rank 的节点都必须已经能读到模型的文件（节点的本地存储，或节点挂着的共享存储），判断方式与部署相同；读不到时回 409 `APP_JOB_MODEL_NOT_PRESENT`。**任务执行不下载模型**：先在模型页把模型下载或复制到要运行的节点上。发起表单带上 `?model=<参数>:<ID>` 时，读不到这个模型的节点标为不可执行（`reason` `model`）。执行的 `models` 记录用了哪个模型。

### 模型作为输出

声明了 `x-gpuworks.platform: [models]` 并被授予 `platform.models` 的应用（常驻服务或任务），可以经平台 API 把自己数据目录里的一个目录登记为平台模型（见[登记模型](../reference/app-format.md#登记模型)），例如训练任务结束前登记它的输出目录。模型出现在控制台的模型列表里，可以像别的模型一样部署；它记着登记它的实例和任务执行。应用可以列出、删除自己登记的模型（目录里的文件不动，有部署在用时不能删），删不了别人的。

### 执行分组

发起时可以带 `group`（`[a-z0-9][a-z0-9_-]{0,62}`）把几次执行归为实例的一个执行分组：列表可以按 `?group=` 和 `?state=` 筛选，`GET /api/v1/app-instances/{id}/job-run-groups/{group}` 给出分组概况（各状态的个数、没结束的个数、最早与最晚的创建时间、最后的结束时间），`POST .../job-run-groups/{group}/cancel` 在一个事务里取消组里所有没结束的执行。平台不给组里的执行排先后：先后、预设和「全部运行」是应用自己的事。保留按整组算：一个实例保留最新的 200 个已结束执行，跨过这个数的那一组整组保留，有执行没结束的组不删，总数超过 2000 时从最旧的已结束分组整组删起，所以应用读回一个分组时不会只剩一部分。

### 应用自己发起的执行

声明了 `x-gpuworks.platform: [jobs]` 并被授予 `platform.jobs` 的应用，可以经平台 API 为自己的实例发起、列出、取消执行（见[应用格式](../reference/app-format.md#平台-api)）。这些执行与控制台发起的一样出现在列表里，`created_via` 为 `app`；应用转交了用户身份时 `created_by` 是那个用户，否则为 null——除非执行所在分组的第一个执行（7 天内、同一个实例经平台 API 发起）带了用户，这时记为那个用户；控制台发起的是 `console` 与当前登录的用户。一个实例经平台 API 发起、还没结束的执行至多 64 个。

### 跨多个节点运行

声明了 `x-gpuworks.job.nodes`（`max` 大于 1，见[应用格式](../reference/app-format.md#多节点任务)）的任务可以在几个节点上同时运行一次：每个节点一个容器，叫一个 **rank**，rank 0 是 master。只能在平台上这样运行；不经平台时 `docker compose run` 只跑单节点。

- **表单**：`job-options` 另给出 `nodes_min`、`nodes_max`，以及 `network_groups`——能一起运行的节点分组：同在一个计算网络上的节点一组（`network-<id>`），管理网可承载计算流量的节点一组（`management`）。每个节点的 `network_groups` 列出它所在的分组，`multi_node_reason` 说明它为什么不能做 rank（`agent`：agent 太旧，升级它；`vendor`：卡的厂商不支持多节点任务，目前只有 NVIDIA 支持；只用 CPU 的任务不受厂商限制）。一次执行的节点都从同一个分组里选。
- **发起**：请求体用 `ranks: [{"node_uuid": ..., "gpu_indexes": [...]}, ...]` 代替 `node_uuid` 与 `gpu_indexes`，第 i 项是 rank i。每个 rank 在自己的节点上（不能两个 rank 同一节点），卡数相同（否则 400 `APP_JOB_RANK_GPUS_MISMATCH`），rank 数在 `nodes_min` 到 `nodes_max` 之间（否则 400 `APP_JOB_RANKS_INVALID`）。所有 rank 的卡在**一个事务**里一起占：任何一张已不空闲，一张也不占（409 `APP_JOB_CARD_BUSY`，参数里有 `rank`）。
- **网络**：平台用多节点推理部署的同一套规则选 rank 之间的网络：所有节点在同一个计算网络上就用它，否则在管理网可承载计算流量时用管理网，都不行回 409 `APP_JOB_COMPUTE_GROUP`；网络不能承载卡的集合通信时回 409（`COMPUTE_NETWORK_*`，与部署相同）。每个 rank 得到 `NNODES`、`NODE_RANK`、`NODE_ADDR`（它在这个网络上的地址）、`MASTER_ADDR`（rank 0 的地址）和 `MASTER_PORT`（平台在 rank 0 的节点上从应用端口范围里为这次执行留的端口，执行结束即释放），以及选这个网络的 `NCCL_SOCKET_IFNAME` 等变量；主机 RDMA 网络上容器还得到 `/dev/infiniband`、不限 memlock 与 `IPC_LOCK`。
- **启动**：每个节点先拉镜像，拉好后 rank 报告 `ready` 并等待；所有 rank 都 `ready` 后平台让它们同时创建容器。这样 NCCL 用 `MASTER_ADDR:MASTER_PORT` 引导时，各 rank 相隔只有几秒，不会因一个节点拉镜像慢而让其他 rank 连接 rank 0 超时。30 分钟内没有全部 rank 开始运行，最早一个没运行的 rank 以 `APP_JOB_START_TIMEOUT` 失败，其余 rank 被取消。
- **结束**：所有 rank 都运行过，执行才是 `running`；所有 rank 都结束，执行才结束——全部退出 0 为 `succeeded`。任何一个 rank 失败（非零退出、节点丢失、拉不到镜像……），其余 rank 被取消（SIGTERM、宽限期、SIGKILL），执行在它们结束后以那个 rank 的失败结束，`failure.params.rank` 指出是哪个 rank。所有 rank 的卡在执行结束时一起释放。
- **结果**：`ranks` 列出每个 rank 的节点、卡、状态、退出码与失败。`nccl-tests` 这类工具只在 rank 0 打印结果表，日志默认读 rank 0。

### 状态与结果

`GET /api/v1/app-instances/{id}/job-runs` 按时间倒序列出实例的任务执行（`?limit=` 1–200，默认 50；`?before=<任务执行 ID>` 取下一页），`GET /api/v1/app-job-runs/{id}` 返回一个。`state` 是：

| 状态 | 含义 |
|---|---|
| `waiting` | 带等待发起，在等卡，什么都不占（见[等卡](#等卡)） |
| `pending` | 节点还没有接手（节点离线时一直停在这里） |
| `pulling` | 节点在拉镜像，`progress` 为 0 到 1 |
| `running` | 容器在运行，`started_at` 是第一次看到它运行的时间 |
| `canceling` | 已要求取消，节点正在停它 |
| `succeeded` | 退出码为 0 |
| `failed` | 失败，`failure` 给出码、参数与英文说明 |
| `canceled` | 被取消，`exit_code` 是容器的退出码（被 SIGTERM 结束通常是 143，被杀是 137） |

`exit_code` 在容器退出前为 `null`。`failed` 的码：`APP_JOB_EXITED`（非零退出，参数 `exit_code`）、`APP_JOB_OOM_KILLED`（内存超限被杀）、`APP_IMAGE_PULL_FAILED`、`APP_MOUNT_FAILED`、`APP_JOB_DEVICES_FAILED`（节点无法分配卡）、`APP_JOB_START_FAILED`（运行时无法创建容器）、`APP_GPU_DRIVER_MISMATCH`、`APP_GPU_RUNTIME_MISSING`、`APP_DISK_FULL`、`APP_PORT_IN_USE`（运行时无法创建容器并说出了原因，同实例）、`APP_JOB_CONTAINER_LOST`（容器在看到退出码之前消失）、`APP_JOB_NODE_LOST`（节点离线超过 10 分钟或被删除，参数 `node`）、`APP_JOB_CONTENT_CHANGED`（还没启动时应用被重新导入且内容有变）、`APP_JOB_WAIT_TIMEOUT`（等卡到期）、`APP_JOB_MODEL_MOUNT_FAILED`（节点上模型目录不在了）、`APP_JOB_ENDPOINT_FAILED`（节点打不开执行的端点），跨节点执行还有 `APP_JOB_START_TIMEOUT`（见上）。`params` 是这次用的全部参数值（含默认值），`image` 与 `content_digest`（当时 compose 文件的 sha256）说明运行的是什么。`cancelable`、`deletable` 由平台给出，控制台据此显示操作。

详细的结果留在应用的数据目录里，由应用自己的页面展示；平台记录退出码、日志和下面的结构化结果。任务声明了 `x-gpuworks.job.result_page` 时，每个任务执行带 `result_url`——控制台里展示这一次执行的页面 `/apps/open/<实例名>/<页面>?<参数>=<任务执行 ID>`，控制台的「查看结果」直接打开它；没有时为空串，「查看结果」打开实例。

**结构化结果。** 任务可以在退出前写一个[结果文件](../reference/app-format.md#结果文件)：结论（`pass`、`warn`、`fail`）、一个最值得看的数（headline）和逐项检查（关于节点、某张卡或链路，带码、参数和测量值）。执行的 `result` 显示它（跨节点执行显示各 rank 最差的结论与 rank 0 的 headline，各 rank 的在 `ranks[].result`），列表里只带结论与 headline。文件不合格时执行照样按退出码结束，`result_warnings` 里有 `APP_JOB_RESULT_INVALID` 说明哪里不对；结论与退出码不一致时照原样记录并标为 `consistent: false`，成败仍以退出码为准。`GET /api/v1/nodes/{uuid}/job-results` 按卡列出这个节点最近的检查（跨应用），节点页用它显示每张卡最近一次验收的结果。

### 日志

`GET /api/v1/app-job-runs/{id}/logs` 以 SSE 推送容器日志（跨节点执行用 `?rank=N` 选 rank，默认 rank 0；执行没有这个 rank 回 404 `APP_JOB_RANK_NOT_FOUND`）：先是最后 200 行，运行中则继续跟随到容器退出。它与实例日志走同一条节点日志流。容器退出后，节点把它日志的最后 10 MiB 存进 agent 的状态目录，然后删掉容器（退出的容器会钉住旧镜像，让节点的镜像清不掉）；之后同一个路由读存下的日志（最后 200 行），回答与原来相同，直到任务执行被删除或被保留规则淘汰，存下的日志随之删除。容器在节点上不存在、也没有存下的日志时（从未创建，例如镜像拉取失败）回 404 `APP_JOB_LOGS_NONE`，控制台显示没有日志；节点读不到日志时回 503 `APP_JOB_LOGS_UNAVAILABLE`。

### 取消与删除

- `POST /api/v1/app-job-runs/{id}/cancel`：要求取消。节点向容器发 SIGTERM，等任务声明的宽限期（`cancel_grace_seconds`，默认 30 秒，执行上显示）后 SIGKILL，任务执行以 `canceled` 结束；等待中的执行立即取消；跨节点执行取消所有 rank，全部结束后才结束。重复取消没有副作用；已结束的任务执行原样返回。节点还没接手（离线、或 agent 不能运行任务）时立即取消；跨节点执行中节点从未接手、现在也接不了的 rank 立即结束。
- `DELETE /api/v1/app-job-runs/{id}`：删除已结束的任务执行，节点删掉它的容器（如果还在）与存下的日志。没结束的返回 409 `APP_JOB_RUN_ACTIVE`，先取消。

每个实例最多保留最近 200 个已结束的任务执行，发起新的时更早的连同容器一起删除。

### 节点离线、重启与重新导入

- 节点离线时任务执行不迁移。节点 10 分钟内回来，任务照常结束并上报；超过 10 分钟没回来（或节点被删除），任务执行以 `APP_JOB_NODE_LOST` 失败并释放卡；跨节点执行中是那个 rank 以 `APP_JOB_NODE_LOST` 失败，其余 rank 被取消，执行随后失败并释放所有 rank 的卡。server 自己重启时，这 10 分钟从它重新开始观察算起。
- agent 重启后按容器名（`gwjob-<任务执行 ID>`，跨节点执行的 rank 为 `gwjob-<任务执行 ID>-r<rank>`，所以一台主机上的两个逻辑节点能各跑同一个执行的一个 rank）认回它的任务：还在运行的接着等它结束，已经退出的上报退出码；容器已经在存下日志后删掉的，上报存下的结局；一个已经建过容器的任务执行找不到容器、也没有存下的结局时以 `APP_JOB_CONTAINER_LOST` 失败。同一个任务执行在节点上只建一次容器，绝不悄悄重跑。
- 重新导入应用或换版本不影响已经在运行的任务执行；还没启动的（包括在等卡的）按它创建时的版本启动，那个版本已不再保留时以 `APP_JOB_CONTENT_CHANGED` 失败，请重新发起。

## 工作空间

声明了平台 API `workspaces` 并被授予 `platform.workspaces` 的应用（例如「算力容器」这类应用）可以为它的实例创建**工作空间**：在一个节点上长期运行的容器，镜像由应用（或它的用户）选，运行时独占整卡，停止时保留文件。平台只提供机制，界面、模板和策略在应用里；没有安装这样的应用的站点看不到任何工作空间。接口的完整参考见[应用的平台 API：工作空间](../reference/app-platform-api.md#工作空间workspaces)，设计见 [ADR 0154](../adr/0154-workspaces-are-a-platform-mechanism-apps-drive.md)。这一版只有管理员能使用；每个工作空间记下了为谁创建，以后按用户划分时用得上。

### 授权与存储挂载

导入或「修改授权」时勾选 `platform.workspaces`（内置的 workspaces 应用已由平台授予）。工作空间总能挂载实例与应用自己的数据目录和平台模型；要让它挂载存储上的其他目录（共享数据集、用户主目录），在同一个请求里给出存储挂载授权 `storage_mounts`：存储、前缀和是否只读，见[应用格式：存储挂载授权](../reference/app-format.md#存储挂载授权)。应用请求的挂载不在授权之内时被拒绝（`WORKSPACE_MOUNT_INVALID`，`reason` `not_granted`）；节点挂载前解析符号链接，指到授权之外的路径同样失败。授权留空前缀即整个存储，但平台在存储上保留的部分总不在授权之内：存储根、`.gpuworks/` 目录（其他应用的数据也在这里）和模型目录（含模型目录的目录也不行），要用模型请按模型挂载（`reason` `path_reserved`；授予时前缀落在这些路径里同样被拒绝）。节点同样拒绝绑定存储根与 `.gpuworks` 路径，也不经过符号链接或 `..` 走到别处。

收窄或移除授权时，正在运行的工作空间继续运行，但每次启动（含重启、保留挂载的重建）都按当时的授权检查挂载：不再允许的启动被拒绝（409 `WORKSPACE_MOUNT_REVOKED`，说明是哪个挂载、为什么），工作空间保持停止并显示这个原因；去掉这个挂载重建，或重新授权后再启动。保存授权时，「修改授权」对话框列出受影响的已有工作空间（server 在返回的 `ungranted_workspaces` 里算好）。存储被应用的实例、工作空间使用，或有应用被授予了它上面的存储挂载时，不能删除（`STORAGE_IN_USE` 分别列出它们）：先删掉或迁走它们，并在「修改授权」里移除这些授权。

控制台里，导入对话框（文件声明了 `platform.workspaces` 时，在预览的权限下面）和应用详情的「修改授权」对话框都有「工作区可挂载的存储路径」一组：每行从存储列表选一个存储，填存储内的路径前缀（留空即整个存储），用开关决定是否只读，可以添加、移除行；「修改授权」打开时列出当前的授权，导入一个已安装应用的新文件时也从它当前的授权开始。只有改过这一组才会随请求发出 `storage_mounts`（整体替换），没改就保留原来的授权；把行全部移除再保存会清空授权。控制台不做校验，没选存储的行也照样发出：server 逐行检查，有问题时什么也不写（`APP_STORAGE_GRANT_INVALID`），对话框在这一组上方说明有几处要改，并把每处的原因（例如「第 1 条存储挂载没有选存储」）显示在对应那一行的存储或路径下面；改动任意一行后标注消失。

### 管理员查看与操作

不用打开应用，管理员在实例页面的「工作空间」页签就能看到这个实例的全部工作空间：状态（失败或等卡时写着码的说明，最近一次快照的结果）、名称、节点（节点断开时标「不可达」）、占着的卡（停止时是上次的卡）、镜像、端口、为谁创建（经应用创建的另有标注）和创建时间。每行的「⋮」只列平台允许的操作（工作空间的 `actions`）：

- **打开 \<端口\>**：每个 http 端口一项，在新标签页里经入口端口打开（需要 server.yaml 配置 `apps_listen`，见[打开实例的网页](#打开实例的网页)）。
- **终端**：在新标签页里打开工作空间容器里的终端（平台按工作空间自己找到节点与容器）。
- **连接命令**：平台算好的 SSH 与端口转发命令，以及容器里的平台变量。
- **启动**、**不带 GPU 启动**、**重启**、**保存为镜像**、**停止**、**删除**：停止和删除先说明会保留与丢掉什么，保存为镜像要填镜像名。

工作空间也出现在节点的「占用」页签与调度中心的 GPU 热力图里：它占着的卡标为「应用工作空间占用」，提示里写着工作空间、应用与实例。管理 API：`GET /api/v1/app-instances/{id}/workspaces`，以及 `/api/v1/app-workspaces/{id}` 下的查看、修改、`stop`、`start`、`restart`、`snapshot`、`logs`、`stats`、`ports/{name}/open`、`terminal`、`tunnel/{name}` 和删除，见[管理 API](../reference/api.md#工作空间)。

### 停止、删除与重建

| 操作 | 丢什么 | 保留什么 |
|---|---|---|
| 停止 | 进程 | 容器与挂载之外写入的文件、挂载上的数据；卡释放 |
| 删除 | 容器与挂载之外写入的所有文件 | 挂载上的数据 |
| 重建（只有应用能发起，要明确写 `discard_changes`） | 容器与挂载之外写入的所有文件 | 挂载上的数据 |

停止就释放卡，再次启动时卡可能已经被部署、任务或别的工作空间占了：这时可以不带 GPU 启动，或让应用带等待重试。启动时拿到的卡与上次不同，节点会先把停止的容器提交成本地镜像、用新卡重新创建（「重新绑定」），文件都在，时间与写入的数据量成正比。已经创建过的容器在节点上被人删掉时，工作空间以 `WORKSPACE_CONTAINER_LOST` 失败，平台不会再建一个。有工作空间的实例不能删除（`APP_INSTANCE_HAS_WORKSPACES`），有工作空间的节点不能删除（`NODE_HAS_WORKSPACES`），除非强制删除节点：这时那些工作空间以 `WORKSPACE_NODE_LOST` 失败、不再占卡与端口，记录保留 7 天让应用得知（只能删除），它们的容器留在那台机器上。

### 用 SSH 连接

tcp 端口不在节点上对外开放，而是经平台的隧道：`gpuworks workspace proxy` 把标准输入输出接到 `wss://<server>/api/v1/app-workspaces/<ID>/tunnel/<端口名>`，可以直接作为 SSH 的 `ProxyCommand`（见 [CLI 参考](../reference/cli.md#gpuworks-workspace)）。需要管理员的一个读写[平台 API 令牌](../reference/api.md#platform-tokens平台-api-令牌)（`gwp_` 开头，在「API 令牌」页创建；只读令牌被拒绝，应用实例的平台令牌也不行），放在环境变量 `GPUWORKS_TOKEN` 里，命令里不写它；镜像里要有 sshd 并监听工作空间声明的 tcp 端口（例如名为 `ssh` 的 22 端口）。工作空间的「连接命令」给出现成的命令：

```bash
export GPUWORKS_TOKEN=gwp_xxxxxxxxxxxxxxxxxxxxxxxx
ssh -o ProxyCommand='gpuworks workspace proxy --server https://gpuworks.example.com:8800 ws-3f2a9c0d1e4b ssh' root@ws-3f2a9c0d1e4b
```

写进 `~/.ssh/config` 后用 `ssh alice-dev` 即可（`scp`、`rsync`、VS Code Remote-SSH 同样可用）：

```text
Host alice-dev
    HostName ws-3f2a9c0d1e4b
    User root
    ProxyCommand gpuworks workspace proxy --server https://gpuworks.example.com:8800 ws-3f2a9c0d1e4b ssh
    ServerAliveInterval 60
```

不写 `--token` 时命令读 `GPUWORKS_TOKEN`，不写 `--server` 时读 `GPUWORKS_SERVER`。`HostName` 只是给 known_hosts 用的名字，连接走隧道。其他 tcp 端口用 `gpuworks workspace forward <ID> <端口名> [本地端口]` 转发到本机的 `127.0.0.1`。每个工作空间同时至多 8 条隧道，30 分钟没有数据的连接会被关闭，每条连接记一行审计日志。

### 快照

「保存为镜像」（或应用的 `snapshot` 请求）把工作空间的容器提交成它所在节点上的镜像 `gpuworks.local/workspace-snapshot:<ID>-<序号>`：挂载的路径不在镜像里，运行中的容器在提交时短暂暂停。镜像大小默认不能超过 50 GiB，超过时不保存（`WORKSPACE_SNAPSHOT_TOO_LARGE`）：把大文件放在挂载上，镜像就不会越存越大。快照登记在镜像目录里（来源 `snapshot`，「被谁使用」把用它的工作空间算进去），可以用镜像同步传到别的节点，不用时删除；它从不推送到任何镜像仓库。快照正在进行时列在任务中心的平台操作里。
