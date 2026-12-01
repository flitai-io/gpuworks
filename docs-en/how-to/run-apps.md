# Install Apps and Run Instances

An app is a feature the platform does not build itself and leaves to a third-party tool, such as an evaluation interface or a data processing tool. An app is one compose file, in the format described in [App Format](../reference/app-format.md). An administrator installs it on the platform and creates instances of its resident service: the platform chooses a node, assigns ports, runs it there as a container, and lets it reach deployed models with an API key of its own.

This page describes what can be done today: install and uninstall apps, create instances, start, stop and delete them, reveal or reset an instance's gateway key, and run an app's jobs on idle GPUs. **The web entry of apps is not implemented yet**: an instance's web port is only on its node's loopback address, and the console cannot open it yet. Everything below is for administrators only; the routes are in [the Apps section of the API reference](../reference/api.md#apps应用).

## Install an app

`POST /api/v1/app-catalog` with `{"compose": "<the whole compose file>", "trusted": false}`:

- The file is checked against the [App Format](../reference/app-format.md), the same check `gpuworks app lint` runs. A file with problems installs nothing and answers 422 `APP_FILE_INVALID`; `problems` lists each problem with where it is (`path`, `line`, `column`), its stable code (such as `APP_SCHEMA_UNSUPPORTED`), its parameters and an English message.
- The app is installed under the file's `name`; an app of the same name an administrator imported is replaced. When the content changed, every instance of the app gets a new generation (`generation` plus one) and its node recreates the container from the new content: edit the file and import it again, which is the loop for developing an app. An import that changes nothing does nothing.
- `trusted` says the app is trusted: only a trusted app whose resident service declares `web.base_path: true` has its web interface served below a path of the console's own origin (entry mode `path`); every other app with a web interface gets a port of its own (entry mode `port`). The entry mode is derived by the platform, never stored; see `entry_mode` in the app list.
- A builtin app shipped with the platform (`source: builtin`) can be neither replaced nor deleted; importing one of its name answers 409 `APP_BUILTIN`. Import your version under another name.

`GET /api/v1/app-catalog` lists the installed apps: name, title and description in both languages, source, whether trusted, whether it has a resident service, its entry mode, what it asks of the platform (model gateway, code sandbox, data storage), its jobs with their parameters, and its instance count. `DELETE /api/v1/app-catalog/{name}` uninstalls an imported app; one that still has instances answers 409 `APP_IN_USE`.

## Create an instance

`POST /api/v1/app-instances` with `{"app": "<app name>", "name": "", "node_uuid": "", "storage_id": 0}`:

- `name` may be left out: it is then the app's name, or `<app name>-2`, `-3`... while taken; a name you give starts with a lowercase letter followed by up to 39 lowercase letters, digits or hyphens, and must not be another instance's. One app may have several instances.
- `node_uuid` may be left out: the platform chooses, among the online nodes whose agent runs apps (with a container runtime, not the host-process runtime), the one with the fewest instances. A named node that cannot run it answers 409 `APP_NODE_UNSUPPORTED`, with the `reason` (`offline`, `agent`, `storage`, `missing`).
- An app that keeps data (its compose file has `x-gpuworks.data`) needs `storage_id`: the storage must be enabled; for an app that does not accept a local storage it must be a shared one (`nfs`, `nfs_cache`, `shared_dir`); and the node must be one where the storage is ready and writable. An app that keeps no data takes no storage. Otherwise the answer is 400 `APP_STORAGE_UNAVAILABLE`. The data lives below the storage root in `.gpuworks/apps/<app name>/` (shared by the app's instances) and its `<instance ID>/` (one per instance); deleting an instance does not delete its data.
- An app with jobs only and no resident service gets instances too: such an instance runs no container, has no ports and no entry, and its state stays `jobs_only`; it is a named data location the app's jobs run against (see [Run a job](#运行任务)). It has nothing to start, stop or restart: those three answer 409 `APP_JOBS_ONLY`.

The platform assigns each instance its web port and gateway port on its node from 28200–28999, a range apart from the inference engines' ports. The container runs in the node's host network; the platform substitutes these values and the data directories for the `${GPUWORKS_*}` variables of the compose file, and sets:

| Variable | Value |
|---|---|
| `GPUWORKS_WEB_HOST` | `127.0.0.1` |
| `GPUWORKS_WEB_PORT` | the instance's web port |
| `GPUWORKS_BASE_PATH` | `/app/<instance name>/` in entry mode `path`, `/` otherwise |
| `GPUWORKS_GATEWAY_URL`, `OPENAI_BASE_URL` | `http://127.0.0.1:<gateway port>/v1` |
| `GPUWORKS_GATEWAY_KEY`, `OPENAI_API_KEY` | the instance's gateway key |
| `GPUWORKS_APP_DATA`, `GPUWORKS_INSTANCE_DATA` | the two data directories above |

The agent also sets the node's proxy (`HTTP_PROXY` and the rest; `NO_PROXY` always holds the loopback), `TZ`, and `DOCKER_HOST` when the app has a code sandbox.

## An instance's state

`GET /api/v1/app-instances` and `GET /api/v1/app-instances/{id}` return instances. `state` is:

- `pending`: its node has not reported its current generation yet;
- `jobs_only`: the app has only jobs, and the instance runs no container;
- `node_offline`: its node is offline; the instance stays on that node (its data may be there) and is `pending` again once the node returns;
- what the node reports: `pulling` (the image, `progress` from 0 to 1), `starting`, `running`, `stopped`, `failed`, `removing`.

When `failed`, `code` is a stable code and `message` the English detail: `APP_IMAGE_PULL_FAILED`, `APP_MOUNT_FAILED`, `APP_PORT_IN_USE`, `APP_START_FAILED`, `APP_UNHEALTHY` and `APP_RUNTIME_UNSUPPORTED` come from the node; `APP_SPEC_UNRESOLVED` (the app file could not be turned into what the node runs) is set by the platform. One instance's detail also has `access` (the gateway address and the key, masked) and `data_dirs` (the storage directories bound into the container).

## Start, stop, restart and delete

- `POST /api/v1/app-instances/{id}/stop`: stop the container; the instance keeps its ports, key and data.
- `POST /api/v1/app-instances/{id}/start`: start it; starting a stopped instance is a new generation.
- `POST /api/v1/app-instances/{id}/restart`: recreate the container (a new generation), starting a stopped instance too.
- `DELETE /api/v1/app-instances/{id}`: delete the instance, revoke its gateway key and tell its node to remove the container; a node offline at the time no longer finds the instance in the full desired state it gets when it returns, and removes the container then. The instance's ended job runs are deleted with it (their containers and logs too); while it has a job run that has not ended the delete is refused with 409 `APP_INSTANCE_HAS_ACTIVE_RUNS`: cancel the runs first. The data directories on the storage stay.

Stopping or restarting an instance does not touch its job runs.

A node with app instances cannot be deleted (409 `NODE_DELETE_HAS_APPS`); delete the instances first.

## The gateway key

Each instance has a gateway key of its own, owned by the administrator who created it and named `app:<instance name>`; usage and request records are attributed to that name. It is managed with the instance: it is not in the API key list and cannot be revoked there, and while its instance exists it does not count as a configured key, so it never makes a gateway that needed no key start asking for one.

- `POST /api/v1/app-instances/{id}/gateway-key/reveal` returns the key in clear.
- `POST /api/v1/app-instances/{id}/gateway-key/reset` replaces it: the old key stops working at once and the container is recreated with the new one.

An app reaches models through its gateway port on its node's loopback: the agent listens there, and carries each connection over its connection to the server (on the data lane when there is one) to the server's `/v1` gateway, which authenticates it by key like any other client, admitting only this instance's own key and only from the node it runs on.

## Run a job

A job is an app's run-to-completion service (see [the app format](../reference/app-format.md#常驻服务与任务)). An administrator starts a **job run** against an instance: the platform creates one container on idle GPUs of the chosen node and runs the job once; the result is its exit code. The job run belongs to the instance and uses the instance's data directories: `${GPUWORKS_APP_DATA}` and `${GPUWORKS_INSTANCE_DATA}` are the very directories its resident service binds, so the app's own page shows what the job writes there. The platform records only the exit code and the logs.

### Choose the node and the cards

`GET /api/v1/app-instances/{id}/job-options?job=<job name>` returns everything the form needs, computed by the platform:

- `job`: the job and its parameters (as in the app catalog);
- `nodes`: every node that can reach the instance's data: every online node for an app that keeps no data, the instance's own node when its data is on a local storage, and the nodes where the shared storage is ready and writable otherwise. Each lists its idle cards (`index`, model `name`, `memory_bytes`); a node that cannot take the run has `eligible` false and a `reason`: `offline` (the node is offline), `agent` (its agent runs no jobs; upgrade it), `storage` (the instance's storage is not ready there), `local` (the instance's data is on another node's local storage) or `cards` (fewer idle cards than the job's `gpus.min`).

**Idle cards** are the only cards a job may use: the node's own, able to take work (healthy, not stopped by an operator), used by no process outside the platform, claimed by no instance (awake or asleep) and held by no other job run. A job holds its cards exclusively; it preempts no deployment and shares no card with inference.

### Start it

`POST /api/v1/app-instances/{id}/job-runs` with `{"job": "burn", "params": {"DURATION": "600"}, "node_uuid": "", "gpu_indexes": [0, 1]}` answers 201 with the job run:

- `params` gives parameters by name, every value a string; one left out takes its declared default. Each value is checked against the job's declaration (type, `min`/`max`, `enum` options, required), and a name the job does not declare is refused; problems answer 422 `APP_JOB_PARAMS_INVALID`, with each under `problems` as its `path` (`params.<name>`) and code (`APP_PARAM_VALUE`, `APP_PARAM_VALUE_RANGE`, `APP_PARAM_VALUE_OPTION`, `APP_PARAM_REQUIRED`, `APP_PARAM_UNKNOWN`).
- Without `node_uuid` the instance's node is used; a node that cannot take the run answers 409 `APP_JOB_NODE_INELIGIBLE` with the `reason` above.
- `gpu_indexes` are the node's cards to use, at least `gpus.min` of them and none twice (otherwise 400 `APP_JOB_GPUS_INVALID`); a CPU-only job gives `[]`. The cards are checked again when the run is committed, in the transaction that claims them: one no longer idle answers 409 `APP_JOB_CARD_BUSY`, with the card and why (`instance`, `job`, `foreign`, `unusable`, `missing`). Of two requests for one card at once exactly one succeeds.
- A job that asks for access to deployed models (`x-gpuworks.gateway: true`) cannot run yet: 409 `APP_JOB_GATEWAY_UNSUPPORTED`.

Inference placement does not see the cards a job run holds; the moment the run ends (succeeded, failed or canceled) they are free again.

### State and results

`GET /api/v1/app-instances/{id}/job-runs` lists the instance's job runs newest first (`?limit=` 1-200, default 50; `?before=<job run ID>` for the next page), `GET /api/v1/app-job-runs/{id}` returns one. `state` is:

| State | Meaning |
|---|---|
| `pending` | its node has not taken it up yet (it stays here while the node is offline) |
| `pulling` | the node is pulling the image, `progress` from 0 to 1 |
| `running` | the container runs; `started_at` is when it was first seen running |
| `canceling` | a cancel was asked for and the node is stopping it |
| `succeeded` | exit code 0 |
| `failed` | failed; `failure` has the code, its parameters and the English detail |
| `canceled` | canceled; `exit_code` is the container's (usually 143 when SIGTERM ended it, 137 when it was killed) |

`exit_code` is null until the container exited. The codes of `failed`: `APP_JOB_EXITED` (a non-zero exit, parameter `exit_code`), `APP_JOB_OOM_KILLED` (killed for running out of memory), `APP_IMAGE_PULL_FAILED`, `APP_MOUNT_FAILED`, `APP_JOB_DEVICES_FAILED` (the node could not grant the cards), `APP_JOB_START_FAILED` (the runtime could not create the container), `APP_JOB_CONTAINER_LOST` (the container vanished before its exit was seen), `APP_JOB_NODE_LOST` (the node stayed offline for more than 10 minutes, or was deleted; parameter `node`), `APP_JOB_CONTENT_CHANGED` (the app was imported again with other content before the job started). `params` are every parameter value used (defaults included); `image` and `content_digest` (the sha256 of the compose file then) say what ran. `cancelable` and `deletable` come from the platform, and the console shows the actions by them.

Results stay in the app's data directory and are shown by the app's own page; the platform holds only the exit code and the logs.

### Logs

`GET /api/v1/app-job-runs/{id}/logs` streams the container's logs over SSE: the last 200 lines, then what follows while it runs, until the container exits. It is the same node log stream an instance's logs take. The container stays on the node after the job ended, so the logs can be read until the job run is deleted or the retention below drops it.

### Cancel and delete

- `POST /api/v1/app-job-runs/{id}/cancel` asks for a cancel. The node sends the container SIGTERM, waits the grace (30 seconds), then SIGKILL, and the job run ends `canceled`. A repeated cancel changes nothing, and an ended job run is returned as it is. A job run its node has not taken up (offline, or an agent that runs no jobs) is canceled at once.
- `DELETE /api/v1/app-job-runs/{id}` deletes an ended job run, and its node removes the container and its logs. One that has not ended answers 409 `APP_JOB_RUN_ACTIVE`: cancel it first.

Each instance keeps its newest 200 ended job runs; starting a new one deletes the older ones, with their containers.

### Offline nodes, restarts and re-imports

- A job run does not move when its node goes offline. A node back within 10 minutes reports how the job ended as usual; one that stays away longer (or is deleted) fails the run with `APP_JOB_NODE_LOST` and its cards are freed. When the server itself restarts, the 10 minutes count from when it started watching again.
- A restarted agent finds its jobs again by container name (`gwjob-<job run ID>`): one still running is waited for, one that exited has its exit code reported; a job run whose container was created and can no longer be found fails with `APP_JOB_CONTAINER_LOST`. A job run gets one container on its node, ever: it is never run again silently.
- Importing the app again does not disturb a job run that is running; one that has not started yet fails with `APP_JOB_CONTENT_CHANGED`: start it again.

<!-- translation-source-sha256: 1bf4bcbb6f65defacba8c7266bc6a2626981a4b6082cdf523fe64ba66f1140f6 # Install Apps and Run Instances -->
<!-- translation-source-sha256: f48a63b4f4d1d288ca2ca29f95b7f3985d5266d281508c6741e59595a44aaa90 ## Install an app -->
<!-- translation-source-sha256: 1a6df6169c25614afb685471047db36c811a0bb0ed4bd92dde37514c82e555ec ## Create an instance -->
<!-- translation-source-sha256: 0fa693815f7644f79bc0d45b857fa197238a23b3f85611ec3925ed3469bb95a0 ## An instance's state -->
<!-- translation-source-sha256: ac5621f318f917c03bbcf763a6aa509bfd49fd2032c305ae45a2b877538c8fe8 ## Start, stop, restart and delete -->
<!-- translation-source-sha256: 122e6d1950bec7a722fdd75da534d329a9bbbfa22cd28493345d0b8e945e0084 ## The gateway key -->
<!-- translation-source-sha256: 1ba8da4b537a76b37ce89080d9ca04b5197e756550420d660767bb9678f7b733 ## Run a job -->
<!-- translation-source-sha256: 4cb37a3bd8fca10335fe17766b8ca6e81572a8f3f9768963ce2110db3bf4cc72 ### Choose the node and the cards -->
<!-- translation-source-sha256: 102b416c674e329b1b60cc9bb9e9c44d78741b167b4878beddeda8be9b3e3379 ### Start it -->
<!-- translation-source-sha256: 24c36da0336a87b21a7c65ef7c4c1e27e8e6dbc25edf5acbb4bdeac111e1f249 ### State and results -->
<!-- translation-source-sha256: 6ea05534471229ae32333f7995f93cc985c2c4791558e6511f0c455d87dcce43 ### Logs -->
<!-- translation-source-sha256: 25577e609555934462a9ab07abc09739e73b4c3d7c833fbda45b8d251dd5f271 ### Cancel and delete -->
<!-- translation-source-sha256: e196b07cb9afb6c273a7ec702a9fedcd78e8750ee1578a45c08090d1778cb7c2 ### Offline nodes, restarts and re-imports -->
