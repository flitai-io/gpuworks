# ADR 0148: The Task Center Reads Each Owner; There Is No Unified Workload Object

Date: 2026-12-02 · Status: Accepted; supplements [ADR 0145](0145-job-runs-hold-cards-through-their-own-rows.md)

## Context

Much of what happens on the platform starts and ends: what users submit (job runs of apps, batches, evaluation runs) and what the platform does itself (model downloads and syncs, image pulls and transfers, agent upgrades, network tests). Each has its own tables, states, detail page and way to cancel, spread over different pages: job runs could only be found in an app instance's drawer, and the platform's operations sat on the models, images, nodes and networks pages. An administrator asking "what is running right now, and what just failed" had to go through page after page.

Meanwhile the scheduling page's residency timeline and the node detail knew only inference instances: while job runs held cards, the timeline said nothing held them.

## Decision

1. **The task center is a read-only summary, not a new object.** `GET /api/v1/tasks` merges the owners' rows into one list, with no new table, no copied state and no new persisted fact. Each row is a view of one of an owner's rows (`dto.Task`): its kind, title, the link to its detail page, its parent, node and cards, phase, the owner's own state and its label, result, failure, progress, creator, times and the actions possible now. Creation, details and logs stay on each owner's pages; the task center lists, filters, links, and cancels or deletes through the owner's existing routes. No user-facing "workload" or "service" concept is introduced.
2. **One provider per kind; the rules stay beside their owner.** `internal/server/tasks` defines only `Provider` (kind, label, category, visibility, `List`) and the merge; providers are implemented with their owners: job runs in `apps` (`JobRunTasks`), batches in `batch` (`Tasks`, through `TaskRepo`), agent upgrades in `agentupgrade` (`Tasks`). Owners whose rules live only in the store and the API layer (evaluation runs, model files, an image's rows on nodes, network tests) are read by providers in package `tasks` through the store's task reads (`tasks.StoreRows`), with row types in the leaf `tasks/taskrow`. How an owner's states map to the four phases (`pending`, `running`, `stopping`, `ended`) and outcomes (`succeeded`, `failed`, `canceled`), the English and Chinese labels and the actions offered come from the provider (`tasks.StateWords`); the console infers none of them.
3. **Two categories, under the owners' existing visibility.** `category=submitted` covers job runs (administrators only, as apps are), batches (an administrator sees all, a user their own, as on the batches page) and evaluation runs (every signed-in user sees all, as on the evaluations page; evaluation runs are not owned per user); `category=system` (platform operations) is for administrators only. Only an administrator may cancel a batch from the console (the cancel route is administrators'), so a user's rows carry no `cancel`.
4. **Scale: every read is bounded and index-backed, with no extra query per row.** Each provider reads a window: rows in progress (created at any time) by the owner's state index, ended rows of the last seven days only (`since=` changes it) by a time index, at most `limit+1` of each. Migration 324 adds the time indexes needed (`app_job_runs(created_at, id)`, `benchmark_runs(created_at, id)`, `network_test_runs(started_at, id)`, `model_files(state, updated_at, id)`, `image_nodes(state, updated_at, id)`); batches already have `(created_at, id)` and `(user_id, created_at, id)`; agent upgrades keep only the newest 20 runs, read whole by primary key with their items counted by phase in one grouped read, never the items. The merge is a bounded k-way merge by time; the cursor is (time, kind, ID), at one time ordered by kind and then by the owner's own ID order, so paging neither repeats nor skips. Node names, the nodes of cards and creators' usernames are read once per page after the merge. The cursor compares a row value, `(time, id) < (?, ?)`, so a page however deep walks the index without a sort; filtering job runs by node finds that node's runs through `idx_app_job_run_ranks_node` and sorts them, a sort over that node's runs (bounded by each instance's retention). Every query has an `EXPLAIN QUERY PLAN` test.
5. **Owners without an end time list only what is in progress or failed.** Model files and an image's rows on nodes record presence: a finished download is `present`, not a task that ended. They list the rows downloading, syncing or pulling and those that failed or were canceled, ordered by their last change; finished ones are not listed.
6. **What runs on a node.** `GET /api/v1/nodes/{uuid}/occupants` lists a node's inference instances (cards), app instances (no card; their node ports) and job runs that have not ended (their cards on that node), all by node indexes; users who are not administrators see the inference instances only. The scheduling page's residency timeline draws the time job runs held cards as `job_run` segments (never folded into the summary, at most the 50 newest per card); users who are not administrators see that a card was held, not which job run held it.
7. **The API's dependency surface does not grow.** The three log callbacks of `api.Deps` become one `Logs` field, and the task center's `Tasks` field takes the freed place (`api_deps_fields` tightened from 63 to 62); the api package depends on the `TasksService` interface and the DTOs only and does not import `tasks` (`api_fanout` unchanged).

## Rejected

- **A unified `workloads` table or object.** Each owner already has its rows and state machine; a second copy needs either a dual write on every state change (against "events are not published from ORM hooks", and more write transactions) or a periodic sync (stale, and a full pass every time at scale). Summarizing on read copies no fact.
- **Querying each kind directly in the api package.** The rules would leave their owners and scatter into the api, and `api_fanout` would grow; with providers the rules stay with their owners, and a new kind is a new provider.

## Consequences

- A new kind (training, say) implements `tasks.Provider` beside its owner and is registered at assembly.
- The task center shows the same state as the owner's page: they read the same row through the mapping the owner wrote.
- Migration 324's indexes are maintained with each table's writes; each is a small index of two or three columns.

<!-- translation-source-sha256: 319f9d1e04aac34ac4c53805aa41a23a303a355dc6ec6bf214debf3171dd9b4f # ADR 0148: The Task Center Reads Each Owner; There Is No Unified Workload Object -->

<!-- translation-source-sha256: 98652e167d516c739d48cbf9d5c565950fc5b5ee684ab23ba52d546017e89081 ## Context -->

<!-- translation-source-sha256: 72d85d87f575ee70ab0dd85268c8ea9572a322d5161b0da93901da313cde6e38 ## Decision -->

<!-- translation-source-sha256: 12e92333ff34e90dbafa7dafcbf256e66482dade5af060c0a43be26891c98034 ## Rejected -->

<!-- translation-source-sha256: 07025d6ec239159e62fd5789a264acb145eb300868ae89cd3c8e0ad5562e6157 ## Consequences -->
