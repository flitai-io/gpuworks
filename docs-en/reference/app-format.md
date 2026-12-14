# App Format

An app is a directory: a standard compose file plus the images it uses. Without the platform, `docker compose up` runs it; on the platform, the platform reads the compose file's `x-gpuworks` extensions, assigns it GPUs, opens a web entry, and provides a model gateway and data directories. One compose file can hold one long-running **resident service** and any number of run-to-completion **jobs**.

This page describes the format and the command that checks it, `gpuworks app lint`. The platform installs apps, creates and runs instances of their resident services and runs their jobs on idle GPUs, and opens their web pages in the console, see [Install Apps and Run Instances](../how-to/run-apps.md). The code that reads the format is `internal/appspec`; where this page and the code disagree, the code wins.

Writing your first app? Work through [Build and Package Your First App](../tutorials/build-an-app.md) first: it builds an app from scratch and explains each field as it is added.

## Directory and Files

- The app directory holds `compose.yaml` (`compose.yml` is accepted too; having both is an error, because compose reads only one of them).
- The file must be valid for compose itself: `docker compose -f compose.yaml config` parses it. The platform accepts a subset of compose; every key outside the subset is refused with a reason, never silently ignored.
- A file holds a single YAML document; YAML anchors, aliases and the merge key `<<` are not supported; a key may not repeat within one mapping.
- The current format version is `x-gpuworks.schema: 2`.

## Resident Service and Jobs

| | Resident service | Job |
|---|---|---|
| How it is recognized | A service without `profiles` | A service with `profiles` **and** `x-gpuworks.job` |
| How many | 0 or 1 (an app of jobs only is fine) | Any number |
| Without the platform | `docker compose up` starts it | `docker compose up` does not start it; `docker compose run --rm <service>` runs it once |
| On the platform | Runs for a long time, may have a web interface and the model gateway | The platform runs it once on the GPUs it assigns; its result is its exit code |
| GPUs | None | Assigned exclusively per `x-gpuworks.job.gpus` |

A second resident service is reported as `APP_RESIDENT_EXTRA`: several resident services in one app are not supported yet; make it a job, or move it into another app.

## Top Level

Only three keys are allowed at the top level:

| Key | Description |
|---|---|
| `name` | Required. The app name, which is also the compose project name; matches `[a-z][a-z0-9-]{0,39}` |
| `services` | Required, at least one service; service names also match `[a-z][a-z0-9-]{0,39}` |
| `x-gpuworks` | Required, the app's metadata, see below |

Top-level `x-gpuworks`:

| Field | Description |
|---|---|
| `schema` | Required, the integer `2`. Any other value is `APP_SCHEMA_UNSUPPORTED`; another version is never guessed at |
| `title`, `description` | Required, `{en: ..., zh: ...}`, both languages present and not blank |
| `version` | Optional, the app's [version](#版本), a quoted semantic version (`"1.2.0"`); a file that goes into an [app index](app-index.md) must have it |
| `requires` | Optional, `{platform: ">=26.12"}`: what the app requires of the platform version, see [Version](#版本) |
| `image_sources` | Optional, copies of the app's images in other registries (a list of strings), see [Further pull addresses of the images](#镜像的其他拉取地址) |
| `data` | `{prefer: shared \| local, allow_local: bool, downgrade: allowed \| refused, shared_across_versions: bool}`: which kind of storage holds the app's data, and how the data relates to [versions](#版本). Required when a service binds a data directory, not allowed otherwise |

### Version

`x-gpuworks.version` is the app's own version number, unrelated to the image tags; versions are ordered by [Semantic Versioning 2.0.0](https://semver.org/) (`1.0.0-rc.1` is lower than `1.0.0`, and build metadata `+...` does not take part in the comparison). Write it as a quoted string, or the file is reported as `APP_VERSION_INVALID`. A hand-imported file may leave it out, and the platform then only knows it as "no version" and does not tell an upgrade from a downgrade; a file that goes into an app index must have it, and a published version never changes its content: change the file and you change the version number.

`x-gpuworks.requires.platform` is what the app requires of the platform version: one or more comparisons joined by commas, each being `>=`, `>`, `<=`, `<` or `=` followed by `year.month` or `year.month.patch` (`>=26.12`, `>=26.12.1, <27.1`); all of them must hold, and a malformed one is `APP_REQUIRES_PLATFORM`. The platform's version is the number at the start of the server's version string (`v26.12.0`, `v26.12.0-rc.1` and `v26.12.0+ee` all read as 26.12.0). A development build satisfies every requirement, with a line in the server's log: one with no release number, and one built from a commit after its tag or from a dirty tree (the `-5-gabc1234` and `-dirty` that `git describe` adds). When it is not met, import, preview and install are refused (`APP_NEEDS_NEWER_PLATFORM`) and nothing is installed. It is not the service-level `x-gpuworks.platform: [jobs]` (use of the platform API).

The two fields of `data` that concern versions:

| Field | Description |
|---|---|
| `downgrade` | `allowed` (the default) or `refused`. While a version that says `refused` is installed, moving to a lower version (import, install from a repository, rollback) is refused (`APP_DOWNGRADE_REFUSED`) unless an administrator forces it; the platform does not convert data. Any other value is `APP_DATA_DOWNGRADE` |
| `shared_across_versions` | False by default. True says instances of different versions may share the app's data directory (`GPUWORKS_APP_DATA`), so one instance alone can be moved to another version; without it the whole app can only move together |

For upgrades, rollbacks and which versions are kept, see [Running Apps](../how-to/run-apps.md#版本升级与回滚).

Refused top-level keys:

| Key | Reason |
|---|---|
| `version` | Obsolete in compose; remove it (an app's version goes in `x-gpuworks.version`) |
| `volumes` | The platform provides the data directories; bind `${GPUWORKS_APP_DATA:-...}` or `${GPUWORKS_INSTANCE_DATA:-...}` in a service's `volumes` |
| `networks` | On the platform apps run in the host network; the platform decides the network |
| `configs` | Not supported; put files in the app's data directory |
| `secrets` | Not supported; the platform injects the gateway key |
| `include` | An app is one self-contained file |
| Any other key (other `x-*` extensions included) | Only `name`, `services` and `x-gpuworks` are allowed at the top level |

### Further Pull Addresses of the Images

`x-gpuworks.image_sources` lists copies of the app's images in other registries ([ADR 0038](../adr/0038-template-image-sources.md)); a node tries them before the image's own address when it pulls, still under the site's pull source rules. An address is a copy of one image, not of every image in the file: for each image the platform takes only the addresses **that name it**, which have the same repository path once the registry host is left out and the same tag (or digest):

```yaml
x-gpuworks:
  image_sources:
    - swr.cn-southwest-2.myhuaweicloud.com/gpuworks/app-finetune:0.3.3
    - quay.io/gpuworks/app-finetune:0.3.3
    - swr.cn-southwest-2.myhuaweicloud.com/gpuworks/app-finetune-trainer:0.3.3
    - quay.io/gpuworks/app-finetune-trainer:0.3.3
services:
  web:
    image: gpuworks/app-finetune:0.3.3            # uses the first two only
  train:
    image: gpuworks/app-finetune-trainer:0.3.3    # uses the last two only
```

- The repository path is the whole path after the host, compared in lower case (a repository name is lowercase): a mirror that adds a project in front (`registry.example.com/mirror/gpuworks/app-finetune:0.3.3`) is not a copy; configure such a mirror with a pull source rule. A Docker Hub name of one segment counts as `library/<name>` (a copy of `nginx:1.27` is `mirror.example/library/nginx:1.27`).
- Tags are compared as written; an address with neither tag nor digest counts as `latest` and names only an image without a tag or with `latest`.
- An address with a digest (`@sha256:…`) names only an image with the same digest (the image may carry a tag too); an address with a tag names an image with that tag, never one given by digest alone.

The same rule picks each image's `sources` in the [app index](app-index.md), the copies recorded when the app's images are registered in the image catalog, and the copies of a [workspace](#工作空间)'s image the app creates: a workspace's image is not a service's image, so an app may list its copies (a template's image, say) in `image_sources` too, and the platform picks the addresses that name the workspace's image.

`gpuworks app lint`, import and the index refuse an address in the repository of a service's image with another tag or digest (`APP_IMAGE_SOURCE_MISMATCH`): almost always the image's tag moved and the address did not. An address in a repository of none of the services' images is allowed (it may be a copy of a workspace image), and `gpuworks app lint` prints a `note:` for it.

## Service Fields

| Key | Resident service | Job | Description |
|---|---|---|---|
| `image` | Required | Required | Literal, no variables or whitespace. A node that holds the tag does not pull it again, so give every build a new tag (such as `:0.1.1`); a tag that gets overwritten, like `latest`, is not pulled again, and an image rebuilt under the same tag reaches an instance only on a node where it was rebuilt, after the instance restarts |
| `command`, `entrypoint` | Optional | Optional | A list or one string. A string is split the way compose splits it (no shell runs it): single quotes keep text literally, double quotes group, a backslash escapes the next character; an unquoted `;`, `&`, `\|`, `<`, `>`, `` ` ``, `(` or `)` is an error; for a shell write `["sh", "-c", "..."]` |
| `environment` | Optional | Optional | A mapping or a `NAME=value` list; every variable needs a value (the platform passes no host environment), names may not repeat, and `OPENAI_BASE_URL`, `OPENAI_API_KEY`, `DOCKER_HOST` and the proxy variables the platform injects may not be set |
| `volumes` | Optional | Optional | Binds platform data directories only, see [Data Directories](#数据目录) |
| `shm_size` | Optional | Optional | The size of the container's `/dev/shm`, see [shm_size](#shm_size) |
| `privileged` | Optional | Optional | Boolean; `true` runs the container privileged and needs an administrator's grant, see [Privileged containers](#特权容器) |
| `profiles` | Not allowed | Required | A non-empty list of strings that marks a job |
| `ports` | Optional with `web` | Refused | Ignored by the platform, see [ports](#ports) |
| `build` | Optional | Optional | Ignored by the platform: the platform runs the published image, `build` is for `docker compose build` while developing; `image` is still required |
| `deploy`, `gpus`, `devices`, `runtime` | Refused | Optional | Ignored by the platform, see [Device Stanzas](#设备声明) |
| `x-gpuworks` | Optional | Required | Platform capabilities, see [Service x-gpuworks](#服务的-x-gpuworks) |

Keys the platform ignores (`ports`, `build`, device stanzas) are recorded in the parsed result's `IgnoredOnPlatform`, and `gpuworks app lint` prints a note for each.

Refused service keys:

| Key | Reason |
|---|---|
| `expose` | The platform assigns ports; use `${GPUWORKS_WEB_PORT:-...}` |
| `networks`, `network_mode` | On the platform apps run in the host network; the platform decides the network |
| `depends_on` | The platform starts the resident service and runs each job itself |
| `links` | Services reach each other through the host network |
| `healthcheck` | Declare `x-gpuworks.web.health_path`; the platform probes it |
| `restart` | The platform restarts the resident service itself |
| `container_name` | The platform names the container |
| `env_file` | List the variables in `environment` |
| `extends` | An app is one self-contained file |
| `labels` | The platform labels the container |
| `ipc` | The platform does not share the host's IPC namespace; set `shm_size` for a larger `/dev/shm` (NCCL's shared-memory transport needs it) |
| Any other key | A service takes only the keys in the previous table |

### ports

On the platform containers use the host network and `ports` has no effect; it exists only so that the resident service's web interface is reachable from the host when the app runs without the platform. So exactly one form is accepted, on the resident service and only when it declares `x-gpuworks.web`: one entry, the same web port variable with a default on both sides, optionally prefixed with `127.0.0.1:`:

```yaml
ports:
  - "127.0.0.1:${GPUWORKS_WEB_PORT:-8080}:${GPUWORKS_WEB_PORT:-8080}"
```

A fixed port (`"8080:8080"`), different defaults on the two sides, several entries, the long syntax, `ports` on a job (`APP_PORTS_NOT_RESIDENT`) or on a resident service without `web` (`APP_PORTS_WITHOUT_WEB`) are errors.

The web server in the container should listen on `${GPUWORKS_WEB_HOST:-0.0.0.0}`: without the platform the container sits in compose's network and must listen on every address for the port mapping to reach it; on the platform the variable is `127.0.0.1` and the web interface is reached only through the platform's entry.

### Device Stanzas

A job may carry `deploy.resources.reservations.devices`, `gpus`, `devices` or `runtime` so that `docker compose run` gives the container GPUs; on the platform the scheduler assigns devices per `x-gpuworks.job.gpus` and these stanzas are ignored. `deploy` may hold only `resources.reservations.devices`; anything else (`replicas`, `resources.limits` and so on) is `APP_DEPLOY_UNSUPPORTED`. The resident service gets no GPU; any device stanza on it is `APP_DEVICES_ON_RESIDENT`.

### shm_size

A container's `/dev/shm` is by default only the small one the runtime gives (64 MiB under Docker), which makes NCCL's shared-memory transport, among others, fail. The resident service and a job may both write `shm_size`, in compose's grammar: an integer (bytes), or a string `<digits>[unit]` where the unit is one of `b`, `k`, `m`, `g`, `kb`, `mb`, `gb` (any case, binary multiples, such as `1g` or `512m`); fractions are not accepted. The size must be above 0 and at most 64 GiB (`APP_SHM_SIZE_RANGE`, parameters `value` and `max`); another form is `APP_SHM_SIZE_INVALID` (parameter `value`). The value is not interpolated: a variable in it is `APP_VARIABLE_FORBIDDEN`. Without it the runtime's default applies. Without the platform, compose sets `/dev/shm` from it just the same.

`ipc` is always refused (`APP_KEY_UNSUPPORTED`, with the explanation in the table above): the platform does not let an app share the host's IPC namespace; use `shm_size` for more shared memory.

### Data Directories

`volumes` accepts the short syntax `source:container-path[:ro]` only:

- The source is `${GPUWORKS_APP_DATA:-default-dir}` or `${GPUWORKS_INSTANCE_DATA:-default-dir}`, optionally followed by `/sub-path` (a clean relative path that cannot climb out with `..`); the default may not be empty, it is what compose binds without the platform. Host paths are not allowed.
- The container path is a clean absolute path, not `/`, and not repeated within the service; the only mode is `ro` (read-write is the default).
- When a service binds a data directory, the top level needs `x-gpuworks.data`, and the other way round.

`${GPUWORKS_APP_DATA}` is shared by every instance of the app, `${GPUWORKS_INSTANCE_DATA}` belongs to one instance. These two variables may appear only in a volume's source; `command` and `environment` use the path inside the container.

The platform owns these directories: before starting a container the node creates the ones that do not exist yet (with the bound sub-paths, mode 0775), read-only binds (`:ro`) included, so a fresh storage needs no directories made by hand. On a storage that is read-only on the node they cannot be created, and a missing one fails with `APP_MOUNT_FAILED`; the node binds only paths inside the app's own data directory.

## Service x-gpuworks

| Field | Resident service | Job | Description |
|---|---|---|---|
| `web` | Optional | Refused | The service serves a web interface and the platform opens an entry in front of it. `health_path`: the path probed with HTTP GET (starts with `/`; without it a TCP connection counts as healthy), which the node probes at the root of the web port, without `GPUWORKS_BASE_PATH` and without an identity header; a status below 400 is healthy. While it waits the instance is `starting` with the step "waiting for the app to answer its health check" and what the probe saw last (an HTTP status or the class of a connection error); a new container not healthy within 10 minutes fails with `APP_UNHEALTHY`, which keeps the last probe result; `views`: 2–8 interfaces `{key, path, label}`, the first the default; `base_path`: boolean, `true` means the interface works below a sub-path of the entry and reads that path from `${GPUWORKS_BASE_PATH:-/}` when it needs it; `pages`: pages that open with parameters, see [web.pages](#webpages) |
| `gateway` | Optional | Optional | `true` gives the service a model gateway address and key (the `GPUWORKS_GATEWAY_*` variables); each run of a job gets its own, see [A job's node-local endpoint](#任务的节点本地端点) |
| `api` | Optional | Refused | HTTP APIs the service offers other apps; needs `web`; see [api](#api) |
| `calls` | Optional | Optional | `true` lets the service call other apps' APIs through the platform (the `GPUWORKS_APPS_*` variables); see [calls](#calls) |
| `sandbox` | Optional | Refused | Only `docker`: the service may start sandbox containers through a restricted Docker API |
| `platform` | Optional | Optional | The platform APIs the service uses: `jobs`, `models` (the `GPUWORKS_PLATFORM_*` variables), see [Platform API](#平台-api) |
| `volume_labels` | Optional | Optional | `{container-path: {en, zh}}`, what each data directory is for; every key must be the container path of a volume of this service |
| `job` | Not allowed | Required | See the next section |

An unknown key anywhere inside `x-gpuworks` is `APP_EXTENSION_KEY_UNKNOWN`; it is never ignored.

## Permissions

What an app file asks of the platform is read from the file as a closed list of **permissions** (`appspec.Capabilities` in the code; `gpuworks app lint`, the import preview and the import all use it). A **risky** permission is granted by an administrator, item by item, at import; an **informational** one is listed so the administrator knows what the app does, and needs no approval. An app runs with what it declares and was granted: declaring a risky permission the import does not grant (but `console_origin`) fails the import (`APP_GRANTS_MISSING`): grant it or drop it from the file. A re-import that asks for another risky permission needs it granted again; a built-in app shipped with the platform is granted everything it declares. How to approve them and what each risks: [Approving an app's permissions](../how-to/run-apps.md#批准应用的权限); the design: [ADR 0150](../adr/0150-app-permissions-and-the-platform-api.md).

| Permission | Risky | Read from the file as |
|---|---|---|
| `console_origin` | Yes | The resident service declares `web.base_path: true`. Granted, its pages are served below the console's own origin at `/app/<instance name>/` (entry mode `path`); not granted, it gets an entry port of its own (`port`) and the import does not fail |
| `gateway` | Yes | A service (resident or job) declares `x-gpuworks.gateway: true` |
| `calls` | Yes | A service declares `x-gpuworks.calls: true` |
| `sandbox` | Yes | The resident service declares `x-gpuworks.sandbox: docker` |
| `platform.jobs` | Yes | A service declares `x-gpuworks.platform` containing `jobs`, see [Platform API](#平台-api) |
| `privileged` | Yes | A service writes `privileged: true`, see [Privileged containers](#特权容器) |
| `platform.models` | Yes | A service declares `x-gpuworks.platform` containing `models`: it registers a directory of its own data as a platform model that anyone can then deploy, see [Registering a model](#登记模型) |
| `rdma` | Yes | A job writes `x-gpuworks.job.rdma: true`: the container gets the node's RDMA devices, unlimited locked memory and `IPC_LOCK`, see [RDMA](#rdma) |
| `platform.workspaces` | Yes | A service declares `x-gpuworks.platform` with `workspaces`: long-lived containers of any image on idle cards, their ports reachable through the platform, see [Workspaces](#工作空间); the grant may come with [storage mount grants](#存储挂载授权) |
| `platform.deployments` | Yes | A service declares `x-gpuworks.platform` with `deployments`: it deploys platform models on idle cards, and stops, starts and deletes the deployments it created |
| `platform.benchmarks` | Yes | A service declares `x-gpuworks.platform` with `benchmarks`: it starts performance benchmarks against any deployment (sending load to it), and reads and cancels the ones it started |
| `platform.read` | Yes | A service declares `x-gpuworks.platform` with `read`: it reads the IDs, names and states of every model and deployment on the platform |
| `data` | No | The top level has `x-gpuworks.data` |
| `gpus` | No | The app has jobs (a job run holds its cards exclusively) |
| `multi_node` | No | A job's `nodes.max` is above 1 |
| `host_network` | No | A job runs in the host network: it writes `network: host`, or declares `gateway`, `calls` or `platform` (see [A job's node-local endpoint](#任务的节点本地端点); the resident service always runs in the host network) |
| `api` | No | The resident service declares `x-gpuworks.api` |
| `pages` | No | The resident service declares `x-gpuworks.web.pages` |

## Platform API

A service that writes `x-gpuworks.platform` may use the platform API to act for **its own instance**. The members of the list:

| Member | Permission | What it can do |
|---|---|---|
| `jobs` | `platform.jobs` | Start, read and cancel job runs of its own instance: suites, presets, thresholds, "run all" and reports live in the app, and the platform gives it the interface to run jobs |
| `models` | `platform.models` | Register a directory of its own instance's (or app's) data as a platform model, list and delete the ones it registered, see [Registering a model](#登记模型) |
| `workspaces` | `platform.workspaces` | Create and manage its own instance's workspaces: long-lived containers that keep their files and release their cards when stopped, see [Workspaces](#工作空间) |
| `deployments` | `platform.deployments` | Deploy platform models as inference services (the request is the same as the console's create request), and read, stop, start and delete the deployments it created, see [The platform API for apps: deployments](app-platform-api.md#部署deployments) |
| `benchmarks` | `platform.benchmarks` | Start performance benchmarks against deployments, and read and cancel the ones it started, see [The platform API for apps: benchmarks](app-platform-api.md#压测benchmarks) |
| `read` | `platform.read` | Read the platform's directory of models and deployments (bounded), see [The platform API for apps: directory](app-platform-api.md#目录read) |

Any other value is `APP_PLATFORM_MEMBER_UNKNOWN` (parameters `member`, `allowed`), one listed twice `APP_PLATFORM_MEMBER_DUPLICATE`, an empty list `APP_PLATFORM_EMPTY`. Resident services and jobs may both write it; each run of a job gets its own endpoint and token, see [A job's node-local endpoint](#任务的节点本地端点). Each member needs the administrator to grant its permission.

The service gets the platform variables `GPUWORKS_PLATFORM_URL` (`http://127.0.0.1:<port>/platform` on the node-local endpoint, the same endpoint as `GPUWORKS_APPS_URL`) and `GPUWORKS_PLATFORM_TOKEN` (`gwplat_` and 64 hex digits; a resident service has one per instance and generation, derived as the apps token is under a label of its own; a job has one per run, valid until the run ends); both are empty without the platform. A request may use only the members the service declared and was granted: one not declared answers 403 `APP_PLATFORM_NOT_PERMITTED` (`jobs`), `APP_PLATFORM_MODELS_NOT_PERMITTED` (`models`), `APP_PLATFORM_WORKSPACES_NOT_PERMITTED` (`workspaces`) or `APP_PLATFORM_MEMBER_NOT_PERMITTED` (`deployments`, `benchmarks`, `read`; parameters `name`, `member`), one declared but not granted answers 403 `APP_GRANT_MISSING`. The complete reference of every route is [The platform API for apps](app-platform-api.md). A request carries `Authorization: Bearer $GPUWORKS_PLATFORM_TOKEN`; the token is valid below `/platform` only, `/v1` and `/apps` refuse it, and neither the apps token nor a gateway key is valid below `/platform`. Errors have the management API's body (`{error, code, params}`).

The routes are below `$GPUWORKS_PLATFORM_URL/v1/` and act on the caller's own instance and its runs only: another instance's run reads as one that does not exist (`APP_JOB_RUN_NOT_FOUND`).

| Method and path | What it does |
|---|---|
| `GET nodes` | The nodes this instance's jobs can run on: `{items:[{node_uuid,node_name,online,accelerator_vendor,gpus:[{index,name,memory_bytes,idle}],network_groups}]}` |
| `GET job-options?job=<job>&model=<param>:<model ID>` | The same dictionary as the console's start form (`model` is optional; with a model chosen, the nodes that cannot read it are marked) |
| `POST job-runs` | Start a run; the console's request, `gpus` rules, `group` and `wait` included (waiting for cards, see [Waiting for cards](#等卡)); returns the run |
| `GET job-runs?group=&state=&limit=&before=&include=result` | Its own instance's runs, newest first; with `include=result` each item carries the full result file (checks included), at most 50 to a page |
| `GET job-runs/{id}`, `POST job-runs/{id}/cancel`, `DELETE job-runs/{id}` | Read, cancel, delete a run |
| `GET job-run-groups/{group}?wait_seconds=&since=`, `POST job-run-groups/{group}/cancel` | A run group's summary (with a `marker`); cancel the whole group. With `since=<the last marker>` and `wait_seconds` (1–60) it is a long poll: it answers at once when the summary's `marker` differs from `since`, otherwise waits until it changes or `wait_seconds` is up (the server wakes on the runs' change events and does not poll) |
| `GET job-runs/{id}/logs?rank=&tail=` | The last lines of a rank's container logs (plain text, `tail` 1-200, default 200), not followed; a run that ended reads the logs the node stored; link to the console for live logs |
| `GET models?mine=true` | The models this instance registered `{items:[{id,name,source_id,job_run_id,created_at,console_path,deploy_path}]}`, newest first (`models` member) |
| `POST models` | Register a directory as a model, see [Registering a model](#登记模型) (`models` member) |
| `DELETE models/{id}` | Delete a model it registered (the files in the directory stay); another's or a missing one answers 404 `APP_MODEL_NOT_FOUND`, one a deployment uses 409 `APP_MODEL_IN_USE` (`id`, `count`) (`models` member) |

**On whose behalf.** A run the app starts is `created_via: "app"`. When the app acts for a signed-in user it may put the `X-GPUWorks-Identity` it received, as it was, in the request header `X-GPUWorks-On-Behalf-Of`: the platform verifies it with the instance's identity secret (valid for 10 minutes after it was issued, longer than the header's own 60 seconds, so the app may hold it a little before acting) and records that user as `created_by`; one that does not verify answers 400 `APP_ON_BEHALF_OF_INVALID` (`reason`: `signature`, `expired`, `instance`, `subject`). Without the header the run records no user, with one exception: when the run is in a run group whose first run was started by the same instance through the platform API with a verified on-behalf-of identity, within the last 7 days, the run records that user. That way a test that runs for hours does not lose its user in the later runs because the identity header expired; the group's first run is the record (there is no separate group row). A job run that calls the platform API through its own endpoint acts as its instance likewise.

**Limits.** At most 20 requests a second per instance (bursts of 40; beyond that 429 `APP_PLATFORM_BUSY` with `Retry-After`); at most 64 runs started through the platform API that have not ended (`APP_PLATFORM_RUNS_LIMIT`); a body of at most 256 KiB. Each request is logged on one line (instance, route, status, duration), never a token, a query or a body. A request without `wait` is still 409 when a card is busy; one with `wait` waits, see [Waiting for cards](#等卡).

### Registering a Model

`POST $GPUWORKS_PLATFORM_URL/v1/models`, with the body:

| Field | Description |
|---|---|
| `name` | Required, the model's name, 1–255 bytes |
| `source_path` | Required, the directory to register, a clean path relative to the data directory (not absolute, and it cannot climb out with `..`) |
| `base` | Optional, `instance` (default: relative to the instance's own data directory `${GPUWORKS_INSTANCE_DATA}`) or `app` (relative to the app's shared data directory `${GPUWORKS_APP_DATA}`) |
| `job_run_id` | Optional, the job run that produced the directory (it must be this instance's) |
| `description` | Optional, at most 512 bytes, the model's description when the directory has no README |

The platform reads the directory on the node that holds the data (for local storage, the node of the instance; for shared storage, preferably the node of rank 0 of the run named by `job_run_id`, then the instance's node, then any online node with the storage mounted): the same path as the console's "register a path that already exists on a node", so the directory must be exactly one complete model (an unfinished `.part` file, no model files, a parent directory and the like are refused), and after symbolic links are resolved it must still lie inside the data directory. The data directories are under the storage's `.gpuworks/apps/...`; a storage scan skips directories that start with a dot, but registering by path is not affected. On success it answers 201 `{id,name,source_id,job_run_id,created_at,console_path,deploy_path}`: the model's source is `local` and its source ID `app:<instance ID>/<name>` (registering the same name again from the same instance updates the same model); it lies on the storage the app's data is on and records the instance and the run that registered it; `console_path` is the model's address in the console (`/models?detail=<id>`) and `deploy_path` is the deploy form with this model chosen (`/deploy?model=<id>`), which the app can join to `GPUWORKS_CONSOLE_URL` to make links. After that it appears in the console's model list and can be deployed like any other model.

Errors: a `source_path` that breaks the rules is 400 `APP_MODEL_SOURCE_INVALID` (`reason`: `empty`, `absolute`, `outside`, `base`, `no_data`: the app has no data directory, `no_node`: no online node holds the data); a directory the node does not accept is 409 `APP_MODEL_REJECTED` (`reason`: `invalid`, `unavailable`, `path`); a `job_run_id` that is not a run of this instance is 404 `APP_JOB_RUN_NOT_FOUND`.

### A Job's Node-Local Endpoint

A job that declares `gateway`, `calls` or `platform` gets, for each run, an endpoint of its own on the node of each of its ranks: its port is allocated from the apps' port range for the run and released when the run (that rank) ends. The run gets the variables the resident service gets, with the same names and meanings: `GPUWORKS_GATEWAY_URL`, `GPUWORKS_GATEWAY_KEY`, `GPUWORKS_GATEWAY_PORT` (and `OPENAI_BASE_URL`, `OPENAI_API_KEY`), `GPUWORKS_APPS_URL`, `GPUWORKS_APPS_TOKEN`, `GPUWORKS_PLATFORM_URL`, `GPUWORKS_PLATFORM_TOKEN`, each with a value only when the matching capability is declared. The tokens and the gateway key are derived from the server's master secret by run ID (the gateway key starts with `sk-gwjob-`) and are valid only while the run has not ended and the request comes from the node of one of its ranks; they stop working the moment the run ends. The endpoint listens on the node's loopback (`http://127.0.0.1:<port>`), which only a container in the host network reaches, so the platform always runs such a job in the host network, whether or not the file writes `network: host`; `gpuworks app lint` prints a note (`note:`) for a job that does not, which is not a problem. The run acts as its instance: calling a model uses the instance's gateway key for usage (recorded as `app:<instance name>`, as for a resident service), and calling the platform API acts on the instance only. A job like this cannot be placed on a node whose agent does not support it (no `apps.jobs.endpoint` capability): `APP_JOB_NODE_INELIGIBLE` with `reason` `agent`.

### Waiting for Cards

When a start request carries `wait: {"timeout_seconds": N}` (1–86400), a run whose cards cannot be had now (busy, not enough idle cards, the cards the ranks' rules pick differ in number) is not refused but stored in the state `waiting`: it holds nothing (no cards, ports or models) and is sent to no node. When cards may have been released (a job run ends, an inference instance changes, merged into at most one round a second) and every 15 seconds, the platform claims cards for the waiting runs in creation order, trying at most 64 a round; claiming uses the same transaction as starting, and on success the run becomes `pending` and is sent to its nodes. The rules:

- **Every card is first come, first served.** A card that an earlier waiting run wants is busy (`reason` `queued`) for every later claim, with or without `wait`, so a later, smaller run does not take the cards an earlier waiting run wants; a run that wants other cards is not affected. A rank that names cards wants those cards; a rank whose cards are picked by a rule (`all_idle`, `count`) wants **every** card of its node.
- **`all_idle` does not wait for every card to be idle.** It claims all the cards idle at that moment once at least the job's `gpus.min` of them are.
- **A multi-node run claims together.** It claims only when every rank can claim its cards in the same transaction; otherwise it keeps waiting.
- **No priority, no preemption, no reservation.** The placement of inference deployments is not affected and never waits for a job: a deployment may take the idle cards a waiting run wants.
- **Bounded.** At most 32 waiting runs per instance and 1000 on the whole platform (beyond that 409 `APP_JOB_WAIT_LIMIT`); a run that has no cards by its deadline fails with `APP_JOB_WAIT_TIMEOUT`; a waiting run may be canceled at any time (it ends at once). Cards that do not exist, cards the job cannot use, and a node that cannot run it are still refused outright.
- The run's `waiting_since`, `wait_deadline` and `wait_reason` say since when it has waited, until when, and why it cannot have cards now (a code, with the cards and the node); the start form's `wait` gives the bounds and how many are waiting now.

### Workspaces

The `workspaces` member lets an app create **workspaces** for its own instance: long-lived containers on one node, of any image, holding zero or more whole cards while they run, keeping the container and its writable layer when stopped and releasing the cards, startable again (the cards may have been taken meanwhile: start without cards, or wait for them), with http ports opened through the platform's entry ports, tcp ports (SSH and the like) connected through the platform's tunnel, and the container savable as an image (a snapshot). The routes are below `$GPUWORKS_PLATFORM_URL/v1/workspaces`; every field of requests and answers, the states and the codes are in [The platform API for apps: workspaces](app-platform-api.md#工作空间workspaces). A workspace's cards are rows of the same card claim table as a job run's, under the same wait rule. The platform provides the mechanism only: templates, screens and idle policies are the app's. Below, an excerpt of the resident service of the first-party Compute containers app (`workspaces`):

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

### Storage Mount Grants

A workspace can always mount the instance's and the app's own data directories and platform models (read-only). To mount other paths of platform storages, an administrator gives the app **storage mount grants** when granting `platform.workspaces` (at import, or with "change permissions"): the body of the import request `POST /api/v1/app-catalog` and of the grants request `PUT /api/v1/app-catalog/{name}/grants` may carry

```json
{"storage_mounts": [{"storage_id": 3, "path_prefix": "datasets", "read_only": true}, {"storage_id": 5, "path_prefix": "", "read_only": false}]}
```

Each entry is a storage (`storage_id`), a clean prefix relative to its root (`path_prefix`, `""` for the whole storage less what the platform keeps) and whether it is read-only (`read_only`; omitted is `false`, read-write). What the platform keeps on a storage is in no grant: the `.gpuworks/` directory (every app's data, staging and trash), the hidden directories named `.gpuworks` beside model directories, and the model directories themselves (models are mounted as `model`, read-only); a workspace's `storage` mount can be neither the storage root, nor one of these paths, nor a directory that holds a model directory. When given it replaces the app's grants whole, omitted keeps them, `[]` clears them. A workspace's `storage` mount must lie within a grant, and a read-only grant's mounts must be read-only. Every row is checked, and a refusal is 400 `APP_STORAGE_GRANT_INVALID`: the error itself names the first problem, and `problems` lists each one, with the parameters `row` (1-based), `field` (`storage_id` or `path_prefix`) and `reason`: `required` (no storage chosen), `unknown_storage` (the storage does not exist, with `storage_id`), `path_absolute` (the prefix starts with `/`), `path_outside` (it climbs out of the storage with `..`), `path_too_long` (longer than `max` bytes), `path_invalid` (it holds a NUL), `path_reserved` (the prefix lies in a path the platform keeps: the `.gpuworks` directory or a model directory of a shared storage). An app that does not declare `platform.workspaces` is refused with `reason` `capability` (with `app`, no row). The same storage path on two rows is kept once. Each app in the app catalog lists its current grants under `storage_mounts`. Narrowing or removing a grant leaves running workspaces alone, but every start of a workspace checks its mounts against the grants as they are then (one no longer allowed answers 409 `WORKSPACE_MOUNT_REVOKED`, see [Platform API: mounts](app-platform-api.md#挂载)); the answer to saving grants lists the existing workspaces this affects under `ungranted_workspaces`. The grants are kept in a typed table, per app.

## Privileged Containers

With `privileged: true` on a service (resident or job) the platform runs its container privileged (`--privileged` on docker and nerdctl) once an administrator granted `privileged`; any other runtime fails it with `APP_PRIVILEGED_UNSUPPORTED`. A privileged container sees every device of the host and can change the host: granting it trusts the app with the machine. A job still holds only the cards it is given (a privileged job **claims** only those), though its container can technically see the others. So for a privileged job the card visibility variables (such as `CUDA_VISIBLE_DEVICES`, `ASCEND_RT_VISIBLE_DEVICES`) carry the **host** indexes or identifiers of the cards it was given, not numbers counted again from 0: the libraries in the container count every card of the host, and numbering from 0 would make the tools use the wrong cards. This goes through the same vendor-neutral path as the other device injection (how each vendor writes it when the container can see the host's devices); where a vendor cannot work out the host form, the ordinary form is kept. A job that only needs RDMA does not have to be privileged, see [RDMA](#rdma). `pid: host` and `cap_add` stay refused.

## APIs, Pages and Calls for Other Apps

Apps never talk to each other directly: an app calling an API another instance declares, or the console opening a page another app declares, always goes through the platform. The platform identifies the caller, checks that the target declared the API, forwards the request as it is (it does not read the body), and tells the target who is calling with a signed [identity header](#身份头). How to use it is in [Calling another app](../how-to/run-apps.md#调用另一个应用) and [Opening an app's page](../how-to/run-apps.md#打开应用的页面); the design is [ADR 0148](../adr/0148-apps-call-apps-through-the-platform.md).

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

(To show both sides at once, this snippet puts two resident services together; in fact they belong to two apps, as an app has at most one resident service.)

### api

The resident service's `x-gpuworks.api` is 1–32 APIs, each:

| Field | Description |
|---|---|
| `name` | Required, `[a-z][a-z0-9_-]{0,31}`, unique within the service (`APP_API_NAME`, `APP_API_NAME_DUPLICATE`) |
| `path` | Required, a path prefix: a clean path starting with `/`, without a query, fragment, `%` escape, backslash, empty segment, or `.` or `..` segment, and not ending with `/` unless it is `/` itself (`APP_API_PATH`, params `path` and `reason`). It covers itself and the paths below it by segment: `/api/runs` covers `/api/runs` and `/api/runs/7`, not `/api/runsx`. No two APIs' paths may cover each other (`APP_API_PATH_OVERLAP`, params `path` and `other`), so a request belongs to at most one API |
| `methods` | Optional, distinct methods out of `GET`, `HEAD`, `POST`, `PUT`, `PATCH`, `DELETE` and `OPTIONS`, in upper case; leaving it out means all seven; an empty list, or an unknown or repeated method, is `APP_API_METHOD` |
| `title` | Required, `{en, zh}` |
| `description` | Optional, `{en, zh}` |

`api` needs `web` on the same service (`APP_API_WITHOUT_WEB`): the platform forwards calls to the instance's web port, below `/app/<instance name>` for an instance in entry mode `path`. Only a request whose path falls below a declared API and whose method is in its `methods` is forwarded; the platform refuses any other, which never reaches the app. `api` on a job is `APP_RESIDENT_ONLY`.

### web.pages

`x-gpuworks.web.pages` is 1–32 pages that open with parameters, each:

| Field | Description |
|---|---|
| `key` | Required, `[a-z][a-z0-9_-]{0,31}`, unique (`APP_PAGE_KEY`, `APP_PAGE_KEY_DUPLICATE`) |
| `path` | Required, an absolute path below the entry, by the rules of a view's `path`, with no query of its own (`APP_PAGE_PATH`) |
| `title` | Required, `{en, zh}` |
| `description` | Optional, `{en, zh}` |
| `params` | Optional, at most 32 parameters (`APP_PAGE_PARAMS_COUNT`), declared and checked as [job parameters](#任务的-x-gpuworksjob) are (`type`, `default`, `required`, `min`, `max`, `options`), except that the name is a query parameter's name `[a-z][a-z0-9_]{0,31}` (`APP_PAGE_PARAM_NAME`), and not `lang`, `theme` or `tz`, which the console adds when it opens a page, nor one starting with `gpuworks_` (`APP_PAGE_PARAM_RESERVED`) |

The parameters reach the page as its query: the platform checks the given values against the declaration, adds the defaults and encodes them in declaration order, leaving out parameters without a value. The console opens the page at `/apps/open/<instance name>/<key>?<parameters>`.

### Hints the console gives a page

When the console embeds an instance's web page or opens it in a new tab (the entry, `views`, `web.pages`), it adds three hint parameters to the query; a page should follow them, but they are hints only:

| Parameter | Value |
|---|---|
| `lang` | The console's language: `zh` or `en` |
| `theme` | The console's colour scheme: `light` or `dark` (the console has only the light scheme for now, so always `light`) |
| `tz` | The browser's time zone, an IANA name such as `Asia/Shanghai` |

When the address already has a parameter of that name (a page that declares a parameter called `theme` or `tz`, say), the console neither overrides it nor adds another. A page should work without them: opened without the console, they are absent.

### calls

`x-gpuworks.calls: true` lets the service call other apps through the platform: it gets the platform variables `GPUWORKS_APPS_URL` and `GPUWORKS_APPS_TOKEN`, and referencing them needs `calls` (otherwise `APP_VARIABLE_NEEDS_CAPABILITY`). `calls` and `gateway` are independent: a service with only `calls` cannot use the models on `/v1`, and one with only `gateway` cannot call other apps. A job may write `calls` too; each of its runs calls through an endpoint of its own, see [A job's node-local endpoint](#任务的节点本地端点). In this version it is a boolean and lists no apps to call: what may be called is decided by the `api` the targets declare, and a caller may call any instance that declares an API.

## Job x-gpuworks.job

| Field | Description |
|---|---|
| `title` | Required, `{en, zh}` |
| `description` | Optional, `{en, zh}` |
| `gpus` | `{min: integer, exclusive: true}`. `min` defaults to 1 and is how many cards a run (each rank of a run over several nodes) holds at least; `0` makes the cards optional: a run with none picked uses the CPU only and can run on a node without a GPU, and cards picked are held exclusively; GPUs are always exclusive, `exclusive` may be left out and can only be `true` (`false` is `APP_GPUS_SHARED`: shared GPUs are not supported). Optional `vendors`: the accelerator vendors whose cards the job runs on (the platform's vendor names such as `nvidia`, `ascend`; an unknown or repeated one, or an empty list, is `APP_GPUS_VENDOR`), any vendor without it; optional `min_memory_gib`: the least memory of each card (GiB, an integer; a negative one is `APP_GPUS_MEMORY`). Cards that do not fit are marked unusable in the start form (`vendor`, `memory`), and a run that names one is refused |
| `network` | Optional, only `host`; required when `nodes.max` is above 1 |
| `nodes` | Optional, `{min, max}`: how many nodes one run may span, see [Multi-Node Jobs](#多节点任务). Without it the job is `{min: 1, max: 1}` |
| `params` | Optional, a list of parameters, see below |
| `cancel_grace_seconds` | Optional, an integer 1–3600, default 30: the seconds between SIGTERM and SIGKILL on a cancel; outside the range is `APP_JOB_CANCEL_GRACE_RANGE` (parameters `value`, `min`, `max`). The job should save a checkpoint and exit in that time |
| `rdma` | Optional, boolean; with `true` the container gets the node's RDMA devices, see [RDMA](#rdma); needs the administrator to grant `rdma` |
| `result_page` | Optional, the `key` of the page in the resident service's [`web.pages`](#webpages) that shows one run. That page must take exactly one parameter, a required `string`: the platform fills it with the run's ID (`GPUWORKS_JOB_RUN_ID` inside the job), and Open results in the console opens `/apps/open/<instance name>/<key>?<param>=<run ID>` directly. A name that is not a declared page is `APP_JOB_RESULT_PAGE_UNKNOWN`, a page whose parameters do not fit is `APP_JOB_RESULT_PAGE_PARAMS`. So the app keeps each run's results under `GPUWORKS_JOB_RUN_ID` |

A parameter reaches the job through the environment variable of the same name:

| Field | Description |
|---|---|
| `name` | Required, an environment variable name `[A-Z][A-Z0-9_]*`, not starting with `GPUWORKS_`, not the name of a [rank variable of multi-node jobs](#rank-变量) (`APP_PARAM_NAME_RANK_VARIABLE`, for every job), unique within the job |
| `type` | Required, `string`, `int`, `number`, `bool` (`true`/`false`), `enum` or `model` (a platform model, see [Model parameters](#模型参数); only for a job's parameters, a page parameter that writes it is `APP_PARAM_MODEL_PAGE`) |
| `default` | Optional; must parse as the `type`, lie within `min`/`max`, and for `enum` be one of `options` |
| `required` | Optional, boolean. With `true` and no default, the platform's form must be filled in |
| `title`, `description` | Optional, `{en, zh}` |
| `min`, `max` | Optional, for `int` and `number` only; `min` may not exceed `max` |
| `options` | Required for `enum` and for `enum` only: a non-empty list of distinct strings |

### Model Parameters

A parameter with `type: model` lets the start form pick a platform model; its value is the model's ID (a positive integer):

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

- The platform mounts the model's directory **read-only** into the container at `/gpuworks/models/<parameter name>` (`/gpuworks/models/BASE` above) and sets three variables: `<parameter name>` (the model ID), `<parameter name>_PATH` (the mount path) and `<parameter name>_NAME` (the model's name). The file may reference any one of them (`${BASE_PATH:-./models/base}`), and referencing any one counts as using the parameter; write any default (it only serves `docker compose run` without the platform). All three variables are in the container's environment whether or not the file writes them. With no model picked (not required), all three are empty and nothing is mounted.
- A model parameter may not write `default` (`APP_PARAM_MODEL_FIELD`), `min`/`max` or `options`; no other parameter may take the names `<parameter name>_PATH` or `<parameter name>_NAME` (`APP_PARAM_MODEL_VARIABLE`); a command in string form may not reference these variables (`APP_COMMAND_PARAM`).
- The node of every rank of the run must **already** be able to read the model's files: in the node's local storage, or on a shared storage the node mounts (an nfs_cache storage must already be in the node's cache), by the same rules as a deployment reading a model. When it cannot, the answer is 409 `APP_JOB_MODEL_NOT_PRESENT` (`reason` is the model location's reason); a model that does not exist is 404 `APP_JOB_MODEL_NOT_FOUND`. **A job run never downloads or copies a model**: ask the administrator to put it there first. The start form's `model_params` lists the models to pick from (each with `id`, `name` and `source_id`: the source ID the model was registered with, such as `Qwen/Qwen3-0.6B`, an empty string when none, by which an app finds the model its template is based on instead of guessing from the display name), and with `?model=<param>:<ID>` it marks the nodes that cannot read it (`reason` `model`).
- The run records the models it used (for each rank: the model ID, its name at the time, the path on the node, the files' revision) in its `models`; deleting the model later does not change the record. When the directory is gone from the node the run fails with `APP_JOB_MODEL_MOUNT_FAILED`. It needs the node's agent to have the `apps.jobs.models` capability.

### RDMA

A single-node job that needs RDMA (to measure IB bandwidth, say) without a whole privileged container writes `x-gpuworks.job.rdma: true`: the container gets `/dev/infiniband`, unlimited memlock and the `IPC_LOCK` capability, the same (one set of options) as the ranks of a multi-node run on the host's RDMA network get, with no need for `privileged`. It needs the administrator to grant `rdma`. It takes effect only on runtimes that have these options, which are docker and nerdctl. On a node without `/dev/infiniband` (no RDMA kernel modules loaded) the node leaves that device out and keeps the other options, so the job still starts: the app finds and reports that there is no RDMA device rather than its container failing to start.

## Multi-Node Jobs

`x-gpuworks.job.nodes` says how many nodes one run may span:

```yaml
x-gpuworks:
  job:
    network: host
    nodes:
      min: 1
      max: 64
```

| Field | Description |
|---|---|
| `min` | An integer, at least 1, default 1. Below 1 is `APP_NODES_MIN` (parameter `min`) |
| `max` | An integer, not below `min` and at most 64, default `min`. Below `min` is `APP_NODES_RANGE` (parameters `min`, `max`), above 64 is `APP_NODES_MAX` (parameters `max`, `limit`) |

Another key inside `nodes` is `APP_EXTENSION_KEY_UNKNOWN`, a value that is not an integer is `APP_WRONG_TYPE`. A job whose `nodes.max` is above 1 must write `network: host` so that its processes on the different nodes reach each other, otherwise `APP_NODES_NEED_HOST_NETWORK`. A job without `nodes` is a single-node job.

On the platform a multi-node run is started from the console or the API, and the platform runs the job once on each node (one **rank**) and sets the rank variables for each.

### Rank Variables

Rank variables are the second class of variables the platform supplies, besides the platform variables, and only a job whose `nodes.max` is above 1 may reference them. The names are the ones the multi-node inference launch uses:

| Variable | Meaning | Default it must be written with | What the platform gives on a multi-node run |
|---|---|---|---|
| `NNODES` | The number of nodes in the run | `1` | The number of ranks |
| `NODE_RANK` | This node's rank | `0` | The 0-based rank; rank 0 is the master |
| `NODE_ADDR` | This node's address | Any | This node's address on the compute network the ranks share, else its management address |
| `MASTER_ADDR` | The master's address | Any | The same kind of address of rank 0's node |
| `MASTER_PORT` | The rendezvous port | Any | A port the platform reserves for the run on rank 0's node, from the apps' port range, released when the run ends |

Rules:

- Every reference carries a default (`${NNODES:-1}`), otherwise `APP_PLATFORM_DEFAULT_MISSING`; one variable has the same default everywhere in the file, otherwise `APP_PLATFORM_DEFAULT_DIFFERS`.
- The default of `NNODES` must be `1` and that of `NODE_RANK` must be `0`, so that `docker compose run` without the platform is a one-node run; otherwise `APP_RANK_DEFAULT` (parameters `variable`, `want`, `written`).
- They may appear in the values of `environment`, `command` and `entrypoint`, not in the source of a `volumes` entry. In a `command`/`entrypoint` written as one string, the default may likewise not contain whitespace, quotes or backslashes (`APP_COMMAND_DEFAULT`).
- The resident service and a job whose `nodes.max` is not above 1 that reference one get `APP_RANK_VARIABLE_SINGLE_NODE` (parameters `variable`, `service`).
- A job parameter may not take one of these names (`APP_PARAM_NAME_RANK_VARIABLE`), and they need no declaration.
- A single-node run (also a run of a job with `nodes.max` above 1 that uses one node) is given no rank values: every reference takes the default written in the file.

On a multi-node run the platform also sets the following environment variables in each node's container, for choosing the network. They are not interpolated, and a variable of the same name in the file's own `environment` wins:

| Environment variable | Value |
|---|---|
| `NCCL_SOCKET_IFNAME`, `GLOO_SOCKET_IFNAME` | The interface of the compute network the ranks share |
| `NCCL_IB_DISABLE` | `1` on Ethernet, `0` on host RDMA |
| `NCCL_NET`, `NCCL_IB_HCA`, `UCX_NET_DEVICES` | Set on host RDMA only: `NCCL_NET=IB`, `NCCL_IB_HCA` is the rails in use, `UCX_NET_DEVICES` likewise |

On host RDMA the container also gets `/dev/infiniband`, unlimited memlock and the `IPC_LOCK` capability.

## Variables

A compose file may write variables in two forms only: `${NAME}` and `${NAME:-default}`; `$$` is a literal `$`. Compose's other forms—`$NAME`, `${NAME-default}`, `${NAME:?error}`, `${NAME:+alternative}`, a variable nested in a default—are errors: they behave differently for an empty and an unset variable, or fail the whole file, so the same file would run differently on and off the platform. Variables may appear only in the values of `command`, `entrypoint` and `environment` and in the source of `volumes` (and in the one `ports` form above); `image`, container paths and the metadata in `x-gpuworks` are literal.

Platform variables:

| Variable | Value on the platform | Needs |
|---|---|---|
| `GPUWORKS_WEB_PORT` | The node port the platform assigns to the web interface | `web` |
| `GPUWORKS_WEB_HOST` | `127.0.0.1` | `web` |
| `GPUWORKS_BASE_PATH` | The sub-path the entry gives the interface: `/app/<instance name>` (no trailing `/`) in entry mode `path`, `/` otherwise | `web.base_path: true` |
| `GPUWORKS_IDENTITY_SECRET` | The secret to verify the [identity header](#身份头) with, one per instance (64 hexadecimal digits); empty without the platform | `web` |
| `GPUWORKS_GATEWAY_URL` | The model gateway address (`.../v1`) | `gateway: true` |
| `GPUWORKS_GATEWAY_KEY` | The model gateway key | `gateway: true` |
| `GPUWORKS_GATEWAY_PORT` | The model gateway's port on the node | `gateway: true` |
| `GPUWORKS_APPS_URL` | Where the service calls other apps: `http://127.0.0.1:<port>/apps` on the node-local endpoint, without a trailing `/`; empty without the platform (write `${GPUWORKS_APPS_URL:-}`), meaning there is no platform and nothing to call | `calls: true` |
| `GPUWORKS_APPS_TOKEN` | The token the service calls other apps with (`gwapps_` and 64 hex digits), one per instance and generation; empty without the platform | `calls: true` |
| `GPUWORKS_PLATFORM_URL` | The platform API: `http://127.0.0.1:<port>/platform` on the node-local endpoint; empty without the platform | `platform` |
| `GPUWORKS_PLATFORM_TOKEN` | The token for the platform API (`gwplat_` and 64 hex digits), one per instance and generation for a resident service, one per run for a job; empty without the platform | `platform` |
| `GPUWORKS_CONSOLE_URL` | The console's external address as the server knows it: the server address recorded when the node it runs on was installed (such as `https://gpu.example.com`, no trailing `/`); empty when the server does not know it (a node the server dials in to, say) and without the platform. An app in port mode may use it to link to console pages (such as the `deploy_path` that registering a model returns). The value is substituted when the container is created | None |
| `GPUWORKS_APP_DATA` | The data directory shared by the app | A volume source only |
| `GPUWORKS_INSTANCE_DATA` | The instance's own data directory | A volume source only |

Rules:

- Every reference to a platform variable carries a default (`${GPUWORKS_APP_DATA:-./data}`; an empty default such as `${GPUWORKS_GATEWAY_KEY:-}` is fine). This is what lets `docker compose up` run the file without the platform; the platform always substitutes its own value, never the default.
- One platform variable has the same default everywhere in the file; otherwise compose would run with two values (one port in the command and another in `ports`, say).
- Any other name starting with `GPUWORKS_` is `APP_PLATFORM_VARIABLE_UNKNOWN`.
- The resident service uses platform variables only; any other variable is `APP_VARIABLE_IN_RESIDENT`: write a literal. A multi-node job may also use the [rank variables](#rank-变量).
- In a `command`/`entrypoint` written as one string, a variable's default may not contain whitespace, quotes or backslashes (compose substitutes before splitting and would split it into other words), and a job parameter may not be used; write a list instead.

## Identity Header

Every request the platform's web entry forwards to an app carries an `X-GPUWorks-Identity` header naming the account that is asking; a header of that name the browser sent is replaced, so an app can tell who the user is without a sign-in of its own. The value is two unpadded base64url parts joined by `.`:

```
<payload>.<signature>
payload   = base64url(JSON)
signature = base64url(HMAC-SHA256(key = the string of GPUWORKS_IDENTITY_SECRET as given, message = the ASCII text of <payload>))
```

The JSON keys:

| Key | Type | Meaning |
|---|---|---|
| `sub` | string | The kind of caller: absent for a signed-in account, `app` for another app instance calling through the platform |
| `uid` | integer | The account's numeric ID (for an account only) |
| `usr` | string | The username (for an account only) |
| `role` | string | `admin` or `user` (for an account only; only administrators open apps in this version) |
| `app` | string | The calling instance's app name (only when `sub` is `app`) |
| `ins_from` | string | The calling instance's name (only when `sub` is `app`) |
| `ins` | string | The instance name the request is for |
| `iat` | integer | When it was issued, unix seconds |
| `exp` | integer | When it expires, unix seconds (60 seconds after issue) |

Requests from the web entry and from `/api/v1/apps/...` are an account's; requests from an app calling an app (`$GPUWORKS_APPS_URL`) are `sub: app`, for example `{"ins":"notes","iat":1796126400,"exp":1796126460,"sub":"app","app":"flows","ins_from":"pipeline"}`.

**Compatibility rule.** The payload only grows: an existing key never changes its meaning; a verifier ignores keys it does not know; a new kind of caller is a new `sub` value, and a verifier must refuse a `sub` it does not know; a later field narrowing who may call (a tenant or a project) is a new key, which an app that needs it requires to be present. The header's format (two base64url parts) stays. So a verifier written before `sub` existed either refuses an app call for lack of the account's keys (an implementation that requires `uid`, `usr` and `role`) or sees a request with no account and no role, never an administrator; an app that authorizes by `role` stays safe.

To verify: compare the signature in constant time, then decode the JSON, and refuse it once the current time is at or past `exp`. Each instance has its own secret, derived from the platform's master secret, the same for the same instance across server restarts; it verifies only the headers meant for its instance and cannot sign one for another. With `GPUWORKS_IDENTITY_SECRET` empty (running without the platform) there is no trusted identity, and an app should trust no identity header. The first-party apps repository's `sdk/go/runkit` has a standard-library-only Go implementation (`VerifyIdentity`). The platform's signer is checked against a fixed set of test vectors, in `internal/server/appentry/testdata/identity_golden.json` in the platform repository, and an implementation in any language should test against it: secret `6b1d4c9e0a7f3d2b8c5e1f4a9d7b3c6e2f8a1d5c9b4e7f0a3d6c2b8e5f1a4d7c`, identity `{"uid":7,"usr":"alice","role":"admin","ins":"notes","iat":1796126400,"exp":1796126460}`, header value

```
eyJ1aWQiOjcsInVzciI6ImFsaWNlIiwicm9sZSI6ImFkbWluIiwiaW5zIjoibm90ZXMiLCJpYXQiOjE3OTYxMjY0MDAsImV4cCI6MTc5NjEyNjQ2MH0.9K4BAaXcG96E0F5TKy4RuDD_hmvZGMqgJ9Lf7FuWpGU
```

With the same secret, the app-call vector is the `sub: app` identity above, and the header value is (also under `app_call` in `identity_golden.json`):

```
eyJpbnMiOiJub3RlcyIsImlhdCI6MTc5NjEyNjQwMCwiZXhwIjoxNzk2MTI2NDYwLCJzdWIiOiJhcHAiLCJhcHAiOiJmbG93cyIsImluc19mcm9tIjoicGlwZWxpbmUifQ.yVCRV57KRKjqX-pDEuVV4whmKDI3WVe1m9ed_r9HVBg
```

**The sub-path.** An instance in entry mode `path` (its resident service declaring `web.base_path: true` and the app granted `console_origin`) is opened at `/app/<instance name>/` on the console's own origin, and `GPUWORKS_BASE_PATH` is `/app/<instance name>`; the platform forwards the path as it is, without stripping the prefix, so every page, asset and API of the app must be below it, and the platform redirects `/app/<instance name>` to `/app/<instance name>/`. Requests carry none of the console's cookies and no `Authorization` header, and the cookies the app sets hold only within its prefix (see [Install Apps and Run Instances](../how-to/run-apps.md#打开实例的网页)). In entry mode `port` the app is at the root of an origin of its own and `GPUWORKS_BASE_PATH` is `/`.

**A form cannot lead to another origin.** In entry mode `path`, `'self'` in the app's CSP is the console's origin, and browsers check `form-action` on the redirects that follow a form submission as well; so when the app's own CSP says `form-action 'self'` (or stricter), a form posted to its path that redirects to another origin (its own entry port, an external sign-in page and the like) is blocked by the browser. In practice: post forms only to the app's own path and answer there; to go to another origin, open it with a link in a new window (`<a target="_blank" rel="noopener">`) instead of a redirect after a form submission.

## The Four Rules a Job Follows

1. **Mark a job with both `profiles` and `x-gpuworks.job`.** `profiles` alone is `APP_PROFILES_WITHOUT_JOB`, `x-gpuworks.job` alone is `APP_JOB_WITHOUT_PROFILES`. `profiles` keeps `docker compose up` from starting it; `x-gpuworks.job` tells the platform what it needs.
2. **Use only your own parameters, and use each of them.** Every variable of a job other than the platform's (and the rank variables of a multi-node job) must be one of its declared parameters (otherwise `APP_VARIABLE_UNDECLARED`); every declared parameter is referenced at least once in the service's `environment`, `command` or `entrypoint` (otherwise `APP_PARAM_UNREFERENCED`).
3. **Write the declared default where you reference a parameter.** When a parameter declares a default, each reference carries the same default (`${DURATION:-600}` for `default: 600`); a missing one is `APP_PARAM_REFERENCE_NO_DEFAULT`, a different one (including a default on a reference to a parameter that declares none) is `APP_PARAM_DEFAULT_DIFFERS`. A run without the platform and a run on the platform with the defaults then behave the same.
4. **The platform assigns GPUs, exclusively.** A job's GPU needs go in `x-gpuworks.job.gpus` only; device stanzas exist for running without the platform and are ignored on it; shared GPUs cannot be requested. A job has no web interface, sandbox or `ports` either.

## How a Job Runs on the Platform

Each time the platform runs a job (a **job run**) it does so for an app instance, in one container created on the chosen node and run once:

- **Data directories**: `${GPUWORKS_APP_DATA}` and `${GPUWORKS_INSTANCE_DATA}` take that instance's values, the very directories its resident service binds, so the resident service sees what the job writes. When the instance's data is on a local storage, its jobs run only on the instance's node.
- **Parameters**: the form's values (a parameter left out takes its declared default) are substituted for `${NAME}` in the file, and every parameter is also an environment variable of its own name in the container, whether or not the file's `environment` names it.
- **Environment the platform adds**: `GPUWORKS_JOB_RUN_ID` is the job run's ID, for naming what the job writes into the data directory; `GPUWORKS_GPU_INDEXES` are the host indexes of its cards (comma-separated, in the order the container sees them, so the app reports the card numbers the console shows), `GPUWORKS_NODE_NAME` is the node's name, `GPUWORKS_CANCEL_GRACE_SECONDS` is the seconds between SIGTERM and SIGKILL on a cancel (the run's `cancel_grace_seconds`, see "Cancel" below), `GPUWORKS_RESULT_FILE` is the path of the [result file](#结果文件) and `GPUWORKS_PROGRESS_FILE` the path of the [progress file](#进度文件) (in the same per-run, per-rank directory `/run/gpuworks-result` as the result file), and each model parameter has `<parameter name>`, `<parameter name>_PATH` and `<parameter name>_NAME`; the node's proxy (`HTTP_PROXY` and the others, `NO_PROXY` always holding the loopback) and `TZ` are set as well. The card visibility variables (`CUDA_VISIBLE_DEVICES`, `ASCEND_VISIBLE_DEVICES` and the like) are set by the platform for the node's vendor; the container sees only the cards it was given.
- **GPUs**: the platform gives the job the chosen idle cards exclusively and injects the devices as the node's vendor needs. The file's device declarations (`deploy.resources.reservations.devices`, `gpus`, `devices`, `runtime`) are ignored. A job uses only the cards it was given. A job with `gpus.min: 0` may be run with no card: such a run holds none, gets no device, and can run on a node without a GPU; cards picked are held exclusively as usual.
- **Network**: with `x-gpuworks.job.network: host` the job uses the node's host network, otherwise the container runtime's default network; a job that declares `gateway`, `calls` or `platform` uses the host network whether or not it writes `network: host`, because its [node-local endpoint](#任务的节点本地端点) is on the node's loopback.
- **Shared memory**: when the service writes `shm_size`, the container's `/dev/shm` is set to it.
- **Several nodes**: a job whose `nodes.max` is above 1 may run across nodes, see [Multi-Node Jobs](#多节点任务); one container runs on each node, with its own rank values substituted.
- **Exit code**: the exit code is the result: 0 succeeds, anything else fails (`APP_JOB_EXITED`, with `exit_code`); a job killed for running out of memory is `APP_JOB_OOM_KILLED`. There is no health probe, and the platform does not restart it.
- **Cancel**: the platform sends the container's main process SIGTERM, then SIGKILL after the job's `cancel_grace_seconds` (default 30 seconds). To save a checkpoint on a cancel, handle SIGTERM and exit within the grace period (the run is then `canceled`); as the container's process 1, a program that does not handle SIGTERM is not ended by it and waits for SIGKILL. The run's `cancel_grace_seconds` gives its grace period (the value when it was created), and `GPUWORKS_CANCEL_GRACE_SECONDS` in the container is the same number, so the job plans its checkpoint by it instead of copying the number into code (the variable is empty without the platform).
- **Waiting for cards**: a run started with `wait` waits when the cards cannot be had, see [Waiting for cards](#等卡).
- **Progress**: the job may write its progress to `$GPUWORKS_PROGRESS_FILE`, see [Progress File](#进度文件).
- **Models**: a parameter with `type: model` mounts the picked model into the container read-only, see [Model parameters](#模型参数).
- **Endpoint**: a job that declares `gateway`, `calls` or `platform` has a node-local endpoint of its own for each run, see [A job's node-local endpoint](#任务的节点本地端点).
- **Logs**: once the container exits, the node stores the last 10 MiB of its logs in the agent's state directory and removes the container (an exited container pins the old image); after that the console's and the platform API's log routes read the stored logs, which are deleted with the run. When storing the logs fails, the container is kept until the run is deleted.
- **Results**: detailed results go into the data directory, named by `GPUWORKS_JOB_RUN_ID`, and the app's own page shows them; for a job that declares `result_page` the console's Open results opens the page that shows that one run. The platform records the exit code, the container's logs (readable until the job run is deleted) and the [result file](#结果文件) the job writes.
- **Privileges**: a service with `privileged: true`, granted, runs privileged, see [Privileged containers](#特权容器).
- **Console address**: `${GPUWORKS_CONSOLE_URL}` is the console's external address (empty when unknown), see [Variables](#变量).

## Progress File

While it runs a job may write its progress to `$GPUWORKS_PROGRESS_FILE` (`progress.json` in the same directory as the result file; the variable is empty without the platform), rewriting the **whole** file each time (write a temporary file, then rename it):

```json
{"schema": 1, "step": 120, "total": 1000, "eta_seconds": 340,
 "message": {"en": "Epoch 2 of 8", "zh": "第 2 轮，共 8 轮"},
 "metrics": [{"name": "loss", "value": 1.23, "unit": ""}]}
```

| Field | Description |
|---|---|
| `schema` | Required, `1` |
| `step`, `total`, `eta_seconds` | Optional, non-negative integers: which step it is on, how many steps there are, the estimated seconds left |
| `message` | Optional, `{en, zh}`, `en` required |
| `metrics` | Optional, at most 8 of `{name, value, unit}` (`name` and `value` required) |

The file is at most 4 KiB, each string at most 128 bytes, and any key it does not know is refused; the JSON Schema is [app-progress.schema.json](app-progress.schema.json). The node reads the file when its modification time changes, at most once every 5 seconds, and reports it only when the content changed; when the container exits it reads the file a last time and, if it changed, reports it with the final status, so progress written in the last seconds before the exit is not lost; after checking it the platform keeps only each rank's **latest** one (no history: the app saves its own curves), given in the run's `progress_detail` (rank 0's) and in `ranks[].progress_detail`, with an `updated_at`. A file that does not pass is ignored and the previous one kept; after the run ends it is no longer updated. The run's `progress` field is still only the image pull progress.

## Result File

Before it exits a job may write a structured result to `$GPUWORKS_RESULT_FILE` (the platform binds a directory of each run's, each rank's, own into the container, and the file is `result.json` in it; without the platform the variable is empty and nothing is written). The node reads it once the container exited, the platform checks it and keeps it in typed tables, the console shows it beside the run, and the node page gathers each card's latest checks. **The exit code still decides success and failure**: the file says what was measured and found. The design: [ADR 0151](../adr/0151-structured-job-results.md); the JSON Schema: [app-result.schema.json](app-result.schema.json).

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

| Field | Description |
|---|---|
| `schema` | Required, `1` |
| `verdict` | Required, `pass`, `warn` or `fail` |
| `headline` | Optional, the run's one figure: `label` (`{en, zh}`, `en` required), `value` (a number), `unit` |
| `checks` | Optional, at most 256: `id` (required); `status` (required, one of `pass`, `warn`, `fail`, `skip`, `na`; `skip` and `na` are not passes); `entity` (optional, `{kind: node \| gpu \| link, gpu_index}`; `gpu` needs `gpu_index`, `node` takes none); `code` (optional, an UPPER_SNAKE code of the app's) with `params` (at most 16 strings); `metrics` (at most 16 `{name, value, unit}`); `title` (`{en, zh}`) |

`gpu_index` is the card's **host** index, the number the console shows: the container's card i is item i of `$GPUWORKS_GPU_INDEXES` (comma-separated). Every string is at most 256 bytes, the file at most 64 KiB, and an unknown key is refused. Write it atomically (a temporary file, then a rename).

A file that does not pass (too large, not JSON, off the schema, unreadable) leaves the run ending by its exit code with an `APP_JOB_RESULT_INVALID` warning (`reason`: `too_large`, `json`, `schema`, `unreadable`; `path`: the field at fault). A verdict that disagrees with the exit code (exit 0 with `fail`, or another code with `pass` or `warn`) is kept as reported and flagged inconsistent (`consistent: false`); the run's success or failure is still its exit code. Over several nodes each rank writes its own; the run's verdict is the worst of its ranks' and its headline rank 0's. A result is kept and deleted with its run.

## Complete Example

A burn-in app: the resident service `web` lists the logs of past runs with Python's built-in HTTP server, and the job `burn` runs gpu-burn on the GPUs it is assigned for `DURATION` seconds, writing its log to the app's data directory.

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

What `gpuworks app lint` prints for it:

```text
gpu-burn/compose.yaml: app gpu-burn is valid (resident service: web; jobs: burn)
note: services.web.ports: accepted, ignored on the platform: the platform runs containers in the host network and opens the web entry itself; ports only publishes the web port under plain compose
note: services.burn.deploy: accepted, ignored on the platform: the platform's scheduler assigns the job's devices; this stanza only gives the job GPUs under plain compose
```

## Running Without the Platform

In the app directory:

```bash
docker compose config                         # check the file
docker compose up -d                          # start the resident service: http://127.0.0.1:8080/
docker compose run --rm burn                  # run the job once with its defaults
DURATION=60 docker compose run --rm burn      # another value: compose substitutes ${DURATION:-600}
docker compose down
```

Every platform variable takes the default written in the file, and the data directory is `./data`. On the platform, the same file's platform variables take the platform's values, job parameters come from the platform's form (a parameter left empty takes its declared default), and device stanzas and `ports` are ignored.

## Checking: gpuworks app lint

```bash
gpuworks app lint DIR
```

Reads `DIR/compose.yaml` (or `compose.yml`) and lists every problem at once, one per line as `file:line:column: YAML path: code: message`, in the order they appear in the file; for a valid app it prints a summary and a note (`note:`) for each key the platform ignores, for each job the platform runs in the host network without `network: host`, and for each address in `image_sources` that names none of the services' images. It exits 0 for a valid app, 1 when the file has problems, and 2 when the directory does not exist or holds no compose file. See the [CLI Reference](cli.md#gpuworks-app).

## Problem Codes

A problem code is a stable identifier; the message is only an English fallback, never something to match.

| Code | Meaning |
|---|---|
| `APP_YAML_INVALID`, `APP_FILE_EMPTY`, `APP_MULTIPLE_DOCUMENTS` | Not valid YAML, an empty file, more than one YAML document |
| `APP_WRONG_TYPE` | A value of the wrong type (parameter `want`: mapping, list, value, boolean, integer, number) |
| `APP_ANCHOR_UNSUPPORTED`, `APP_KEY_INVALID`, `APP_KEY_DUPLICATE` | An anchor or alias, a merge key or a key that is not plain text, a repeated key |
| `APP_FIELD_REQUIRED` | A required field is missing |
| `APP_KEY_UNSUPPORTED` | A compose key the format does not take (reasons in the tables above) |
| `APP_EXTENSION_KEY_UNKNOWN` | An unknown field inside `x-gpuworks` |
| `APP_NAME_INVALID`, `APP_SERVICE_NAME_INVALID` | The app name or a service name breaks the naming rule |
| `APP_SCHEMA_UNSUPPORTED` | `schema` is not 2 |
| `APP_TEXT_INCOMPLETE`, `APP_TEXT_LANGUAGE` | A text lacks `en` or `zh`, or uses another language |
| `APP_VARIABLE_FORBIDDEN` | A variable where nothing is interpolated |
| `APP_IMAGE_INVALID` | An image reference is empty or holds whitespace |
| `APP_IMAGE_SOURCE_MISMATCH` | An address in `image_sources` is in the repository of a service's image but has another tag or digest (parameters `source`, `image`), see [Further pull addresses of the images](#镜像的其他拉取地址) |
| `APP_DATA_PREFER`, `APP_DATA_MISSING`, `APP_DATA_UNUSED` | A wrong `data.prefer`, a data directory bound without `data`, `data` without a binding |
| `APP_DATA_DOWNGRADE` | `data.downgrade` is neither `allowed` nor `refused` |
| `APP_VERSION_INVALID`, `APP_REQUIRES_PLATFORM` | `version` is not a quoted semantic version; `requires.platform` cannot be read (parameter `reason`) |
| `APP_SERVICES_MISSING` | No service |
| `APP_RESIDENT_EXTRA` | A second resident service |
| `APP_PROFILES_WITHOUT_JOB`, `APP_JOB_WITHOUT_PROFILES`, `APP_PROFILES_INVALID` | Only one of a job's two marks, empty `profiles` |
| `APP_PORTS_NOT_RESIDENT`, `APP_PORTS_WITHOUT_WEB`, `APP_PORTS_SHAPE` | `ports` on a job, on a resident service without `web`, or not the one accepted form |
| `APP_DEVICES_ON_RESIDENT`, `APP_DEPLOY_UNSUPPORTED` | A device stanza on the resident service, `deploy` content other than device reservations |
| `APP_RESIDENT_ONLY` | `web`, `sandbox` or `api` on a job |
| `APP_PLATFORM_EMPTY`, `APP_PLATFORM_MEMBER_UNKNOWN`, `APP_PLATFORM_MEMBER_DUPLICATE` | An empty `platform`, an unknown platform API (params `member`, `allowed`), one listed twice |
| `APP_COMMAND_EMPTY`, `APP_COMMAND_QUOTE`, `APP_COMMAND_BACKSLASH`, `APP_COMMAND_SHELL_OPERATOR` | An empty command, an unterminated quote, a trailing backslash, an unquoted shell operator |
| `APP_COMMAND_PARAM`, `APP_COMMAND_DEFAULT` | A job parameter in a string command, a variable default that would be split |
| `APP_ENV_NAME_INVALID`, `APP_ENV_RESERVED`, `APP_ENV_DUPLICATE`, `APP_ENV_VALUE_MISSING` | An invalid environment variable name, one the platform sets, a repeated one, one without a value |
| `APP_VOLUME_SYNTAX`, `APP_VOLUME_SOURCE`, `APP_VOLUME_TARGET`, `APP_VOLUME_MODE`, `APP_VOLUME_DUPLICATE` | A volume's syntax, source, container path or mode is wrong, or a container path repeats |
| `APP_VOLUME_LABEL_TARGET`, `APP_VOLUME_LABELS_EMPTY` | A `volume_labels` key that is not a volume of the service, an empty `volume_labels` |
| `APP_HEALTH_PATH`, `APP_VIEWS_COUNT`, `APP_VIEW_KEY`, `APP_VIEW_KEY_DUPLICATE`, `APP_VIEW_PATH` | The web health path or the list of views breaks its rules |
| `APP_SANDBOX_UNSUPPORTED` | `sandbox` is not `docker` |
| `APP_API_COUNT`, `APP_API_NAME`, `APP_API_NAME_DUPLICATE`, `APP_API_PATH`, `APP_API_PATH_OVERLAP`, `APP_API_METHOD`, `APP_API_WITHOUT_WEB` | `api` empty or longer than 32, a name that breaks the rules or repeats, a path that breaks the rules, two paths that cover each other, a method unknown or repeated or an empty list, a service without `web` |
| `APP_PAGES_COUNT`, `APP_PAGE_KEY`, `APP_PAGE_KEY_DUPLICATE`, `APP_PAGE_PATH`, `APP_PAGE_PARAMS_COUNT`, `APP_PAGE_PARAM_NAME`, `APP_PAGE_PARAM_RESERVED` | `pages` empty or longer than 32, a key that breaks the rules or repeats, a path that breaks the rules, more than 32 parameters, a parameter name that is no query parameter name, a parameter named `lang`, `theme` or `tz` or starting with `gpuworks_` |
| `APP_GPUS_MIN`, `APP_GPUS_SHARED`, `APP_NETWORK_UNSUPPORTED` | A negative `gpus.min`, shared GPUs requested, a `network` other than `host` |
| `APP_GPUS_VENDOR`, `APP_GPUS_MEMORY` | An unknown or repeated vendor in `gpus.vendors`, or an empty list (params `vendor`, `reason`); a negative `gpus.min_memory_gib` (param `value`) |
| `APP_NODES_MIN`, `APP_NODES_MAX`, `APP_NODES_RANGE` | `nodes.min` below 1, `nodes.max` above 64 (parameters `max`, `limit`), `nodes.max` below `nodes.min` |
| `APP_NODES_NEED_HOST_NETWORK` | `nodes.max` above 1 without `network: host` |
| `APP_RANK_VARIABLE_SINGLE_NODE`, `APP_RANK_DEFAULT` | A rank variable referenced by the resident service or a single-node job; a default of `NNODES` other than `1` or of `NODE_RANK` other than `0` |
| `APP_PARAM_NAME_RANK_VARIABLE` | A parameter takes a rank variable's name |
| `APP_JOB_CANCEL_GRACE_RANGE` | `cancel_grace_seconds` is outside 1–3600 (params `value`, `min`, `max`) |
| `APP_PARAM_MODEL_FIELD`, `APP_PARAM_MODEL_VARIABLE`, `APP_PARAM_MODEL_PAGE` | A model parameter writes `default` (params `param`, `field`), another parameter takes a variable name derived from a model parameter (params `param`, `variable`), a page parameter writes `type: model` |
| `APP_JOB_RESULT_PAGE_UNKNOWN`, `APP_JOB_RESULT_PAGE_PARAMS` | `result_page` is not a page of the resident service's `web.pages`; that page does not take exactly one required `string` parameter (params `job`, `page`) |
| `APP_SHM_SIZE_INVALID`, `APP_SHM_SIZE_RANGE` | A `shm_size` that is not a compose size, is 0, or exceeds 64 GiB |
| `APP_PARAM_NAME`, `APP_PARAM_NAME_RESERVED`, `APP_PARAM_DUPLICATE`, `APP_PARAM_TYPE` | A parameter name that breaks the rule, starts with `GPUWORKS_` or repeats; a wrong type |
| `APP_PARAM_DEFAULT`, `APP_PARAM_DEFAULT_RANGE`, `APP_PARAM_DEFAULT_OPTION` | A default that does not parse as its type, lies out of range, or is not an option |
| `APP_PARAM_RANGE_TYPE`, `APP_PARAM_RANGE_INVALID`, `APP_PARAM_OPTIONS_MISSING`, `APP_PARAM_OPTIONS_TYPE`, `APP_PARAM_OPTION_DUPLICATE` | `min`/`max` on a non-numeric type or `min` above `max`; an `enum` without options, options on a type other than `enum`, a repeated option |
| `APP_PARAM_UNREFERENCED`, `APP_PARAM_DEFAULT_DIFFERS`, `APP_PARAM_REFERENCE_NO_DEFAULT` | A parameter never referenced, a reference default other than the declared one, a reference without the declared default |
| `APP_INTERPOLATION_INVALID`, `APP_INTERPOLATION_UNSUPPORTED` | A lone `$` or an unclosed `${`, an unsupported interpolation form |
| `APP_PLATFORM_VARIABLE_UNKNOWN`, `APP_PLATFORM_DEFAULT_MISSING`, `APP_PLATFORM_DEFAULT_DIFFERS` | An unknown `GPUWORKS_*` variable, a platform variable without a default, two defaults for one platform variable |
| `APP_VARIABLE_NEEDS_CAPABILITY`, `APP_DATA_VARIABLE_PLACEMENT` | A platform variable without the capability it needs, a data directory variable outside a volume source |
| `APP_VARIABLE_UNDECLARED`, `APP_VARIABLE_IN_RESIDENT` | A job uses an undeclared variable, the resident service uses a variable other than the platform's |

When the platform substitutes values (`Resolve`) there are also: `APP_SERVICE_UNKNOWN` (no such service), `APP_PARAM_UNKNOWN` (no such parameter; the resident service takes none), `APP_PARAM_REQUIRED` (a required parameter without a value), `APP_PARAM_VALUE`, `APP_PARAM_VALUE_RANGE`, `APP_PARAM_VALUE_OPTION` (a parameter value that does not parse as its type, lies out of range, or is not an option; a model parameter whose value is not a positive integer ID is also `APP_PARAM_VALUE`), and `APP_PLATFORM_VALUE_MISSING` (a platform variable the service uses has no value).

<!-- translation-source-sha256: 42eacce5c5c93bb7406d5a6289188ec56152ae3191436f4f0847da00fb70924e # App Format -->

<!-- translation-source-sha256: c97b58c3958e590c2fad29dd99a9151d6b85147a368ef65355a5e9af510f5d3d ## Directory and Files -->

<!-- translation-source-sha256: 306dd3a086d688c180c906f2e4ed49ecf7e12733677e5732bc82f06d56c30975 ## Resident Service and Jobs -->

<!-- translation-source-sha256: 0f00f97fcf5bf8972d91ec97c430db175976aff44431ee8be94e19f695b8792f ## Top Level -->

<!-- translation-source-sha256: d5660d65183d17aeb337a317758ac545af929f9d236990870a84143ff5cb19c0 ### Version -->

<!-- translation-source-sha256: a635d0516ef72c0c0ef307bc26974ac794ebac7e4dcb2263e3f96fd7436ad383 ### Further Pull Addresses of the Images -->

<!-- translation-source-sha256: 376a70eeb239ed56d92fa087fc1dd56e5483bc75186bc10c86ea990705da5d96 ## Service Fields -->

<!-- translation-source-sha256: a34f9c0b6b42ea18b61fc3104ff804da121731b8cc94d09380e15298a15a8f91 ### ports -->

<!-- translation-source-sha256: 55504328f6ce3f056e0886c7b25d5ecd7db1b59e8284bc182e1605889086b084 ### Device Stanzas -->

<!-- translation-source-sha256: ba77f6cfd6bd38dfa33a2de01f1e27595a2ab3a46fd29bd3266c73f4bbcfab16 ### shm_size -->

<!-- translation-source-sha256: 0d56dccd3a2263fe9dd919f50db3b88a86c7f7ed77deb26199664d7d7fcf56e5 ### Data Directories -->

<!-- translation-source-sha256: dabc09a292f5d000c6b015857e09c5dfc4bb414a1ba099d6ab5b525cd1456bf0 ## Service x-gpuworks -->

<!-- translation-source-sha256: 136a69a6c13491f180948a094279a589e056bc100173ea11f8e9e56115afbaaa ## Permissions -->

<!-- translation-source-sha256: 7b059e693d8cd845033081ec0841928ece869229f7b07dd1fa316a3004499106 ## Platform API -->

<!-- translation-source-sha256: bd6cf378481bc2f52db26ce18159060a91c8c7623e7d2094b18349b7c6f5a357 ### Registering a Model -->

<!-- translation-source-sha256: 1e1221792adbbfcdd609707405e530b568f1784743794c91d6b7b73948bb1b3b ### A Job's Node-Local Endpoint -->

<!-- translation-source-sha256: 5d208ce64afa54c8ed4163d2463a6d9f29183ca21fb412549a2914bf2c48e8d1 ### Waiting for Cards -->

<!-- translation-source-sha256: 2d56128f43e4bd7460b06187ce64d1406791bcabf36465e484f3361b4600e306 ### Workspaces -->

<!-- translation-source-sha256: 50cb08f798a68608ff519d0a50f610b624671be2a7c57adcc0a557fedafc96ac ### Storage Mount Grants -->

<!-- translation-source-sha256: 8e3ba58cc5a5dcfd111fcd5e0a837c9eeffd7ef57a5776747aacf0065b463e3f ## Privileged Containers -->

<!-- translation-source-sha256: 519a881e6e2e6b9575b604c560df347cc8a9962c6fdbb002179d21bf091a7ce2 ## APIs, Pages and Calls for Other Apps -->

<!-- translation-source-sha256: 8b8c66a0bd370d4405ffb53ff8940cb787991c1c73eb7bd8f8d6b59caae9dbe5 ### api -->

<!-- translation-source-sha256: fb2690a6aaae6c9599be64abd28ca1ca4ddb58a2dc2361089901d00cbaae893b ### web.pages -->

<!-- translation-source-sha256: 08fe9d72a4f85a43ac3666e9b9a69a558d5f7ea67f715267790289a7cedd83d4 ### Hints the console gives a page -->

<!-- translation-source-sha256: 8d8891f7a283a29299d5e3f0aa1149f8e2da8c73b768bcc62418c303c6ad6c24 ### calls -->

<!-- translation-source-sha256: e545e0332fdaa04a62a91ffb21a7fd4665eeaf8e6fd687d7ec80284fade31281 ## Job x-gpuworks.job -->

<!-- translation-source-sha256: 29e7b5c809b4f7f344dc8578bc581ca4e0117659ed2843b18b4bd10084e0e093 ### Model Parameters -->

<!-- translation-source-sha256: 4c540b49a4da0625b1c044094c6276a12d6b245239136bf05e6cf522182e891e ### RDMA -->

<!-- translation-source-sha256: f0b5bbcff7d9f2286362d5bd14b427f1255f1f0d19ec6f18e431619c079cfdcb ## Multi-Node Jobs -->

<!-- translation-source-sha256: e257a88a862d678b9a1b10a525e19dcf279e65dacca17829f55d516c2c1cb982 ### Rank Variables -->

<!-- translation-source-sha256: 7d4ccb7a661e5f2988ad7f7aca2729a2bee7664e5a742c9400d5668c468efced ## Variables -->

<!-- translation-source-sha256: a4ff5315a9859e659970ccdf8bfe49ae21d325fa6aa51a2ebfc03da883ce9b4a ## Identity Header -->

<!-- translation-source-sha256: 2eff2f4b971370b2518b78643779b55f6590bd5acbeed180185e30a98ebb98c6 ## The Four Rules a Job Follows -->

<!-- translation-source-sha256: cb06ca76fac821b15d9d889aa986d6a5c01f345c44a790d51c089793023d7166 ## How a Job Runs on the Platform -->

<!-- translation-source-sha256: ff9293f5d1840fc44048e688b71fcda7a6e5a7ef1f65b270436979c03f453e23 ## Progress File -->

<!-- translation-source-sha256: 5d2caa177632cc8d4d2c15ec069c3715354b3598cf918154597fe4f042edb285 ## Result File -->

<!-- translation-source-sha256: 8b419209e6afa717f697da0c314181d878f0954ea6601f20f03e03e98bb7a79a ## Complete Example -->

<!-- translation-source-sha256: c5b7736cc001a89041c00476c29c157a8f167cf9469e1b252f3b94827451bdb6 ## Running Without the Platform -->

<!-- translation-source-sha256: 88dc697d88efde8016b89338009f0521449f58477b04a384f952c9132d55a927 ## Checking: gpuworks app lint -->

<!-- translation-source-sha256: 5db9b0cb2a7a55e999361a077571e81f2157a4eef2b4682780cccb403d212576 ## Problem Codes -->

<!-- translation-localized-code-block: 6987178ff8b19212480c336303e2da6810f6dd2b2a423b273dca796550ddeceb b36f66eb2faf1a07f245fc6513980732e329772a03afb116842cc14f0f27a9d9 -->
