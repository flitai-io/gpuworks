# ADR 0145: Job Runs Hold Cards Through Rows of Their Own, and the Ledger Charges Them Beside the Instances

Date: 2026-12-01 · Status: Accepted; supplements decision 3 of [ADR 0143](0143-apps-as-installed-compose-files.md)

## Context

An app's job (see [App Format](../reference/app-format.md#任务在平台上怎样运行)) runs once on GPUs the platform allocates, and its result is its exit code. A job run holds its cards exclusively: it takes idle cards only (no instance claims them, awake or asleep; no process outside the platform uses them; they can take work), inference placement cannot use them while it runs, and they are free the moment it ends; it preempts no deployment.

Until now card occupancy was derived from the `instances` table alone: the ledger (`gpuAllocations` and `allocateInstances` in `planning/ledger.go`), the placement ranking (`HeldGPUs` in `planning/cards.go` and `AwakeGPUHolders` in `store/node_occupancy.go`) and the fleet's card view (`planning/fleet_cards.go`) read instances only; the agent takes the cards in `Engine.HeldCards` for the platform's own, which decides what counts as a process outside the platform and whether a card gets the runtime self-check. The question is where a job run's cards come from.

## Decision

1. **A job run holds its cards through rows of its own.** Each job run is a row of `app_job_runs` (its parameters in `app_job_run_params`), and each of its cards a row of `app_job_run_cards(run_id, gpu_index, node_id, ident, held)`. `held` true means the card is held; the partial unique index `(node_id, gpu_index) WHERE held` lets one job run hold a card at a time, so of two concurrent requests for a card only one can commit. When the run ends (succeeded, failed, canceled, node lost) the same transaction that records the end sets `held` false, and the card is free at once; the row stays as the record of where it ran.
2. **The two sources never overlap, each checking the other in its own write transaction.** Creating a job run reads the node's cards, instances and held cards inside the transaction that claims the cards (three per-node reads): a card that is not the node's, cannot take work, is used outside the platform, is claimed by any instance (`proto.InstanceClaimsCards`, the same rule as the ledger's `holdsClaim`) or is held already is refused, naming the card and why. Creating an instance (`store.createInstance`, and `SchedulingTx.CreateInstance`) refuses a card a job run holds in the same transaction (`ErrCardHeldByJobRun`). The writer runs one transaction at a time, so the two never both commit on a card.
3. **The ledger charges a card a job run holds as a whole card.** `gpuAllocations`, `FleetAllocations`, `NodeCards` and `FleetCards` read the held cards of the node (or of all nodes, once) beside the instances and charge each as a whole card (`WholeGPUAllocated`, `AllocatedBytes` the card's whole memory, `GPUAllocation.JobRun` and `FleetCard.JobRun` naming the run). The scheduler's snapshot, wake admission, quota and the fleet's card view therefore all see it taken; `HeldGPUs` counts it too. The new reads are per node (or one read of a small table that only has held rows for cards in use), never a full read of the instance or job run tables.
4. **On the agent the apps manager runs them, and their cards are the agent's own.** Job runs travel with the apps' desired state (`proto.AppJobRun`, capability `apps.jobs`) and are run by the manager in `internal/agent/apps`: one container per run on a node (`gwjob-<run ID>`; a rank of a run over several nodes `gwjob-<run ID>-r<rank>`), created once; devices are granted through the engine's vendor-neutral injection (`Engine.GrantDevices`, the path instances and the card self-check take). The manager reports the cards its runs hold (`Manager.JobCards`); the composition root hands that reader to the card occupancy (`cardOccupancy.setJobCards`), and `cardsInUse` merges it with the engine's: a job's process is never reported as outside the platform, and the runtime self-check never runs on a card a job uses. `NodeRuntime` and `Engine` gain no field; a full desired state applies the job runs before the engine's instances.
5. **No silent rerun.** A run's container on the node is named by the run's ID: one that exists is adopted, one that exited has its exit code reported; before the container is created the agent writes a marker in its state directory, and the server sends `started` once it has seen the container run. When the container is gone and the marker or `started` says it was made, the run fails with `APP_JOB_CONTAINER_LOST`; another is never created. An ended run is sent by ID only (`done`), and the node starts nothing for it.
6. **A lost node follows the replicas' rule.** A run whose node is offline for more than 10 minutes (the wait of `planning.DefaultNodeReplaceAfter`, counted from when the server started watching) or is deleted fails with `APP_JOB_NODE_LOST`, and its cards are freed.

## Rejected: Each Rank of a Job Run as a Row of `instances`

Scheduling, card inventory, yielding and eviction would need no change, but:

- every reader of the instance table assumes an instance belongs to a deployment, and each would need checking and a test proving it is not polluted: `allocateInstances` and `wakeStates` (`planning/ledger.go:206`, `:376`) read the deployment for `gpu_mem_util` and its name by `DeploymentID`, `newFleetCharge` (`planning/fleet_cards.go`) reads the deployment's model, `deployment/list_snapshot.go` and `LiveInstances` in `store/fleet_ledger.go` feed the deployment list and the fleet view, the controller's reconcile (`controller/schedule.go`, `controller/pinned_cards.go`, `controller/unit_nodes.go`) and node deletion (`api/node_delete.go:66`) decide by instance counts, and the dashboard and metrics count instances.
- an instance has no "finished successfully" state (`proto.Inst*` only has `stopped` and `failed`); one would have to be added and every hard-coded "has it ended" test changed together (`holdsClaim` in `planning/cards.go`, the SQL of `AwakeGPUHolders` and `SleepingGPUHolders` in `store/node_occupancy.go`, several state sets in `deploy.go`).
- the agent's engine takes any container exit for a failure and recreates it, and runs readiness probes after a start (`engine/readiness_recovery.go`, `engine/health_probe.go`); a job would have to bypass them, a branch for another kind of workload inside the engine, whose fields and maps are under ratchets.

This decision instead adds one per-node source to the ledger and one per-node check to instance creation, and keeps the agent's state in the apps manager's own types.

## Readers Checked

| Reader | Handling |
|---|---|
| `planning/ledger.go` `gpuAllocations`/`GPUAllocations` (`nodeSnapshot`, `wakeStates`, `YieldTargets` at `planning/lifecycle.go:131`, `planning/quota_room.go:62`) | charges a job run's cards (`chargeJobRuns`) |
| `planning/fleet_cards.go` `FleetCards`, `FleetAllocations`, `NodeCards` (`api/scheduling_overview_build.go:29`) | one read of all held cards, then charged; the card is in state `job_run` (ahead of `held_outside`, so the run's own processes do not read as held outside), `JobRun` naming the run |
| `planning/cards.go` `HeldGPUs` (`controller/unit_pool.go:53`, `deployment/evaluate_placement.go:125`, `api/deployments_candidates.go:89`, `planning/node_failover.go:93`) | adds the cards job runs hold |
| `planning/ledger.go` `suggestEviction` | suggests putting instances to sleep only; a job's card stays taken, so no useless eviction is suggested |
| `planning/cards.go` `InstanceCards`, `SplitByCards` (`api/deployments_yield_policy.go:62`, `app/automation_adapter.go:283`) | concern cards shared between instances; a job run never shares a card with an instance, unchanged |
| `store/node_occupancy.go` `AwakeGPUHolders`, `SleepingGPUHolders` | read instances only; `HeldGPUs` adds the job runs |
| `store/deploy.go` `createInstance`, `store/scheduling.go` `SchedulingTx.CreateInstance` | refuse a held card inside their transaction |
| agent `app/card_occupancy.go` `cardsInUse` (the occupancy report, the self-check in `card_smoke.go`, `card_pcie.go`, the doctor in `control.go`) | merges `Manager.JobCards` |
| agent `engine/card_binding.go` `HeldCards` | unchanged: instances only |

## Consequences

- Deployment and instance lists, counts, dashboards, metrics and the controller's reconcile never see a job run's rows; job runs appear only in the ledger's charge of the cards.
- A job run does not move while its node is offline; a node that comes back reports as usual. The waits for a lost node and for a server restart are the replicas'.
- The first version records only the exit code and the logs; the app's own page shows the results. A job that asks for access to deployed models (`x-gpuworks.gateway`) cannot run yet.
- Multi-node jobs (ranks on several nodes, `NNODES`/`NODE_RANK`/`MASTER_ADDR`/`MASTER_PORT`) keep this model: one job run's cards span several nodes, each node's card rows belong to the same run and are claimed together in one transaction; each node receives its own `AppJobRun` (with its rank and the master's address) and reports on its own, and the job run ends when every rank has.

<!-- translation-source-sha256: 200fecffc32d5c13ce19d01c1127391b4993f2469ec108c81edf8ba0adf6c340 # ADR 0145: Job Runs Hold Cards Through Rows of Their Own, and the Ledger Charges Them Beside the Instances -->

<!-- translation-source-sha256: 083864b7a06348c8843cb4a73078a3d96eb757fb8447393b92f22c06eb1c691f ## Context -->

<!-- translation-source-sha256: c8bc4a6df6e1a8d508fbd219964c23357054b0bdd065919619dc04ae49c5943a ## Decision -->

<!-- translation-source-sha256: f9f1671655a5c60bdf11148af0c2423cd2849ba2d10e011772a835eb42e15703 ## Rejected: Each Rank of a Job Run as a Row of `instances` -->

<!-- translation-source-sha256: 67cf7fec884fdf9641c7bfe2f9ca0940797732295e12b6b6f317cb6601b7adff ## Readers Checked -->

<!-- translation-source-sha256: b15a214f4b85d12f7c75b43bd7aa3eb93969b2562f47ee2caa06e97c0619d0e7 ## Consequences -->
