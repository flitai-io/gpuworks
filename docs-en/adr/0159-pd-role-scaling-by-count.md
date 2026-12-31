# ADR 0159: PD Roles Scale by Count, Drain Deadlines Are Stored, and a Swap on Full Cards Holds the Released Cards for the New Instance

Date: 2026-12-24 (amended 2026-12-31 for implementation) · Status: Accepted, being implemented

Origin: [issue #929](https://github.com/flitai-io/gpuworks/issues/929). Builds on [ADR 0028](0028-pd-disaggregated-deployment.md) (PD is one deployment with instance roles), [ADR 0033](0033-replica-level-lifecycle.md) (`draining`), [ADR 0043](0043-health-by-probe-not-rules.md) (monitoring states facts only), [ADR 0047](0047-pd-request-breakdown.md) (PD request stage observability), [ADR 0058](0058-scheduling-center-acts-through-operator-orders.md) (the server does not scale by load), and [ADR 0173](0173-native-compute-containers.md) (unified whole-card ledger).

## Background

When the ratio of input to output changes over the day, a PD deployment needs its prefill (P) and decode (D) counts adjusted separately. Deciding when to adjust by load belongs to an external controller. The platform has to give it an interface it can call repeatedly and safely. `PUT /deployments/{id}/pd` can already change each role's instances online, but does not suit this use:

- The request is a role's whole instance list and carries no version. A change made after the caller's read is overwritten.
- The drain limit is fixed at 5 minutes and timed in memory. Events do not tell a timeout from an empty drain.
- The caller can choose the instance to remove only indirectly, by node or pinned cards. Several on one node without pinned cards cannot be told apart, and in-flight load is not considered.
- On full cards, "one P fewer, one D more" under automatic placement is refused with 409: the leaving P still counts as holding its cards.
- Apart from P's mean queue length, the caller must aggregate signals by role, and the deployment-level `stale` does not show that one role stopped reporting.

## Decision

1. **Add `PUT /api/v1/deployments/{id}/pd/scale`, by count, for one or both roles.** The body is `roles.<role>.{from,to}`, with optional `drain_timeout_seconds`, `remove` (UUIDs of instances to remove) and `reason`.
   - When every role already equals `to`, it answers 200 and changes nothing (marking the audit unchanged), so a retry is safe. When every role equals `from`, it applies. Anything else is 409 and writes nothing.
   - The permission is `deployments.operate`, as for `PUT /replicas`; under a platform growth refusal, scale-downs and card-neutral or reducing P↔D swaps remain allowed. `reason` goes only to the timeline.
   - `pdmode` still decides the bounds. There is no request-level switch such as "forbid zero".
   - Growth by count is only for deployments placed automatically whose instances each fit one node. Others get an error code and grow through `PUT /pd` with named nodes. Shrinking has no such limit.
2. **The server chooses the instances to remove**, in this order: unfilled slots, not running, asleep, fewest in-flight requests (including pending gateway KV handoffs), newest. With a target of at least 1, the only ready instance is therefore never removed before one that is not ready. During a full-card swap when the caller did not pin all victims via `remove`, if the default victims are fragmented across nodes or sit on externally leased nodes so the new units cannot fit (for example when decode TP exceeds prefill TP), the server searches for the lowest-disruption feasible victim subset on eligible nodes. The chosen active instances are marked `draining` in the transaction that writes the placement.
3. **The drain start time and deadline are two nullable time columns on the instance (`drain_started_at`, `drain_deadline`).** The default is 300 seconds and the range 0–3600; the existing 3-second minimum drain stays (so `0` cuts after the 3-second route-table rebuild grace). They cannot be derived from other data (they come from the request) and must hold across a restart or a leader change with accurate waited durations, so they are stored. During the 60-second HA leader-term observation window, a drain still waits conservatively before its deadline, while reaching the deadline cuts on time (and marks in-flight unknown rather than falsely reporting 0). The end of a drain writes an event (`INSTANCE_DRAIN_COMPLETED` or `INSTANCE_DRAIN_TIMED_OUT`) with the outcome, the time waited, and the in-flight count at a timeout.
4. **On full cards, the cards this request releases are held for the new instance.** Free cards are tried first. Only when there are none do the cards of the instances being removed count as available.

   ```mermaid
   flowchart TD
       subgraph OLD["1 Leaving P still has the cards, hold for D already recorded"]
           P1["P drains: no new requests"] --> P2{"In-flight requests and<br/>pending KV gone?"}
           P2 -->|"No, before the deadline"| P2W["Keep waiting"]
           P2W --> P2
           P2 -->|"Yes"| P3["Stop the container"]
           P2 -->|"No, deadline reached"| P2T["Cut the remaining requests<br/>and record how many"]
           P2T --> P3
       end
       subgraph HOLD["2 Cards are free, only the new D may use them"]
           H1["Every P making room has stopped<br/>10 minutes start"] --> H2{"Can D start?"}
           H2 -->|"Not yet"| H3["Retry"]
           H3 --> H2
       end
       subgraph NEW["3 The new D has the cards"]
           D1["One transaction<br/>writes D and takes the holds on its cards"] --> D2["Load the model, check health"]
           D2 --> D3["D takes requests"]
       end
       P3 --> H1
       H2 -->|"Yes"| D1
       H3 -->|"Time is up, retries exhausted, D moved or removed, or deployment stopped"| Z["Release the hold, write an event"]
       classDef ask fill:#fff4d6,stroke:#c98a00,color:#3d2b00
       classDef act fill:#dcebff,stroke:#2f6fd0,color:#0b2545
       classDef good fill:#dcf5e3,stroke:#2e8b57,color:#0f3d24
       classDef stop fill:#fde2e1,stroke:#c0392b,color:#4a1512
       class P2,H2 ask
       class P1,P2W,P3,H1,H3,D1,D2 act
       class D3 good
       class P2T,Z stop
   ```

   - Holds are recorded by card in a small table `pd_gpu_reservations` (ownership: `tenant, from Deployment.`), one row per card: deployment, role, node, card index (unique on `(node_id, gpu_index)`), expiry, and first-freed time `freed_at`, written in the transaction that writes the new placement. They cannot be derived: after the old instance is deleted and before the new one is written, nothing else says the card is spoken for.
   - The old instance stops and is deleted as usual, and the existing cleanup does not change. The whole-card ledger (inference scheduling, sleep wake admission, and compute container `card_claims`) counts a held card as taken for every other deployment and role and as free for this role of this deployment. A unit with a hold is not moved to another node automatically by `autoPlaceUnit`.
   - The transaction that writes the new instance (`CreateInstancesWithWarnings`) refuses inserts by any other deployment/role onto held cards and deletes the holds on the cards the owning role uses. Several old instances making room for one new one, or one for several, therefore leave no gap.
   - The expiry is first written as the latest drain deadline of the request plus 10 minutes (`freed_at = NULL`). Once every old instance making room on `(deployment_id, role, node_id)` has stopped, `freed_at = now` is set atomically once and expiry tightens to `min(expires_at, now + 10m)` (restart-safe). A hold ends, with an event, at its expiry, when the node no longer has a unit of this role waiting to start (removed, failed over, or drained off), or when the deployment is stopped or deleted; when the target unit exhausts startup retries (`retry_exhausted`), it is released immediately by default (configurable via deployment policy `pd_reservation_release_on_retry_exhausted`).
   - It is only for whole cards the old instance had to itself. Nodes whose cards are leased from an external platform (`RequiresStopConfirmation == true`) are excluded and answer 409: the lease is returned when the old instance stops, beyond the reach of a local hold.
   - This stops before it starts, so capacity drops for the drain plus the model load. With free cards this path is not taken.
5. **`pd.roles[]` gains `draining` and the nearest deadline (`nearest_drain_deadline`).** `draining` includes instances whose containers are being stopped. The change has converged when every role has `ready == desired` and `draining == 0`; `retry_exhausted` means it will not converge by itself.
6. **Monitoring gives facts by role, not conclusions.** `GET /monitor/deployments/{id}` accepts `?window=60s|5m` (default `5m`) and adds `roles[]` under `pd`: `running`, `waiting`, `queue_p95_ms`, `ttft_p95_ms`, `prefill_p95_ms`, `kv_usage` (0–1 ratio), `tpot_p95_ms`, `as_of`, and `reporting_instances`. `ttft_p95_ms` comes from each role's engine TTFT metric across both vLLM and SGLang in 60s and 5m windows; `prefill_p95_ms` comes from the engine prefill metric (`null` when unexposed such as SGLang). Missing data is `null`, never 0.
7. **Every placement write is conditional on the placement that was read.** Writes by schedules, node failover, automatic re-picks, and multi-node/edit mutations compare the placement text as well as the scheduling generation; on a mismatch they read again and decide again. The points above depend on this.

## Rejected Alternatives

- **Scaling by load inside the server**: conflicts with ADR 0058, and thresholds depend on model, hardware and load.
- **Turning a P into a D in place**: the role is an engine launch argument, so the process must restart.
- **Checking only at write time, without holding the cards**: a drain can last an hour, during which another deployment or compute container can take the cards, leaving one P fewer and no D.
- **Keeping the hold in memory**: a restart loses it, and cannot recover it if the cards were released and D had not started.
- **A separate operation object and query interface**: progress follows from each role's desired, ready and draining counts, so no new stored object is needed.
- **Taking back an instance that is still draining on a scale-up**: it saves a load, but needs the cause of the drain (scale-down, restart, eviction) told apart. Left until there is real data.

## Consequences

- Two additions to storage: drain start and deadline columns on the instance row, and a table `pd_gpu_reservations` of holds by card with expiry and freed time. The table is normally empty.
- An external controller needs only polling and one write interface. The first version has no Prometheus scrape endpoint for inference metrics.
- Once released, cards sit idle for at most 10 minutes (or released earlier on `retry_exhausted` by default, configurable).
- When P and D have different TP, a one-for-one swap may not fit and answers 409.
- Fetching weights over RDMA from a running instance is outside this decision.

<!-- translation-source-sha256: 4cc5b448b8f0a218d7ff9efc11b72b74fe466f0e499b7a181f29b319742a2b20 # ADR 0159: PD Roles Scale by Count, Drain Deadlines Are Stored, and a Swap on Full Cards Holds the Released Cards for the New Instance -->

<!-- translation-source-sha256: 86174a8b8925b19ff03dded2527f1755c55c7f75c69c59e4b54d101a0e3bf5f3 ## Background -->

<!-- translation-source-sha256: ac1558832dd1768beb796cb113f1d499d9b4bd453622e38583d4ffe084febd23 ## Decision -->

<!-- translation-source-sha256: 4f45fdab825f5bc2cc947a36e9b2cf6ef544dfd9240a91b46a1de86f01a58549 ## Rejected Alternatives -->

<!-- translation-source-sha256: 216cd7658976cdf90e8ca21c772afd979e8a299109235671fff8d2bf74a6fcf9 ## Consequences -->

<!-- translation-localized-code-block: 09fabe42c8cbdada36adce464dc245ff1d735c747d513b1da68d0d0cd90ea03c fc18aed66094749802b9e0baed051d17b74b539e147122750555c79e2c69b724 -->
