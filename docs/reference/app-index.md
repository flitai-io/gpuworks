# 应用索引

应用仓库用一份 `index.json` 发布它提供的应用与版本，每个版本的 compose 文件放在它旁边，按 sha256 核对。平台从三处读索引：server 内嵌的（仓库 `builtin`，内置应用从它预装），官方仓库（`official`，经发布渠道的「检查更新」或上传的索引包），以及管理员按地址添加的仓库。怎么安装、升级与回滚见[运行应用](../how-to/run-apps.md#版本升级与回滚)，设计依据见 [ADR 0151](../adr/0151-app-versions-indexes-and-the-apps-repository.md)。机器可读的结构是 [app-index.schema.json](app-index.schema.json)。

## 目录布局

```text
index.json
<应用>/<版本>/compose.yaml
<应用>/icon.svg            可选
```

`gpuworks app index build` 写的就是这个布局。路径都相对 `index.json`，只能是干净的相对路径：不以 `/` 开头，不含 `..`、`.`、空段、反斜杠或控制字符，至多 256 字节，不能是 `index.json` 本身。

## index.json

```json
{
  "format": 1,
  "serial": 3,
  "generated_at": "2026-12-01T08:00:00Z",
  "apps": [
    {
      "name": "hello",
      "title": {"en": "Hello", "zh": "你好"},
      "description": {"en": "The example app", "zh": "示例应用"},
      "icon": {"path": "hello/icon.svg", "sha256": "…"},
      "versions": [
        {
          "version": "0.3.0",
          "schema": 2,
          "requires": {"platform": ">=26.12"},
          "compose": {"path": "hello/0.3.0/compose.yaml", "sha256": "…"},
          "images": [{"ref": "gpuworks/app-example-hello:0.3.0", "sources": []}],
          "capabilities": ["gpus", "api", "pages"],
          "changelog": {"en": "Adds the run page.", "zh": "加上执行页面。"},
          "released_at": "2026-12-01T08:00:00Z"
        }
      ]
    }
  ]
}
```

| 字段 | 含义 |
|---|---|
| `format` | 必填，`1`。其他值报 `APP_INDEX_FORMAT`，不按别的格式猜着读 |
| `serial` | 仓库每发布一次就增大；平台不采用比已有序号低的索引（`APP_INDEX_SERIAL_OLDER`） |
| `generated_at` | 生成时间（RFC 3339） |
| `apps` | 必填（空仓库写 `[]`），按 `name` 排序，同名不能出现两次，至多 512 个 |
| `apps[].name` | 应用名，与 compose 文件的 `name` 一致 |
| `apps[].title`、`description` | `{en, zh}`，两种语言都要有；取自最新版本的文件 |
| `apps[].icon` | 可选，图标文件（SVG 或 PNG，至多 256 KiB）的 `{path, sha256}` |
| `apps[].versions` | 新的在前，按语义化版本排序，同一版本不能出现两次，至多 64 个 |
| `version` | 语义化版本，等于文件的 `x-gpuworks.version` |
| `schema` | 文件的 `x-gpuworks.schema`；平台读不了的版本列为不可安装（`APP_INDEX_SCHEMA_UNSUPPORTED`） |
| `requires.platform` | 文件的 `x-gpuworks.requires.platform`，没有时省略 |
| `compose` | compose 文件的 `{path, sha256}`（至多 1 MiB） |
| `images` | 服务用到的镜像，按服务顺序各一次：`ref`，可选的 `digest`（`sha256:<64 位十六进制>`）与 `size_bytes`，`sources` 是文件的 `image_sources` 里指向这个镜像的那些地址（仓库路径与标签相同，见[镜像的其他拉取地址](app-format.md#镜像的其他拉取地址)），没有时为空列表 |
| `capabilities` | 文件声明的[权限](app-format.md#权限)名，按平台的顺序 |
| `changelog` | 这个版本的更新说明 `{en, zh}`，可以为空 |
| `released_at` | 发布时间 |

平台先校验结构，再对每个版本读文件、核对 sha256（`APP_INDEX_CHECKSUM`；文件缺失 `APP_INDEX_FILE_MISSING`）、用 `gpuworks app lint` 的同一份检查读 compose 文件（`APP_INDEX_COMPOSE_INVALID`），并要求索引写的名称、版本、schema、`requires`、权限与镜像就是文件里的（`APP_INDEX_COMPOSE_MISMATCH`）。版本的 `requires.platform` 不允许本平台时，这个版本列为不可安装（`APP_NEEDS_NEWER_PLATFORM`）。

## 索引包

把上面的目录装进一个 tar（可以 gzip 压缩）就是索引包，`index.json` 在根上：

```bash
gpuworks app index build ./apps --out ./index --bundle apps-index.tar.gz
# 或者对已有的目录：
tar -C ./index -czf apps-index.tar.gz .
```

包里只能有普通文件和目录：链接、设备、重复的成员报 `APP_INDEX_BUNDLE`，不干净的路径报 `APP_INDEX_PATH`；解开后至多 4096 个文件、64 MiB，单个文件至多 4 MiB（`APP_INDEX_LIMIT`）。离线站点在应用中心的「应用仓库」里上传它，作为官方仓库的索引。

## 生成与校验

```bash
gpuworks app index build DIR --out OUT [--base INDEX] [--only APP,...] [--serial N] [--bundle FILE]
gpuworks app index verify INDEX
```

`build` 在 `DIR` 下找每个含 `compose.yaml` 的目录（一个应用一个目录，不再往里找；跳过隐藏目录与 `data`、`node_modules`、`vendor`、`testdata`），按 `gpuworks app lint` 检查，要求写了 `x-gpuworks.version`。应用目录里可选的 `release.json`（`{"changelog": {"en", "zh"}, "released_at"}`）给出更新说明与发布时间，`icon.svg` 或 `icon.png` 是图标。`--base` 是上一次发布的索引（目录或索引包）：新索引保留它的全部版本，序号加一；同一个版本换了内容会被拒绝（`APP_INDEX_VERSION_DUPLICATE`），所以改了文件就要换版本号。设置了 `SOURCE_DATE_EPOCH` 时用它作生成时间，同一份输入得到同样的输出。

`verify` 读一个索引目录或索引包，按上面的规则逐项校验；通过时退出 0，不通过 1，读不了 2。

## 内嵌快照与 apps.lock

server 内嵌一份索引（`internal/server/appsnapshot/index`），只含每个内置应用的一个版本，由平台仓库根目录的 `apps.lock` 钉住：

```json
{
  "index": "gpuworks-app-references",
  "source": "<应用仓库的提交>",
  "serial": 1,
  "apps": [
    {"name": "acceptance", "version": "0.4.0", "compose_sha256": "…", "preinstall": true},
    {"name": "evalscope", "version": "1.0.0", "compose_sha256": "…", "preinstall": true},
    {"name": "finetune", "version": "0.1.0", "compose_sha256": "…", "preinstall": false}
  ]
}
```

`make apps-snapshot APPS_REPO=../gpuworks-app-references` 从应用仓库的检出按锁里的应用名重新生成快照与锁（取检出里的版本），`go run ./scripts/appsnapshot -index <URL、目录或索引包>` 改从已发布的索引按锁取版本、核对摘要。生成的文件提交进仓库，构建不联网；`internal/server/appsnapshot` 的测试核对快照与锁一致。

重新生成是可复现的：同一份检出与锁生成逐字节相同的文件。锁已记着索引名时沿用它（检出所在的目录叫什么都不影响，例如名字不同的 worktree），锁里没有时才取检出目录的名字；索引与检出新增的版本盖检出最后一次提交的时间，而当前快照里已有、compose 摘要相同的版本（同一应用、同一版本、同一 sha256）保留原来的 `released_at`。

`preinstall` 决定拥有 store 的 server 是否自己装这个应用（ADR 0151 修订）：

- `true`：内置应用，新装的 server 启动时预装，平台升级时提升到内嵌的版本（规则见 [运行应用](../how-to/run-apps.md)）。
- `false`：只在内嵌仓库 `builtin` 里列为可安装（`GET /api/v1/app-catalog/available` 中 `installed: null`、`action: "install"`），新装与升级都不自动装。管理员从内嵌仓库装上后它就是内置应用，之后和其他内置应用一样随平台升级、可以卸载。
- 不写读作 `true`，所以在这个字段之前写的锁照旧预装每个应用；`make apps-snapshot` 为每个应用写出它。

已经预装过、后来改为 `false` 的应用不会被卸载；管理员卸载的内置应用不会被装回。

生成时锁被原样复制进快照（`internal/server/appsnapshot/index/apps.lock`），server 从这份副本读 `preinstall`，`index.json` 的格式不变；快照测试要求副本与根目录的锁一致。

要内嵌一个新应用，在 `apps.lock` 的 `apps` 里按名字顺序手工加一项，只写名字与是否预装，例如 `{"name": "finetune", "preinstall": false}`，然后对含有它的应用仓库检出运行 `make apps-snapshot`：生成器取检出里该应用的最新版本，补上 `version` 与 `compose_sha256`。注意 `make apps-snapshot` 带 `-update`，锁里的每个应用都会取检出里的最新版本。
