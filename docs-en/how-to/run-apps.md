# Install Apps and Run Instances

An app is a feature the platform does not build itself and leaves to a third-party tool, such as an evaluation interface or a data processing tool. An app is one compose file, in the format described in [App Format](../reference/app-format.md). An administrator installs it on the platform and creates instances of its resident service: the platform chooses a node, assigns ports, runs it there as a container, and lets it reach deployed models with an API key of its own.

This page describes what can be done today: install and uninstall apps, create instances, start, stop and delete them, reveal or reset an instance's gateway key, open an instance's web interface in the console, let an app call the APIs another app declares through the platform (see [Calling another app](#调用另一个应用)), open a page an app declares by the instance's name (see [Opening an app's page](#打开应用的页面)), and run an app's jobs on idle GPUs (see [Run a job](#运行任务)). All of it can be done on the console's Apps page (see [In the console](#在控制台中操作)) or through the API. Everything below is for administrators only; the routes are in [the Apps section of the API reference](../reference/api.md#apps应用).

Writing your first app? Work through [Build and Package Your First App](../tutorials/build-an-app.md) first, then come back here.

## In the console

The side menu's "Apps" group has two entries: "App center" (`/apps/catalog`) and "My apps" (`/apps/instances`). Job runs are listed with the platform's other tasks in the "Task center" under "Monitoring and analysis" (`/tasks`; see [See every task in the task center](task-center.md)). The older addresses `/apps?...` lead to the matching new page.

**App center**: one card per installed app: its icon (the first letter of its title when the app has none), its title and one line of description in the console's language, and a few facts (instances running of all instances, jobs, whether it needs a GPU, source). With an instance to open, the card has "Open", leading to the instance's page; "Create instance" opens the create dialog; "Details" opens a drawer: the permissions the app asks for (each with one sentence on its risk, a risky one marked granted or not), interfaces, APIs and pages for other apps, jobs with their parameters and GPU needs (cards, vendors, memory, privileged or not), and under "Advanced" the content digest and the like. The details offer "Change permissions" (see [Approving an app's permissions](#批准应用的权限)): an imported app's permissions that need granting, and the storage paths workspaces may mount for an app that declares `platform.workspaces` (a built-in one too); the server says in the catalog which parts can change. "Delete" is in the details and is refused while instances remain. The page refreshes itself only while an instance is pulling, starting or being removed, and not while a drawer or dialog is open.

**Import an app**: "Import app" at the top right of the app center; choose a compose file or paste it (the editor has line numbers, and a link to the format document). First "Validate": a file with problems installs nothing and lists each with its position and description, and clicking one goes to that line; a clean file shows a preview: the app's name and description, whether it is new or replaces an installed one, which instances restart and which cannot go on for lack of something, and the permissions it asks for. Each risky permission shows its name and one sentence on its risk; what the installed app of that name holds now starts ticked, and what the file newly asks for starts unticked and is granted only when ticked (`console_origin` serves the pages in the console's own origin, where they can act as the signed-in administrator, so grant it only to apps whose code you have reviewed; left unticked, the app gets an entry port of its own); the informational ones are only listed. The app is installed on confirmation. A built-in app cannot be replaced by a file, and the preview says so; built-in apps move between the versions a repository offers.

**Available apps and versions**: "Available apps" at the top right of the app center lists the apps the [app repositories](#可安装的应用与应用仓库) offer, the newest version this platform can install, and the version of the installed app of the same name; by the platform's verdict it offers "Install" or "Upgrade to x". A card shows the current version, and when there is an update it carries "Update available: x" and "Upgrade". Installing and upgrading go through the same preview as an import: which version to which, the release notes of this version, which instances restart, and the permissions to grant (extra risky permissions start unticked); a downgrade that the app's data refuses needs "Install anyway" ticked. "Versions" in the details lists the versions kept, and you can switch to one or roll back. "App repositories" manages the repositories: check for updates, upload an offline index bundle, add and delete repositories; it is entered from "General" in the settings.

**Create an instance**: "Create instance" on an app's card. The name may be left empty (the app's name, then `-2`, `-3` and so on when taken); an app that stores data needs a storage; the node may be left to the platform. The storages and nodes to choose from are worked out by the platform with the same rules as the creation (`GET /api/v1/app-catalog/{name}/placement`): those that cannot be used say why, and nodes are worked out again when the storage changes. A name that is refused says why under the name. After creating, the instance's page opens.

**My apps**: a table of every instance: name, app, node, storage and state, with search and an app filter (kept in the address). The name opens the instance's page; each row's "⋮" lists only what the platform allows (the instance's `actions`): details (a small drawer with the state and entry, linking to the instance's page), open, run a job, start or stop, restart and delete, delete last; stop, restart and delete ask for confirmation. On a narrow screen each instance is a card.

**The instance's page** (`/apps/instances/<instance ID>`): at the top, the app's icon, the instance's name and state, a view switch (when the app has several views), "Run job" (the app's jobs), "New tab", "Full screen" and "⋮" (restart, stop, delete); on a narrow screen all of them fold into "⋮". Below are its tabs, kept in the address (`?tab=`):

- **App**: the embedded web page, filling the rest of the page's height. An instance in entry mode `path` opens below `/app/<instance name>/` on the console's own origin; one in `port` fetches a one-time ticket each time it opens. Without an entry port yet, it says to ask an administrator to open app entry ports on the server; an app in entry mode `none` has no such tab. The console adds three hint parameters to the page's address, `lang`, `theme` and `tz` (see [App Format](../reference/app-format.md#控制台给页面的提示参数)).
- **Jobs**: the app's jobs, each with "Run".
- **Runs**: this instance's job runs: state, job, GPU (node and cards), result (the verdict and headline, when the app gives one), creator, creation time and duration; the job's name opens the run's page. The runs of one [run group](#执行分组) fold into one row with the group's name and its runs per state, expanding to the group's runs; while some have not ended, "Stop group" cancels them.
- **Workspaces** (only when the app declares the platform API's `workspaces`): the workspaces the app created for this instance, see [Workspaces](#工作空间).
- **Logs**: the instance container's logs.
- **Settings**: the gateway address and key (reveal and reset), data directories (browsable on the storage page), the code sandbox, and under "Advanced" the ports on the node and the generation.

`/apps/open/<instance name>/<page>` opens a page an app declares by name: the platform checks the name, the page and the parameters, then the instance's page opens on that view (see [Opening an app's pages](#打开应用的页面)). An instance of an app with only jobs runs no container: it has no "App" tab and no open, start, stop or restart.

**Run a job**: from "Run job" on the instance's page or its "Jobs" tab. The form is built entirely from the options the platform gives: parameters by type (text, integer, number, yes/no, choice) with the app's titles and descriptions in both languages; a parameter with a default is not marked required, and a changed one can be "Restored to default". Nodes are those that can reach the instance's data, those that cannot run it saying why (no card of a vendor the job runs on, or too little memory, among the reasons). Cards default to "All idle cards on the node"; "By count" is the other rule, and "Pick cards" under advanced lists each idle card of the chosen node (index, model, memory, and why the job cannot use it when it cannot); the platform picks the cards by the rule when it claims them, and the run's page shows the cards it got. When the platform refuses, the error shows where it belongs. A job that may span nodes (`nodes_max` above 1; see [Running over several nodes](#跨多个节点运行)) lists its ranks in order in a "Nodes" field instead, rank 0 the master, each with a node and its cards. A job can also be run from "Run" beside it in the app center's details: with one instance the form opens at once, with several an instance is chosen first.

**A job run's page** (`/tasks/job-runs/<ID>`): the state, job, instance, node and cards, times, creator and group (when known), the parameters it was given (folded), the result the app gives (verdict, headline and each check), the ranks of a run over several nodes, and its logs filling the rest of the height, by rank; "Pause scrolling" only stops following the newest line, the logs keep arriving. Actions: "View result" (when the app declares a result page for the job), "Run again" (the form with the same parameters), "Stop run" (while it has not ended, after confirmation) and "Delete" (once it ended).

## Install an app

`POST /api/v1/app-catalog` with `{"compose": "<the whole compose file>", "grants": ["gateway"]}`:

- The file is checked against the [App Format](../reference/app-format.md), the same check `gpuworks app lint` runs. A file with problems installs nothing and answers 422 `APP_FILE_INVALID`; `problems` lists each problem with where it is (`path`, `line`, `column`), its stable code (such as `APP_SCHEMA_UNSUPPORTED`), its parameters and an English message.
- The app is installed under the file's `name`; an app of the same name an administrator imported is replaced. When the content changed, every instance of the app gets a new generation (`generation` plus one) and its node recreates the container from the new content: edit the file and import it again, which is the loop for developing an app. The response's `recreated_instances` lists the instances renewed, by name.
- What the new content needs and the platform can supply by itself, it gives the existing instances in the same transaction: when `web`, `gateway` or `calls` is newly declared and an instance lacks the matching port, it gets a web port or a node-local endpoint port on its node, picked by the same rules as at instance creation, and `recreated_instances[].assigned` says which (`web_port`, `endpoint_port`); every instance has had its gateway key since it was created. What the platform cannot supply makes the import fail: new content that keeps data (`x-gpuworks.data`) while instances were created without a storage answers 409 `APP_INSTANCES_LACK_STORAGE`, with each such instance under `instances`, and installs nothing — delete those instances and create them again with a storage, or keep the earlier declaration. Removing `data`, `gateway` or `calls` needs nothing; the instances keep the storage and ports they hold.
- An import that changes nothing does nothing and restarts no instance: the response carries `notice` (code `APP_IMPORT_UNCHANGED`) and `restart_instances` (the instances a restart would recreate). A node that holds the image's tag does not pull it again, so an image rebuilt under the same tag runs only after the instance restarts, and only on a node where it was rebuilt; the console's import dialog offers Restart instances. Give an image you ship to others a new tag for every build.
- `grants` are the permissions you grant; every risky one the file declares must be among them (but `console_origin`), see [Approving an app's permissions](#批准应用的权限). Only an app granted `console_origin` (its resident service declares `web.base_path: true`) has its web interface served below a path of the console's own origin (entry mode `path`); every other app with a web interface gets a port of its own (entry mode `port`). The entry mode is derived by the platform, never stored; see `entry_mode` in the app list.
- A builtin app (`source: builtin`) cannot be replaced by a file; importing one of its name answers 409 `APP_BUILTIN`. It changes version through an [app repository](#可安装的应用与应用仓库), or you uninstall it first and import your version.
- A file whose `x-gpuworks.requires.platform` this platform does not satisfy answers 409 `APP_NEEDS_NEWER_PLATFORM` and installs nothing; the rules for versions are under [Version Upgrades and Rollbacks](#版本升级与回滚).

`GET /api/v1/app-catalog` lists the installed apps: name, title and description in both languages, source, its permissions and their grants (`capabilities`; `trusted` is deprecated and says `console_origin` is granted), whether it has a resident service, its entry mode, what it asks of the platform (model gateway, code sandbox, data storage), its jobs with their parameters, its instance count, its current version and where it came from (`version`, `origin`, `repository`), the number of versions kept (`versions_kept`) and the update available (`update_available`). `DELETE /api/v1/app-catalog/{name}` uninstalls an app and the versions it kept; one that still has instances answers 409 `APP_IN_USE`.

## Version Upgrades and Rollbacks

An app writes its own version in `x-gpuworks.version` of its compose file (a semantic version, see [App Format](../reference/app-format.md#版本)). The platform keeps versions of every installed app: the current version, the versions instances run, the version an unfinished job run was created with, and the 5 other most recently installed ones; each version is its compose file, its digest and where it came from (`builtin` the embedded index, `index` a repository, `import` a hand import).

- **Upgrading** is installing a higher version: import a new file, or install from a repository (`POST /api/v1/app-catalog/install`). By default the whole app moves together: every instance gets a new generation and its container is recreated from the new version. Risky permissions the new version declares in addition have to be granted again; the preview's `capabilities_added` lists them.
- **Rolling back** is installing a kept version again: `POST /api/v1/app-catalog/{name}/rollback` with `{"version": "1.0.0"}` or `{"id": 7}`; without `grants` the app's grants for the permissions this version declares are kept, and a permission the version needs that the app was not granted answers 409 `APP_GRANTS_MISSING`: grant it in `grants`. `GET /api/v1/app-catalog/{name}/versions` lists the kept versions, the most recently installed first.
- **Downgrading**: when the current version declares `x-gpuworks.data.downgrade: refused`, moving to a lower version (import, install or rollback) answers 409 `APP_DOWNGRADE_REFUSED`; add `"force": true` to the request to install anyway, and the server log gets a line with `audit` (who, from which version to which). The platform does not convert data and never touches the data directory: a rollback does not roll data back.
- **Moving only one instance**: add `"instance": "<instance ID>"` to the request, and only that instance moves to this version; the app's current version and its other instances are left alone. Instances share the app's data directory, so the current version and the target version must either keep no data or both declare `x-gpuworks.data.shared_across_versions: true`, or the request answers 409 `APP_VERSION_PIN_REFUSED`; grants belong to the app, and a target version that needs more grants than the app has is refused too. A later upgrade or rollback of the whole app moves every instance, this one included.
- **Job runs** run with the content they were created with: one that is running ends as usual; one that has not started starts with the version it was created with; one whose version is no longer kept fails with `APP_JOB_CONTENT_CHANGED`.
- A file that names no version counts as "no version": the platform does not tell an upgrade from a downgrade (`changes.version.kind` is `unversioned`) and does not suggest updates.

## Installable Apps and App Repositories

The platform reads the apps that can be installed from [app indexes](../reference/app-index.md), which come from three kinds of repository (`GET /api/v1/app-repositories`):

- `builtin`: the index embedded in the server, holding the built-in app versions pinned when the platform was released. Acceptance tests (`acceptance`) and model evaluation (`evalscope`) are preinstalled; fine-tuning (`finetune`) is only offered for installation, for the sites that want it (see `preinstall` in the [embedded index](../reference/app-index.md)).
- `official`: the official repository. "Check for updates" (`POST /api/v1/app-repositories/official/refresh`) reads the index bundle the release channel publishes, following the proxy and offline settings as the image catalog and the template catalog do; an offline site uploads a bundle with `POST /api/v1/app-repositories/official/upload` (see [Offline Deployment](deploy-offline.md#应用)).
- Repositories an administrator adds: `POST /api/v1/app-repositories` with `{"name": "lab", "url": "https://apps.example.com/index.json"}`, read through the platform's outbound proxy (an internal address has to be allowed in `server.yaml`'s outbound private addresses); `POST /api/v1/app-repositories/{name}/refresh` reads it again, and `DELETE` deletes the repository (apps installed from it stay as they are).

Reading a repository only updates what can be installed; it never installs or upgrades anything. The index and each file it lists are checked first (digests, format, agreement with the compose file); one that fails is not used, the index already held stays, and the reason is recorded in the repository's `error`; an index with a lower serial number than the one held is not taken. `GET /api/v1/app-catalog/available` lists the apps and versions each repository offers, whether this platform can install them (with the reason when it cannot, such as `APP_NEEDS_NEWER_PLATFORM`) and the action the platform gives (`install`, `upgrade`, `none`). Apps from an added repository are never granted anything automatically: permissions are approved item by item at install, as for an import.

When it installs or upgrades, the images a version uses are registered in the image catalog (series `app: <app>`): they show on the image page, their presence is recorded per node, they are pulled by the pull rules, and can be prefetched and transferred; the catalog does not delete an image an app instance or an unfinished job run uses.

### Built-in apps

The server preinstalls the first-party apps `acceptance` (acceptance tests: DCGM diagnostics, GPU burn-in, memcpy bandwidth, NCCL within a node, through its network adapters and across nodes, storage and CPU/memory, one job each; its page runs them over many nodes at once as suites, see [Acceptance suites](#验收套件)) and `evalscope` (EvalScope model evaluation, see the example under opening an instance's web interface). Their source is in the separate first-party apps repository; when the platform is released, one version of each is pinned in `apps.lock` and compiled into the server as the embedded index. At every start the server preinstalls from the embedded index: source `builtin`, granted every permission they declare. When a platform upgrade brings a new embedded version, the built-in app is raised to it (its instances get a new generation and their containers are recreated from the new content), except where an administrator has already moved to a higher version; when the embedded version has not changed nothing happens, and a version an administrator rolled back to stays. When an administrator has imported an app of the same name, the built-in app does not overwrite it, and the server logs that it skipped it.

A built-in app without instances can be uninstalled; after that it is not installed again at the next start, and to have it back you install it from `builtin` under "Available apps". When a newer server no longer ships a built-in app: one without instances is uninstalled; one that still has instances is kept, its instances keep running, and once all its instances are deleted it can be uninstalled.

Some first-party apps are embedded with the platform but not preinstalled (`"preinstall": false` in `apps.lock`, see [App Index](../reference/app-index.md#内嵌快照与-appslock)), such as the fine-tuning app `finetune`: neither a fresh nor an upgraded server installs it by itself, and it only appears under `builtin` in "Available apps"; once installed from there it is a built-in app, raised with platform upgrades and uninstallable by the rules above.

The built-in apps' images (`gpuworks/app-acceptance:<version>`, `gpuworks/app-evalscope:<version>`) must be pullable from the nodes; when the pull fails, the instance or job run fails with `APP_IMAGE_PULL_FAILED`. In an offline site, first configure a pull source in the pull settings that has these images.

### Acceptance suites

The page of `acceptance` (the view **Suites**) runs many acceptance tests over many nodes as one action, a **suite**: pick a preset (`quick`, about five minutes: DCGM level 1, a 60-second burn-in, NCCL within the node; `standard`: DCGM level 2, a ten-minute burn-in, memcpy bandwidth, NCCL within the node and through its network adapters, storage, CPU/memory, then NCCL across the nodes that passed; `full`: every test, longer), or **Custom** and tick the tests; adjust parameters and thresholds (the form's titles, defaults and bounds are the same dictionary as the console's job form), tick the target nodes, and click **Start suite**.

- Per-node tests run in parallel across nodes and in order on a node, each on all of the node's idle cards (the storage and CPU tests take none); when a step fails and is set to stop the node's later tests, they are skipped on that node. The cross-node `nccl-multi` runs after every per-node test has ended, over the nodes that passed what it needs (at least two); when their idle card counts differ, every rank is trimmed to the smallest and the report says so.
- When cards are busy (the platform answers 409) a step is retried with a backoff, and skipped on that node after the wait set on the form.
- A suite is one run group on the platform (named by the suite's ID); **Cancel suite** cancels the group. After the app restarts it resumes its unfinished suites from the group's run states without starting any run twice.
- The report shows a node by test matrix, a list of failures and warnings (node, host GPU index, check, measured value and threshold, code, links to the app's record of the run and the console's job run page), every node's checks by GPU, and exports as JSON and as a printable self-contained HTML page. Other apps read suites through `GET /api/suites` and `GET /api/suites/{id}`.

Presets are data: on first start the app copies `presets.json` into the app's data directory, where an administrator can edit it (for example to set thresholds such as `MIN_BUSBW_GBS` per hardware class). `dcgm-diag` fetches a pinned DCGM from NVIDIA's repository on its first run (its binary license does not allow shipping it in the image); offline sites point the parameter `DCGM_REPO` at a mirror. `nccl-nic` declares `rdma: true` and needs the `rdma` permission (the container gets the node's RDMA devices, unlimited locked memory and `IPC_LOCK`, without being privileged), which a built-in app is granted; on a node without RDMA devices the job still starts and the test reports that there is no RDMA adapter. None of this app's jobs runs privileged. The tests, their parameters and what passes are in the app directory's `README.md`.

## Approving an app's permissions

Importing an app (or a new version of it) approves what it asks for. The platform reads the permissions an app declares from its file (the full list and how each is read: [App Format](../reference/app-format.md#权限)); you grant the risky ones item by item, and the informational ones only tell you what the app does:

| Permission | What it is | Risk |
|---|---|---|
| `console_origin` | Its pages are served at `/app/<instance name>/` on the console's own origin | Their scripts can call the console's API as the signed-in administrator. Not granted, the app gets an entry port of its own and works as well |
| `gateway` | It calls the deployed models through the gateway | It calls models, and reads that user's batches, as the administrator who created the instance, and uses capacity |
| `calls` | It calls APIs other app instances declare | It can read and write what other apps offer through their APIs |
| `sandbox` | It starts sandbox containers on the node through a restricted Docker API | It runs any image on the node (within limits) |
| `platform.jobs` | It starts and cancels its own instance's job runs | It can run jobs on idle cards by itself, holding GPUs |
| `privileged` | Its containers run privileged | They see every device of the host and can change the host: the app is trusted with the machine |
| `platform.workspaces` | It creates, starts and stops its own instance's workspaces | Long-lived containers of any image on idle cards hold GPUs, their ports reachable through the platform; they can mount the storage paths you grant besides |
| `platform.deployments` | It deploys platform models and manages the deployments it created | Inference services on idle cards hold GPUs and are served through the gateway |
| `platform.benchmarks` | It starts performance benchmarks against deployments | It can send load to any deployment, affecting the requests it is serving |
| `platform.read` | It reads the directory of models and deployments | The app's code sees the names and states of every model and deployment on the platform |
| `data`, `gpus`, `multi_node`, `host_network`, `api`, `pages` | Informational: keeps data, jobs hold cards, spans nodes, host network, offers APIs, offers pages | No approval needed |

Preview before importing: `POST /api/v1/app-catalog/preview` with `{"compose": "<the whole file>"}` changes nothing and returns the file's problems (as the import's), the app's name and title, each permission as `{name, risky, granted}` (`granted`: the installed app of that name holds it now), and what the import would change: whether the app is new, whether the file is unchanged, `capabilities_added` (risky ones not granted now), and each instance's `effect` (`restart`: its container is recreated, `none`, `blocked`: it lacks what `lacks` names and the import would be refused). The console's import dialog lets you tick them one by one from this.

On import, `grants` lists the permissions you grant. Every risky permission the file declares must be granted, or the import fails (409 `APP_GRANTS_MISSING`, `missing` listing them); only `console_origin` may be left out, and the app then gets an entry port of its own. Grants are kept per app and replaced on each import by exactly the ones you granted that the file declares. A new version that declares another risky permission needs it granted again; other grants for the same file (taking back `console_origin`, say) are a change too: the instances get a new generation and are recreated with the new entry mode. A built-in app shipped with the platform is granted everything it declares, an upgrade's new permissions included.

Grants also change without the file: `PUT /api/v1/app-catalog/{name}/grants` with `{"grants": [...]}` imports the file the platform keeps again with these grants, with the import's checks and answer (a risky permission left out is still 409 `APP_GRANTS_MISSING`), so `console_origin` is the only one that can be taken back this way; taking back another means importing a version that no longer declares it. The console's "Change permissions" in the app center's details uses it.

A built-in app keeps the permissions that need granting the platform granted it; they cannot be changed here: the request's `grants` must be exactly those it holds now, else 409 `APP_BUILTIN_GRANTS_FIXED`. Storage mount grants (`storage_mounts`, see [Grants and storage mounts](#授权与存储挂载)) differ from site to site, and an administrator changes them here for built-in and imported apps alike. The console follows the catalog's `grants_editable` and `storage_mounts_editable` for which parts of the dialog can change: a built-in app's permissions are listed read-only, and the storage paths group can be edited. Every part of the request is checked before anything is written: when a storage mount grant is refused, the permission change does not take effect either.

The platform admits by the grant at every point: the entry mode, the model gateway, calls to other apps, the sandbox, the platform API and privileged containers. A permission declared and not granted (after an upgrade from an old version, say, where a file that no longer parsed kept only `console_origin`) has its requests refused and the instance fails with `APP_GRANT_MISSING`; import the app again and grant it. The old "trusted" becomes the `console_origin` grant on upgrade, and every other risky permission the app declares is granted with it (an administrator installed it under the old rule).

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
| `GPUWORKS_BASE_PATH` | `/app/<instance name>` in entry mode `path`, `/` otherwise |
| `GPUWORKS_IDENTITY_SECRET` | The instance's identity secret, to verify the `X-GPUWorks-Identity` header with (see below) |
| `GPUWORKS_GATEWAY_URL`, `OPENAI_BASE_URL` | `http://127.0.0.1:<gateway port>/v1` |
| `GPUWORKS_GATEWAY_KEY`, `OPENAI_API_KEY` | the instance's gateway key |
| `GPUWORKS_APP_DATA`, `GPUWORKS_INSTANCE_DATA` | the two data directories above |
| `GPUWORKS_APPS_URL`, `GPUWORKS_APPS_TOKEN` | with `calls: true`: `http://127.0.0.1:<gateway port>/apps` and the token for calling other apps (see [Calling another app](#调用另一个应用)) |

The agent also sets the node's proxy (`HTTP_PROXY` and the rest; `NO_PROXY` always holds the loopback), `TZ`, and `DOCKER_HOST` when the app has a code sandbox.

## Open an instance's web interface

An instance with a web interface is opened by its entry mode: `entry_mode` in the list and the detail says which, `entry_path` and `entry_port` where.

**Entry mode `path`: `/app/<instance name>/` on the console's own origin.** Only an app granted `console_origin` (its resident service declares `web.base_path: true`) is opened this way. The instance starts with `GPUWORKS_BASE_PATH=/app/<instance name>` and serves its pages below that prefix; the platform forwards the path as it is, without stripping the prefix. Opening it takes the console's login session (the session cookie), and in this version administrators only: a browser that is not signed in is sent to the sign-in page (`/login?next=<the path>`), a non-administrator gets 403. `/app/<instance name>` redirects 308 to `/app/<instance name>/`; an instance that is not running answers a short 503 page.

**What granting `console_origin` means.** A page on the same origin shares it with the console: its scripts can call the console's API as the signed-in administrator (the browser sends the session cookie; HttpOnly only keeps scripts from reading the cookie itself). So grant `console_origin` only when you trust its code. The platform strips the credentials it could take directly: the platform cookies of the request (the session cookie and every cookie whose name starts with `gpuworks_`) and its `Authorization` header never reach the app; the app can set cookies only for its own prefix (one without a path gets `/app/<instance name>/`; one with a path outside the prefix, with a `Domain`, or under a platform cookie's name is dropped), and the `Service-Worker-Allowed` and `Clear-Site-Data` response headers are removed. The reasoning is in [ADR 0145](../adr/0145-app-web-entries.md).

**Entry mode `port`: an entry port and an origin of its own per instance.** An app not granted `console_origin`, or one that does not work below a sub-path, is opened this way, and its pages cannot reach the console's session. The entry port pool is off by default; turn it on with `apps_listen` in server.yaml (see the [configuration reference](../reference/configuration.md)), for example:

```yaml
apps_listen: ["0.0.0.0:28801-28810"]
```

Each entry is `IP:port` or `IP:start-end`, ports 1024 or above, at most 100 in all, none of them a port `listen` uses; a change takes effect when the server restarts. An instance takes a free port from the pool when it is created; with the pool full or off it has no entry port (`entry_port` 0, and the console shows no web entry), and it is given one when it is opened once a port is free. The console opens an instance by calling `POST /api/v1/app-instances/{id}/ticket` for an address with a one-time ticket; when the browser visits it, the entry trades the ticket for a cookie of that port alone and redirects to the address without the ticket. From then on the instance opens while the cookie is valid, the login session that asked for it is still signed in, and it is still the same administrator's; a rebuilt instance (a new generation) has to be opened again. Browsers must reach the entry ports: open them in any firewall or reverse proxy in between.

**How an app knows who is asking.** In both modes every request the platform forwards carries an `X-GPUWorks-Identity` header naming the account, signed with the instance's own secret (`GPUWORKS_IDENTITY_SECRET`) and valid for 60 seconds; a header of that name the browser sent is replaced. Its format and how to verify it are in [App Format](../reference/app-format.md#身份头).

**Example: the model evaluation app.** The built-in app `evalscope` (source in `evalscope/` of the first-party apps repository) is a complete example: a resident service with two views (Eval Studio and EvalScope's classic interface), the model gateway, the code sandbox and data directories. It declares `web.base_path: true` and, as a built-in app, is granted `console_origin`, so its instances open at `/app/<instance name>/` (entry mode `path`); it has no jobs and needs no GPU. With `GPUWORKS_IDENTITY_SECRET` set it verifies the identity header on every request except its health check and refuses cross-origin writes, and it serves generated reports and other HTML under a sandbox CSP so that they never run scripts in the console's origin. Off the platform, `docker compose up` in its directory runs it.

## An instance's state

`GET /api/v1/app-instances` and `GET /api/v1/app-instances/{id}` return instances. `state` is:

- `pending`: its node has not reported its current generation yet;
- `jobs_only`: the app has only jobs, and the instance runs no container;
- `node_offline`: its node is offline; the instance stays on that node (its data may be there) and is `pending` again once the node returns;
- what the node reports: `pulling` (the image, `progress` from 0 to 1), `starting`, `running`, `stopped`, `failed`, `removing`.

While `starting`, `step` says what the node is doing: `creating_container`, or `awaiting_health` (the container runs; the node probes `health_path` at the root of the web port, without the sub-path and without an identity). While it waits for the health check, `probe` is `{port, path, status, error, hint}`: `status` is the HTTP status of the last answer, and when there was none `error` is the class of the connection error (`connection_refused`, `connection_reset`, `timeout`, `other`); `hint` is the platform's reading of it, which the console words: `identity` (401/403: the health path asks for an identity the probe never sends), `base_path` (404: the health check is answered only below the sub-path), `listen` (refused: nothing listens on the web port; the app listens on another port or address), `slow` (a timeout).

When `failed`, `code` is a stable code and `message` the English detail: `APP_IMAGE_PULL_FAILED`, `APP_MOUNT_FAILED`, `APP_PORT_IN_USE`, `APP_START_FAILED`, `APP_UNHEALTHY` and `APP_RUNTIME_UNSUPPORTED` come from the node, which also reports `APP_GPU_DRIVER_MISMATCH` (the NVIDIA driver libraries are another version than the loaded kernel module: reboot the node or reload the nvidia kernel module), `APP_GPU_RUNTIME_MISSING` (the NVIDIA container runtime is missing or cannot initialise) and `APP_DISK_FULL` (the disk is full) when the runtime refused the container and named the cause, `message` then being the runtime's own output; `APP_SPEC_UNRESOLVED` (the app file could not be turned into what the node runs) is set by the platform. `APP_UNHEALTHY` (no passing health check within 10 minutes) keeps the last `probe`. One instance's detail also has `access` (the gateway address and the key, masked) and `data_dirs` (the storage directories bound into the container).

A failed container stays on the node so its log can be read: it is replaced when the node tries again after a backoff or the instance restarts, and removed when the instance stops or is deleted.

### Instance Logs

`GET /api/v1/app-instances/{id}/logs` streams the instance's container log over SSE: the last 200 lines, then what follows until the container exits, through the same node log stream as job run logs. When the container does not exist on the node (the image is still being pulled or could not be, or the instance is stopped) the answer is 404 `APP_INSTANCE_LOGS_NONE` and the console shows no logs; a node that cannot read the log answers 503 `APP_INSTANCE_LOGS_UNAVAILABLE`, and a node that is not connected 503. The console shows the log on the Logs tab of the instance's details.

## Start, stop, restart and delete

- `POST /api/v1/app-instances/{id}/stop`: stop the container; the instance keeps its ports, key and data.
- `POST /api/v1/app-instances/{id}/start`: start it; starting a stopped instance is a new generation.
- `POST /api/v1/app-instances/{id}/restart`: recreate the container (a new generation), starting a stopped instance too. The new container is created from the image the tag names on the node now: an image rebuilt on the node under the same tag is used after a restart.
- `DELETE /api/v1/app-instances/{id}`: delete the instance, revoke its gateway key and tell its node to remove the container; a node offline at the time no longer finds the instance in the full desired state it gets when it returns, and removes the container then. The instance's ended job runs are deleted with it (their containers and logs too); while it has a job run that has not ended the delete is refused with 409 `APP_INSTANCE_HAS_ACTIVE_RUNS`: cancel the runs first. The data directories on the storage stay.

Stopping or restarting an instance does not touch its job runs.

A node with app instances cannot be deleted (409 `NODE_DELETE_HAS_APPS`); delete the instances first.

## The gateway key

Each instance has a gateway key of its own, owned by the administrator who created it and named `app:<instance name>`; usage and request records are attributed to that name. It is managed with the instance: it is not in the API key list and cannot be revoked there, and while its instance exists it does not count as a configured key, so it never makes a gateway that needed no key start asking for one.

- `POST /api/v1/app-instances/{id}/gateway-key/reveal` returns the key in clear.
- `POST /api/v1/app-instances/{id}/gateway-key/reset` replaces it: the old key stops working at once and the container is recreated with the new one.

An app reaches models through its gateway port on its node's loopback: the agent listens there, and carries each connection over its connection to the server (on the data lane when there is one) to the server's `/v1` gateway, which authenticates it by key like any other client, admitting only this instance's own key and only from the node it runs on.

## Calling another app

Apps do not talk to each other directly. When an app needs another app's data or function, it calls an API the other app's instance declares, and the request goes through the platform: the platform identifies which instance is calling, checks that the target runs and declares an API covering the path and method, forwards the request to the target as it is (it does not read the body), and signs who is calling into the `X-GPUWorks-Identity` header. Like one app on a phone calling another through the operating system. The design is in [ADR 0148](../adr/0148-apps-call-apps-through-the-platform.md).

### Offering an API

Declare the APIs offered to other apps in the resident service's `x-gpuworks.api`: a name, a path prefix, optional methods and a title in both languages (format in [App Format](../reference/app-format.md#api)). Only requests below a declared path, with a method it takes, reach the app; the app's other pages and interfaces are out of other apps' reach.

A request arrives without the caller's `Authorization` and cookies (the platform removes them), with its path and query as sent (below `/app/<instance name>` for an instance in entry mode `path`), and with `X-GPUWorks-Identity`: for an app calling, the payload is `{"sub":"app","app":"<caller's app>","ins_from":"<caller instance>","ins":"<this instance>",...}`; for an administrator calling through `/api/v1/apps/...` it is that account. Verify it with `GPUWORKS_IDENTITY_SECRET` (see [Identity Header](../reference/app-format.md#身份头)) and decide by `sub`, `app` and `ins_from` what to show. The response streams back to the caller as it is, without `Set-Cookie`.

### Calling

The caller's resident service declares `x-gpuworks.calls: true` and hands the two platform variables to its process:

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

`GPUWORKS_APPS_URL` is `/apps` on the same node-loopback endpoint as the model gateway, and `GPUWORKS_APPS_TOKEN` is the token this instance calls other apps with. Request `$GPUWORKS_APPS_URL/<target instance name>/<API path>` with `Authorization: Bearer $GPUWORKS_APPS_TOKEN`. Inside the caller's container:

```bash
# What may be called: instances whose app declares an API or a page
curl -s -H "Authorization: Bearer $GPUWORKS_APPS_TOKEN" "$GPUWORKS_APPS_URL/"

# Call the API runs of the instance named acceptance
curl -s -H "Authorization: Bearer $GPUWORKS_APPS_TOKEN" "$GPUWORKS_APPS_URL/acceptance/api/runs"
```

The directory `GET $GPUWORKS_APPS_URL/` returns `{items:[{name, app, state, running, apis:[{name,path,methods,title,description}], pages:[{key,title,params,open_url}], open_url}], total}` (`title` and `description` are the `{en, zh}` the app wrote, empty when it wrote no description), only instances whose app declares an API or a page, by name, at most 1000; it is rebuilt at most every 2 seconds after the apps change, so a state may lag by a few seconds. Instances are addressed by name: the administrator chooses it when creating the instance, so a caller should make the target's name a setting of its own rather than hard-code it.

An empty `GPUWORKS_APPS_URL` means the app runs without the platform (`docker compose up`); the app should turn off what calls other apps rather than fail. The endpoint's port is assigned when the instance is created; when an app gains `calls` later, importing it again (or installing or upgrading to such a version) assigns its existing instances an endpoint port in the same transaction, and their next generation has both variables, with no need to recreate them (see [Install an app](#安装应用)).

### When a call fails

A failed call is answered with JSON `{"error": "<English text>", "code": "<code>", "params": {...}}`; decide by `code`, never by the text:

| Status | Code | When | What the caller does |
|---|---|---|---|
| 401 | `APP_CALL_TOKEN_INVALID` | No token, or not this instance's token for its current generation | A recreated instance gets a new token: use the one in the environment now |
| 403 | `APP_CALL_NOT_PERMITTED` | The caller does not declare `calls` | Fix the app file |
| 404 | `APP_INSTANCE_NAME_UNKNOWN` | No instance has that name | The target may not exist yet, or was deleted: degrade, do not retry in a loop |
| 404 | `APP_CALL_API_NOT_OFFERED` | The target declares no API covering the path | The target is another version: degrade |
| 405 | `APP_CALL_METHOD_NOT_ALLOWED` | The API does not take the method; `Allow` lists the ones it takes | Fix the call |
| 400 | `APP_CALL_PATH_INVALID` | The path has an encoded `/` or `\`, an empty segment, or a `.` or `..` segment | Fix the call |
| 503 | `APP_CALL_NOT_RUNNING` | The target is not running (`params.state`), with `Retry-After` | Retry later, or degrade |
| 503 | `APP_CALL_UNAVAILABLE` | The target node's data lane is reconnecting | Retry shortly |
| 502 | `APP_CALL_UPSTREAM_FAILED` | The target's web port does not answer | Retry shortly |
| 504 | `APP_CALL_UPSTREAM_TIMEOUT` | The target sent no response header within 120 seconds | Have the target answer first, then stream |
| 413 | `APP_CALL_BODY_TOO_LARGE` | The body is larger than 32 MiB | Send it in parts, or put large files in the data directory |
| 429 | `APP_CALL_BUSY` | The caller already has 16 calls in flight, with `Retry-After` | Call less in parallel |
| 508 | `APP_CALL_LOOP` | The chain of calls has passed through 4 forwards | Check whether calls go round in a circle |

What the target's declared API itself answers reaches the caller unchanged; the platform does not rewrite it.

### Limits

- Each caller (an instance, or an account calling through `/api/v1/apps`) has at most 16 calls in flight; a body is at most 32 MiB; the target must send its response header within 120 seconds, after which the body has no time limit and is not buffered; SSE and WebSocket upgrades are forwarded (an upgraded connection holds an in-flight slot for as long as it lasts).
- The platform adds `X-GPUWorks-Call-Depth` to forwarded requests (1 on the first forward) and adds one to a call that arrives with it; a call that would reach 4 is refused. An app that calls other apps while serving a call should copy the header from the request it serves, or the platform cannot count a circle of calls (the in-flight limit still holds).
- Each call is one `app call` line in the server's log: caller, target, API name, method, status, bytes and duration; never the query, a body or the token.
- An app may call an API it declares itself, through the platform as for any other.

### The token

`GPUWORKS_APPS_TOKEN` is not stored: it is derived from the server's master key, the instance ID and its generation. It can only call other apps, not reach the models on `/v1`, and the gateway key does not stand in for it. When the instance gets a new generation (a restart, a start from stopped, new content, a gateway key reset) the token is replaced and the old one stops working at once. If a token may have leaked, restart the instance. Like the gateway key, whoever can read the container's environment can read it, which is within a node root's reach anyway.

### Administrators and tools

Administrators and tools call the same APIs through the main API: `/api/v1/apps/<instance name>/<path>`, with a console login session or a platform token (a read-only token may only GET, HEAD and OPTIONS), and the directory at `GET /api/v1/apps`. The rules and codes are those above, and the target gets that account's identity; since the response is on the console's origin, the platform also sets `Content-Security-Policy: sandbox`, so it cannot run as a page of the console. See [the API reference](../reference/api.md#apps应用).

```bash
curl -s -H "Authorization: Bearer $GPUWORKS_TOKEN" "https://gpuworks.example.com/api/v1/apps/acceptance/api/runs"
```

## Orchestrating several apps

The platform has no workflow engine: chaining several apps and the platform's own inference into one flow (for example fine-tune → register the model → deploy → benchmark → stop the deployment, with a scheduled start, and a scheduled checkpoint save and pause) is the work of an **orchestration app**. The first-party app repository's "Pipelines" (`pipelines`) is such an app: it keeps pipelines and their runs, schedules them by cron, [calls the APIs other apps declare](#调用另一个应用) through the platform (for example the fine-tuning app's `/api/jobs`), and through the platform API deploys models, benchmarks deployments and reads the directory of models and deployments. It exists only on sites that install it.

The permissions it needs: `calls` (calling other apps), `platform.deployments`, `platform.benchmarks` and `platform.read` (see [Approving an app's permissions](#批准应用的权限)). The deployments and benchmarks it creates are visible in the console as usual and record which instance created them; it can stop and delete only the deployments it created. The routes are in [The platform API for apps](../reference/app-platform-api.md#部署deployments), the design in [ADR 0155](../adr/0155-orchestration-is-an-app-over-the-platform-api.md).

## Opening an app's page

An app may declare pages that open with parameters in its resident service's `x-gpuworks.web.pages` (format in [App Format](../reference/app-format.md#webpages)), such as acceptance's page `run` with the parameter `id`. The console opens one at a stable address:

```text
/apps/open/<instance name>/<page key>?<parameters>
/apps/open/<instance name>
```

The console first asks the server (`GET /api/v1/app-instances/open/<instance name>/<page>?<parameters>`), which checks the instance, the page and the parameters against the app's declaration, adds the defaults and answers the page's path below the entry and the encoded query; the console then embeds the page as it embeds an instance's interface. Without a page it opens the instance's default view. An unknown instance or page, or parameters that do not fit, show why, the code and a link back to Apps; an instance that is not running says to start it first.

Other apps get each page's `open_url` from the directory (the parameters go in its query) and can link to it from their own pages. An app in entry mode `path` shares the console's origin, so embedded in the console it opens the page across the whole console with a relative link and `target="_top"`:

```html
<a href="/apps/open/acceptance/run?id=20261201T101500Z-0a1b2c3d" target="_top">Open the run</a>
```

An app in entry mode `port` is on another origin, where a relative address points at its own entry port; in this version it has no way to learn the console's address, so it can only show `open_url`.

## Run a job

A job is an app's run-to-completion service (see [the app format](../reference/app-format.md#常驻服务与任务)). An administrator starts a **job run** against an instance: the platform creates one container on idle GPUs of the chosen node and runs the job once; the result is its exit code. The job run belongs to the instance and uses the instance's data directories: `${GPUWORKS_APP_DATA}` and `${GPUWORKS_INSTANCE_DATA}` are the very directories its resident service binds, so the app's own page shows what the job writes there. The platform records the exit code, the logs and the [result file](#状态与结果) the job writes.

### Choose the node and the cards

`GET /api/v1/app-instances/{id}/job-options?job=<job name>` returns everything the form needs, computed by the platform:

- `job`: the job and its parameters (as in the app catalog);
- `gpus_min`, `gpus_optional`, `gpus_default`: how many cards a run (each rank) holds at least, whether it may hold none, and which cards the form starts with (`all_idle`, every idle card; `none`, no card, for a job whose cards are optional). The cards of a job whose `gpus.min` is 0 are optional: the form lists the idle cards to pick, a run starts with none picked, and a node without a GPU can take it;
- `nodes`: every node that can reach the instance's data: every online node for an app that keeps no data, the instance's own node when its data is on a local storage, and the nodes where the shared storage is ready and writable otherwise. Each lists its idle cards (`index`, model `name`, `memory_bytes`); a node that cannot take the run has `eligible` false and a `reason`: `offline` (the node is offline), `agent` (its agent runs no jobs; upgrade it), `storage` (the instance's storage is not ready there), `local` (the instance's data is on another node's local storage) or `cards` (fewer idle cards than the job's `gpus.min`).

**Idle cards** are the only cards a job may use: the node's own, able to take work (healthy, not stopped by an operator), used by no process outside the platform, claimed by no instance (awake or asleep) and held by no other job run. A job holds its cards exclusively; it preempts no deployment and shares no card with inference.

### Start it

`POST /api/v1/app-instances/{id}/job-runs` with `{"job": "burn", "params": {"DURATION": "600"}, "node_uuid": "", "gpu_indexes": [0, 1]}` answers 201 with the job run:

- `params` gives parameters by name, every value a string; one left out takes its declared default. Each value is checked against the job's declaration (type, `min`/`max`, `enum` options, required), and a name the job does not declare is refused; problems answer 422 `APP_JOB_PARAMS_INVALID`, with each under `problems` as its `path` (`params.<name>`) and code (`APP_PARAM_VALUE`, `APP_PARAM_VALUE_RANGE`, `APP_PARAM_VALUE_OPTION`, `APP_PARAM_REQUIRED`, `APP_PARAM_UNKNOWN`).
- Without `node_uuid` the instance's node is used; a node that cannot take the run answers 409 `APP_JOB_NODE_INELIGIBLE` with the `reason` above.
- `gpu_indexes` are the node's cards to use, at least `gpus.min` of them and none twice (otherwise 400 `APP_JOB_GPUS_INVALID`); a job whose cards are optional may give `[]` (CPU only: no card held, no device injected) or the cards it wants. The cards are checked again when the run is committed, in the transaction that claims them: one no longer idle answers 409 `APP_JOB_CARD_BUSY`, with the card and why (`instance`, `job`, `foreign`, `unusable`, `missing`). Of two requests for one card at once exactly one succeeds.
- `wait: {"timeout_seconds": N}` (1–86400) makes a run whose cards cannot be had now wait for them instead of answering 409, see [Waiting for cards](#等卡) below.
- When the job has a model parameter its value is a model ID, see [Models as input](#模型作为输入).
- A job that declares `gateway`, `calls` or `platform` gets, for each run, an endpoint of its own on the node (model gateway, calling apps, platform API); the node's agent must support it (otherwise 409 `APP_JOB_NODE_INELIGIBLE` with `reason` `agent`). The endpoint is on the node's loopback, so such a job always runs in the host network, whether or not the file writes `network: host`; its capability list shows `host_network` for that reason.

Inference placement does not see the cards a job run holds; the moment the run ends (succeeded, failed or canceled) they are free again.

### Cards by rule, vendors and memory

A run may name no cards and give a rule in `gpus` instead, applied in the same transaction that claims the cards, to the cards idle then (no read-then-claim race): `{"rule": "all_idle"}` takes every idle card of the node the job can use (at least `gpus.min`), `{"rule": "count", "count": N}` the N lowest-index ones. `gpus` beside `gpu_indexes` answers 400 `APP_JOB_GPUS_INVALID`; too few idle cards 409 `APP_JOB_CARDS_SHORT`. Over several nodes each rank picks on its own node, and the ranks must then hold as many cards as usual (`APP_JOB_RANK_GPUS_MISMATCH` names the rank); `{"rule": "all_idle", "equalize": true}` trims every rank to the smallest count (the lowest indexes kept). A busy card is still 409 for a request without `wait`; one with `wait` waits for cards. The run shows the cards it got.

A job may write `vendors` (only these vendors' cards) and `min_memory_gib` (the least memory of each card) in `x-gpuworks.job.gpus`. The start form marks the cards that do not fit as unusable (`reason` `vendor` or `memory`), and a node without a usable card names the same reasons; a run that names such a card answers 409 `APP_JOB_CARD_INELIGIBLE`, and rules skip them.

### Waiting for cards

A start request with `"wait": {"timeout_seconds": 3600}` stores a run whose cards cannot be had now (busy, not enough idle cards) in the state `waiting`: it holds nothing and is sent to no node. When cards may have been released (a job run ends, an inference instance changes) and every 15 seconds, the platform claims cards for the waiting runs in creation order, and once it has them the run becomes `pending` and runs as usual.

- **First come, first served, card by card.** The cards an earlier waiting run wants cannot be had by later requests (with or without `wait`, alike): `APP_JOB_CARD_BUSY` with `reason` `queued`; a run that wants other cards is not affected. A run that names cards wants those cards, a run whose cards are picked by a rule wants every card of its node; `all_idle` does not wait for every card to be idle, it claims all the idle ones once the job's `gpus.min` of them are.
- **Inference does not wait for jobs.** Waiting is not a reservation: a deployment may take the idle cards a waiting run wants; there is no priority and nothing is preempted.
- **Deadline and limits.** A run that still has no cards at its deadline fails with `APP_JOB_WAIT_TIMEOUT`; at most 32 waiting runs per instance and 1000 on the whole platform (beyond that 409 `APP_JOB_WAIT_LIMIT`). A waiting run may be canceled at any time and ends at once.
- **Visible.** The run's `waiting_since`, `wait_deadline` and `wait_reason` (a code, with the cards and the node, such as held by another job run, or behind an earlier run) say what it waits for; the start form's `wait` gives the bounds and how many are waiting now.

### Progress

While it runs a job may write its progress to `$GPUWORKS_PROGRESS_FILE` (the [progress file](../reference/app-format.md#进度文件): which step it is on, how many steps there are, the estimated time left, a line of text and at most 8 metrics). The node reads the file when it changed (at most once every 5 seconds), and the platform keeps only each rank's latest one, given in the run's `progress_detail` and in `ranks[].progress_detail`; the app saves any full curve itself. The `progress` field is still only the image pull progress.

### Models as input

A job's `type: model` parameter lets the form pick a platform model (`model_params` in `job-options` lists the models to pick from). The platform mounts the model's directory read-only into the container at `/gpuworks/models/<parameter name>` and sets `<parameter name>`, `<parameter name>_PATH` and `<parameter name>_NAME`. The node of every rank must already be able to read the model's files (the node's local storage, or a shared storage it mounts), judged as for a deployment; when it cannot, the answer is 409 `APP_JOB_MODEL_NOT_PRESENT`. **A job run does not download a model**: download or copy the model to the node it will run on first, on the Models page. With `?model=<param>:<ID>` the start form marks the nodes that cannot read the model as unable to run it (`reason` `model`). The run's `models` records which model it used.

### Models as output

An app (a resident service or a job) that declares `x-gpuworks.platform: [models]` and was granted `platform.models` can register a directory of its own data as a platform model through the platform API (see [Registering a model](../reference/app-format.md#登记模型)), a training job registering its output directory before it ends, for instance. The model appears in the console's model list and can be deployed like any other; it records the instance and the job run that registered it. The app may list and delete the models it registered (the files in the directory stay, and a model a deployment uses cannot be deleted), and cannot delete another's.

### Run groups

A run may carry `group` (`[a-z0-9][a-z0-9_-]{0,62}`), putting it in a run group of the instance: the list filters by `?group=` and `?state=`, `GET /api/v1/app-instances/{id}/job-run-groups/{group}` summarizes the group (runs per state, those that have not ended, the first and last creation, the last end), and `POST .../job-run-groups/{group}/cancel` cancels every run of the group that has not ended, in one transaction. The platform orders nothing in a group: the order, presets and "run all" are the app's. Retention goes by whole groups: an instance keeps its newest 200 ended runs, the group that crosses that number is kept whole, a group with a run that has not ended is never deleted, and past 2000 runs the oldest ended groups go whole, so an app that reads a group back never finds part of it gone.

### Runs an app starts

An app that declares `x-gpuworks.platform: [jobs]` and was granted `platform.jobs` starts, lists and cancels its own instance's runs through the platform API (see [App Format](../reference/app-format.md#平台-api)). Its runs appear in the list as the console's do, with `created_via` `app`; `created_by` is the user the app forwarded the identity of, null when it forwarded none, unless the first run of the run's group (within 7 days, started by the same instance through the platform API) carried a user, in which case it is that user; a run the console starts is `console`, for the signed-in user. An instance has at most 64 runs it started through the platform API that have not ended.

### Run over several nodes

A job that declares `x-gpuworks.job.nodes` (`max` above 1, see [the app format](../reference/app-format.md#多节点任务)) can run once over several nodes at the same time: one container per node, called a **rank**, rank 0 being the master. Only the platform runs a job this way; without it `docker compose run` runs one node.

- **The form**: `job-options` also gives `nodes_min`, `nodes_max` and `network_groups`, the groups of nodes that can run together: the nodes on one compute network make a group (`network-<id>`), and the nodes whose management network may carry compute traffic make one (`management`). Each node's `network_groups` lists the groups it is in, and `multi_node_reason` says why it cannot be a rank (`agent`: its agent is too old, upgrade it; `vendor`: its cards' vendor runs no multi-node jobs, only NVIDIA does today; a CPU-only job is not bound by the vendor). One run takes all its nodes from one group.
- **Start it** with `ranks: [{"node_uuid": ..., "gpu_indexes": [...]}, ...]` instead of `node_uuid` and `gpu_indexes`, item i being rank i. Each rank is on a node of its own (two ranks on one node are refused) with as many cards as rank 0 (otherwise 400 `APP_JOB_RANK_GPUS_MISMATCH`), and there are `nodes_min` to `nodes_max` ranks (otherwise 400 `APP_JOB_RANKS_INVALID`). Every rank's cards are claimed in **one transaction**: if one is no longer idle, none is claimed (409 `APP_JOB_CARD_BUSY`, with `rank` among its parameters).
- **The network** between the ranks is chosen by the rules a multi-node inference deployment follows: the compute network every node is on, else the management network when it may carry compute traffic for all of them, else 409 `APP_JOB_COMPUTE_GROUP`; a network that cannot carry the cards' collectives answers 409 (`COMPUTE_NETWORK_*`, as for deployments). Each rank gets `NNODES`, `NODE_RANK`, `NODE_ADDR` (its address on that network), `MASTER_ADDR` (rank 0's) and `MASTER_PORT` (a port the platform holds for the run on rank 0's node, from the apps' port range, released when the run ends), and the variables that select that network such as `NCCL_SOCKET_IFNAME`; on a host RDMA network the container also gets `/dev/infiniband`, no memlock limit and `IPC_LOCK`.
- **The start**: each node pulls the image first, and its rank then reports `ready` and waits; once every rank is `ready` the platform lets them all create their containers. The ranks so start seconds apart when NCCL bootstraps from `MASTER_ADDR:MASTER_PORT`, and a node slow to pull cannot make the others time out connecting to rank 0. If not every rank is running within 30 minutes, the first rank that is not fails with `APP_JOB_START_TIMEOUT` and the others are canceled.
- **The end**: the run is `running` once every rank has run, and it ends once every rank has: `succeeded` when all exited 0. When a rank fails (a non-zero exit, a lost node, an image it cannot pull, ...) the others are canceled (SIGTERM, the grace, SIGKILL), and once they have ended the run fails with that rank's failure, `failure.params.rank` naming it. Every rank's cards are released together when the run ends.
- **Results**: `ranks` lists each rank's node, cards, state, exit code and failure. Tools such as `nccl-tests` print their results table on rank 0 only; the logs read rank 0 by default.

### State and results

`GET /api/v1/app-instances/{id}/job-runs` lists the instance's job runs newest first (`?limit=` 1-200, default 50; `?before=<job run ID>` for the next page), `GET /api/v1/app-job-runs/{id}` returns one. `state` is:

| State | Meaning |
|---|---|
| `waiting` | started with a wait and waiting for cards, holding nothing (see [Waiting for cards](#等卡)) |
| `pending` | its node has not taken it up yet (it stays here while the node is offline) |
| `pulling` | the node is pulling the image, `progress` from 0 to 1 |
| `running` | the container runs; `started_at` is when it was first seen running |
| `canceling` | a cancel was asked for and the node is stopping it |
| `succeeded` | exit code 0 |
| `failed` | failed; `failure` has the code, its parameters and the English detail |
| `canceled` | canceled; `exit_code` is the container's (usually 143 when SIGTERM ended it, 137 when it was killed) |

`exit_code` is null until the container exited. The codes of `failed`: `APP_JOB_EXITED` (a non-zero exit, parameter `exit_code`), `APP_JOB_OOM_KILLED` (killed for running out of memory), `APP_IMAGE_PULL_FAILED`, `APP_MOUNT_FAILED`, `APP_JOB_DEVICES_FAILED` (the node could not grant the cards), `APP_JOB_START_FAILED` (the runtime could not create the container), `APP_GPU_DRIVER_MISMATCH`, `APP_GPU_RUNTIME_MISSING`, `APP_DISK_FULL`, `APP_PORT_IN_USE` (the runtime could not create the container and named why, as for an instance), `APP_JOB_CONTAINER_LOST` (the container vanished before its exit was seen), `APP_JOB_NODE_LOST` (the node stayed offline for more than 10 minutes, or was deleted; parameter `node`), `APP_JOB_CONTENT_CHANGED` (the app was imported again with other content before the job started), `APP_JOB_WAIT_TIMEOUT` (the wait for cards ran out), `APP_JOB_MODEL_MOUNT_FAILED` (the model directory is gone from the node), `APP_JOB_ENDPOINT_FAILED` (the node could not open the run's endpoint), and for a run over several nodes `APP_JOB_START_TIMEOUT` (see above). `params` are every parameter value used (defaults included); `image` and `content_digest` (the sha256 of the compose file then) say what ran. `cancelable` and `deletable` come from the platform, and the console shows the actions by them.

Detailed results stay in the app's data directory and are shown by the app's own page; the platform keeps the exit code, the logs and the structured result below. For a job that declares `x-gpuworks.job.result_page`, every run carries `result_url` — the console page that shows that run, `/apps/open/<instance name>/<page>?<param>=<job run ID>` — which the console's Open results opens; it is an empty string otherwise, and Open results opens the instance.

**Structured results.** Before it exits a job may write a [result file](../reference/app-format.md#结果文件): a verdict (`pass`, `warn`, `fail`), one figure worth showing (the headline) and checks (about the node, a card or a link, with a code, parameters and measured values). The run's `result` shows it (for a run over several nodes the worst verdict of its ranks with rank 0's headline, each rank's under `ranks[].result`); a listing carries only the verdict and the headline. A file that does not pass leaves the run ending by its exit code, with an `APP_JOB_RESULT_INVALID` in `result_warnings` saying what was wrong; a verdict that disagrees with the exit code is kept as reported and flagged `consistent: false`, success or failure still being the exit code. `GET /api/v1/nodes/{uuid}/job-results` lists the node's latest checks by card, across apps; the node page shows each card's latest acceptance result from it.

### Logs

`GET /api/v1/app-job-runs/{id}/logs` streams the container's logs over SSE (`?rank=N` picks the rank of a run over several nodes, rank 0 by default; a rank the run does not have answers 404 `APP_JOB_RANK_NOT_FOUND`): the last 200 lines, then what follows while it runs, until the container exits. It is the same node log stream an instance's logs take. Once the container has exited, the node stores the last 10 MiB of its logs in the agent's state directory and then removes the container (an exited container pins its old image, so the node's images could not be cleaned); after that the same route reads the stored logs (the last 200 lines) and answers as before, until the job run is deleted or the retention below drops it, which deletes the stored logs too. When the container does not exist on the node and no logs are stored (never created, for instance because its image failed to pull) the answer is 404 `APP_JOB_LOGS_NONE` and the console shows that there are no logs; a node that cannot read the logs answers 503 `APP_JOB_LOGS_UNAVAILABLE`.

### Cancel and delete

- `POST /api/v1/app-job-runs/{id}/cancel` asks for a cancel. The node sends the container SIGTERM, waits the grace the job declares (`cancel_grace_seconds`, 30 seconds by default, shown on the run), then SIGKILL, and the job run ends `canceled`; a waiting run is canceled at once; a run over several nodes cancels every rank and ends once all have. A repeated cancel changes nothing, and an ended job run is returned as it is. A job run its node has not taken up (offline, or an agent that runs no jobs) is canceled at once; in a run over several nodes, a rank whose node never took it up and cannot now ends at once.
- `DELETE /api/v1/app-job-runs/{id}` deletes an ended job run, and its node removes its container (if it is still there) and its stored logs. One that has not ended answers 409 `APP_JOB_RUN_ACTIVE`: cancel it first.

Each instance keeps its newest 200 ended job runs; starting a new one deletes the older ones, with their containers.

### Offline nodes, restarts and re-imports

- A job run does not move when its node goes offline. A node back within 10 minutes reports how the job ended as usual; one that stays away longer (or is deleted) fails the run with `APP_JOB_NODE_LOST` and its cards are freed; in a run over several nodes that rank fails with `APP_JOB_NODE_LOST`, the other ranks are canceled, and the run then fails and frees every rank's cards. When the server itself restarts, the 10 minutes count from when it started watching again.
- A restarted agent finds its jobs again by container name (`gwjob-<job run ID>`; a rank of a run over several nodes `gwjob-<job run ID>-r<rank>`, so two logical nodes on one host can each run a rank of the same run): one still running is waited for, one that exited has its exit code reported; one whose container was removed after its logs were stored has the stored outcome reported; a job run whose container was created and can be found no more, with no stored outcome, fails with `APP_JOB_CONTAINER_LOST`. A job run gets one container on its node, ever: it is never run again silently.
- Importing the app again or changing its version does not disturb a job run that is running; one that has not started yet (waiting for cards included) starts with the version it was created with, and one whose version is no longer kept fails with `APP_JOB_CONTENT_CHANGED`: start it again.

## Workspaces

An app that declares the platform API's `workspaces` and was granted `platform.workspaces` (a "compute container" app, for one) can create **workspaces** for its instance: long-lived containers on one node, of an image the app (or its user) chooses, holding whole cards while they run and keeping their files when stopped. The platform provides the mechanism only; screens, templates and policies are the app's, and a site that installs no such app sees no workspace. The complete reference of the routes is [The platform API for apps: workspaces](../reference/app-platform-api.md#工作空间workspaces), the design [ADR 0154](../adr/0154-workspaces-are-a-platform-mechanism-apps-drive.md). Only administrators use them in this version; each workspace records whom it was created for, which a division by user will build on later.

### Grants and storage mounts

Tick `platform.workspaces` when importing or with "change permissions" (the platform already granted it to the built-in workspaces app). A workspace can always mount the instance's and the app's own data directories and platform models; to let it mount other directories of a storage (a shared dataset, users' home directories), give storage mount grants `storage_mounts` in the same request: the storage, a prefix and whether it is read-only, see [App format: storage mount grants](../reference/app-format.md#存储挂载授权). A mount the app asks for outside the grants is refused (`WORKSPACE_MOUNT_INVALID`, `reason` `not_granted`); the node resolves symbolic links before mounting, and a path leading outside the grant fails as well. An empty prefix grants the whole storage, but what the platform keeps there is never in a grant: the storage root, the `.gpuworks/` directory (other apps' data is there too) and the model directories (and any directory holding one); to use a model, mount it as a model (`reason` `path_reserved`; a grant whose prefix lies in these paths is refused as well). The node also refuses to bind the storage root or a `.gpuworks` path, and does not follow a symbolic link or `..` elsewhere.

Narrowing or removing a grant leaves running workspaces running, but every start (a restart and a recreate keeping the mounts included) checks the mounts against the grants as they are then: a start with a mount no longer allowed is refused (409 `WORKSPACE_MOUNT_REVOKED`, naming the mount and why), and the workspace stays stopped showing that reason; recreate it without the mount, or start it again once the path is granted again. When the grants are saved, the "change permissions" dialog lists the existing workspaces this affects (the server works them out and returns them as `ungranted_workspaces`). A storage that app instances or workspaces use, or on which an app is granted storage mounts, cannot be deleted (`STORAGE_IN_USE` lists each kind): delete or move them first, and remove the grants with "change permissions".

In the console, the import dialog (below the preview's permissions, when the file declares `platform.workspaces`) and the "change permissions" dialog of an app's details both have a "Storage paths workspaces may mount" group: each row picks a storage from the storage list, a path prefix within it (empty for the whole storage) and a read-only switch, and rows can be added and removed. "Change permissions" opens with the current grants, and so does importing a new file of an installed app. `storage_mounts` is sent (replacing the grants) only when the group was edited; left alone, the grants are kept, and removing every row and saving clears them. The console checks nothing itself, and sends a row without a storage too: the server checks every row and writes nothing when one is at fault (`APP_STORAGE_GRANT_INVALID`); the dialog says above the group how many fields need a change and shows each reason (for example "Storage mount 1 has no storage chosen") under the storage or the path of the row it is about. Changing any row clears the marks.

### What administrators see and do

Without opening the app, an administrator sees all of an instance's workspaces on the instance page's "Workspaces" tab: the state (a failure or a wait as its code's text, the last snapshot's outcome), the name, the node ("Unreachable" when it is disconnected), the cards it holds (the last ones while stopped), the image, the ports, whom it was created for (marked when created through the app) and when. Each row's "⋮" lists only what the platform allows (the workspace's `actions`):

- **Open \<port\>**: one per http port, opened through an entry port in a new tab (needs `apps_listen` in server.yaml, see [Open an instance's web interface](#打开实例的网页)).
- **Terminal**: a terminal in the workspace's container, in a new tab (the platform finds the node and the container from the workspace).
- **Connection commands**: the SSH and port forwarding commands the platform computed, and the platform variables in the container.
- **Start**, **Start without GPUs**, **Restart**, **Save as image**, **Stop**, **Delete**: stop and delete first say what they keep and lose; saving as an image asks for the image's name.

Workspaces also appear on a node's "Occupants" tab and in the scheduling center's GPU heatmap: the cards they hold are marked "Held by an app workspace", with the workspace, app and instance in the hint. Management API: `GET /api/v1/app-instances/{id}/workspaces`, and below `/api/v1/app-workspaces/{id}` reading, changing, `stop`, `start`, `restart`, `snapshot`, `logs`, `stats`, `ports/{name}/open`, `terminal`, `tunnel/{name}` and deleting, see the [management API](../reference/api.md#工作空间).

### Stop, delete and recreate

| Operation | Loses | Keeps |
|---|---|---|
| Stop | The processes | The container and the files written outside the mounts, the data on mounts; the cards are released |
| Delete | The container and every file written outside the mounts | The data on mounts |
| Recreate (only an app asks for it, stating `discard_changes`) | The container and every file written outside the mounts | The data on mounts |

A stop releases the cards, and a later start may find them taken by a deployment, a job or another workspace: start without GPUs then, or let the app retry with a wait. When a start gets other cards than last time, the node first commits the stopped container to a local image and creates it again on the new cards (a "rebind"): every file is there, in a time in proportion to the data written. A container that was created and then removed by hand from the node fails its workspace with `WORKSPACE_CONTAINER_LOST`; the platform does not create another one. An instance with workspaces cannot be deleted (`APP_INSTANCE_HAS_WORKSPACES`), nor a node with workspaces (`NODE_HAS_WORKSPACES`) unless the node is deleted with force: those workspaces then fail with `WORKSPACE_NODE_LOST`, hold no card or port, and stay listed for 7 days so their app learns it (they can only be deleted); their containers stay on that machine.

### Connecting with SSH

tcp ports are not opened on the node toward the outside; they go through the platform's tunnel: `gpuworks workspace proxy` connects standard input and output to `wss://<server>/api/v1/app-workspaces/<ID>/tunnel/<port name>` and works as SSH's `ProxyCommand` (see the [CLI reference](../reference/cli.md#gpuworks-workspace)). It needs one of an administrator's read-write [platform API tokens](../reference/api.md#platform-tokens平台-api-令牌) (starting `gwp_`, created on the "API tokens" page; a read-only token is refused, and the app instance's platform token does not work either) in the `GPUWORKS_TOKEN` environment variable, never on the command line; the image needs an sshd listening on a tcp port the workspace declares (port 22 named `ssh`, say). The workspace's "Connection commands" give ready commands:

```bash
export GPUWORKS_TOKEN=gwp_xxxxxxxxxxxxxxxxxxxxxxxx
ssh -o ProxyCommand='gpuworks workspace proxy --server https://gpuworks.example.com:8800 ws-3f2a9c0d1e4b ssh' root@ws-3f2a9c0d1e4b
```

With it in `~/.ssh/config`, `ssh alice-dev` is enough (`scp`, `rsync` and VS Code Remote-SSH work the same):

```text
Host alice-dev
    HostName ws-3f2a9c0d1e4b
    User root
    ProxyCommand gpuworks workspace proxy --server https://gpuworks.example.com:8800 ws-3f2a9c0d1e4b ssh
    ServerAliveInterval 60
```

Without `--token` the command reads `GPUWORKS_TOKEN`, without `--server` it reads `GPUWORKS_SERVER`. `HostName` is only the name known_hosts records; the connection goes through the tunnel. Other tcp ports are forwarded to `127.0.0.1` on your machine with `gpuworks workspace forward <ID> <port name> [local port]`. A workspace carries at most 8 tunnels at once, a connection without data for 30 minutes is closed, and each connection writes one audit log line.

### Snapshots

"Save as image" (or the app's `snapshot` request) commits the workspace's container to an image on its node, `gpuworks.local/workspace-snapshot:<ID>-<seq>`: mounted paths are not in the image, and a running container is paused briefly while it is committed. The image may be at most 50 GiB by default; beyond that nothing is saved (`WORKSPACE_SNAPSHOT_TOO_LARGE`): keep large files on mounts and images do not keep growing. A snapshot is registered in the image catalog (source `snapshot`; "used by" counts the workspaces using it), can be carried to other nodes with the image sync and deleted when unused; it is never pushed to any registry. A snapshot in progress is listed among the platform operations in the task center.

<!-- translation-source-sha256: 580b136a5c335d1480b10052c14d27f071854e15b64a7da9bdb3cef1ef1f95c9 # Install Apps and Run Instances -->

<!-- translation-source-sha256: 51324cbcfadedf90467da8487d20b166380489f480c4f914a343806f631f1e00 ## In the console -->

<!-- translation-source-sha256: f70943c345083eb4ebd8a7c1965aa25a9ace05e0fd2aac58e2a2fb565ff416d4 ## Install an app -->

<!-- translation-source-sha256: 1a55c551e052e61dae23a88ca3870ea7e2369616d13ea0ee9f73103d1a30c2cf ## Version Upgrades and Rollbacks -->

<!-- translation-source-sha256: ca237527ca281a32fd9d04e223aff6d2972530d19b8a0cdf70c8d3243472613d ## Installable Apps and App Repositories -->

<!-- translation-source-sha256: 4cc3a7656fdd2b04321410b69326cc4ab33f3101f0ab965879dde332efe8060d ### Built-in apps -->

<!-- translation-source-sha256: 6c26b8d170fe65dc05cd247627874ef9809d035d293fea1633165e1abf5ccb8a ### Acceptance suites -->

<!-- translation-source-sha256: b3a4b84411959cf3edc3e8d88b213130ed9643c6e6778c6e8ca33d9dfd6a5cdf ## Approving an app's permissions -->

<!-- translation-source-sha256: 15d8d6b5c99239f20a70ede3d5f72e203851824edf4451f4eaed0d21ede0278c ## Create an instance -->

<!-- translation-source-sha256: b0fcb3baed3b4ec48037d299fb85f53200f82a4f4ba6e4d3fe10ee724266eda6 ## Open an instance's web interface -->

<!-- translation-source-sha256: b812280f025b8ce1cb4e2569b1f41d4eb40358dca4bde9b81a3a3f89c712345b ## An instance's state -->

<!-- translation-source-sha256: 085eb017d67262fbcf586a59642751b0c3054a0bf5b66c08334048caef2372c4 ### Instance Logs -->

<!-- translation-source-sha256: 6b448d16c1bcb37da28d0470fa9199c014edd872edb4b64fb86e22e7a9e766cd ## Start, stop, restart and delete -->

<!-- translation-source-sha256: 122e6d1950bec7a722fdd75da534d329a9bbbfa22cd28493345d0b8e945e0084 ## The gateway key -->

<!-- translation-source-sha256: dbdc4a555fb2b4d8baa40ea76cb9ce9469b8de3b632889152813cf05fef8a0ba ## Calling another app -->

<!-- translation-source-sha256: 63d27e39b3b67af33e9a249145553000aa80056e2e487c5b047a819eda0d4327 ### Offering an API -->

<!-- translation-source-sha256: f7270bbffd963223cbf56c493a3d9eeabd2f0a1be2e83f8a70021fd5396e31c6 ### Calling -->

<!-- translation-source-sha256: 806c0a0bc779227e0397e4107a860741ff5d99ebc67a79ee6f083c0b4d0fd26a ### When a call fails -->

<!-- translation-source-sha256: 8dab207c5a7e42c42a2341c92b2a08853ea5bf67584937fa667792f20c036a02 ### Limits -->

<!-- translation-source-sha256: fcad1549c3ddf180e9c5883d416b691d03f57e68a42500e0e662e41b2046f5d4 ### The token -->

<!-- translation-source-sha256: df3b1d48e49342db9c1a0990bee0ef7378f50745adfca0fe69d463e2edf082a5 ### Administrators and tools -->

<!-- translation-source-sha256: 04a52f6659e1413cf14f93befc9c6b04965695aaf6c9c8760f8a7a359ce7f62b ## Orchestrating several apps -->

<!-- translation-source-sha256: a94411ec17f0f3d7510d305a626f117902e73a91d8b098710ff17e2c335b6090 ## Opening an app's page -->

<!-- translation-source-sha256: dd6c1114326fad5c31cfa3d1f9706a0dc3e4e0935975b8952b5a99245206bad4 ## Run a job -->

<!-- translation-source-sha256: ae996e6c7c4a6de78de60d2502e1a0b57d19d047c5389650a44431745d6df786 ### Choose the node and the cards -->

<!-- translation-source-sha256: 73cbfea86ca6de9b26b22320bb568accf00d324ec32c98c71e5080b47ec6ef29 ### Start it -->

<!-- translation-source-sha256: 7e7d78b3f89955fb5cf646028f6c2bb8a46f6fc9571f57c0a19baa6eaf442896 ### Cards by rule, vendors and memory -->

<!-- translation-source-sha256: 73efda05ff52bbec97ec1834da387b18b275bae45c356be452e7d6fcff0b2124 ### Waiting for cards -->

<!-- translation-source-sha256: 67423dd896424d964b9c1689362801ce5c4d093b5437bb7185cddd500dcf154b ### Progress -->

<!-- translation-source-sha256: 3dd25574dffd42c11e98179045a8a81ea5cfc169498d552882ff0b5b0c2f8d18 ### Models as input -->

<!-- translation-source-sha256: 72e85a91f9195976ab4062da8b16d6842e06dc7e5f8b1675ad8695e8dd2e5a5f ### Models as output -->

<!-- translation-source-sha256: e89da91d683994d00907fd709a7a887370c6beeaa4539f0b95a25e2b9341ce8d ### Run groups -->

<!-- translation-source-sha256: e6a090712a440ce22951b19a3e33e7b6235b75391a7ef37b7ea6bd67b978ed2a ### Runs an app starts -->

<!-- translation-source-sha256: 1600182fd49a3d4637cf67ab13848a565cb9a3a42cdba7a65d7f0b02ed7b04ab ### Run over several nodes -->

<!-- translation-source-sha256: 847c0fd934541d53f59985da74836b99b9efc48f7b7fa5657797da78fe5b9d85 ### State and results -->

<!-- translation-source-sha256: 1f6843f507292cd5f3634ba7ef40883017836ec65a563644d7858ebeae15c379 ### Logs -->

<!-- translation-source-sha256: b00d81d37a9821f55c82a18d04f70b5fa37d2b20fdcaafa83593b2b5114a02d1 ### Cancel and delete -->

<!-- translation-source-sha256: f9fc9a51d8a7c933a1b5e8736d1292209565e7cd0e0e8469063a6eea213c8e33 ### Offline nodes, restarts and re-imports -->

<!-- translation-source-sha256: 7f3b07a0f048c65025cef0af70f631ea837c22b9511ab06bcdd0b8891257e115 ## Workspaces -->

<!-- translation-source-sha256: 156227a66967aa14d0f5d22fc71c20fce068d1342ff25f0b3fd691fe00e16131 ### Grants and storage mounts -->

<!-- translation-source-sha256: a155128e9d31aac7b25f924621c5ca632d526eab4793d9e46f8a9ed7ef8a637a ### What administrators see and do -->

<!-- translation-source-sha256: 693c05fc0df19946320626bd7fc351a6ac1111cf69eaff73579c29612b645c77 ### Stop, delete and recreate -->

<!-- translation-source-sha256: 3ed13b103faa2590c6e806dedf784a1a48199a75f83be78b1510fe5d60e46975 ### Connecting with SSH -->

<!-- translation-source-sha256: 7c22a22116fc6f77308ce39f37156edc3be12ae0d2ec4607a04ddbc626454cbc ### Snapshots -->
