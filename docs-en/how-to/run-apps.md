# Install Apps and Run Instances

An app is a feature the platform does not build itself and leaves to a third-party tool, such as an evaluation interface or a data processing tool. An app is one compose file, in the format described in [App Format](../reference/app-format.md). An administrator installs it on the platform and creates instances of its resident service: the platform chooses a node, assigns ports, runs it there as a container, and lets it reach deployed models with an API key of its own.

This page describes what can be done today: install and uninstall apps, create instances, start, stop and delete them, reveal or reset an instance's gateway key, and open an instance's web interface in the console. All of it can be done on the console's Apps page (see [In the console](#在控制台中操作)) or through the API. **Jobs cannot run yet**: an app made of jobs only can be installed, but has no instance to create. Everything below is for administrators only; the routes are in [the Apps section of the API reference](../reference/api.md#apps应用).

## In the console

The Apps page, under Inference Services in the side menu, has two tabs:

- **Installed apps**: one card per app with its title and description in the console's language, its source (built-in or imported), whether it is trusted, how its web interface opens (in the console, on its own port, or no web interface), what it needs, and how many jobs and instances it has. The instance count switches to the Instances tab filtered to that app; Details lists the app's interfaces (views) and its jobs with the GPUs each holds and its parameters; Delete is refused while the app has instances, and the confirmation shows why.
- **Instances**: every instance with its name, app, node, storage and state, a failure shown as its code's text; it can be filtered by app. Each row opens the web interface (when the instance has an entry), starts or stops, restarts and deletes it; stopping, restarting and deleting ask first. The name opens the details: state, web entry, gateway address and key (shown and reset there), data directories (with a link to browse them on the Storage page), code sandbox and the ports on the node.

**Import an app**: Import app at the top right; pick the compose file or paste its content. "Trust this app" starts unticked: a trusted app's pages are served in the console's own origin and can act as the signed-in administrator, so trust only apps whose code you have reviewed. A file with problems installs nothing; the dialog lists each problem with where it is (path, line, column) and what is wrong, to fix and import again.

**Create an instance**: Create instance on the app's card. The name may be left empty (the app's name, numbered when taken); an app that keeps data asks for a storage; the node may be left to the platform. When the name, storage or node is not accepted, the dialog says why.

**Open the web interface**: once the instance runs, Open in its row or its details shows the web interface inside the console, with reload, open in a new tab and details; an app with several interfaces lets you switch between them, and the console remembers the choice in this browser. An instance with entry mode `path` opens directly below the console's own origin at `/app/<instance name>/`, signed in by the console's session; one with entry mode `port` takes a single-use ticket from the server on every open and opens through its entry port. An instance with entry mode `port` but no entry port assigned yet shows that it has no web entry and that the administrator has to enable app entry ports on the server; an app with entry mode `none` has no web interface.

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
| `GPUWORKS_BASE_PATH` | `/app/<instance name>` in entry mode `path`, `/` otherwise |
| `GPUWORKS_IDENTITY_SECRET` | The instance's identity secret, to verify the `X-GPUWorks-Identity` header with (see below) |
| `GPUWORKS_GATEWAY_URL`, `OPENAI_BASE_URL` | `http://127.0.0.1:<gateway port>/v1` |
| `GPUWORKS_GATEWAY_KEY`, `OPENAI_API_KEY` | the instance's gateway key |
| `GPUWORKS_APP_DATA`, `GPUWORKS_INSTANCE_DATA` | the two data directories above |

The agent also sets the node's proxy (`HTTP_PROXY` and the rest; `NO_PROXY` always holds the loopback), `TZ`, and `DOCKER_HOST` when the app has a code sandbox.

## Open an instance's web interface

An instance with a web interface is opened by its entry mode: `entry_mode` in the list and the detail says which, `entry_path` and `entry_port` where.

**Entry mode `path`: `/app/<instance name>/` on the console's own origin.** Only an app that is trusted (`trusted: true` when installed) and whose resident service declares `web.base_path: true` is opened this way. The instance starts with `GPUWORKS_BASE_PATH=/app/<instance name>` and serves its pages below that prefix; the platform forwards the path as it is, without stripping the prefix. Opening it takes the console's login session (the session cookie), and in this version administrators only: a browser that is not signed in is sent to the sign-in page (`/login?next=<the path>`), a non-administrator gets 403. `/app/<instance name>` redirects 308 to `/app/<instance name>/`; an instance that is not running answers a short 503 page.

**What trusting an app means.** A page on the same origin shares it with the console: its scripts can call the console's API as the signed-in administrator (the browser sends the session cookie; HttpOnly only keeps scripts from reading the cookie itself). So mark an app trusted only when you trust its code. The platform strips the credentials it could take directly: the platform cookies of the request (the session cookie and every cookie whose name starts with `gpuworks_`) and its `Authorization` header never reach the app; the app can set cookies only for its own prefix (one without a path gets `/app/<instance name>/`; one with a path outside the prefix, with a `Domain`, or under a platform cookie's name is dropped), and the `Service-Worker-Allowed` and `Clear-Site-Data` response headers are removed. The reasoning is in [ADR 0095](../adr/0095-app-web-entries.md).

**Entry mode `port`: an entry port and an origin of its own per instance.** An app that is not trusted, or does not work below a sub-path, is opened this way, and its pages cannot reach the console's session. The entry port pool is off by default; turn it on with `apps_listen` in server.yaml (see the [configuration reference](../reference/configuration.md)), for example:

```yaml
apps_listen: ["0.0.0.0:28801-28810"]
```

Each entry is `IP:port` or `IP:start-end`, ports 1024 or above, at most 100 in all, none of them a port `listen` uses; a change takes effect when the server restarts. An instance takes a free port from the pool when it is created; with the pool full or off it has no entry port (`entry_port` 0, and the console shows no web entry), and it is given one when it is opened once a port is free. The console opens an instance by calling `POST /api/v1/app-instances/{id}/ticket` for an address with a one-time ticket; when the browser visits it, the entry trades the ticket for a cookie of that port alone and redirects to the address without the ticket. From then on the instance opens while the cookie is valid, the login session that asked for it is still signed in, and it is still the same administrator's; a rebuilt instance (a new generation) has to be opened again. Browsers must reach the entry ports: open them in any firewall or reverse proxy in between.

**How an app knows who is asking.** In both modes every request the platform forwards carries an `X-GPUWorks-Identity` header naming the account, signed with the instance's own secret (`GPUWORKS_IDENTITY_SECRET`) and valid for 60 seconds; a header of that name the browser sent is replaced. Its format and how to verify it are in [App Format](../reference/app-format.md#身份头).

**Example: the model evaluation app.** [`apps/evalscope`](../../apps/evalscope/README.md) in the repository is a complete example: a resident service with two views (Eval Studio and EvalScope's classic interface), the model gateway, the code sandbox and data directories. It declares `web.base_path: true`, so a trusted instance opens at `/app/<instance name>/`. With `GPUWORKS_IDENTITY_SECRET` set it verifies the identity header on every request except its health check and refuses cross-origin writes, and it serves generated reports and other HTML under a sandbox CSP so that they never run scripts in the console's origin. Off the platform, `docker compose up` in its directory runs it.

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

<!-- translation-source-sha256: ecc130d5cfc27479c8a6c8a3da921ee63318ce6231a17761bbb5c3374302e98b # Install Apps and Run Instances -->
<!-- translation-source-sha256: 206ab65443a11cd26b5daa3750d51eca7fddd62979c31d800534ad75873d811f ## In the console -->
<!-- translation-source-sha256: f48a63b4f4d1d288ca2ca29f95b7f3985d5266d281508c6741e59595a44aaa90 ## Install an app -->
<!-- translation-source-sha256: b8b894c1fc14ab387d9d1ea133a7508c39cce3ed3ee981cdfe5bd1660b2421c0 ## Create an instance -->
<!-- translation-source-sha256: aa1b6a057bfa0270759617bf3c1eb0aff1b7c4daba83c343cc820a087a0c2ef4 ## Open an instance's web interface -->
<!-- translation-source-sha256: 5bfdd2a41cea5c881549541e75db95b49348f688d9de5e9907de437be041ef5a ## An instance's state -->
<!-- translation-source-sha256: 9a40cd2896c1005b3163f778760fb61e3511c954e8673ee3330c18210b0121d3 ## Start, stop, restart and delete -->
<!-- translation-source-sha256: 5bc7500b601945b074277b1e54f06084a164be237f8f15669a018a52909f6ea3 ## The gateway key -->
