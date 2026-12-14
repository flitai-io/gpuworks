# The Platform API for Apps

An app's service (a resident service or a job) that declares `x-gpuworks.platform`, and that an administrator granted the matching permission, can act for **its own instance** through the platform API: start job runs (`jobs`), register models (`models`), create and manage workspaces (`workspaces`), deploy models (`deployments`), benchmark deployments (`benchmarks`), and read the directory of models and deployments (`read`). This page is the complete reference of the platform API; declaring and granting it is described in [App format: platform API](app-format.md#平台-api), what administrators see and do in [Install apps and run instances](../how-to/run-apps.md#工作空间), and the design in [ADR 0150](../adr/0150-app-permissions-and-the-platform-api.md), [ADR 0154](../adr/0154-workspaces-are-a-platform-mechanism-apps-drive.md) and [ADR 0155](../adr/0155-orchestration-is-an-app-over-the-platform-api.md).

## Address, Token and Members

The service gets two platform variables:

| Variable | Value |
|---|---|
| `GPUWORKS_PLATFORM_URL` | `http://127.0.0.1:<port>/platform`: the node-local endpoint, the same one as `GPUWORKS_APPS_URL`; empty when not run by the platform |
| `GPUWORKS_PLATFORM_TOKEN` | `gwplat_` followed by 64 hex digits. One per instance and generation for a resident service (a new generation invalidates it), one per run for a job (invalid once the run ends) |

Every route is below `$GPUWORKS_PLATFORM_URL/v1/` and every request carries `Authorization: Bearer $GPUWORKS_PLATFORM_TOKEN`. The token is valid only for requests from the instance's node and only below `/platform`; the `/v1` gateway and `/apps` calls do not accept it, and the apps token and gateway keys are not accepted below `/platform`. A missing or wrong token answers 401 `APP_PLATFORM_TOKEN_INVALID`.

| Member | Permission (needs a grant) | Paths | When not declared |
|---|---|---|---|
| `jobs` | `platform.jobs` | `nodes`, `job-options`, `job-runs…`, `job-run-groups…` | 403 `APP_PLATFORM_NOT_PERMITTED` |
| `models` | `platform.models` | `models…` | 403 `APP_PLATFORM_MODELS_NOT_PERMITTED` |
| `workspaces` | `platform.workspaces` | `workspaces…` | 403 `APP_PLATFORM_WORKSPACES_NOT_PERMITTED` |
| `deployments` | `platform.deployments` | `deployments…` | 403 `APP_PLATFORM_MEMBER_NOT_PERMITTED` (`name`, `member`) |
| `benchmarks` | `platform.benchmarks` | `benchmarks…` | The same |
| `read` | `platform.read` | `directory/…` | The same |

A member that is declared but was not granted by an administrator answers 403 `APP_GRANT_MISSING` (`app`, `capability`).

## Common Rules

**Only your own instance.** Every request is scoped to the calling instance: other instances' job runs, models, workspaces, deployments and benchmarks do not exist for it (`APP_JOB_RUN_NOT_FOUND`, `APP_MODEL_NOT_FOUND`, `WORKSPACE_NOT_FOUND`, `APP_DEPLOYMENT_NOT_FOUND`, `APP_BENCHMARK_NOT_FOUND`). Only the directory (`read`) lists the whole platform's models and deployments.

**On behalf of whom.** When the app acts for a signed-in user, it puts the `X-GPUWorks-Identity` it received, unchanged, into the request header `X-GPUWorks-On-Behalf-Of`. The platform verifies it with the instance's identity secret (valid for 10 minutes after it was issued) and records that account as the object's `created_by`; an invalid one answers 400 `APP_ON_BEHALF_OF_INVALID` (`reason`: `signature`, `expired`, `instance`, `subject`, `missing`; `minutes`). Without the header the object records `created_via: "app"` and no user. Opening a workspace's http port **requires** the header (the entry admits the browser as that account). The header's format is in [App format: identity header](app-format.md#身份头).

**Limits.** At most 20 requests a second per instance (bursts of 40; beyond that 429 `APP_PLATFORM_BUSY` with `Retry-After`); a request body of at most 256 KiB (413 `REQUEST_TOO_LARGE` beyond); an unknown key in a request body answers 400 `BAD_REQUEST`. Each request writes one access log line (instance, route, status, duration), never the token, the query or the body.

**Error body.** The same as the management API's:

```json
{"error": "workspace ws-3f2a9c0d1e4b is stopped, which does not allow restart", "code": "WORKSPACE_STATE_CONFLICT", "params": {"id": "ws-3f2a9c0d1e4b", "state": "stopped", "action": "restart"}}
```

`code` is the stable code, `params` its values, `error` an English fallback only; an app decides by `code` and words its text from `params`.

## Job Runs (jobs)

| Method and path | What it does |
|---|---|
| `GET nodes` | The nodes the instance's jobs can run on, and whether each card is idle |
| `GET job-options?job=<job>&model=<param>:<model ID>` | The same dictionary as the console's run form |
| `POST job-runs` | Starts a run; cards by rule, groups and waits (`wait`). Answers 201 and the run |
| `GET job-runs?group=&state=&limit=&before=&include=result` | Lists runs, newest first |
| `GET job-runs/{id}`, `POST job-runs/{id}/cancel`, `DELETE job-runs/{id}` | Reads, cancels, deletes a run |
| `GET job-run-groups/{group}?wait_seconds=&since=`, `POST job-run-groups/{group}/cancel` | A group's summary (long-pollable), cancels a whole group |
| `GET job-runs/{id}/logs?rank=&tail=` | The last lines of a rank's logs (plain text) |

The fields of requests and answers, the wait rule and the cap on runs started through the platform API that have not ended (64, `APP_PLATFORM_RUNS_LIMIT`) are in [App format: platform API](app-format.md#平台-api) and [Waiting for cards](app-format.md#等卡).

## Models (models)

| Method and path | What it does |
|---|---|
| `GET models?mine=true` | The models the instance registered |
| `GET models/{id}` | One model the instance registered |
| `POST models` | Registers a directory of its data as a model, answers 201 |
| `DELETE models/{id}` | Deletes a model it registered that no deployment uses (the files stay), answers 204 |

Fields and errors are in [App format: registering models](app-format.md#登记模型).

## Deployments (deployments)

An app deploys platform models as inference services and manages **the deployments it created**: they are exactly the deployments an administrator creates in the console (the same create entry, the same rules, the same scheduling and placement), except that they record the instance that created them.

| Method and path | What it does | Answer |
|---|---|---|
| `POST deployments` | Creates one; the body is the console's create request | 201 and the deployment |
| `GET deployments` | The deployments the instance created, newest first, at most 64 | `{"items": [...]}` |
| `GET deployments/{id}` | A deployment's state | The deployment |
| `POST deployments/{id}/stop`, `POST deployments/{id}/start` | Stops, starts (no body) | The deployment |
| `DELETE deployments/{id}` | Deletes: the node stops it first, then the record goes (its `state` is `deleting` meanwhile) | 204 |

### Creating

The body is what the console's "Deploy" form submits ([API reference: deployments and instances](api.md#deployments--instances部署与实例)); an unknown key answers 400 `BAD_REQUEST`. With only the model it is the console's "Deploy this model", and the server fills in the defaults:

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

| Field | When omitted |
|---|---|
| `model_id` | Required (400 `FIELD_INVALID`) |
| `placement_mode` | `auto` when no node is named (`node_uuid`, `node_uuids`): the platform picks nodes and cards by the console's automatic placement |
| `name` | `<instance name>-m<model ID>-<6 hex digits>` |
| `served_name` | Equal to `name`; it is the model name callers use through the gateway |
| `engine`, `image`, `template_id`… | Filled in by the console's create entry from the model and template (the default engine, an automatically chosen image) |

A refused create answers the console's code and status (for example 400 `REPLICAS_NEGATIVE`, 409 `SERVED_NAME_IN_USE`, a placement failure's code). Each instance may have at most 32 deployments it created that are not being deleted (409 `APP_PLATFORM_DEPLOYMENTS_LIMIT`, `name`, `limit`). With `X-GPUWorks-On-Behalf-Of` the deployment records that account (see [On behalf of whom](#共同规则)).

### The Deployment Object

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

| Field | Meaning |
|---|---|
| `state` | The state of the console's deployment list: `pending`, `pulling`, `starting`, `running`, `offline`, `failed`, `stopped`, `deleting`, `sleeping`, `asleep` |
| `desired_state` | The requested state: `active`, `stopped`, `deleting` |
| `ready` | `state` is `running` and at least one replica is ready: it can be called through the gateway now |
| `gateway_model` | The `model` of a request that calls it through the gateway (`/v1`) |
| `console_path` | The deployment's page in the console; prefix it with `GPUWORKS_CONSOLE_URL` to make a link |
| `created_by` | The account acted for; `null` when none |

An app waiting for a deployment to become ready polls `GET deployments/{id}` (for example backing off from 2 seconds, multiplying up to 30 seconds): the platform offers no long poll or events for deployments. When `state` is `failed`, the console's deployment page has the reason.

## Benchmarks (benchmarks)

An app starts performance benchmarks against deployments, and reads and cancels **the ones it started**. They are the benchmarks an administrator starts in the console (the same create handler, the same execution), except that they record the instance that started them. Any deployment can be benchmarked (not only the ones it created): the directory shows them.

| Method and path | What it does | Answer |
|---|---|---|
| `POST benchmarks` | Starts one | 202 and the benchmark |
| `GET benchmarks` | The benchmarks the instance started, newest first, at most 64 | `{"items": [...]}` |
| `GET benchmarks/{id}` | The state and the best measured point | The benchmark |
| `POST benchmarks/{id}/cancel` | Cancels (one that has ended is returned as it is) | The benchmark |

The body is the part of the console's benchmark request ([API reference: benchmarks](api.md#benchmarks评测)) that applies to a platform deployment:

```json
{
  "name": "qwen3-ft-0412-perf",
  "deployment_id": 7,
  "dataset": {"kind": "random", "input_tokens": 512, "output_tokens": 128},
  "mode": "grid",
  "search": {"concurrency": [1, 4, 16]}
}
```

| Field | Meaning |
|---|---|
| `name`, `deployment_id` | Required |
| `dataset`, `mode`, `search`, `keep_detail`, `detail_cap_mb`, `tokenizer_source`, `allow_conflict`, `instance_uuid` | As in the console; omitted, the console's defaults apply |
| `tokenizer_ref` | Omitted, as in the console (the model repository's tokenizer); for a model without a repository (one registered from a directory on a node, such as an app's merged weights) the `tokenizer.json` in the model's own directory on the load node |
| `load_origin` | Omitted, the platform measures the deployment's leader instance **directly** from the node it runs on; a node's UUID may be given instead. `server` (measuring through the gateway) answers 400 `FIELD_INVALID`: measuring through the gateway needs to call the gateway as a signed-in account, which an app does not have |

An external address, an external key and a request priority class are not part of the request (one written answers 400 `BAD_REQUEST`). A deployment without a running leader instance answers 409 `BENCHMARK_LEADER_NOT_RUNNING`; any other refusal answers the console's code and status. Each instance may have at most 4 benchmarks it started that have not ended (409 `APP_PLATFORM_BENCHMARKS_LIMIT`, `name`, `limit`).

### The Benchmark Object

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

A benchmark has ended when `state` is `done`, `failed` or `canceled`. `failure` is the failure's code and parameters (`{code, params, message}`, `null` when none), `error` the English fallback. `best_point` is the measured point the benchmark's conclusion picked (`null` while there is none yet): the numbers of successful and failed requests, the throughput (requests a second, output and total tokens a second), and the latencies in milliseconds (p50 and p99 of the first token, of each output token and end to end). Every measured point and the report are on the `console_path` page.

## Directory (read)

Reads the platform's models and deployments, for an app to let its users choose or refer to them (an orchestration app's forms, for example). The directory lists everything an administrator sees, not only this instance's.

| Method and path | What it does |
|---|---|
| `GET directory/models?q=&limit=` | Models: `{"items": [{"id", "name", "source_id", "nodes": [{"uuid", "name"}]}], "total", "truncated"}`; `nodes` are the nodes holding its files |
| `GET directory/deployments?q=&limit=` | Deployments, newest first: `{"items": [{"id", "name", "served_name", "model_id", "state", "ready"}], "total", "truncated"}` |

`q` is the console list's search (a substring of the name, the served name or the model name, at most 128 bytes); `limit` is 1–200, 100 by default. `total` is the number of matches, `truncated` says some matches are not listed.

```json
{"items": [{"id": 12, "name": "qwen3-ft", "source_id": "app:app-5c1d0e9a7b23/qwen3-ft", "nodes": [{"uuid": "2f6c1a9e-6d0b-4c3e-9a51-0c7d2e8b4f10", "name": "gpu-a"}]}], "total": 1, "truncated": false}
```

## Audit

Creating, stopping, starting and deleting a deployment, and creating and canceling a benchmark, each write one server log line marked `audit`: the instance, the account acted for, the action (such as `deployments.create`), the object's ID, the result (`ok`, `refused`, `failed`) and the code, never the request body.

## Workspaces (workspaces)

A workspace is a **long-lived container** an app creates for its instance: on one node (its filesystem is on that machine, so it is pinned there), holding zero or more whole cards while it runs, keeping its container and writable layer when it stops and releasing its cards. The image is any image; mounts, ports and the command come from the app and the platform checks each. A site that installs no app using it sees nothing; the console gives administrators a view and actions.

### States

| `state` | Meaning |
|---|---|
| `waiting` | A start waits for cards (the request had `wait`): holds nothing |
| `pending` | The cards are held; the node has not begun |
| `pulling` | The node pulls the image |
| `starting` | The node creates or starts the container (including a rebind when the cards change, see below) |
| `running` | The container runs |
| `stopping` | Stopping |
| `stopped` | Stopped: the container and its writable layer are kept, no card is held |
| `failed` | Failed, see `failure`; the cards are released |
| `snapshotting` | A snapshot is being saved (a container that ran keeps running) |
| `deleting` | Being deleted |

`desired` is what the app asked it to be: `running`, `stopped` or `deleted`. While the node is disconnected `node.online` is `false`: `state` is the last one known; the platform does not change it and never moves the workspace elsewhere.

`actions` are what may be done now, computed by the server (do not derive them from the state yourself). The platform API lists only the actions it has a route for: the console's web terminal (`terminal` on the management API) is not among them; an app that wants to give its users a terminal links to the instance's page in the console.

| Action | Offered when |
|---|---|
| `stop` | It is asked to run (waiting, pulling and starting included) |
| `start` | Asked to stop (also while still stopping) or failed, with no snapshot being taken; not when the container is lost (`WORKSPACE_CONTAINER_LOST`) |
| `restart` | Running |
| `recreate` | Asked to stop (also while still stopping) or failed, with no snapshot being taken |
| `snapshot` | Its container was created, `state` is `running` or `stopped`, no snapshot is in progress, the node is online |
| `open_port` | Running, the node online, with an http port |
| `delete` | Always, except while deleting |

### Stop, Start, Recreate and Delete: What Each Loses

| Operation | Writable layer (files written outside the mounts) | Data on mounts | Cards | Ports |
|---|---|---|---|---|
| Stop | Kept | Kept | Released | Host ports kept; entry ports released |
| Start | Kept | Kept | Claimed again (may fail) | Unchanged |
| Start on other cards (rebind) | Kept | Kept | The new cards | Unchanged |
| Recreate (`recreate`) | **Discarded** | Kept | — | Allocated again for the new declaration |
| Delete | **Discarded** | Kept | Released | Released |

**Rebinding.** A container's devices and environment are fixed when it is created; stopping it and starting it again can only use the same cards. So when a start claims cards other than the ones the container was created with (other cards, `without_gpus`, or cards where it had none), the node first commits the stopped container's writable layer to a local image `gpuworks.local/workspace-binding:<workspace ID>-b<number>`, creates the container again from it with the new cards, and removes the old container and the previous binding image: every file is there, the processes start afresh. This takes time in proportion to the writable layer's size; on failure the old container stays as it was (`WORKSPACE_REBIND_FAILED`). Anonymous volumes an image declares with `VOLUME` do not follow into the new container; keep data that must last on a mount.

**Lost containers.** A container that was created but is gone from the node (removed by hand) fails the workspace with `WORKSPACE_CONTAINER_LOST`; the platform **never** quietly creates another one (the user's files were in the old one). An agent restart adopts the containers that are still there; a `gwws-` container no workspace describes is not cleaned up either.

### Creating

`POST workspaces` answers 201 and the workspace.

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

| Field | Required | Rules |
|---|---|---|
| `name` | Yes | Lower-case letters, digits and `-`, starting with a letter or digit, 1–63 characters; unique within the instance (409 `WORKSPACE_NAME_TAKEN` when taken, 400 `WORKSPACE_NAME_INVALID` when malformed) |
| `description` | No | At most 512 bytes |
| `image` | Yes | Any image reference (without a digest), at most 512 bytes (400 `WORKSPACE_IMAGE_INVALID`). The node pulls it under the site's pull source rules and registry logins, so private registries work as they do for inference; the addresses in the app's `x-gpuworks.image_sources` that name this image (see [Further pull addresses of the images](app-format.md#镜像的其他拉取地址)) are its copies, which the node tries first; the image is registered in the image catalog (purpose `workspace`) with those copies and its "used by" counts workspaces, stopped ones included |
| `command` | No | Replaces the image's entrypoint; omitted keeps the image's |
| `args` | No | The arguments; omitted keeps the image's |
| `env` | No | Names `^[A-Za-z_][A-Za-z0-9_]*$`, not starting with `GPUWORKS_` (`reason` `reserved`), values at most 4096 bytes, at most 128 of them |
| `node_uuid` | No | The node to run on; omitted is the instance's node. The node must be online, its agent must run workspaces and the mounts' storages must be ready there (409 `WORKSPACE_NODE_INELIGIBLE`, `reason`: `missing`, `offline`, `agent`, `storage`, `local`) |
| `gpus` | No | Whole cards for its starts: `{"indexes":[0,1]}` names them, `{"rule":"count","count":2}` or `{"rule":"all_idle"}` (every idle card then, at least one) picks them; omitted or `{}` asks for none. Only idle cards are taken: held by no inference instance, job run or other workspace, used by no process outside the platform, able to take work |
| `wait` | No | `{"timeout_seconds": N}` (1–86400): busy cards make it `waiting` instead of an immediate 409, see [Waiting for cards](#等卡) |
| `shm_size` | No | The size of `/dev/shm` in compose form (`"512m"`, `"8g"`); omitted keeps the runtime's default |
| `mounts` | No | At most 32, see [Mounts](#挂载) |
| `ports` | No | At most 16, see [Ports](#端口) |
| `user` | No | `uid` or `uid:gid` (numbers); omitted keeps the image's |
| `working_dir` | No | An absolute container path; omitted keeps the image's |
| `ssh_user` | No | The user `connect.ssh_command` logs in as; omitted is `root`. A POSIX user name: letters, digits, `.`, `_` and `-`, not starting with `-`, not only digits, 1–32 characters (otherwise 400 `WORKSPACE_SSH_USER_INVALID`, parameter `ssh_user`). The platform only writes it into the command; whether the image's SSH server takes that user is up to the image. It cannot be changed after creation |
| `labels` | No | The app's own metadata: keys of lower-case `[a-z0-9._/-]` (at most 63 characters), values at most 255 bytes, at most 32; the platform does not read them, `PATCH` changes them |
| `max_lifetime_seconds` | No | Once it has run this long since its last start the platform stops it (stop reason `WORKSPACE_LIFETIME_EXCEEDED`); 0 or omitted is no limit, at most 30 days |

Lists and strings past their bounds or malformed answer 400 `WORKSPACE_REQUEST_INVALID` (`field`, `reason`). There is no field for privilege, the host's network, PID or IPC namespace, devices or host paths: a workspace runs on the container runtime's bridge network and its ports are published on the node's loopback.

Once created it starts at once (`desired: running`); when the cards cannot be claimed, a request without `wait` answers 409 `WORKSPACE_CARDS_BUSY` and creates nothing. An instance has at most 16 workspaces (`WORKSPACE_LIMIT`) and its workspaces hold at most 16 cards at once (`WORKSPACE_CARD_LIMIT`), parameters `name`, `limit`.

### Options for the create form

`GET workspaces/options?model=<model ID>` (`model` optional, repeated or comma-separated, at most 8) answers what a create form needs; the app needs no `jobs` member for it:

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

| Field | Meaning |
|---|---|
| `nodes` | Every connected node: `reason` is why it cannot hold a workspace (`agent`: its agent runs no workspaces; empty when it can), `instance_data` whether the instance's data directory is readable there (a `data` mount needs it), `missing_models` the models of the query whose files it cannot read, `gpus` every card with whether it is idle now (`[]` for a node that cannot hold one) |
| `models` | The platform models a workspace may mount (at most 200), the same list as the job form's |
| `storage_mounts` | The [storage mount grants](app-format.md#存储挂载授权) an administrator gave the app, with the storage's name; `[]` when none |
| `limits` | How many workspaces an instance may have, how many cards they may hold at once, the largest snapshot image |

### Mounts

| `kind` | Fields | Rules |
|---|---|---|
| `data` | `source_path`, `target`, `read_only` | A clean relative path in the instance's data directory (the one `${GPUWORKS_INSTANCE_DATA}` names), `""` for all of it; refused when the app has no data directory |
| `model` | `model_id`, `target` | A platform model, read-only (`read_only` is forced to `true`); its files must be readable on the workspace's node (the job model parameters' rule), the platform starts no download; a start that finds them unreadable (also when the model went after the create) fails with `WORKSPACE_MODEL_UNAVAILABLE` |
| `storage` | `storage_id`, `source_path`, `target`, `read_only` | A clean path relative to a platform storage's root, within one of the [storage mount grants](app-format.md#存储挂载授权) an administrator gave the app; a read-only grant requires `read_only: true` (else `reason` `read_only`). Whatever the grants say, it cannot be the storage root, a path the platform keeps (the `.gpuworks/` directory, which holds every app's data, staging and trash, and the hidden directories named `.gpuworks` beside model directories), a model directory or a directory that holds one (`reason` `path_reserved`): models are mounted as `model` |

`target` is an absolute container path: clean, not `/`, not below `/proc`, `/sys`, `/dev` or `/run/gpuworks-result`, not repeated. The node resolves symbolic links before mounting; a path that resolves outside the data directory or the storage fails the workspace with `APP_MOUNT_FAILED`. Broken rules answer 400 `WORKSPACE_MOUNT_INVALID` (`target`, `reason`: `kind`, `target`, `duplicate`, `path`, `storage`, `model`, `not_granted`, `read_only`, `path_reserved`, `limit`).

An administrator may narrow or remove the grants afterwards. A `storage` mount is checked again against the app's grants as they are and the reserved paths at every start (a start, a restart, a recreate that keeps the mounts, and a start whose turn comes after waiting for cards): one no longer allowed refuses the start with 409 `WORKSPACE_MOUNT_REVOKED` (`target`, `storage_id`, `path`, `reason`: `not_granted`, `read_only`, `path_reserved`), and the workspace stays stopped with it as its `failure` (a start that waited for cards ends `failed`); a running one is not affected until its next start. Recreate it without the mount, or start it again once an administrator granted the path again.

### Ports

Each of `ports` is `{name, port, protocol}`: `name` follows the workspace name's rules and is unique within the workspace, `port` is 1–65535 and not repeated, `protocol` is `http` or `tcp` (400 `WORKSPACE_PORT_INVALID`, `name`, `reason`: `name`, `port`, `protocol`, `duplicate`, `limit`). The platform gives each port a host port on the node's loopback (`host_port`) from the app port range and publishes `127.0.0.1:<host_port> → <port>`; it stays reserved while the workspace exists, stopped too. A node with no free port answers 409 `WORKSPACE_PORTS_EXHAUSTED` (`node`, `start`, `end`). A node whose container runtime cannot publish ports fails it with `WORKSPACE_PORTS_UNSUPPORTED`.

- **http** ports are reached through the platform's **entry ports** (the `apps_listen` pool of server.yaml, shared with apps opened on entry ports): one is assigned when the port is [opened](#打开-http-端口) and released when the workspace stops or is deleted. An entry port is an origin apart from the console: a workspace's pages are arbitrary user content, and the platform never serves them on the console's origin. Requests travel through the hub's tunnel to `127.0.0.1:<host_port>` on the node, unbuffered and without a response timeout; WebSocket works (Jupyter, code-server).
- **tcp** ports (SSH and the like) are reached through the platform's [tunnel](#tcp-隧道); nothing is opened on the node toward the outside.

### Variables in the Container

Besides `env` the platform sets:

| Variable | Value |
|---|---|
| `GPUWORKS_WORKSPACE_ID` | The workspace's ID, such as `ws-3f2a9c0d1e4b` |
| `GPUWORKS_WORKSPACE_NAME` | The workspace's name |
| `GPUWORKS_GPU_INDEXES` | The host indexes of the cards it holds, comma-separated (`"0,1"`; empty for none). The vendor's visibility variables in the container (such as `CUDA_VISIBLE_DEVICES`) are set by the device injection as usual |
| `GPUWORKS_PORT_<NAME>` | Each port's host port; `<NAME>` is the port's name upper-cased with `-` written `_`, such as `GPUWORKS_PORT_JUPYTER=28305` |

The variables are written when the container is created; a start on other cards (a rebind) writes them again for the new cards.

### The Workspace Object

`GET workspaces/{id}` and every request that changes a workspace answer the same object:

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

| Field | Meaning |
|---|---|
| `failure` | Why it failed when `state` is `failed` (`{code, params, message}`), and a stop's reason (stopped by the platform at the end of its lifetime: `WORKSPACE_LIFETIME_EXCEEDED`; a wait that ran out: `WORKSPACE_WAIT_TIMEOUT`); `null` otherwise |
| `gpus` | How it asks for cards (the latest request's) |
| `gpu_indexes` | The cards it holds now (`[]` while stopped) |
| `last_gpu_indexes` | The cards it held last: a start by rule prefers them, and when nothing changes no rebind is needed |
| `wait` | While waiting, `{since, deadline, reason}`, `reason` being why it cannot claim now (read now, `code` `WORKSPACE_CARDS_BUSY`); `null` otherwise |
| `stops_at` | When it has `max_lifetime_seconds` and runs, when the platform will stop it |
| `ssh_user` | The user `connect.ssh_command` logs in as (the one given at creation, `root` when omitted; workspaces created before it are `root`) |
| `created_by` | The account it was created for (see [on behalf of whom](#共同规则)); `null` for none |
| `activity` | The last use through the platform: the terminal, tcp tunnels, the http entry, each up to a minute stale, `null` when never. An app implements its own idle policy from these |
| `snapshot` | The last snapshot, see [Snapshots](#快照); `null` when none was ever taken |
| `connect` | Commands the server computed from the server address (the one the node recorded when it was installed): `ssh_command` when a tcp port is named `ssh` (or there is a single tcp port), one `forward_commands` entry per tcp port. The commands carry no token: `gpuworks workspace` reads an administrator's read-write [platform API token](api.md#platform-tokens平台-api-令牌) (starting `gwp_`, created on the console's "API tokens" page; not the app instance's platform token) from the `GPUWORKS_TOKEN` environment variable, so the token stays out of the shell history and the process list |

### Listing, Reading and Changing

| Method and path | What it does | Answer |
|---|---|---|
| `GET workspaces` | The instance's workspaces, oldest first | `{"items": [...], "total": N}` |
| `GET workspaces/{id}` | One workspace | The workspace |
| `GET workspaces/options` | The options of the create form, see [above](#创建表单的选项) | The options |
| `PATCH workspaces/{id}` | Changes what needs no new container: `{"description": "...", "labels": {...}}` (`labels`, when given, replaces them whole) | The workspace |

### Stopping and Starting

`POST workspaces/{id}/stop` (no body) stops the container, keeps it and its writable layer, and releases its cards and entry ports in the same transaction; a stop of a waiting workspace takes effect at once. It answers the workspace (`desired: stopped`, `state` first `stopping`).

`POST workspaces/{id}/start`; the body may be omitted:

```json
{"gpus": {"indexes": [0]}, "wait": {"timeout_seconds": 300}}
```

```json
{"without_gpus": true}
```

| Field | Meaning |
|---|---|
| `gpus` | The cards for this start; omitted asks the way it asked last (by rule, preferring the cards it held last) |
| `without_gpus` | Start with no card (not together with `gpus`, `reason` `without_gpus`) |
| `wait` | Wait when the cards are busy |

A workspace asked to stop (`desired` `stopped`, including one its node is still stopping, `state` `stopping`) or `failed` starts; otherwise 409 `WORKSPACE_STATE_CONFLICT` (`id`, `state`, `action`); while a snapshot is being taken, 409 `WORKSPACE_SNAPSHOT_RUNNING`. **The last request wins**: a start right after a stop need not wait for the node to report `stopped`; the platform records the new request and the node starts the workspace once it has stopped it. Every start reaches the node (a start after a failure, and a stop and a start merged together, too); when the container still runs, the node stops it and starts it again, a restart. A workspace whose container is lost (`WORKSPACE_CONTAINER_LOST`) cannot start; only a recreate helps. When the cards cannot be claimed and it does not wait: 409 `WORKSPACE_CARDS_BUSY` (`node`, `reason`; `gpu_index` for a named card, `want` and `idle` for a rule), and the workspace stays stopped; an app can offer "start without GPUs" or "wait". When the cards differ from the ones the container was created with, the start first goes through a [rebind](#停止启动重建与删除各丢什么).

`POST workspaces/{id}/restart` (no body) restarts a running workspace's container on the same cards; its files stay.

### Waiting for Cards

A create or start with `wait` whose cards are busy becomes `waiting`: it holds no card, and the platform tries again whenever cards may have been freed (a job run or an inference instance changed, at most once a second) and every 15 seconds. It shares **one first-come-first-served rule** with job runs: a card that an earlier waiter (a job run or a workspace) wants is busy to every later claim (`reason` `queued`); a waiter that picks by rule wants every card of its node. A wait that runs out returns the workspace to `stopped` with `failure` `WORKSPACE_WAIT_TIMEOUT` (`seconds`). A waiting workspace may be stopped. Waiting workspaces have the job runs' caps, counted apart: at most 1000 on the platform and 32 per instance (`APP_JOB_WAIT_LIMIT`, `scope`, `limit`).

### Recreating

`POST workspaces/{id}/recreate` replaces the settings that need a new container. **The container and its writable layer are discarded**, which the request must state with `"discard_changes": true`, else 400 `WORKSPACE_DISCARD_REQUIRED`. Only for a workspace asked to stop (including one still stopping) or `failed`; while a snapshot is being taken, 409 `WORKSPACE_SNAPSHOT_RUNNING`. A recreate right after a stop is accepted: the node discards the old container once it has stopped it, and `state` stays `stopping` meanwhile. It is still stopped afterwards, `start` it. An omitted field keeps its value, a given one replaces it whole:

```json
{
  "discard_changes": true,
  "image": "quay.io/jupyter/pytorch-notebook:cuda12-2025-01-06",
  "env": {"TZ": "Asia/Shanghai", "PIP_INDEX_URL": "https://mirrors.example.com/pypi/simple"},
  "ports": [{"name": "jupyter", "port": 8888, "protocol": "http"}]
}
```

The fields it replaces: `image`, `command`, `args`, `env`, `mounts`, `ports`, `shm_size`, `user`, `working_dir`, checked as on creation. Changed ports are given host ports again.

### Deleting

`DELETE workspaces/{id}` is taken in any state (also while starting or stopping) and answers 204: the node removes the container and its writable layer (and the binding images a change of cards left), the data on mounts stays; the cards and ports are released, and the record goes once the node confirms (meanwhile `state` is `deleting`). When the node itself was deleted the record goes at once. An instance cannot be deleted before its workspaces (`APP_INSTANCE_HAS_WORKSPACES`); deleting a node with workspaces is refused (`NODE_HAS_WORKSPACES`), and after an administrator's forced node delete those workspaces fail with `WORKSPACE_NODE_LOST`: `node` is empty, their cards and ports are released and `actions` is only `delete`; the records stay for 7 days for the app to learn the outcome (the app may delete them sooner), after which the platform deletes them.

### Snapshots

`POST workspaces/{id}/snapshot` answers 202 and the workspace (`state` becomes `snapshotting`, `snapshot.state` `running`):

```json
{"name": "alice-dev-before-upgrade", "description": "before the CUDA upgrade", "exclude": ["/home/jovyan/.cache"]}
```

| Field | Meaning |
|---|---|
| `name` | Required, the image's name in the image catalog, at most 128 bytes |
| `description` | Optional, at most 512 bytes |
| `exclude` | Optional, at most 32 absolute container paths left out besides the mounts |

The node commits the container to an image on that node, `gpuworks.local/workspace-snapshot:<workspace ID>-<seq>` (`snapshot.ref`; `<seq>` is the workspace's snapshot number `snapshot.seq`, from 1), never pushed to any registry. A running container is paused briefly while it is committed; mounted paths never enter the image. `exclude` is honoured only for a **stopped** workspace on a runtime that exposes the writable layer's directory (docker's overlay2): the node moves the paths aside inside the writable layer, commits and moves them back (also on failure); a running workspace or such a runtime fails it with `WORKSPACE_SNAPSHOT_EXCLUDE_UNSUPPORTED` (its `message` says whether the workspace was running or the runtime does not support it).

**Size cap.** The image may be at most 50 GiB by default (`snapshot.max_bytes`): when the writable layer and the image already exceed it, nothing is committed; when the result exceeds it, the result is removed; both fail with `WORKSPACE_SNAPSHOT_TOO_LARGE` (`size_bytes`, `max_bytes`). A runtime that reports no image size (nerdctl) is checked against the size found before the commit (nerdctl does not report the base image's size either, so that is the writable layer alone), and `size_bytes` is that value; when no size can be found at all, the result is removed and the snapshot fails with `WORKSPACE_SNAPSHOT_FAILED`. A runtime that cannot commit containers fails it with `WORKSPACE_SNAPSHOT_UNSUPPORTED`, any other failure is `WORKSPACE_SNAPSHOT_FAILED`. A request while a snapshot is in progress answers 409 `WORKSPACE_SNAPSHOT_RUNNING`.

Once it succeeded, `snapshot` is:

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

The image is registered in the image catalog (`image_id`) with the source mark `snapshot` and is present on that node only; the image catalog's existing sync carries it to other nodes, and it can be deleted when nothing uses it. To create a workspace from it, put `ref` in `image` and set `node_uuid` to the node that has it (or sync it there first). Snapshots are listed among the platform operations in the task center.

### Opening an HTTP Port

`POST workspaces/{id}/ports/{name}/open` **requires** `X-GPUWorks-On-Behalf-Of` (missing: 400 `APP_ON_BEHALF_OF_INVALID`, `reason` `missing`):

```json
{"url": "https://gpuworks.example.com:28820/?gpuworks_ticket=Zm9v...", "entry_port": 28820}
```

`url` is a one-time address (valid for 60 seconds, spent on first use); the browser that opens it trades it for a cookie of that entry port alone, and every later request checks that the account still exists and is still an administrator (cached for 10 seconds). The address's host is the server address the workspace's node recorded when it was installed; without one the answer is 409 `APP_ENTRY_NOT_CONFIGURED`. The workspace must run (409 `WORKSPACE_NOT_RUNNING`) and the port must be http (400 `WORKSPACE_PORT_PROTOCOL`, `name`, `protocol`, `want`); no such port is 404 `WORKSPACE_PORT_NOT_FOUND`; a server without an entry port pool answers 409 `APP_ENTRY_NOT_CONFIGURED`, a full pool 503 `APP_ENTRY_PORTS_EXHAUSTED`; an offline node 503 `WORKSPACE_NODE_OFFLINE`.

Pages are served at the entry port's root (no path prefix): Jupyter takes `--ServerApp.base_url=/`, code-server needs nothing. Forwarded requests carry no platform cookie and **no identity header at all**: a workspace holds arbitrary user content, and an `X-GPUWorks-Identity` signed with the instance's identity secret could be replayed by it to the instance's own pages or API as the browsing administrator; an `X-GPUWorks-Identity` the client sends is removed as well. `Authorization` and the other request headers pass through unchanged (they belong to the service in the workspace, Jupyter's token for one). When a template needs to know the user, the app passes it in `env` at create (a user name, for one).

### TCP Tunnel

`GET workspaces/{id}/ports/{name}/tunnel` upgrades to a WebSocket whose binary messages are the tcp port's raw bytes, both ways. It is for the app's own server-side code; end users use the console's tunnel (the management API's `GET /api/v1/app-workspaces/{id}/tunnel/{name}`, with an administrator's login session or platform API token) through `gpuworks workspace proxy|forward`, see the [CLI reference](cli.md#gpuworks-workspace).

- At most 8 tunnel connections per workspace at once (429 `WORKSPACE_TUNNEL_LIMIT`, `id`, `limit`).
- A connection with no bytes either way for 30 minutes is closed by the platform.
- Each connection writes one audit log line when it ends: the workspace, the port, who (the instance or the user), the bytes each way, the duration.
- The workspace must run, the port must be tcp and the node online, else the codes above refuse it before the upgrade.

### Logs and Statistics

`GET workspaces/{id}/logs?tail=N`: the last `N` lines of the container's logs (1–200, default 200) as plain text, not followed. No container answers 404 `APP_JOB_LOGS_NONE`, a node that cannot read them 503 `APP_JOB_LOGS_UNAVAILABLE`.

`GET workspaces/{id}/stats`:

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

`gpus` is each held card's latest telemetry (`null` values before the first sample); `cpu_percent` and `memory_bytes` are the container's latest, reported by the node about once a minute, `null` when its runtime cannot report them. `cpu_percent` is measured as `docker stats` measures it (it comes from the container runtime's stats): 100 is one logical CPU fully busy, so it goes above 100 when several cores are busy, up to about `cpu_cores` × 100; divide by `cpu_cores` for the share of the whole machine. `cpu_cores` is the node's logical CPU count (as its agent reported it); a workspace is given no CPU limit, so this is the most it can use; `null` when the node has not reported it. `activity` is as in the workspace object. This version of the platform does not stop workspaces when idle; it provides these figures and `max_lifetime_seconds`.

### Codes

Failures the node reports (`failure.code`, `snapshot.failure.code`):

| Code | Parameters | Meaning |
|---|---|---|
| `WORKSPACE_CONTAINER_LOST` | — | A container that was created is gone; the platform does not create it again |
| `WORKSPACE_START_FAILED` | — | The container could not be created or started, for none of the causes below the runtime named; `message` is the runtime's own output |
| `APP_GPU_DRIVER_MISMATCH`, `APP_GPU_RUNTIME_MISSING`, `APP_DISK_FULL`, `APP_PORT_IN_USE`, `APP_IMAGE_PULL_FAILED` | — | The runtime refused to create or start the container and named why: the node's NVIDIA driver libraries are another version than its loaded kernel module (the libraries were upgraded and the module not reloaded: reboot the node or reload the nvidia module), the NVIDIA container runtime is missing or cannot initialise, the disk is full, a port to publish is taken, the image is missing or its registry refused it; `message` is the runtime's own output |
| `WORKSPACE_DEVICES_FAILED` | — | The cards could not be granted |
| `WORKSPACE_EXITED` | — | The container exited by itself while it was to run (`message` names the exit code); its files are kept, start it again (the platform does not restart it) |
| `WORKSPACE_MODEL_UNAVAILABLE` | — | A platform model it mounts is not readable on the node (not there, not ready, or its directory gone): the start fails rather than bind a missing path; start again once the model is ready |
| `WORKSPACE_MOUNT_REVOKED` | — | A `storage` mount is no longer allowed by the app's storage mount grants (see [Mounts](#挂载)): the start is refused and the workspace stays stopped; `message` names the mount and why |
| `WORKSPACE_REBIND_FAILED` | — | Committing the stopped container to change its cards failed; the container stays as it was |
| `WORKSPACE_PORTS_UNSUPPORTED` | — | The runtime cannot publish ports |
| `APP_IMAGE_PULL_FAILED`, `APP_MOUNT_FAILED`, `APP_RUNTIME_UNSUPPORTED` | — | The image pull, a mount (a symbolic link escaping included), an unsupported runtime |
| `WORKSPACE_SNAPSHOT_UNSUPPORTED`, `WORKSPACE_SNAPSHOT_TOO_LARGE`, `WORKSPACE_SNAPSHOT_EXCLUDE_UNSUPPORTED`, `WORKSPACE_SNAPSHOT_FAILED` | See [Snapshots](#快照) | A snapshot failed |
| `WORKSPACE_NODE_LOST` | — | The node was deleted with force, and the container and its writable layer with it; the record stays for 7 days and can only be deleted |
| `WORKSPACE_WAIT_TIMEOUT`, `WORKSPACE_LIFETIME_EXCEEDED` | `seconds` (the former) | Why it stopped (the state is `stopped`) |

Refused requests:

| Code | HTTP | Parameters |
|---|---|---|
| `WORKSPACE_NOT_FOUND` | 404 | `id` |
| `WORKSPACE_NAME_INVALID` | 400 | `name` |
| `WORKSPACE_NAME_TAKEN` | 409 | `name` |
| `WORKSPACE_SSH_USER_INVALID` | 400 | `ssh_user` |
| `WORKSPACE_REQUEST_INVALID` | 400 | `field`, `reason` |
| `WORKSPACE_IMAGE_INVALID` | 400 | `image` |
| `WORKSPACE_MOUNT_INVALID` | 400 | `target`, `reason` |
| `WORKSPACE_MOUNT_REVOKED` | 409 | `target`, `storage_id`, `path`, `reason` |
| `WORKSPACE_PORT_INVALID` | 400 | `name`, `reason` |
| `WORKSPACE_STATE_CONFLICT` | 409 | `id`, `state`, `action` |
| `WORKSPACE_DISCARD_REQUIRED` | 400 | — |
| `WORKSPACE_LIMIT`, `WORKSPACE_CARD_LIMIT` | 409 | `name`, `limit` |
| `WORKSPACE_NODE_INELIGIBLE` | 409 | `node`, `reason` |
| `WORKSPACE_CARDS_BUSY` | 409 | `node`, `reason`, `gpu_index` or `want`, `idle` |
| `WORKSPACE_PORTS_EXHAUSTED` | 409 | `node`, `start`, `end` |
| `WORKSPACE_PORT_NOT_FOUND` | 404 | `name` |
| `WORKSPACE_PORT_PROTOCOL` | 400 | `name`, `protocol`, `want` |
| `WORKSPACE_NOT_RUNNING` | 409 | `id`, `state` |
| `WORKSPACE_NODE_OFFLINE` | 503 | `id`, `node` |
| `WORKSPACE_TUNNEL_LIMIT` | 429 | `id`, `limit` |
| `WORKSPACE_SNAPSHOT_RUNNING` | 409 | `id` |
| `APP_JOB_WAIT_INVALID`, `APP_JOB_WAIT_LIMIT` | 400, 409 | See [Waiting for cards](app-format.md#等卡) |
| `APP_ENTRY_NOT_CONFIGURED`, `APP_ENTRY_PORTS_EXHAUSTED` | 409, 503 | — / `ports` |
| `APP_ON_BEHALF_OF_INVALID` | 400 | `reason`, `minutes` |
| `APP_PLATFORM_WORKSPACES_NOT_PERMITTED`, `APP_GRANT_MISSING` | 403 | `name` / `app`, `capability` |

**How the first-party apps show codes.** The first-party apps show the codes above and the failure codes of job runs (see [Run a job](../how-to/run-apps.md#运行任务)) this way, and your app can do the same: write their own explanation from `code` and its parameters in the page's language, translating parameters with a fixed set of values such as `reason` and `state` too; never drop the platform's English `message` (in a failure often the container runtime's own output), but show it beside the explanation: a short one (one line, up to about 120 characters) right after it, a longer or multi-line one folded under "Details" and copyable; when the explanation and the `message` are the same, it shows once. A code the page does not know shows the platform's `message` with the code, never the code alone. Which codes need an explanation is not copied by hand: the `platformcodes` contract in the first-party apps repository is generated from the platform source and lists the workspace and job run codes and `reason` values the platform gives, and each app's tests check that every code has an explanation in both languages, so a new platform code fails those tests once the contract is refreshed.

### Not in This Version

Multi-tenancy and quotas (every object records who created it, so it can be divided by that later), fractional cards and dGPU, stopping when idle, clusters of workspaces, moving between nodes, pushing snapshots to a registry. The reasons are in [ADR 0154](../adr/0154-workspaces-are-a-platform-mechanism-apps-drive.md).

<!-- translation-source-sha256: ec8af1a76c2d497d04ba02d760fd9245a194d25ccf700dafc5a841a6f9c40cbe # The Platform API for Apps -->

<!-- translation-source-sha256: 2d4c9be11196dbe285440e19834dcf7514049184f446c1831e8dab7fb0326d2a ## Address, Token and Members -->

<!-- translation-source-sha256: bd5e7bfc966f21034a540c74a0b5307f0556fd09841513f9c7e01b77368adff7 ## Common Rules -->

<!-- translation-source-sha256: de38f86ed4da69440e2d329b1331f44146ec54e47cd337471c50d9ce494b1893 ## Job Runs (jobs) -->

<!-- translation-source-sha256: 98e9236cc6d37420e73b63f3df4d2514eb65740fa00443c9672c7f9e909eaa3d ## Models (models) -->

<!-- translation-source-sha256: 7f1f82e4c24d5f0bbbf63a74165bb279823d09e22dd7777f5f09721c7378ad2b ## Deployments (deployments) -->

<!-- translation-source-sha256: b1298ad2d10d38d716d7752aab5d8d3528f10ebdc6c3d4e149b1dcc9212a8ba9 ### Creating -->

<!-- translation-source-sha256: f9356cef1814a7fd52b83477d6e8bc25e35e4baf6b56bfd2a65cbbbd4322a057 ### The Deployment Object -->

<!-- translation-source-sha256: 4a76139254e1eaff69841fa5472478f50146bfa5b21d2d3b548e70b369d9b1f7 ## Benchmarks (benchmarks) -->

<!-- translation-source-sha256: 9f6fa185f44077e7a91a1ef8e5375e2fc31af5e1e077c22ef5e2f36282a11137 ### The Benchmark Object -->

<!-- translation-source-sha256: 7e14f07d57bb5d1558836fe90fa303cda72fcd84f74224bf29c8207102c1a78d ## Directory (read) -->

<!-- translation-source-sha256: 1d56e7969ca36d5ac64574b06313416e00869bf07d88ff00103bc20dae246343 ## Audit -->

<!-- translation-source-sha256: 4c0a03b10947c265fa7110e5a75c89026f3678ed7c9c2f0cf950d441f4a9c953 ## Workspaces (workspaces) -->

<!-- translation-source-sha256: 80bc150f1644168ac8b3b5e4ac2ae8c046a000dcce811ac0f0d712bac1545410 ### States -->

<!-- translation-source-sha256: 07192a1988a4e107b8f768dbd6d16aedcadbcb0cee37319f466bf8d500d69422 ### Stop, Start, Recreate and Delete: What Each Loses -->

<!-- translation-source-sha256: 5580f546834f94ece993e2bb389433c43dd1c66793b6023f2ed975418043e9ba ### Creating -->

<!-- translation-source-sha256: bfaa07841ec22ad6d1dcace9111dc42df09942f15dd310ad67bad8f346a503a1 ### Options for the create form -->

<!-- translation-source-sha256: 0efeb6eadf211264d69f847e810ee6fe1f69b815651c6d28d5b48813963b9b1f ### Mounts -->

<!-- translation-source-sha256: df800df75d13fe04d0b9f31570dfd2516d6575d4122945f02bc026c5425c2061 ### Ports -->

<!-- translation-source-sha256: 1ae8aee2e1a1a8d44cec284d90f4f1843f7c81ab4b898114a3d0f2dce8b20459 ### Variables in the Container -->

<!-- translation-source-sha256: 12cbb0bc62ed9d13f4d5225ad105d151476c39cb62f608b440b1979f9f2ad4c6 ### The Workspace Object -->

<!-- translation-source-sha256: fc393b1d0dfca687c7e17ca0ff1b001ecf5f2631f92e51fbd8f97a4d5885ab99 ### Listing, Reading and Changing -->

<!-- translation-source-sha256: 44e04d8ae9a0b02804cb4428e97816a4056a125bb798847c5727b0eea1ad8e57 ### Stopping and Starting -->

<!-- translation-source-sha256: f880a792b897590d53889b722e09152119dec852087b1135146f69aca94ed9e3 ### Waiting for Cards -->

<!-- translation-source-sha256: 74b80cf7d323e80aa87109a97350f97aa342b0e338d5be5fcb67ab338ef6c662 ### Recreating -->

<!-- translation-source-sha256: 4aa75d42ca577a4de410d8b790c020781f224aab02a1e7eaf6b71ba8c711b962 ### Deleting -->

<!-- translation-source-sha256: 917a2fe87951b281bb96228970bd15d936937e7ea27446bf9d63b8f7f3830c41 ### Snapshots -->

<!-- translation-source-sha256: 6b747b9ce8d46a78837c1d77c040697d8d45bb0bd1fb4babb1bb489fec7f4f9d ### Opening an HTTP Port -->

<!-- translation-source-sha256: c09a09cc43191caa9d4d60895457c8280d7406ed41b0f29044f9c3bb4be1d933 ### TCP Tunnel -->

<!-- translation-source-sha256: cd69142449d27ea2ab162d2edff39532d55d269d16608f8b646297d2e2f4f1a7 ### Logs and Statistics -->

<!-- translation-source-sha256: 2e18822f7ac6809bca6979b4d5365e59d0946b01db404772f7df3b09bf730963 ### Codes -->

<!-- translation-source-sha256: b465c52cf0fc8f23c288547f2882a0c3ed7736a7ce481767a58258e19ea1e999 ### Not in This Version -->
