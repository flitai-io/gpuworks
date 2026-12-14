# ADR 0146: Job runs over several nodes: one rank per node, cards claimed together, one rank failing fails the run

Date: 2026-12-01 · Status: Accepted; supplements [ADR 0145](0145-job-runs-hold-cards-through-their-own-rows.md)

## Context

Jobs such as a collective communication test must run once over several nodes at the same time: one process per node, meeting at rank 0 (NCCL's `NCCL_COMM_ID` bootstrap). The job runs of [ADR 0145](0145-job-runs-hold-cards-through-their-own-rows.md) have one node; its consequences announced that multi-node jobs would keep the same model. Multi-node inference deployments already have rules for choosing the network and the addresses (`network.Service.ComputeGroup`, `planning.CheckGroupNetwork`, `planning.GroupPeers`, `deploy.computeNetworkEnv`), and jobs should use them rather than a second copy.

## Decision

1. **The format.** A job declares how many nodes it may span with `x-gpuworks.job.nodes: {min, max}` (`max` at most 64; absent: one node), and with `max` above 1 it must say `network: host`. Such a job may reference the rank variables `NNODES`, `NODE_RANK`, `NODE_ADDR`, `MASTER_ADDR`, `MASTER_PORT`, the names multi-node inference launches use, under the platform variables' rules: a default everywhere, the same across the file, `NNODES` defaulting to `1` and `NODE_RANK` to `0`, so plain `docker compose run` is a one-node run (see [the app format](../reference/app-format.md#多节点任务)). Only the platform runs a job over several nodes.

2. **Ranks are rows of the job run.** Each node of a run is a row of `app_job_run_ranks(run_id, node_rank, node_id, state, exit_code, code, message, started_at, finished_at, updated_at)`, rank 0 the master; `node_rank` joins the primary key of `app_job_run_cards` (two ranks may hold the same card index on their own nodes). The run row keeps `node_id` and `gpu_count` as rank 0's facts (`gpu_count` is also every rank's card count), so the old wire fields mean what they did for a single-node run, and `ranks` is added. Migration 322 turns every existing run into its rank 0 and its cards into rank 0's (rebuilding the cards table for the new key). A node holds at most one rank of a run, so a node's report finds its rank by run and node, and the status wire is unchanged.

3. **The cards are claimed together, in one transaction.** The write transaction that creates the run reads each rank's node's cards, instances and held cards, and rolls back entirely when any card is not idle (`*approw.CardClaimError` names the rank); the partial unique index is ADR 0145's. Every rank holds as many cards. The master port on rank 0's node comes from the apps' port range, picked under the lock instance ports are given out under, and is the run row's `master_port`; the partial unique index `(node_id, master_port) WHERE master_port > 0 AND finished_at IS NULL` gives a port to one unended run at a time, and the run's end releases it.

4. **The network follows multi-node inference's rules.** Package apps chooses no network; it declares the narrow interface `RankPlanner`, which the composition root implements over `network.Service.ComputeGroup` and `planning.PlanJobRanks`: one compute network, else the management network as the fallback, else 409 `APP_JOB_COMPUTE_GROUP`; ranks holding cards also pass `CheckGroupNetwork` (accelerator networks, udocker on RDMA and so on). Each rank's `NODE_ADDR` is the address `GroupPeers` gives it, and `MASTER_ADDR` rank 0's; the network selection (`NCCL_SOCKET_IFNAME`, `NCCL_IB_*` and so on) and the host RDMA container options come from `deploy.RankNetworkEnv` and `deploy.RankNetworkDockerArgs`, which are `computeNetworkEnv` and `rdmaDockerArgs` themselves. The form's network groups are computed by `planning.JobNetworkGroups` from the same resolution. `nettest` is not made a launcher, and no peers file is written: a job needs only the rank variables.

5. **Vendors.** A multi-node run that holds cards runs only on nodes whose vendor definition declares `multiNodeJobs` (`accelerator.MultiNodeJobs`, NVIDIA only today), otherwise 409 `APP_JOB_MULTI_NODE_VENDOR`; a CPU-only run is not restricted. AMD's and Hygon's RCCL read the same `NCCL_*` variables and would likely work without a change, but that is not verified, so it is not declared.

6. **The ranks start together.** In NCCL's bootstrap rank 0 opens a listener and the other ranks connect to it: a refused connection is retried with a linear backoff (`NCCL_SOCKET_RETRY_CNT` 34 and `NCCL_SOCKET_RETRY_SLEEP_MSEC` 100 by default, the k-th wait k×100 ms) and given up after about 60 seconds, while rank 0 waits for the others with no limit. Nodes may pull an image far more than 60 seconds apart, so each cannot start as soon as it has pulled. An agent (capability `apps.jobs.ranks`) only pulls while `WaitForRanks` is set, reports `ready` and waits; once every rank is `ready` the server sends every node a body without the wait, and the ranks create their containers within seconds. If not every rank has run within 30 minutes of the run's creation (pulls included), the first rank that has not fails with `APP_JOB_START_TIMEOUT`.

7. **One rank failing fails the run.** The run follows its ranks in the same write transaction: the first rank to fail (the earliest end) is the run's failure (code, detail, exit code and `failed_rank`), and the ranks still running are canceled (the run is `canceling`, and every rank's body carries `Cancel`: SIGTERM, the grace, SIGKILL); when every rank has ended the run ends (`failed` when one failed, `canceled` when one was canceled, `succeeded` when all exited 0) and releases every rank's cards and the port together. A lost node is ADR 0145's rule 6, for that rank. A cancel cancels every rank; a rank whose node never took it up and cannot now ends at once, so the run does not wait for it.

8. **Older agents.** An agent with `apps.jobs` only runs single-node runs as before; a rank of a run over several nodes goes only to a node with `apps.jobs.ranks`, otherwise 409 `APP_JOB_NODE_INELIGIBLE` (`reason` `agent`).

## Rejected alternatives

- **Each rank starts once it has pulled, and the app retries its rendezvous.** nccl-tests does not retry; NCCL itself gives up after about 60 seconds, and a node pulling an image of several GB takes far longer.
- **Create every rank's container without starting it, then start them all.** The runtime drivers have no "create only"; every driver would need the step, and waiting for the images already brings the starts within seconds.
- **Store the ranks' addresses.** They follow from the network configuration and are no new fact; they are computed per rank's node when a body is rendered (once per send). A network changed before the start so that the ranks no longer reach each other fails a rank that has not started with the planner's code; a rank that has started is adopted as usual.

## Consequences

- Single-node runs keep their wire, states and behaviour; they only gain `ranks` (one item).
- Results are usually printed by rank 0 only; the logs route takes `?rank=N`, rank 0 by default.
- Two ranks of one run can land on two logical nodes that share one container runtime (two agents on one host): a rank of a run over several nodes names its container with its rank (`gwjob-<run ID>-r<rank>`; a single-node run keeps `gwjob-<run ID>`), the created marker records the container's name, and the label `gpuworks.state-dir` records the state directory of the agent that made it. An agent adopts, reads the logs of and removes only the container its marker names, and the orphan sweeps skip a container labelled with another agent. A rank container made before the upgrade as `gwjob-<run ID>` is adopted through its empty marker.

<!-- translation-source-sha256: b6d03727d2e8dd72573a983f678522e21b439365694cdd4ff309f034d423eeae # ADR 0146: Job runs over several nodes: one rank per node, cards claimed together, one rank failing fails the run -->

<!-- translation-source-sha256: 1641712d2f46722ee91ca210e11257cc0dcd372c104f1c90a14236426d00dbc2 ## Context -->

<!-- translation-source-sha256: d70423edbc2572f8f1a720ec1416b463656f1debff842da056629fdeec97baf9 ## Decision -->

<!-- translation-source-sha256: 336076288653ce011509479f9785a8673fef583f25a21c929f95b2e8bf22c29e ## Rejected alternatives -->

<!-- translation-source-sha256: ef337d4c3c1c828647f1bf9a93765e6efdabd4968beabe8a1b986c12ca958249 ## Consequences -->
