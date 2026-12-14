# ADR 0154: Orchestration Is an App: the Platform API Gains Deployments, Benchmarks and a Directory, and the Platform Builds No Workflow Engine

Date: 2026-12-03 · Status: Accepted; supplements [ADR 0147](0147-apps-call-apps-through-the-platform.md), [ADR 0149](0149-app-permissions-and-the-platform-api.md), [ADR 0152](0152-job-runs-wait-report-progress-and-take-models.md)

## Context

Training is an app (the fine-tuning app), evaluation is an app (the evaluation app), inference is the platform's own. What users want is often a whole flow: fine-tune → register the model → deploy → benchmark → stop the deployment, with a scheduled start, scheduled checkpoint saves and a scheduled pause. Up to ADR 0153 an app could manage its own job runs, register models and manage workspaces through the platform API, and call the APIs other apps declare through the platform (ADR 0147), but it could not touch the inference side: it could not deploy a model, could not benchmark a deployment, and did not know which models and deployments the platform has. So either the flow goes into the platform (and the platform has a workflow engine, timers and events), or an orchestration app calls the management API with an administrator's key (and the app can touch everything it should not).

Facts in the code that shape the decision:

- Creating and evaluating a deployment has one entry, `internal/server/deployment` (`Service.Create`); the console's "Deploy this model" (`/deploy?model=<id>`) only prefills the form: the model, an automatically chosen image, automatically chosen nodes, 1 replica, and the server fills in the rest through the same entry.
- Creating a benchmark is in a handler of `api` (`createBenchmark`), and a server-side load execution lives in the memory of that same handler instance (`benchmarkExecutions`), which canceling has to go through as well. A benchmark through the gateway has the server re-sign the starter's session to call `/api/v1/playground`.
- Deployment and benchmark rows record no "who created it": the benchmark row has a `created_by` that was never written, the deployment row has nothing.

## Decision

1. **Orchestration is an app; the platform builds no workflow engine.** "Pipelines" (`pipelines`) in the first-party app repository defines pipelines, keeps runs, schedules them by cron, passes outputs between steps, and does each step by calling other apps through the platform (ADR 0147) and through the platform API. Like any other app it is optional: installed only on sites that want it. The platform adds no workflows, timers, events or subscriptions; the platform only opens the atomic actions apps cannot do yet.

2. **The platform API gains three members, each a permission that needs a grant.** `deployments` (`platform.deployments`): deploy platform models, and read, stop, start and delete the deployments it created. `benchmarks` (`platform.benchmarks`): start performance benchmarks against deployments, and read and cancel the ones it started. `read` (`platform.read`): read the directory of the platform's models and deployments. Not declared answers 403 `APP_PLATFORM_MEMBER_NOT_PERMITTED` (parameters `name`, `member`: one code covers later members, no longer one code per member), declared but not granted answers 403 `APP_GRANT_MISSING`. Resident services and jobs may both declare them; like the other members they go through the node-local endpoint, the same token and the same rate limit.

3. **Writes go through the console's own entries, with no validation of their own.** Creating a deployment calls `deployment.Service.CreateFor`, and the request body is the console's create request (`dto.DeployRequest`, an unknown key answers 400); stopping, starting and deleting, and creating and canceling a benchmark, call the console's handlers in process, through the same set of rules, sharing the memory of server-side benchmark executions. The handling is in `internal/server/appplatform` (authentication, members, rate limit, scope, audit) and `AppInference` in `internal/server/api` (the adapter to the console's entries); once the API's handler is built, `app` hands it to the platform API (`SetInference`). The administrators' routes and their answers are unchanged.

4. **The origin is recorded in typed columns, written in the same insert.** Migration 332 adds `app_instance_id` (indexed) and `app_created_by` to `deployments`, and `app_instance_id` (indexed; the account acted for goes into the existing `created_by`) to `benchmark_runs`. A deployment gets it from `CreateFor`'s `Origin` in the same row, a benchmark from the request context in the console's create handler (a context value, which a client cannot set). An instance sees only its own: another instance's, or one that does not exist, answers 404 `APP_DEPLOYMENT_NOT_FOUND`, `APP_BENCHMARK_NOT_FOUND`. On behalf of whom works as for job runs (`X-GPUWorks-On-Behalf-Of`, ADR 0149 decision 7).

5. **The defaults match the console's "Deploy this model".** A request that names no node uses automatic placement (`placement_mode: auto`); an omitted name is `<instance name>-m<model ID>-<6 hex digits>`, an omitted served name equals the name; the engine, image, template and replicas are filled in by `CreateFor` by the console's rules. The answer is a small, stable object: the state is the deployment list's state, `ready` is running with at least one replica ready, `gateway_model` is the model name to call it with through the gateway (the served name), `console_path` is the console's page.

6. **An app's benchmark measures the leader instance directly.** A benchmark through the gateway has to call the gateway with a signed-in account's session, which an app does not have; so when an app writes no `load_origin` the platform measures the deployment's leader instance directly from the node it runs on (the same path as the console's "load from a node"), and another node may be named; `load_origin: server` answers 400 `FIELD_INVALID`. An external address, an external key and a request priority class are not in the request (they are for administrators' sessions only). The answer carries the full metrics of the best measured point (`best_point`, latencies in milliseconds).

7. **The directory is bounded and reads everything an administrator sees.** `GET directory/models` and `GET directory/deployments` call the console's lists in process (the same `q` filter), at most 200 entries (100 by default), and answer `total` and `truncated`; models carry the nodes holding their files, deployments their state and whether they are ready. `platform.read` needs a grant as well: it hands the names of the whole platform's models and deployments to the app's code, and the app may be written by a third party; with multi-tenancy, limiting the directory by tenant happens in this one place.

8. **Bounded and auditable.** Each instance may have at most 32 deployments it created that are not being deleted (`APP_PLATFORM_DEPLOYMENTS_LIMIT`), and at most 4 benchmarks it started that have not ended (`APP_PLATFORM_BENCHMARKS_LIMIT`); lists answer the latest 64; request bodies and rates keep the platform API's limits. Every write (creating, stopping, starting, deleting a deployment; creating, canceling a benchmark) writes one log line marked `audit`: the instance, the account acted for, the action, the object, the result and the code, never the request body; once the audit table (ADR 0104) lands, it is written there instead.

9. **The apps directory carries the APIs' titles and descriptions.** Each API in `GET $GPUWORKS_APPS_URL/` gains `title` and `description` (`{en, zh}`), from which the orchestration app lists the APIs a "call a declared API" step can choose. The platform invents no description language for request formats: the orchestration app writes connectors for the first-party apps it knows, and uses a generic HTTP call step for the rest.

## Not Built

- Workflow engines, cron, events, subscriptions and webhooks: pipelines, schedules and retries are in the orchestration app; the platform does not order calls.
- Long polls for deployment state: the orchestration app polls `GET deployments/{id}` with backoff; the job run group long poll is not extended to deployments, as there is no one-line way to extend it.
- Managing others' deployments: an app can stop, start and delete only the ones it created; it can benchmark any deployment (the directory shows them).
- Benchmarks through the gateway, external targets and priority classes: they need an account's session, and wait for a design in which the platform API issues sessions for the account acted for.
- Orchestrating the evaluation app: the evaluation app declares no API yet; the orchestration app uses the generic HTTP call step and gets a connector once it declares one.
- Multi-tenancy: this version has administrators only; the origin columns and the directory's one place are where a division by tenant goes later.

## Extension Level

By [ADR 0084](0084-extension-levels-and-table-kind-registry.md): what is opened is "what apps can do with the platform's inference side".

- Level now: L2, data open. The behavior is all in the core (authentication, members and grants, scope, limits, the adapter to the console's entries); an app file only declares, an administrator only grants. The target level is the same.
- Criterion 3 (a hot path?): every request passes the member check and the rate limit, reading memory; reading deployments and benchmarks goes by the `app_instance_id` index, and the directory calls the console's lists (bounded, rate limited).
- Criterion 4 (runs code in containers or on the host, grants devices?): a deployment runs inference containers on nodes and holds GPUs, exactly as one an administrator deploys, through the same scheduling and placement; only once an administrator grants it.
- Criterion 6 (platform behavior unchanged for those not using it?): apps that do not declare these members, and administrators' deployments and benchmarks, are unchanged; existing rows have an empty origin.

## Trade-offs

- **Orchestration in an app, not in the platform.** The platform stays small, orchestration evolves at the app's pace, and sites that do not want it do not install it; the cost is that the orchestration app does its own persistence, resumption after restarts and deduplication ("look before creating" and deterministic names), while the platform only guarantees each atomic action acts on the caller's own objects.
- **Calling the console's handlers in process, not moving the logic out.** Benchmark creation and execution state live in `api`, and moving them out is a larger job; calling in process keeps apps and administrators on the same set of rules, at the cost of one more outward adapter type in `api`, and errors have to be read back from the answers the console writes.
- **The origin as columns, not a side table.** When a deployment is deleted its origin goes with the row, so a reused ID never makes a new deployment look like the app's; the cost is a few more columns on two existing tables.
- **The directory needs a grant too.** One more tick, in exchange for the administrator knowing the app can see the whole platform's inventory.

## Follow-ups

These larger proposals are left for later; each needs its own design first and none is built in this version:

- **A tunnel for workspace HTTP ports.** Today a workspace's http ports open only through entry ports (a one-time ticket), and only tcp ports go through the platform's tunnel; letting http ports reach a local port through the tunnel too would spare an entry port for every port opened.
- **A snapshot listing API.** An app can now read only a workspace's latest snapshot from its `snapshot`; listing and cleaning up the snapshot images an instance has taken needs an endpoint that lists snapshots by instance.
- **A session or stream for gateway benchmarks.** Benchmarking through the gateway needs an account's session (see "Not Built"): either the platform API issues a short-lived session on an account's behalf, or it offers a streaming benchmark endpoint where the platform holds the session for the app.
- **An idempotency-key convention in the platform API.** Apps deduplicate on their own today: finetune jobs and acceptance suites accept an `Idempotency-Key` header or a `client_ref`, and the orchestration app relies on "look before creating" and deterministic names. The platform API's create endpoints (deployments, benchmarks, workspaces, job runs) should agree on one idempotency key: the same instance, key and request body answer the same object, a different body answers a conflict, and keys are kept for a bounded time.

<!-- translation-source-sha256: 44eea3bc49cf7f8d7e2c446a7dabae06542fae47e7afbefe118a6c06481c1593 # ADR 0154: Orchestration Is an App: the Platform API Gains Deployments, Benchmarks and a Directory, and the Platform Builds No Workflow Engine -->

<!-- translation-source-sha256: 7fe59b728a4e4b405d28a86f0b62409e3483ab8306a918e36ff628f909be70b8 ## Context -->

<!-- translation-source-sha256: e71eaa22039190e859064b13a886348af4536d9fd7396e6de632c886ed1eab68 ## Decision -->

<!-- translation-source-sha256: 5459d899231e70dc4daa5c922807460e9211ccbe627a5564d261d1e3b3001142 ## Not Built -->

<!-- translation-source-sha256: 5f84886c485323ffaa5db60d3f734811746635a5ad44b609dbd5a5a438727303 ## Extension Level -->

<!-- translation-source-sha256: 48b70a50d7ecc011855dd8acfe224619f208ca657b7e03de835e9f4a9b8218c5 ## Trade-offs -->

<!-- translation-source-sha256: 9fed9a011025639d799decc0731a65a9dc35f316666005a0c6ea96de9eae8963 ## Follow-ups -->
