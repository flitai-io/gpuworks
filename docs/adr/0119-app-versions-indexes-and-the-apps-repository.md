# ADR 0119: 应用有版本，从应用索引安装与升级；第一方应用在自己的仓库里，平台内嵌一份钉住的快照

日期：2026-12-02 · 状态：已接受；修订 [ADR 0071](0071-installable-extensions.md) 决策 4 与 [ADR 0111](0111-apps-as-installed-compose-files.md) 决策 1 里内置应用的规则

## 背景

到 ADR 0118 为止，一个应用就是 `apps` 表里的一份 compose 文件：再导入就整份替换，旧内容不留；内置应用（`acceptance`、`evalscope`）的 compose 文件用 `go:embed` 编进 server，源码就在平台仓库的 `apps/` 下，平台的测试直接解析它们。这留下四个问题：

- 没有版本。管理员看不出装的是哪一版，也回不去：替换之后旧文件就没了，而它无法从任何现有数据推出来。
- 没有「可安装的应用」。平台只知道已经装上的，新版本要管理员自己拿到文件再导入；离线站点更没有办法。
- 等待中的任务执行在应用被再次导入后失败（`APP_JOB_CONTENT_CHANGED`），哪怕旧内容本可以照常启动。
- 第一方应用和平台绑在一个仓库、一个发布节奏里，应用之间还共用代码（`apps/internal/runkit`、`apptest`），应用测试直接依赖平台的 `internal/appspec`。

产品负责人已决定：平台与应用分开，第一方应用也不放在平台仓库；所有第一方应用放在一个单独的公开仓库，彼此独立（除了小的、显式引用的库不共享代码），各自构建、测试、发布；不用 git submodule，而是独立仓库 + 带版本的应用索引 + 平台发布时内嵌一份钉住的快照（离线站点用）。签名与发布者身份、多租户以后再说。权限按应用声明、逐项批准（ADR 0117），升级多出需要授权的权限要重新批准。

ADR 0071 决策 4 写的是「云厂商驱动与第三方应用用同一种格式」（插件包 `.gwpkg`）。产品负责人现在决定：插件与应用是两种格式，应用就是 compose 文件。

## 决策

1. **应用是 compose 文件，不是插件包。** 修订 ADR 0071 决策 4：插件包 `.gwpkg` 只用于插件（云厂商驱动等 server 侧扩展）；应用——第一方的与第三方的——都是带 `x-gpuworks` 扩展的 compose 文件（ADR 0111），不经插件包、不跑在 server 里。两者的安装、权限、索引各是各的：插件索引是签名的信封（`pkg/extapi`），应用索引借它的形状（按应用列版本、版本带要求与文件摘要、`serial` 只增），不借签名。

2. **版本写在文件里。** `x-gpuworks.version` 是语义化版本（SemVer 2.0.0，加引号）；手工导入的文件可以不写，进索引的必须写。`x-gpuworks.requires: {platform: ">=26.12"}` 是对平台版本的要求，键放在 `requires` 下，不会和服务上的 `x-gpuworks.platform: [jobs]` 混淆。平台版本取 server 自己的版本串（`internal/version.Version`）开头的 `年.月[.补丁]`（`v26.12.0`、`v26.12.0-5-gabc`、`v26.12.0-rc.1` 都读作 26.12.0）；读不出发行号的开发构建满足一切要求。要求是逗号连接的比较（`>=`、`>`、`<=`、`<`、`=`），都成立才算满足。不满足时导入、预览、安装都回 409 `APP_NEEDS_NEWER_PLATFORM`，什么都不装。`x-gpuworks.data` 另有 `downgrade: allowed|refused`（默认 `allowed`）与 `shared_across_versions: bool`（默认 false）。lint 码 `APP_VERSION_INVALID`、`APP_REQUIRES_PLATFORM`、`APP_DATA_DOWNGRADE`。

3. **平台保留应用的版本。** 新表 `app_versions`（迁移 267）：每个应用每份不同的文件一行——版本号、compose 原文、sha256、来处（`builtin` 内嵌索引、`index` 某个仓库、`import` 手工导入）与仓库名、最近一次成为当前版本的时间。`apps.compose` 移进这张表、原列删除，compose 原文仍是一列文本（`store_text_columns` 不变）；`apps.current_version_id` 指向当前版本，`app_instances.version_id` 记着每个实例运行的版本。保留当前版本、实例在运行的版本、未结束的任务执行创建时的版本（按摘要），以及最近安装的另外 5 个；其余在下一次安装时删掉。这是新增的持久化事实：被替换的文件无法从别处推出。

4. **一切安装走同一条路。** 导入文件、安装仓库里的版本、回滚到保留的版本、启动时预装内嵌索引，都经同一个安装函数：lint；平台版本要求；授权（ADR 0117 的检查，多出的需要授权的权限要重新授予，预览照旧给出 `capabilities_added`）；降级检查——当前版本声明了 `downgrade: refused`、新版本更低时回 409 `APP_DOWNGRADE_REFUSED`，`force` 照装并在 server 日志写一条 `audit` 行（谁、从哪版到哪版）；然后换上新内容，实例换一代、按新内容重建容器。默认整个应用一起换；只换一个实例要求当前与目标版本都没有数据或都声明 `shared_across_versions: true`（实例共用 `GPUWORKS_APP_DATA`），否则 409 `APP_VERSION_PIN_REFUSED`；单个实例换版本不改应用的授权，目标版本要的授权超出应用已有的就拒绝。平台从不动数据目录：降级不转换数据，回滚不回滚数据。

5. **任务执行按它创建时的内容运行。** 正在运行的执行本来就按摘要认回；等待中的执行改为按摘要找保留的版本、用它启动，不再因应用被再次导入而失败；只有那个版本已不保留时才以 `APP_JOB_CONTENT_CHANGED` 结束。

6. **应用索引。** 一个仓库发布 `index.json`（`format: 1`、`serial`、`generated_at`、按名排序的应用，每个应用按新到旧列版本：版本号、schema、`requires`、compose 文件的路径与 sha256、镜像及其副本地址、声明的权限、中英文更新说明、发布时间）与它旁边的 compose 文件；装成一个 tar（或 tar.gz）就是索引包。读者先校验结构，再逐个校验文件摘要、用 lint 检查 compose 文件、核对索引写的与文件一致；包里不许有链接、`..`、绝对路径或重复成员，大小与文件数有上限。`gpuworks app index build DIR` 从一个目录里的应用目录生成索引（`--base` 接着上一次发布的索引，已发布的版本不可换内容），`gpuworks app index verify` 校验目录或包。格式见 [应用索引](../reference/app-index.md)。

7. **四个来源。** （1）内嵌快照：server 二进制里的 `internal/server/appsnapshot/index`，由仓库根目录的 `apps.lock`（来源、应用仓库的提交、索引序号、每个应用的版本与 compose 摘要）钉住，`make apps-snapshot APPS_REPO=../gpuworks-apps` 从应用仓库的检出重新生成两者，测试核对快照与锁一致；生成的文件提交进仓库，构建不联网，与内嵌的镜像目录、模板目录同一个做法。（2）官方仓库：发布渠道的签名索引新增 `app_index`（索引包），管理员点「检查更新」时经渠道读取，与目录一样遵循站点的代理与离线设置，从不自动升级。（3）离线上传：设置/应用中心上传索引包作为官方仓库的索引。（4）管理员按 `index.json` 地址添加的仓库：经平台的出站客户端（代理与私有地址设置）读取，里面的应用从不自动授权、标明来源。校验通过的索引按包的摘要存在 server 的数据目录下，`app_repositories` 记着摘要、序号与上次失败的码；比已有序号低的索引不采用（`APP_INDEX_SERIAL_OLDER`）。读仓库只更新「可安装的应用」，不装、不升级任何东西。

8. **内置应用从内嵌索引预装。** 修订 ADR 0111 决策 1 中内置应用的规则：拥有 store 的 server 每次启动按内嵌索引预装，授予它们声明的全部权限；内嵌的版本变了（平台升级）时把内置应用提升到该版本，管理员已经换到更高版本的不动，同一个内嵌版本的再次启动不动管理员的选择（回滚了就留在回滚的版本）；`app_builtins` 记着上次预装的版本与是否被卸载。内置应用不能被手工导入的文件替换（`APP_BUILTIN`），但可以经仓库换版本、回滚；没有实例时可以卸载，卸载后下次启动不再装回，从内嵌仓库再装一次即恢复为内置应用。内嵌索引不再列出的内置应用照旧：有实例时保留，没有时卸载。

9. **镜像登记进镜像目录。** 安装或升级时，版本的每个镜像以 `custom` 来源、`app` 用途登记到镜像目录（系列 `app: <应用>`，副本地址是应用的 `image_sources`），于是出现在镜像页、按节点记录存在情况、按拉取规则拉取、能预拉与传输；目录里已有的镜像（官方、社区或其他自定义）不动。`ImageReferenceCounts` 现在也数应用实例（按其版本文件里的镜像）与未结束的任务执行，被应用用着的镜像不会被目录删除。

10. **第一方应用在自己的仓库。** `acceptance`、`evalscope`、`examples/hello` 移到一个单独的仓库（本地准备为 `gpuworks-apps`，不保留历史），每个应用一个目录，自带 README、Dockerfile、带版本的 compose 文件、测试与许可声明；应用之间不共享代码目录，Go 的身份校验与结果写入库成为该仓库里的独立模块 `sdk/go`，应用按模块路径显式依赖（暂以 `replace` 指向仓库内路径，与 `pkg/extapi` 的做法相同，打 tag 后改为按版本）。身份头的黄金向量与结果文件的 JSON Schema 是平台的契约，留在平台（`internal/server/appentry/testdata/identity_golden.json`、`docs/reference/app-result.schema.json`），应用仓库存一份副本并按钉住的平台提交核对校验和；平台的读法 `internal/appspec` 也作为测试用的副本放进 `sdk/go/appspec`。应用仓库的 CI 草稿按改动的应用用钉住的平台二进制 lint、跑测试、构建镜像，打 tag 时发布镜像与索引的步骤写好但关着。平台仓库里 `scripts/apps-repo/extract.sh` 从仍有 `apps/` 的检出重新生成那个仓库的目录树，可以在验收应用的改写合入后重跑。平台删除 `apps/`，集成测试从内嵌快照读内置应用；`make check-architecture` 拦住 `apps/` 回来。

## 取舍

- compose 原文移表而不是加一列：版本是新事实，但文件仍只需一份原文；当前版本也只是其中一行，避免两处存同一份文件。
- 版本按文件摘要去重：同一份文件再次安装（回滚、重新导入）复用那一行，任务执行按摘要找内容，不需要另外记版本号。
- 只保留有限的版本：旧版本在不被实例或执行引用后可以删掉，库不随升级无限增长；需要更早的版本时从仓库重新安装。
- 单个实例换版本只在数据跨版本共享时允许：实例共用应用的数据目录，否则一个实例的新版本可能写坏其他实例读的数据。
- 降级只靠应用声明拒绝、管理员可以强制：平台不认识数据格式，只能把应用作者的判断传给管理员。
- 不签名：先把格式、来源与升级语义定下来；索引经渠道下发时由渠道的签名保护，添加的仓库靠 HTTPS 与管理员的选择，这一点写明。
- 快照提交进平台仓库而不是构建时下载：构建与测试不依赖网络或应用仓库，代价是升级内置应用要一次 `make apps-snapshot` 的提交。

## 没有做的

- 索引签名与发布者身份；多租户。
- 应用之间的依赖解析（一个应用要求另一个应用的某个版本）。
- 自动升级：平台从不在读到新版本后自己装。
- 数据回滚或数据迁移：数据目录永远不被平台改动。
- 镜像的摘要与大小：索引可以写，`app index build` 不去查 registry。
- 多台 server 时，各 server 只在自己读过或收到上传时才有某个仓库的索引包，没有时列为 `APP_REPOSITORY_NOT_CACHED`。

## 后果

- 控制台的应用中心多了「可安装的应用」、版本对话框（回滚）与应用仓库对话框；设置里有入口。
- 新路由：`GET /api/v1/app-catalog/available`、`POST /api/v1/app-catalog/install`、`GET /api/v1/app-catalog/{name}/versions`、`POST /api/v1/app-catalog/{name}/rollback`、`/api/v1/app-repositories` 的列出、添加、删除、`{name}/refresh` 与 `official/upload`；目录项多了 `version`、`origin`、`repository`、`versions_kept`、`update_available`。
- 第一方应用的源码、测试与镜像构建不再在平台仓库里跑；平台只核对内嵌快照与锁一致。
