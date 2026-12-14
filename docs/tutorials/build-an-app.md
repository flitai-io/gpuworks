# 构建并打包你的第一个应用

**适用场景**：你有一个工具（脚本、Web 服务、测试程序），想把它做成 GPUWorks 的应用：在控制台里打开它的页面，在空闲的 GPU 上运行它的任务。

**前置条件**：会写 Dockerfile 和 compose 文件，写过一点 Web 后端；有一个能登录的 GPUWorks 控制台，至少一个使用 Docker 运行时的节点。

**目标**：从零做出示例应用 `hello`，先用 `docker compose` 在本机运行，再检查、导入、打开，并在平台上运行它的任务；分清哪些是普通的 compose、哪些是平台加上的东西。

做完的应用在第一方应用仓库（gpuworks-app-references）的 `examples/hello`：一个只用 Go 标准库的 `main.go`、一个 `Dockerfile`、一个 `compose.yaml`。下文每一步都在你自己的目录里改出它的一部分，最后和那里的对照。示例的测试在应用仓库里跑，并核对本教程引用的片段就是它的文件。

## 开始之前

| 你需要 | 说明 |
|---|---|
| Docker 与 Compose v2 | `docker compose version` 能运行；构建在容器里完成，本机不需要装 Go |
| `gpuworks` 命令 | 发布包里的 server 二进制，只用它的 `gpuworks app lint`，不需要连 server |
| GPUWorks 控制台 | 管理员账号；至少一个在线节点，agent 使用 Docker 运行时（应用不在主机进程运行时上运行） |
| 一张空闲 GPU | 第 6 步在平台上运行任务时用；本机运行任务不需要 GPU |
| 平台 token（可选） | 用 API 代替控制台时，在控制台「API 令牌」页创建一个读写令牌，放进环境变量 `GPUWORKS_TOKEN` |

下文用 `https://gpuworks.example.com` 代表你的控制台地址，操作时换成自己的。

## 应用是什么

应用是一个目录：一份标准的 compose 文件，加上它用到的镜像。不经过平台，`docker compose up` 就能运行它，像一个普通的 compose 项目；装到平台上，平台读文件里的 `x-gpuworks` 扩展，给它开网页入口、分配数据目录、在空闲 GPU 上运行它的任务、让它访问已部署的模型。应用和平台之间只有环境变量、挂载的目录和 HTTP，应用不链接平台的任何代码，就像手机上的应用和操作系统。

![应用由 compose 文件和镜像组成；平台提供网页入口、数据目录、任务的 GPU、模型网关和应用之间的调用；同一份文件不经平台时每个平台变量取默认值](../assets/app-anatomy-zh.svg)

| | 普通 compose | 平台加上的 |
|---|---|---|
| 文件 | `services`、`image`、`command`、`environment`、`volumes`、`profiles` | 顶层与服务上的 `x-gpuworks` |
| 端口与网络 | `ports` 发布到本机 | 主机网络，平台分配端口，`ports` 被忽略 |
| 镜像 | `build` 在本机构建 | 只拉取 `image`，`build` 被忽略 |
| 数据 | `./data` | 存储上的应用目录与实例目录 |
| GPU | 设备声明（`deploy.resources...`） | 调度器按 `x-gpuworks.job.gpus` 独占分配空闲卡，设备声明被忽略 |
| 谁在访问 | 没有身份 | 每个请求带签名的 `X-GPUWorks-Identity` |

## 第 1 步：一个最小的网页应用

新建一个目录，把示例的程序和 Dockerfile 拷进来（先克隆第一方应用仓库 gpuworks-app-references，或从它的网页下载这四个文件；也可以照下文各步自己写出来）：

```bash
mkdir hello && cd hello
cp <gpuworks-app-references checkout>/examples/hello/{main.go,platform.go,Dockerfile,.dockerignore} .
```

`main.go` 与 `platform.go`（调用平台 API 的部分，见后文）编译成一个二进制、两个角色：`hello serve` 是网页，`hello job` 是任务。它只从环境变量读配置，每个变量都有默认值，所以不设任何变量也能运行。`Dockerfile` 在 Go 镜像里编译，再把静态二进制放进空镜像：

```dockerfile
FROM golang:1.26.11-bookworm AS build
WORKDIR /src
COPY main.go platform.go ./
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /hello main.go platform.go

FROM scratch
COPY --from=build /hello /hello
CMD ["/hello", "serve"]
```

再写一个最小的 `compose.yaml`。除了顶层的 `x-gpuworks`（格式版本 `schema: 2` 和中英文标题、说明，平台的应用列表显示它们），它就是普通的 compose：

```yaml
name: hello
x-gpuworks:
  schema: 2
  title:
    en: "Hello app"
    zh: "Hello 示例应用"
  description:
    en: "The example app of the app tutorial."
    zh: "应用教程的示例应用。"
services:
  web:
    image: gpuworks/app-example-hello:0.2.0
    build: .
    command: ["/hello", "serve"]
    ports:
      - "8080:8080"
```

构建并启动：

```bash
docker compose build
docker compose up -d
curl -s http://127.0.0.1:8080/healthz
```

```text
 Image gpuworks/app-example-hello:0.2.0 Built
 Container hello-web-1 Started
ok
```

浏览器打开 <http://127.0.0.1:8080/>，页面写着 `Signed in: nobody: not on the platform, so no identity to trust` 和 `No runs yet`：还没有平台，也还没有任务。`docker compose down` 停掉它。

## 第 2 步：让它适配平台

在平台上，应用的容器跑在节点的主机网络里，端口由平台分配；网页可能被放在控制台的子路径下；每个请求带一个签了名的身份头。程序从四个平台变量知道这些，compose 文件把它们交给进程。把 `web` 服务改成：

```yaml
  web:
    image: gpuworks/app-example-hello:0.2.0
    build: .
    command: ["/hello", "serve"]
    environment:
      GPUWORKS_WEB_HOST: ${GPUWORKS_WEB_HOST:-0.0.0.0}
      GPUWORKS_WEB_PORT: ${GPUWORKS_WEB_PORT:-8080}
      GPUWORKS_BASE_PATH: ${GPUWORKS_BASE_PATH:-/}
      GPUWORKS_IDENTITY_SECRET: ${GPUWORKS_IDENTITY_SECRET:-}
    ports:
      - "127.0.0.1:${GPUWORKS_WEB_PORT:-8080}:${GPUWORKS_WEB_PORT:-8080}"
    x-gpuworks:
      web:
        health_path: /healthz
        base_path: true
```

- `x-gpuworks.web` 说明这个服务有网页：平台用 HTTP GET `health_path` 判断它起来了没有，`base_path: true` 表示网页能挂在子路径下（第 4 步）。
- **每个平台变量都要带默认值**（`${GPUWORKS_WEB_PORT:-8080}`）。平台总是代入自己的值；不经平台时 compose 用默认值，同一份文件才能直接 `docker compose up`。默认值也是你本机测试时的取值：监听所有地址、8080 端口、根路径、身份密钥为空。
- `ports` 只为不经平台时把端口发布到本机，平台忽略它；所以它只能是上面这一种写法，两侧是同一个带默认值的端口变量。

格式由 `gpuworks app lint` 检查，它和平台导入时用的是同一份检查，不需要 server。故意写错两处——端口变量不带默认值、`ports` 写成固定端口——看它怎么说：

```bash
gpuworks app lint .
```

```text
compose.yaml:17:26: services.web.environment.GPUWORKS_WEB_PORT: APP_PLATFORM_DEFAULT_MISSING: ${GPUWORKS_WEB_PORT} needs a default, as in ${GPUWORKS_WEB_PORT:-...}, so plain `docker compose up` runs the file
compose.yaml:21:9: services.web.ports[0]: APP_PORTS_SHAPE: "8080:8080" is not the accepted form; on the platform the containers use the host network and ports is ignored, it only publishes the web port under plain compose: write exactly one entry "${GPUWORKS_WEB_PORT:-8080}:${GPUWORKS_WEB_PORT:-8080}", optionally prefixed with "127.0.0.1:"
compose.yaml: 2 problems
```

每行是 `文件:行:列: YAML 路径: 码: 说明`，一次列出所有问题，有问题时以 1 退出。码是稳定的，说明只是英文的后备文本，含义见[问题码](../reference/app-format.md#问题码)。按上面的写法改好后：

```text
compose.yaml: app hello is valid (resident service: web; jobs: none)
note: services.web.build: accepted, ignored on the platform: the platform runs the published image; build is for `docker compose build` while developing
note: services.web.ports: accepted, ignored on the platform: the platform runs containers in the host network and opens the web entry itself; ports only publishes the web port under plain compose
```

`note:` 行列出平台会忽略的键和原因。`docker compose up -d` 仍然照常运行，页面和第 1 步一样。

## 第 3 步：安装与迭代

### 导入

控制台「应用中心」页右上角「导入应用」，选择 `compose.yaml` 或粘贴内容。文件有问题时什么都不装，对话框逐条列出问题的位置、说明和码（说明按控制台语言显示）：

![导入对话框列出文件的两处问题，什么都没有安装](../assets/screenshots/app-tutorial-import-problems.png)

用 API 导入是同一件事，请求体是文件全文和你授予它的权限（这时文件只声明了 `web.base_path`，对应 `console_origin`）：

```bash
jq -Rs '{compose: ., grants: ["console_origin"]}' compose.yaml \
  | curl -s -X POST -H "Authorization: Bearer $GPUWORKS_TOKEN" -H 'Content-Type: application/json' \
      -d @- https://gpuworks.example.com/api/v1/app-catalog \
  | jq -c '{name: .app.name, created, recreated, entry_mode: .app.entry_mode}'
```

```text
{"name":"hello","created":true,"recreated":0,"entry_mode":"path"}
```

有问题时返回 422 `APP_FILE_INVALID`，`problems` 与 lint 的输出一一对应（`path`、`line`、`column`、`code`）。

### 权限决定入口

导入时平台列出文件声明的权限，需要授权的由你逐项授予（见[批准应用的权限](../how-to/run-apps.md#批准应用的权限)）。其中 `console_origin` 默认不授予，它决定网页怎么打开（`entry_mode`）：

| | 网页在哪里 | `GPUWORKS_BASE_PATH` |
|---|---|---|
| 声明 `web.base_path: true` 并被授予 `console_origin`（`path`） | 控制台同源的 `/app/<实例名>/`，用控制台的登录会话 | `/app/<实例名>` |
| 其他有网页的应用（`port`） | 每个实例一个入口端口、一个独立的源；server 要在 `apps_listen` 里开端口池 | `/` |

同源的页面能以当前管理员的身份调用控制台的接口，所以只给代码经过审查的应用授予 `console_origin`。你自己写的、正在开发的应用可以授予；拿到别人的应用先不授予，它照样能经独立端口打开。详见[打开实例的网页](../how-to/run-apps.md#打开实例的网页)。

### 创建实例并打开

在应用卡片上点「创建实例」：名字留空就用应用名，节点可以让平台选。实例启动后在应用卡片上点「打开」（或在「我的应用」里点实例名），页面嵌在控制台里，地址是 `/app/hello/`，这次写着 `Signed in: admin (admin)`——平台转发的请求带着你的身份。API 是：

```bash
curl -s -X POST -H "Authorization: Bearer $GPUWORKS_TOKEN" -H 'Content-Type: application/json' \
  -d '{"app":"hello"}' https://gpuworks.example.com/api/v1/app-instances \
  | jq -c '{id, name, state, entry_path}'
```

```text
{"id":"app-abae1cd2e387","name":"hello","state":"pending","entry_path":"/app/hello/"}
```

实例的 `state` 依次是 `pending`、`pulling`（节点拉镜像）、`starting`、`running`。

### 健康检查：平台在端口根上探测

平台在节点上用 HTTP GET `http://127.0.0.1:<网页端口><health_path>` 探测，**不加子路径、不带身份头**，状态码小于 400 算健康。应用只在 `/app/hello/healthz` 回答、或者对没有身份的请求回 401 时，探测永远不过：实例停在 `starting`，步骤是「等待应用回答健康检查」，下面写着探测最近一次看到了什么；10 分钟后以 `APP_UNHEALTHY` 失败，失败里留着最后一次的探测结果：

```bash
curl -s -H "Authorization: Bearer $GPUWORKS_TOKEN" \
  https://gpuworks.example.com/api/v1/app-instances/app-abae1cd2e387 | jq -c '{state, step, code, probe}'
```

```text
{"state":"starting","step":"awaiting_health","code":"","probe":{"port":28200,"path":"/healthz","status":401,"error":"","hint":"identity"}}
{"state":"failed","step":"","code":"APP_UNHEALTHY","probe":{"port":28200,"path":"/healthz","status":401,"error":"","hint":"identity"}}
```

`status` 是最近一次回答的 HTTP 状态码，没有回答时 `error` 是连接错误的类别；`hint` 是平台的解读，控制台照它提示：401 或 403 是健康检查路径要求身份（`identity`），404 是它只在子路径下回答（`base_path`），`connection_refused` 是网页端口上没人监听——应用监听的端口或地址不是 `GPUWORKS_WEB_HOST:GPUWORKS_WEB_PORT`（`listen`）。

所以 `main.go` 在端口根和子路径下都回答健康检查，并且在校验身份之前回答：

```go
		// The platform probes health_path at the root of the port, not below
		// the base path, and without an identity: answer it in both places.
		if r.URL.Path == "/healthz" || r.URL.Path == prefix+"/healthz" {
			fmt.Fprintln(w, "ok")
			return
		}
```

应用自己的日志在实例详情的「日志」页签里（`GET /api/v1/app-instances/<ID>/logs`）。失败后容器留在节点上，日志一直能读，直到节点在退避之后再试一次、你重启或删除实例。

### 改了代码怎么办

开发时的循环是：改代码 → 构建镜像 → 让平台用新镜像。平台什么时候换容器，取决于你改了什么：

| 改了什么 | 怎么做 | 结果 |
|---|---|---|
| `compose.yaml` 的内容，或授予它的权限（`grants`） | 再导入一次；只改权限时也可以在应用中心「详情」里「修改授权」 | 每个实例换一代（`generation` 加一），节点按新内容重建容器；响应里 `recreated` 是换代的实例数 |
| 只改了镜像，tag 不变 | 再导入同一份文件**不会**做任何事：响应带 `notice`（`APP_IMPORT_UNCHANGED`），导入对话框说明「没有替换，也没有重启实例」并提供「重启 1 个实例」（数字是会重建的实例数）；或在实例上点「重启」 | 重启是新的一代，节点按这个 tag 现在指向的本地镜像重建容器；节点上已有这个 tag 就不再拉取 |
| 镜像换了 tag | 改 `image` 后再导入 | 节点拉新 tag |
| 新声明了 `web`、`gateway` 或 `calls` | 再导入 | 平台在导入的同一个事务里给已有实例分配需要的端口，`recreated_instances` 写明给了什么 |
| 新声明了 `x-gpuworks.data` | 再导入 | 有实例当初没选存储时，导入以 409 `APP_INSTANCES_LACK_STORAGE` 拒绝并列出它们：删掉这些实例后选存储重建，或保留原来的声明 |

单节点开发时，在节点上 `docker compose build` 后「重启」最快：节点发现本地已有这个 tag，不再拉取。多节点时，别的节点上可能留着同一个 tag 的旧镜像，它们不会重新拉，所以发给别人用之前要换 tag（见[打包与发布](#打包与发布)）。本教程里修好健康检查后就是这样做的：

```bash
docker compose build
curl -s -X POST -H "Authorization: Bearer $GPUWORKS_TOKEN" \
  https://gpuworks.example.com/api/v1/app-instances/app-abae1cd2e387/restart >/dev/null
curl -s -H "Authorization: Bearer $GPUWORKS_TOKEN" \
  https://gpuworks.example.com/api/v1/app-instances/app-abae1cd2e387 | jq -c '{state, generation}'
```

```text
{"state":"running","generation":2}
```

### 状态、日志与失败码在哪里看

- 「我的应用」列出每个实例的状态，失败时显示失败码对应的说明；实例页面的「设置」页签有网页入口、数据目录、节点上的端口和代数。
- 实例失败时 `code` 是稳定的码：`APP_IMAGE_PULL_FAILED`、`APP_MOUNT_FAILED`、`APP_PORT_IN_USE`、`APP_START_FAILED`、`APP_UNHEALTHY`、`APP_SPEC_UNRESOLVED`，见[实例的状态](../how-to/run-apps.md#实例的状态)。
- 常驻服务的标准输出就是容器日志：实例详情的「日志」页签，或 `GET /api/v1/app-instances/<ID>/logs`（SSE）。任务执行的日志在任务执行详情里看（第 6 步）。

## 第 4 步：在子路径下工作，并知道是谁

### 子路径

被授予 `console_origin` 的应用（入口方式 `path`）在 `/app/<实例名>/` 下打开，平台**原样转发路径、不去掉前缀**：浏览器请求 `/app/hello/api/runs`，应用收到的也是 `/app/hello/api/runs`。应用从 `GPUWORKS_BASE_PATH` 读前缀（不带结尾的 `/`；不经平台或入口方式为 `port` 时是 `/`）。示例在路由前去掉它，页面里只用相对链接（`run?id=...`、`./`），所以同一套路由在两种情况下都对：

```go
	prefix := strings.TrimSuffix(base, "/")
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/runs", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, readRuns()) })
```

```go
	strip := http.StripPrefix(prefix, mux)
```

前缀外的路径由 `StripPrefix` 回 404；`/app/hello`（不带结尾的 `/`）由平台跳到 `/app/hello/`。控制台把网页嵌进来时在地址后加 `?lang=zh` 或 `?lang=en`，应用可以据此选语言。

### 身份头

平台转发给应用的每个请求都带 `X-GPUWorks-Identity`，浏览器自己带来的同名头会被替换。值是 `<payload>.<signature>`：

```text
payload   = base64url(JSON), no padding
signature = base64url(HMAC-SHA256(key = GPUWORKS_IDENTITY_SECRET as a string, message = <payload> as ASCII)), no padding
```

JSON 里 `usr`、`role` 是登录的账号；`sub` 为 `app` 时是另一个应用在调用（`app`、`ins_from` 是它的应用名和实例名）；`exp` 是过期时间（签发后 60 秒）。校验三件事：用常量时间比较核对签名，`sub` 不认识就拒绝，现在不早于 `exp` 就拒绝。完整的字段表与兼容规则见[身份头](../reference/app-format.md#身份头)。示例的校验函数：

```go
// verify checks a header value: base64url(JSON) "." base64url(HMAC-SHA256
// keyed with the secret string, over the first part), both unpadded.
func verify(header, secret string, now time.Time) (identity, error) {
	var id identity
	if secret == "" {
		return id, errors.New("no identity secret: not running on the platform")
	}
	payload, sig, _ := strings.Cut(header, ".")
	got, err := base64.RawURLEncoding.DecodeString(sig)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(payload))
	if err != nil || !hmac.Equal(got, mac.Sum(nil)) {
		return id, errors.New("missing or invalid identity header")
	}
	raw, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil || json.Unmarshal(raw, &id) != nil || (id.Sub != "" && id.Sub != "app") {
		return id, errors.New("invalid identity payload")
	}
	if now.Unix() >= id.Expires {
		return id, errors.New("identity header has expired")
	}
	return id, nil
}
```

任何语言都能照这个写：HMAC-SHA256、无填充的 base64url、JSON。平台仓库的 `internal/server/appentry/testdata/identity_golden.json` 有一组固定的密钥、载荷与头的值（应用仓库的 `sdk/go/runkit/testdata/` 里有一份核对过校验和的副本），平台的签名与第一方应用的校验都用它测试，你的实现也应该用它测；示例的 `main_test.go` 就是这样做的。

### 密钥为空时

`GPUWORKS_IDENTITY_SECRET` 为空说明不在平台上运行（`docker compose up`）：没有可信的身份，**不要相信任何身份头**——任何人都能伪造一个。示例此时不检查身份、页面写 `nobody`；在平台上（密钥非空）除健康检查外，没有有效身份头的请求一律 401，这挡住了节点上绕过入口直接访问网页端口的进程。

本机就能把两种情况都试一遍：给 compose 设上前缀和一个随机密钥，再自己签一个头：

```bash
export GPUWORKS_BASE_PATH=/app/hello GPUWORKS_IDENTITY_SECRET=$(openssl rand -hex 32)
docker compose up -d
curl -s -o /dev/null -w '%{http_code}\n' http://127.0.0.1:8080/app/hello/healthz
curl -s -w '%{http_code}\n' http://127.0.0.1:8080/app/hello/
PAYLOAD=$(printf '{"uid":1,"usr":"dev","role":"admin","ins":"hello","exp":%d}' $(( $(date +%s) + 60 )) | basenc --base64url | tr -d '=\n')
SIG=$(printf %s "$PAYLOAD" | openssl dgst -sha256 -hmac "$GPUWORKS_IDENTITY_SECRET" -binary | basenc --base64url | tr -d '=\n')
curl -s -H "X-GPUWorks-Identity: $PAYLOAD.$SIG" http://127.0.0.1:8080/app/hello/ | grep Signed
docker compose down; unset GPUWORKS_BASE_PATH GPUWORKS_IDENTITY_SECRET
```

```text
200
missing or invalid identity header
401
<p>Signed in: <b>dev (admin)</b></p>
```

## 第 5 步：保存数据

任务的结果要写下来，网页要读到。数据目录由平台提供，在 `volumes` 里绑定两个平台变量之一：

| 变量 | 是什么 | 不经平台时 |
|---|---|---|
| `GPUWORKS_APP_DATA` | 应用的所有实例共用的目录：存储根下的 `.gpuworks/apps/<应用名>/` | 你写的默认目录，如 `./data` |
| `GPUWORKS_INSTANCE_DATA` | 每个实例自己的目录：上面那个目录下的 `<实例 ID>/` | 同上 |

示例把任务结果放在实例目录里，网页只读挂载、任务读写挂载。给 `web` 加上：

```yaml
    volumes:
      - ${GPUWORKS_INSTANCE_DATA:-./data}:/data:ro
    x-gpuworks:
      web:
        health_path: /healthz
        base_path: true
      volume_labels:
        /data:
          en: "Job results (read-only)"
          zh: "任务结果（只读）"
```

并在顶层 `x-gpuworks` 里说明数据放在哪类存储上：

```yaml
  data:
    prefer: shared
    allow_local: true
```

- `prefer: shared` 偏好共享存储（`nfs`、`nfs_cache`、`shared_dir`），任务就能在任何能访问它的节点上运行；`allow_local: true` 也接受本地存储，代价是实例和它的任务固定在那个节点上。
- 绑定的源只能是这两个变量（可以跟 `/子路径`），不能是宿主机路径；`:ro` 是只读。目录由节点在启动容器前创建（权限 0775），全新的存储上不用手工建。删除实例不删数据。
- `volume_labels` 是控制台实例详情里每个目录旁的说明。

现在创建实例**必须选存储**：控制台的创建对话框里多了「存储」，API 要带 `storage_id`，不带时：

```text
{"code":"APP_STORAGE_UNAVAILABLE","error":"storage 0 cannot hold app hello's data (required)","params":{"app":"hello","reason":"required","storage":0}}
```

**给已经有实例的应用加上数据目录**：这些实例创建时没有选存储，平台替它们选不了，所以重新导入被拒绝，什么都没安装，响应列出缺存储的实例：

```text
{"code":"APP_INSTANCES_LACK_STORAGE","error":"app hello now keeps data, but instance hello was created without a storage: delete and recreate it with a storage, or keep the earlier declaration","instances":[{"id":"app-abae1cd2e387","name":"hello","lacks":["storage"]}],"params":{"app":"hello","count":1,"instances":"hello"}}
```

删掉它们，再导入，然后带上存储重新创建；或者先不加 `data`。反过来，后加 `gateway`、`calls` 或网页不需要你做什么：平台在导入时给已有实例分配需要的端口。

同一个应用的两个实例各有自己的实例目录：在新建的实例 `hello-2` 上 `GET /api/runs` 是 `[]`，看不到 `hello` 的结果；要让所有实例共用的东西（比如下载好的数据集）放在 `GPUWORKS_APP_DATA`。

## 第 6 步：加一个任务

任务是运行到结束的服务，结果是退出码。在 `compose.yaml` 里加：

```yaml
  greet:
    image: gpuworks/app-example-hello:0.2.0
    build: .
    profiles: [job]
    command: ["/hello", "job"]
    environment:
      GREETING: ${GREETING:-hello}
      DURATION: ${DURATION:-10}
      FAIL: ${FAIL:-false}
    volumes:
      - ${GPUWORKS_INSTANCE_DATA:-./data}:/data
    x-gpuworks:
      job:
        title:
          en: "Greet"
          zh: "问候"
        description:
          en: "Print GREETING once a second for DURATION seconds and write the result to runs/<id>.json; FAIL=true makes the run fail."
          zh: "每秒打印一次 GREETING，持续 DURATION 秒，结果写进 runs/<id>.json；FAIL=true 让这次执行失败。"
        gpus:
          min: 1
        params:
          - name: GREETING
            type: string
            default: hello
            title:
              en: "Greeting"
              zh: "问候语"
          - name: DURATION
            type: int
            default: 10
            min: 1
            max: 3600
            title:
              en: "Duration (seconds)"
              zh: "时长（秒）"
          - name: FAIL
            type: bool
            default: false
            title:
              en: "Fail on purpose"
              zh: "故意失败"
```

- **`profiles` 和 `x-gpuworks.job` 一起标出任务。** `profiles` 让 `docker compose up` 不启动它；`x-gpuworks.job` 告诉平台它要什么。
- **参数是带类型的环境变量。** 平台按声明生成表单、检查值（类型、范围、选项），再以同名环境变量交给容器；`environment` 里引用参数时带上与声明相同的默认值，这样不经平台运行和在平台上用默认值运行，结果相同。
- **退出码就是结论。** 示例约定 0 成功、1 失败（`FAIL=true`）、2 参数不对、143 被取消；平台只记 0 与非 0（`APP_JOB_EXITED`，带 `exit_code`）。
- **SIGTERM 就是取消。** 平台取消任务执行时向容器的 1 号进程发 SIGTERM，宽限期（`x-gpuworks.job.cancel_grace_seconds`，1–3600，默认 30 秒）后 SIGKILL。示例收到信号后把这次结果记成 `canceled` 再退出；长任务（训练）应当在宽限期里存好检查点，需要更久就把宽限期写长。不处理 SIGTERM 的 1 号进程只能等到 SIGKILL。
- **结果写进数据目录，由网页展示。** 平台只记退出码和日志。示例把结果写成 `runs/<任务执行 ID>.json`（ID 来自平台注入的 `GPUWORKS_JOB_RUN_ID`，不经平台时用时间戳），先写临时文件再改名，网页不会读到半个文件。

lint 会抓住参数与引用不一致的地方。比如把 `DURATION` 的默认值写成 5、把 `FAIL` 写成字面值：

```bash
gpuworks app lint .
```

```text
compose.yaml:59:17: services.greet.environment.DURATION: APP_PARAM_DEFAULT_DIFFERS: ${DURATION} defaults to "5" here but the parameter declares "10"; plain compose and the platform would run with different values
compose.yaml:88:13: services.greet.x-gpuworks.job.params[2]: APP_PARAM_UNREFERENCED: parameter FAIL is never used; reference ${FAIL} in the environment, command or entrypoint
compose.yaml: 2 problems
```

### 在本机运行

```bash
docker compose run --rm greet; echo "exit=$?"
```

```text
run local-20261202T052758Z: 0 GPU device(s) visible []
hello, step 1/10
...
hello, step 10/10
run local-20261202T052758Z: passed
exit=0
```

参数就是环境变量，compose 会代入你在 shell 里设的值：

```bash
GREETING=bonjour DURATION=3 FAIL=true docker compose run --rm greet; echo "exit=$?"
DURATION=0 docker compose run --rm greet; echo "exit=$?"
```

```text
run local-20261202T052815Z: 0 GPU device(s) visible []
bonjour, step 1/3
bonjour, step 2/3
bonjour, step 3/3
run local-20261202T052815Z: failed
exit=1
DURATION must be an integer from 1 to 3600
exit=2
```

取消就是 SIGTERM，`docker stop` 发的正是它：

```bash
docker compose run -d --name hello-cancel-demo -e DURATION=600 greet
docker stop hello-cancel-demo
docker logs hello-cancel-demo
docker inspect -f '{{.State.ExitCode}}' hello-cancel-demo
docker rm hello-cancel-demo
```

```text
run local-20261202T052828Z: 0 GPU device(s) visible []
hello, step 1/600
hello, step 2/600
hello, step 3/600
run local-20261202T052828Z: canceled
143
```

`docker compose up -d` 再打开 <http://127.0.0.1:8080/>，三次运行都列在页面上。结果在 `./data/runs/` 里，是容器以 root 写的；清理时用 `docker run --rm -v "$PWD:/app" busybox rm -rf /app/data`。

### GPU：设备声明与平台分配

这个任务不做 GPU 计算，在没有 GPU 的机器上也能跑完；它只记下容器里看得到的 NVIDIA 设备文件。要在本机把 GPU 给它，写一个只给 compose 用的覆盖文件 `compose.gpu.yaml`（需要 NVIDIA Container Toolkit）：

```yaml
services:
  greet:
    deploy:
      resources:
        reservations:
          devices:
            - driver: nvidia
              count: all
              capabilities: [gpu]
```

```bash
docker compose -f compose.yaml -f compose.gpu.yaml run --rm greet
```

平台只读 `compose.yaml`，这个文件不会到达平台。设备声明也可以直接写在 `compose.yaml` 的任务上，平台同样忽略它（lint 打一行 `note:`）；但那样没有 GPU 的机器就跑不了 `docker compose run`，会报：

```text
Error response from daemon: could not select device driver "nvidia" with capabilities: [[gpu]]
```

在平台上，GPU 只由 `x-gpuworks.job.gpus` 决定：`min: 1` 表示至少一张，平台把选定的**空闲**卡**独占**分给这次执行——属于这个节点、能接受工作、没有任何实例或别的任务执行占着它——执行一结束立即释放；卡的可见性变量（如 `CUDA_VISIBLE_DEVICES`）由平台按厂商设置。`min: 0` 表示卡是可选的：表单照样列出空闲卡，不选就只用 CPU 运行，没有 GPU 的节点也能执行，选了的卡照常独占。你的节点都没有 GPU 时，把 `min` 改成 `0` 再导入，就能在平台上走完这一步。

### 在平台上运行

重新导入改好的文件（实例换一代；如果实例是第 5 步之前建的，按第 5 步重建）。实例详情的「任务」页签，在「问候」旁点「执行」：表单完全由平台给的选项生成——参数按类型显示，带标题、默认值和范围；节点列出能拿到实例数据的节点；卡列出所选节点的空闲 GPU。

![执行「问候」的表单：参数、节点和空闲 GPU](../assets/screenshots/app-tutorial-job-form.png)

用 API 是两步：先问平台能在哪里运行，再发起：

```bash
curl -s -H "Authorization: Bearer $GPUWORKS_TOKEN" \
  "https://gpuworks.example.com/api/v1/app-instances/app-d57fd49eb2a2/job-options?job=greet" \
  | jq -c '.nodes[] | {node_name, eligible, reason, cards: [.cards[].index]}'
curl -s -X POST -H "Authorization: Bearer $GPUWORKS_TOKEN" -H 'Content-Type: application/json' \
  -d '{"job":"greet","params":{"GREETING":"bonjour","DURATION":"3","FAIL":"true"},"gpu_indexes":[1]}' \
  https://gpuworks.example.com/api/v1/app-instances/app-d57fd49eb2a2/job-runs | jq -c '{id, state, params, gpu_indexes}'
```

```text
{"node_name":"gpu-node-1","eligible":true,"reason":"","cards":[0,1]}
{"id":"jobrun-e27bd88255c8","state":"pending","params":{"DURATION":"3","FAIL":"true","GREETING":"bonjour"},"gpu_indexes":[1]}
```

参数值一律是字符串；不合声明的值在发起时就被拒绝，什么都不运行：

```text
{"code":"APP_JOB_PARAMS_INVALID","error":"the job's parameters have 1 problems","params":{"count":1},"problems":[{"path":"params.DURATION","line":0,"column":0,"code":"APP_PARAM_VALUE_RANGE","params":{"max":"3600","min":"1","param":"DURATION","value":"0"},"message":"DURATION = 0 is outside [1, 3600]"}]}
```

「任务」页签下方列出这个实例的任务执行，点 ID 看详情：状态、失败码、退出码、提交时的参数、镜像和实时日志。`FAIL=true` 的这次以 `APP_JOB_EXITED` 失败：

![任务执行详情：退出码 1、APP_JOB_EXITED、提交时的参数和日志](../assets/screenshots/app-tutorial-job-run.png)

同样的信息在 API 里：

```bash
curl -s -H "Authorization: Bearer $GPUWORKS_TOKEN" \
  https://gpuworks.example.com/api/v1/app-job-runs/jobrun-e27bd88255c8 | jq -c '{state, exit_code, failure}'
curl -sN -H "Authorization: Bearer $GPUWORKS_TOKEN" \
  https://gpuworks.example.com/api/v1/app-job-runs/jobrun-e27bd88255c8/logs
```

```text
{"state":"failed","exit_code":1,"failure":{"code":"APP_JOB_EXITED","params":{"exit_code":"1"},"message":"the job exited with code 1"}}
data: run jobrun-e27bd88255c8: 0 GPU device(s) visible []

data: bonjour, step 1/3

data: bonjour, step 2/3

data: bonjour, step 3/3

data: run jobrun-e27bd88255c8: failed
```

取消一个正在运行的任务执行（`POST /api/v1/app-job-runs/<ID>/cancel`）后，它以 `canceled` 结束，`exit_code` 是 143。回到应用的页面，每次执行都在列表里——结果是应用自己写、自己展示的：

![应用页面列出各次任务执行的结果和当前登录的用户](../assets/screenshots/app-tutorial-app-page.png)

**换成真的 GPU 节点有什么不同。** 上图的 GPUs 列是 0：截图用的节点没有真的 GPU 设备可注入。在装了 NVIDIA Container Toolkit 的 NVIDIA 节点上，平台把选中的卡注入容器，任务的第一行会列出看得到的 `/dev/nvidia<N>`，GPUs 列是分到的卡数；执行期间这张卡不接受推理放置，结束后立即释放。

**直接打开某一次执行的结果。** 示例的常驻服务有一个带参数 `id` 的页面 `run`（第 9 步），任务在结尾写上：

```yaml
        result_page: run
```

平台就把这次执行的 ID（任务里的 `GPUWORKS_JOB_RUN_ID`，也是结果文件的名字）填进这个参数：任务执行带 `result_url`，任务执行详情里的「查看结果」直接打开 `/apps/open/hello/run?id=<任务执行 ID>`，不写时打开实例的首页。页面必须恰好有一个必填的 `string` 参数，否则 lint 报 `APP_JOB_RESULT_PAGE_PARAMS`；名字不是已声明的页面报 `APP_JOB_RESULT_PAGE_UNKNOWN`。

## 第 7 步：写结果文件

应用页面上的结果是应用自己的；平台另外认一个小小的结构化结果，显示在任务执行旁边，节点页也按卡汇总。任务退出前把它写进 `$GPUWORKS_RESULT_FILE`：平台给每次执行一个自己的目录挂进容器，这个变量就是其中 `result.json` 的路径；不经平台时它为空，什么都不写。示例的任务在结束时写一个：

```go
func writeResultFile(getenv func(string) string, r result, passed bool) {
	path := getenv("GPUWORKS_RESULT_FILE")
	if path == "" {
		return
	}
```

内容是结论、一个最值得看的数和逐项检查（完整格式见[结果文件](../reference/app-format.md#结果文件)）。几条规矩：**退出码仍然是成败**，文件只是说明；整个文件一次写好（先写临时文件再改名）；卡号写宿主机上的编号——容器里的第 i 张卡是 `$GPUWORKS_GPU_INDEXES` 的第 i 项，这样应用报的卡号与控制台一致。文件不合格时平台不采用它，执行照样按退出码结束，详情里多一条 `APP_JOB_RESULT_INVALID` 说明哪里不对。

重新导入、运行一次「问候」，任务执行的详情就带着 `result`：

```bash
curl -s -H "Authorization: Bearer $GPUWORKS_TOKEN" \
  https://gpuworks.example.com/api/v1/app-job-runs/jobrun-e27bd88255c8 | jq -c '.result'
```

```text
{"verdict":"pass","consistent":true,"headline":{"label":{"en":"Greetings","zh":"问候次数"},"value":3,"unit":""},"checks":[{"id":"greet","status":"pass","entity":{"kind":"node","gpu_index":null},"code":"","params":{},"metrics":[{"name":"steps","value":3,"unit":""}],"title":{"en":"","zh":""}}]}
```

### 报告进度

跑得久的任务可以告诉平台做到了哪里：把 `{"schema":1,"step":120,"total":1000,"eta_seconds":340,"message":{"en":"Epoch 2 of 8"},"metrics":[{"name":"loss","value":1.23}]}` 整个写进 `$GPUWORKS_PROGRESS_FILE`（同样先写临时文件再改名，至多 4 KiB）。节点在文件变了时读它，平台只留最近的一份，显示在执行的 `progress_detail` 里（完整格式见[进度文件](../reference/app-format.md#进度文件)）。不经平台时变量为空，跳过即可：

```go
func writeProgress(getenv func(string) string, step, total int) {
	path := getenv("GPUWORKS_PROGRESS_FILE")
	if path == "" {
		return
	}
	raw, _ := json.Marshal(map[string]any{"schema": 1, "step": step, "total": total})
	tmp := path + ".tmp"
	if os.WriteFile(tmp, raw, 0o644) == nil {
		_ = os.Rename(tmp, path)
	}
}
```

## 第 8 步：从常驻服务发起自己的任务执行

一次用户操作往往不止一个任务：一套验收测试、几组参数一起跑。这些编排留在应用里，平台给常驻服务一个为**自己的实例**发起任务执行的接口。常驻服务的 `environment` 引用两个平台变量，`x-gpuworks` 末尾声明它要平台 API：

```yaml
      GPUWORKS_PLATFORM_URL: ${GPUWORKS_PLATFORM_URL:-}
      GPUWORKS_PLATFORM_TOKEN: ${GPUWORKS_PLATFORM_TOKEN:-}
```

```yaml
          zh: "任务结果（只读）"
      platform: [jobs]
```

导入时管理员要授予 `platform.jobs`（它能在空闲卡上自己跑任务）。示例的页面多了一个按钮「Run 3 greetings as a group」，按下时用平台 API 发起三次「问候」，放进同一个执行分组，每次让平台挑一张空闲卡，并把按按钮的人的身份转交给平台：

```go
		req.Header.Set("Authorization", "Bearer "+p.token)
		req.Header.Set("Content-Type", "application/json")
		if identity != "" {
			req.Header.Set("X-GPUWorks-On-Behalf-Of", identity)
		}
```

请求体就是控制台发起时的那份，加上 `group` 和选卡规则 `{"rule": "count", "count": 1}`。平台把这些执行记为 `created_via: "app"`，`created_by` 是按按钮的用户；控制台的任务执行列表照样看得到它们，可以按分组筛选、整组取消。卡不够时第三次回 409 `APP_JOB_CARDS_SHORT`，页面把它显示出来：默认平台不排队，什么时候重试由应用决定；想让平台等卡，请求里加 `wait: {"timeout_seconds": N}`，卡不够的执行就以 `waiting` 存下来、有卡时再发给节点（见[等卡](../reference/app-format.md#等卡)）。完整的接口（列出节点、查询分组、取消、读日志尾部）见[平台 API](../reference/app-format.md#平台-api)。

## 第 9 步：可选能力

下面每段都是对 `compose.yaml` 的补充，都能通过 `gpuworks app lint`；示例应用本身只用了其中的 API 与页面。

### 调用已部署的模型

常驻服务写 `gateway: true`，平台给它一个模型网关地址和这个实例自己的 key：

```yaml
  web:
    environment:
      GPUWORKS_GATEWAY_URL: ${GPUWORKS_GATEWAY_URL:-}
      GPUWORKS_GATEWAY_KEY: ${GPUWORKS_GATEWAY_KEY:-}
    x-gpuworks:
      gateway: true
```

网关是 OpenAI 兼容的（`$GPUWORKS_GATEWAY_URL` 以 `/v1` 结尾），平台另外注入 `OPENAI_BASE_URL` 与 `OPENAI_API_KEY`，OpenAI SDK 不用改代码就能用；用量按 `app:<实例名>` 归属。不经平台时这两个变量为空，应用应当关掉用模型的功能，或者让用户填一个自己的地址。任务也可以写 `gateway: true`（以及 `calls`、`platform`）：它的每次执行得到自己的端点与 key，执行结束即失效，用量同样记在实例名下（见[任务的节点本地端点](../reference/app-format.md#任务的节点本地端点)）。

### 以模型为输入

训练、评测这类任务要一个模型时，声明一个 `type: model` 的参数，表单里就能选平台上的模型；平台把它的目录只读挂到 `/gpuworks/models/<参数名>`，路径在 `<参数名>_PATH` 里：

```yaml
    command: ["train", "--base", "${BASE_PATH:-./models/base}"]
    x-gpuworks:
      job:
        params:
          - name: BASE
            type: model
            required: true
            title: {en: "Base model", zh: "基础模型"}
```

不经平台时 `${BASE_PATH:-./models/base}` 取默认值，指向你本机的一个目录。平台不会为任务下载模型：运行的节点上要已经有模型的文件。训练完要把输出交回平台，就声明 `platform: [models]`，经平台 API 把输出目录登记为模型（见[登记模型](../reference/app-format.md#登记模型)）。

### 多节点任务与 shm_size

任务声明能跨几个节点，平台在每个节点上各运行一份（一个 rank），并给 rank 变量。rank 变量也必须带默认值，且 `NNODES` 默认 `1`、`NODE_RANK` 默认 `0`，不经平台的 `docker compose run` 就是一次单节点运行：

```yaml
  train:
    image: example/trainer:1.0
    profiles: [job]
    command: ["torchrun", "--nnodes=${NNODES:-1}", "--node-rank=${NODE_RANK:-0}", "--master-addr=${MASTER_ADDR:-127.0.0.1}", "--master-port=${MASTER_PORT:-29500}", "--nproc-per-node=gpu", "train.py"]
    shm_size: 8g
    x-gpuworks:
      job:
        title:
          en: "Train"
          zh: "训练"
        network: host
        nodes:
          min: 1
          max: 8
```

`nodes.max` 大于 1 必须写 `network: host`。平台按多机推理的规则选 rank 之间的网络，并设置 `NCCL_SOCKET_IFNAME` 等变量；任何一个 rank 失败，其余被取消，整次执行失败。`shm_size` 设容器的 `/dev/shm`（Docker 默认只有 64 MiB，NCCL 的共享内存传输会因此失败），常驻服务和任务都能写；`ipc: host` 不被接受。详见[多节点任务](../reference/app-format.md#多节点任务)。

### 给其他应用提供 API 和页面

示例的常驻服务声明了一个 API 和一个可带参数打开的页面：

```yaml
    x-gpuworks:
      web:
        health_path: /healthz
        base_path: true
        pages:
          - key: run
            path: /run
            title:
              en: "Greeting run"
              zh: "问候运行"
            params:
              - name: id
                type: string
                required: true
      api:
        - name: runs
          path: /api/runs
          methods: [GET, HEAD]
          title:
            en: "Greeting runs"
            zh: "问候运行记录"
```

只有落在声明的路径下、方法也被接受的请求能经平台到达应用；`/api/runs` 覆盖 `/api/runs` 和 `/api/runs/<id>`。管理员和工具可以经主 API 调用它，应用收到的身份是这个账号：

```bash
curl -s -H "Authorization: Bearer $GPUWORKS_TOKEN" \
  https://gpuworks.example.com/api/v1/apps/hello/api/runs | jq -c '.[] | {id, greeting, status}'
curl -s -H "Authorization: Bearer $GPUWORKS_TOKEN" https://gpuworks.example.com/api/v1/apps/hello/
```

```text
{"id":"jobrun-606ba5a4fef7","greeting":"hello","status":"canceled"}
{"id":"jobrun-e27bd88255c8","greeting":"bonjour","status":"failed"}
{"id":"jobrun-441530be9458","greeting":"hi from the console","status":"passed"}
{"id":"jobrun-0ded95ccc3b3","greeting":"hello","status":"passed"}
{"code":"APP_CALL_API_NOT_OFFERED","error":"instance hello offers no API covering /","params":{"name":"hello","path":"/"}}
```

页面 `run` 在控制台里以 `/apps/open/hello/run?id=jobrun-e27bd88255c8` 打开，平台先按声明检查参数（缺 `id` 时报 `APP_PARAM_REQUIRED`）。格式见 [api](../reference/app-format.md#api) 与 [web.pages](../reference/app-format.md#webpages)。

### 调用另一个应用

调用方的常驻服务写 `calls: true`，拿到调用地址与 token；下面这个最小的调用方用 busybox 镜像就能试：

```yaml
name: hello-client
x-gpuworks:
  schema: 2
  title:
    en: "Hello client"
    zh: "Hello 调用方"
  description:
    en: "Calls the API of a hello instance through the platform."
    zh: "经平台调用 hello 实例的 API。"
services:
  web:
    image: busybox:1.36
    command: ["sleep", "infinity"]
    environment:
      GPUWORKS_APPS_URL: ${GPUWORKS_APPS_URL:-}
      GPUWORKS_APPS_TOKEN: ${GPUWORKS_APPS_TOKEN:-}
    x-gpuworks:
      calls: true
```

导入并创建实例后，在它的容器里（节点上 `docker exec gwapp-<实例 ID> sh`）：

```bash
wget -q -O- --header "Authorization: Bearer $GPUWORKS_APPS_TOKEN" "$GPUWORKS_APPS_URL/hello/api/runs"
```

```text
[{"id":"jobrun-a85f9930583f","greeting":"你好","seconds":20,"done":20,"status":"passed",...}]
```

`hello` 收到的身份头里 `sub` 是 `app`、`app` 是 `hello-client`。**容忍对方不在**：被调用的实例由管理员命名、可能还没创建或已删除（404 `APP_INSTANCE_NAME_UNKNOWN`）、没在运行（503 `APP_CALL_NOT_RUNNING`）或版本不同没有这个 API（404 `APP_CALL_API_NOT_OFFERED`）；`GPUWORKS_APPS_URL` 为空则说明不在平台上。这些情况下应用应当把相关功能降级，而不是报错或反复重试；按响应里的 `code` 判断，并把目标实例名做成配置项。错误码全表见[调用另一个应用](../how-to/run-apps.md#调用另一个应用)。

## 打包与发布

**应用目录里有什么。** 一个 `compose.yaml`（平台只读它），构建镜像用的 `Dockerfile` 与源码，可选的 `README` 和只给 compose 用的覆盖文件。平台不构建镜像，也不读目录里的其他文件。

**镜像。**

- `image` 是字面的引用，节点必须能拉到它：放在节点能访问的仓库里（公共仓库、你们自己的仓库），离线环境在「拉取设置」里配置来源。拉不到时实例或任务执行以 `APP_IMAGE_PULL_FAILED` 失败。顶层 `x-gpuworks.image_sources` 可以列镜像在其他仓库里的副本，每个地址只用于仓库路径与标签都相同的那个镜像（见[镜像的其他拉取地址](../reference/app-format.md#镜像的其他拉取地址)），镜像换 tag 时这些地址要一起换。
- 用不可变的版本 tag（`0.1.0`、`0.1.1`），每次构建都换一个，不要用 `latest`，也不要覆盖已经发出去的 tag：节点上已有某个 tag 时直接用本地的那份，不会重新拉取，所以别的节点会一直运行旧镜像。
- 常驻服务和任务可以用同一个镜像（示例就是），分别靠 `command` 区分角色。

**版本。** 在顶层 `x-gpuworks` 里写 `version: "0.2.0"`（语义化版本，加引号），用到了较新的平台能力时再写 `requires: {platform: ">=26.12"}`；应用的数据换版本后不能往回读时写 `data.downgrade: refused`。应用按 `name` 安装，再导入同名文件就是换一个版本：内容有变化时实例换代、重建容器；平台保留之前的版本，可以回滚；还没启动的任务执行按它创建时的版本启动，已经在运行的不受影响。发新版本 = 推新 tag 的镜像 + 改 `image` + 改 `version` + 再导入。见[版本升级与回滚](../how-to/run-apps.md#版本升级与回滚)。

**发布到应用索引。** 要让别的平台从仓库安装和升级你的应用，用 `gpuworks app index build <目录> --out index --base <上一次发布的索引>` 生成[应用索引](../reference/app-index.md)（每个版本必须写 `version`，已发布的版本不能换内容），把 `index` 目录放到任何静态 HTTP 服务上，平台管理员在「应用仓库」里添加它的 `index.json` 地址；离线站点上传 `--bundle` 写出的索引包。应用目录里可选的 `release.json` 写这个版本的更新说明。

**发布前检查。**

- [ ] `gpuworks app lint .` 没有问题，`docker compose config` 能解析，`x-gpuworks.version` 换了
- [ ] 不经平台：`docker compose up` 页面能打开，`docker compose run --rm <任务>` 用默认参数能跑完，退出码符合预期
- [ ] 健康检查路径在端口根上、不需要身份就回答 2xx
- [ ] 设了 `GPUWORKS_BASE_PATH=/app/<名字>` 后页面、资源、接口都在前缀下，链接是相对的
- [ ] 设了密钥后，没有有效身份头的请求被拒绝；密钥为空时不信任任何身份头
- [ ] 任务处理 SIGTERM，在宽限期（默认 30 秒）内存好检查点并退出
- [ ] 结果写进数据目录（整份写入），网页能展示
- [ ] 镜像推到了节点能拉取的仓库，tag 是新的
- [ ] 调用别的应用或模型的功能，在对方不在、变量为空时能降级

## 排障

| 现象 | 原因 | 怎么办 |
|---|---|---|
| lint 或导入报 `APP_PLATFORM_DEFAULT_MISSING` | 平台变量没带默认值 | 写成 `${GPUWORKS_WEB_PORT:-8080}` |
| `APP_PORTS_SHAPE`、`APP_PORTS_WITHOUT_WEB` | `ports` 写成固定端口，或服务没有 `x-gpuworks.web` | 只写 `"127.0.0.1:${GPUWORKS_WEB_PORT:-8080}:${GPUWORKS_WEB_PORT:-8080}"`，并声明 `web` |
| `APP_PARAM_DEFAULT_DIFFERS`、`APP_PARAM_REFERENCE_NO_DEFAULT`、`APP_PARAM_UNREFERENCED` | 任务参数的声明和引用对不上 | 引用写成 `${名字:-声明的默认值}`，每个参数都要引用 |
| `APP_PROFILES_WITHOUT_JOB`、`APP_JOB_WITHOUT_PROFILES` | 任务的两个标记只写了一个 | `profiles` 与 `x-gpuworks.job` 都写 |
| `APP_RESIDENT_EXTRA` | 第二个没有 `profiles` 的服务 | 一个应用至多一个常驻服务：改成任务，或拆成另一个应用 |
| `APP_DEVICES_ON_RESIDENT` | 常驻服务带设备声明 | 常驻服务不分配 GPU；要 GPU 的工作做成任务 |
| `APP_KEY_UNSUPPORTED` | 用了平台不接受的 compose 键（`depends_on`、`healthcheck`、`restart`、`networks`、`ipc` 等） | 按[应用格式](../reference/app-format.md#服务字段)的说明替换；健康检查写 `x-gpuworks.web.health_path` |
| 导入返回 409 `APP_BUILTIN` | 和内置应用同名 | 换个 `name` |
| 创建实例返回 400 `APP_STORAGE_UNAVAILABLE` | 应用要存数据但没选存储，或存储不合要求（`reason`） | 选一个已启用的存储；只接受共享存储的应用要选共享存储 |
| 实例一直 `starting`（等待健康检查），10 分钟后 `APP_UNHEALTHY` | 健康检查没回答 2xx/3xx：探测结果是 401/403（路径要求身份）、404（只在子路径下回答）或连接被拒（进程没监听 `GPUWORKS_WEB_HOST:GPUWORKS_WEB_PORT`） | 在端口根上、不校验身份地回答 `health_path`；实例详情的「日志」页签看应用日志 |
| 实例 `APP_IMAGE_PULL_FAILED` | 节点拉不到镜像 | 推到节点能访问的仓库，或配置拉取来源；单节点开发时先在节点上构建 |
| 导入返回 409 `APP_INSTANCES_LACK_STORAGE` | 应用加上了数据目录，列出的实例当初没选存储 | 删除这些实例后选存储重新创建，或保留原来的声明 |
| 实例 `APP_START_FAILED` | 容器起不来或立即退出 | 实例详情的「日志」页签；检查 `command` 与镜像 |
| 实例 `APP_PORT_IN_USE` | 平台分配的端口在节点上被别的进程占着 | 停掉占用这个端口的进程，再重启实例 |
| 实例 `APP_GPU_DRIVER_MISMATCH` | 节点上的 NVIDIA 驱动库已升级（例如被自动更新），内核模块还是旧的 | 重启节点，或重新加载 nvidia 内核模块后再启动实例 |
| 实例 `APP_GPU_RUNTIME_MISSING` | 节点没装或装坏了 NVIDIA 容器运行时（nvidia-container-toolkit），或驱动没加载 | 在节点上安装或修复 nvidia-container-toolkit 与驱动，重启容器运行时 |
| 实例 `APP_DISK_FULL` | 节点上容器运行时的存储目录所在磁盘满了 | 清理不用的镜像和容器 |
| 实例 `APP_SPEC_UNRESOLVED` | 文件无法转成节点要运行的内容 | 按失败码的说明改文件后再导入 |
| 改了镜像、再导入后什么都没变 | 文件内容没变，导入不做任何事（`APP_IMPORT_UNCHANGED`） | 在导入对话框里「重启实例」；发给别人用之前换 tag、改 `image` 再导入 |
| 网页 401 `missing or invalid identity header` | 请求没经过平台入口，或头已过期 | 从控制台打开；本机测试时自己签头，或不设密钥 |
| 打开网页是 503 页面 | 实例没在运行 | 看实例状态与失败码 |
| 任务执行以 `APP_JOB_EXITED` 失败 | 任务以非零退出 | 看任务执行的日志；这是应用自己的结论 |
| 发起任务 422 `APP_JOB_PARAMS_INVALID` | 参数不合声明 | 按 `problems` 里每个 `params.<名字>` 改 |
| 发起任务 409 `APP_JOB_CARD_BUSY`、`APP_JOB_NODE_INELIGIBLE` | 卡已被占，或节点不能执行（`reason`：`offline`、`agent`、`storage`、`local`、`cards`） | 重新读 `job-options` 选别的卡或节点 |
| 发起任务 409 `APP_JOB_MODEL_NOT_PRESENT` | 节点读不到模型参数选的模型 | 先在模型页把模型下载或复制到那个节点，或换一个节点 |
| 任务执行 `APP_JOB_OOM_KILLED` | 内存超限 | 减小用量 |
| 任务执行 `APP_JOB_CONTENT_CHANGED` | 还没启动时，它创建时的应用版本已不再保留（应用升级多次后被清理） | 重新发起 |
| 取消后等满宽限期才结束，`exit_code` 137 | 1 号进程没处理 SIGTERM | 处理 SIGTERM 并在宽限期内退出 |
| 本机 `could not select device driver "nvidia"` | 任务带设备声明，本机没有 NVIDIA Container Toolkit | 把设备声明放进只给 compose 用的覆盖文件 |
| 本机删不掉 `./data` | 容器以 root 写的文件 | `docker run --rm -v "$PWD:/app" busybox rm -rf /app/data` |

## 平台不替你做的事

- **不构建镜像。** `build` 只给 `docker compose build` 用，平台只拉 `image`。
- **不用 compose 的设备声明。** GPU 只按 `x-gpuworks.job.gpus` 分给任务，常驻服务不分 GPU。
- **一个应用只有一个常驻服务。** 要两个长期运行的进程，放进同一个容器，或拆成两个通过 API 调用的应用。
- **网络是主机网络。** 这一版应用的容器使用节点的主机网络，服务之间经回环地址互访；`networks`、`expose`、`links` 都不接受。端口只用平台给的 `GPUWORKS_WEB_PORT`。
- **不解析结果。** 平台只记退出码和日志，结果的格式和展示归应用。
- **不重试任务。** 一次任务执行只建一次容器，失败就是失败，要再跑就再发起一次。

## 下一步

- 格式的全部细节与问题码：[应用格式](../reference/app-format.md)
- 平台怎样安装、运行、调用应用：[安装应用并运行实例](../how-to/run-apps.md)
- `gpuworks app lint` 的退出码：[CLI 参考](../reference/cli.md#gpuworks-app)
- 更完整的例子：内置应用 `evalscope`（常驻服务带两个界面、模型网关、代码沙箱和数据目录）与 `acceptance`（常驻服务经平台 API 以套件的方式运行自己的八个验收任务，并有结果文件、带参数的页面和给其他应用的 API），源码都在第一方应用仓库 gpuworks-app-references 里
