# Install Apps and Run Instances

An app is a feature the platform does not build itself and leaves to a third-party tool, such as an evaluation interface or a data processing tool. An app is one compose file, in the format described in [App Format](../reference/app-format.md). An administrator installs it on the platform and creates instances of its resident service: the platform chooses a node, assigns ports, runs it there as a container, and lets it reach deployed models with an API key of its own.

This page describes what can be done today: install and uninstall apps, create instances, start, stop and delete them, and reveal or reset an instance's gateway key. **The web entry of apps is not implemented yet**: an instance's web port is only on its node's loopback address, and the console cannot open it yet; **jobs cannot run yet**: an app made of jobs only can be installed, but has no instance to create. Everything below is for administrators only; the routes are in [the Apps section of the API reference](../reference/api.md#apps应用).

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
- An app with jobs only and no resident service has no instance to create: 409 `APP_JOBS_ONLY`.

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
- `node_offline`: its node is offline; the instance stays on that node (its data may be there) and is `pending` again once the node returns;
- what the node reports: `pulling` (the image, `progress` from 0 to 1), `starting`, `running`, `stopped`, `failed`, `removing`.

When `failed`, `code` is a stable code and `message` the English detail: `APP_IMAGE_PULL_FAILED`, `APP_MOUNT_FAILED`, `APP_PORT_IN_USE`, `APP_START_FAILED`, `APP_UNHEALTHY` and `APP_RUNTIME_UNSUPPORTED` come from the node; `APP_SPEC_UNRESOLVED` (the app file could not be turned into what the node runs) is set by the platform. One instance's detail also has `access` (the gateway address and the key, masked) and `data_dirs` (the storage directories bound into the container).

## Start, stop, restart and delete

- `POST /api/v1/app-instances/{id}/stop`: stop the container; the instance keeps its ports, key and data.
- `POST /api/v1/app-instances/{id}/start`: start it; starting a stopped instance is a new generation.
- `POST /api/v1/app-instances/{id}/restart`: recreate the container (a new generation), starting a stopped instance too.
- `DELETE /api/v1/app-instances/{id}`: delete the instance, revoke its gateway key and tell its node to remove the container; a node offline at the time no longer finds the instance in the full desired state it gets when it returns, and removes the container then. The data directories on the storage stay.

A node with app instances cannot be deleted (409 `NODE_DELETE_HAS_APPS`); delete the instances first.

## The gateway key

Each instance has a gateway key of its own, owned by the administrator who created it and named `app:<instance name>`; usage and request records are attributed to that name. It is managed with the instance: it is not in the API key list and cannot be revoked there, and while its instance exists it does not count as a configured key, so it never makes a gateway that needed no key start asking for one.

- `POST /api/v1/app-instances/{id}/gateway-key/reveal` returns the key in clear.
- `POST /api/v1/app-instances/{id}/gateway-key/reset` replaces it: the old key stops working at once and the container is recreated with the new one.

An app reaches models through its gateway port on its node's loopback: the agent listens there, and carries each connection over its connection to the server (on the data lane when there is one) to the server's `/v1` gateway, which authenticates it by key like any other client, admitting only this instance's own key and only from the node it runs on.

<!-- translation-source-sha256: 4de81e60739379ca721078310898d3b5b3d6df123e27e3d351186fc73d74c4be # Install Apps and Run Instances -->
<!-- translation-source-sha256: f48a63b4f4d1d288ca2ca29f95b7f3985d5266d281508c6741e59595a44aaa90 ## Install an app -->
<!-- translation-source-sha256: 108d1e9bb2177b1b31cf5c8efa6fc25b7cca31b7533dcf2668a3ee782ac94426 ## Create an instance -->
<!-- translation-source-sha256: 5bfdd2a41cea5c881549541e75db95b49348f688d9de5e9907de437be041ef5a ## An instance's state -->
<!-- translation-source-sha256: 9a40cd2896c1005b3163f778760fb61e3511c954e8673ee3330c18210b0121d3 ## Start, stop, restart and delete -->
<!-- translation-source-sha256: 5bc7500b601945b074277b1e54f06084a164be237f8f15669a018a52909f6ea3 ## The gateway key -->
