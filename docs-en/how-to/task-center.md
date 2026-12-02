# See Every Task in the Task Center

A task is any piece of work on the platform that starts and ends. The task center lists them in one place: the job runs, batches and evaluation runs you submitted, and the model transfers, image transfers, agent upgrades and network tests the platform runs itself. Creating a task, its details and its logs stay on their own pages; the task center is where you see what runs right now and what just failed, jump to the details, or cancel.

Open it from "Task center" (`/tasks`) in the console's "Monitoring and analysis" group.

## Two tabs

- **Submitted**: job runs (one run of an app's job, shown to administrators only; see [Run jobs](run-apps.md#运行任务)), [batches](batch-api.md) (an administrator sees everyone's, other users their own) and the runs of [evaluations](benchmark.md) (everyone sees all of them, as on the evaluations page).
- **Platform operations**: shown to administrators only. Model transfers (downloads, syncs between nodes and copies; see [Download and sync models](download-and-sync-models.md)), image transfers (pulls and transfers between nodes), agent upgrades and network tests. Models and images list only what is in progress and what failed or was canceled: a downloaded model file or image is present, not a task that ended.

Each row has its kind, title (opening its own detail page), state, result (when an app's job gives a verdict, and a network test's pairs passed), progress (requests, points, bytes, nodes), node and cards, creator, creation time and duration, and in "⋮" the actions the platform allows now: open, cancel (stop the run), run again (job runs: opens the form with the same parameters) and delete. Cancel and delete ask for confirmation and use the same interfaces as the tasks' own pages.

By default the list shows every task in progress and the ended tasks created in the last 7 days, newest first, 50 at a time; "Load more" reads the next page. While a task is in progress the list refreshes itself (from 3 seconds, slowing to 30), and stops once all have ended. When one kind of task cannot be read, the page says the list is incomplete and shows the rest.

## Filters

Filters live in the address, so a link can be shared:

| Filter | Parameter | Values |
|---|---|---|
| Kind | `kind` | One or more of the kinds above; the platform offers the kinds you can see |
| State | `phase` | `pending`, `running`, `stopping`, `ended` |
| Node | `node` | A node UUID: only the tasks running on that node |
| Search | `q` | Text in the title |
| Tab | `category` | `submitted` (the default) or `system` |

For example, `/tasks?kind=app_job_run&phase=running` lists the job runs running now.

## What runs on a node

A node's "Running here" tab lists its inference instances (with their cards), app instances (no card; their ports on the node) and job runs that have not ended (with their cards); when an app has checked the node's cards, the "GPUs" tab shows each card's latest results. The scheduling page's residency timeline also draws the time job runs held cards: hovering names the run, clicking opens it. Users who are not administrators see only inference instances, and on the timeline only that a card was held.

## API

- `GET /api/v1/tasks`: the parameters above, plus `since` (RFC 3339: ended tasks created after it), `limit` (1–100) and `cursor` (the previous page's `next`). Returns `items`, `next`, `kinds` (the kinds this tab shows you) and `unavailable` (kinds that could not be read this time). `category=system` answers 403 to users who are not administrators.
- `GET /api/v1/nodes/{uuid}/occupants`: what runs on a node.
- `GET /api/v1/app-job-runs`: every job run, filtered by app, instance, job, state and node (administrators only).

Fields are in [the API reference's task center section](../reference/api.md#tasks任务中心); the design is [ADR 0116](../adr/0116-task-center-reads-each-owner.md).

<!-- translation-source-sha256: bfe17667f588bea17f4db1a9089a4767d15b895107927480825bb5cd3ab0cc97 # See Every Task in the Task Center -->
<!-- translation-source-sha256: 8dee822576ab2c12b7865c15f9415feafc4f293e73b2a672b8856953ef996bf0 ## Two tabs -->
<!-- translation-source-sha256: c9b45df9d4b768007c08502f3c8af04c2e9599a93db9e82f634b9e43f96fbc54 ## Filters -->
<!-- translation-source-sha256: 39212c7f4c03c0663024bc8c1acc0b3fcb85b320bf174f4b0e71a61624c63f8f ## What runs on a node -->
<!-- translation-source-sha256: ae8aafd982a2f65c08aae2a945358cea01a2b4691d7a5887f52a6e63c221ecd3 ## API -->
