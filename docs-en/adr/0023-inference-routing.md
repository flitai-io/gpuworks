# ADR 0023: The Multi-Replica Inference Gateway Uses Load Balancing and Retries Connection-Level Failures by Default

Date: 2026-09-23 · Status: Accepted

Multiple running replicas of the same deployment use least-request selection by default. Server-side in-memory snapshots maintain candidate instances and node identities; routing does not query the database on the request hot path. The local in-flight request count is the primary signal, while fresh engine queue counts and KV utilization act only as soft penalties. If a node tunnel or target port fails before an upstream response arrives, the gateway replays the request among candidate replicas, briefly cooling down each instance according to its failure count. Once an upstream response arrives, including a 5xx, it is returned unchanged without further retries.

The request body first enters an in-memory replay body with a global budget, spilling to disk only after the threshold is exceeded. `GetBody` creates an independent reader for each retry. Deployments can choose `least_request`, `prefix_affinity` with deterministic rendezvous hashing, or `failover` to retain the old semantics. The policy is routing configuration rather than an engine launch parameter, so changing it does not restart instances.

This decision does not implement load sharing across servers, precise KV event awareness, sleep draining, or prefill/decode (PD) disaggregation. Periodic refreshes, event triggers, and the slow path for snapshot misses preserve eventual consistency for future HA. Affinity hashing uses FNV, which is stable across processes, rather than hashing with a process-random seed.

## Revision (2026-12-10): In-flight Requests Weighted by Cost and Normalized by Run Slots

Least-request no longer counts every in-flight request as 1: each request costs by its body size (1 unit, plus 1 per 8 KiB, at most 9), and a replica's load is the sum of its in-flight cost, engine queue and KV penalty divided by its run slots (a replica that states none takes the median of the other replicas', or 1 when none states any), and replicas are compared by their load after taking this request's cost, so with every replica idle a larger one, or one not judged slow, takes the request first; the KV penalty rises linearly from 80% instead of jumping at 95%. Why: replicas of one deployment may run on different card models with different run slots, so splitting by request count makes the smaller replica queue first, and hand-set replica weights go stale whenever replicas are rescheduled; the body approximates prompt length without reading it before a replica is chosen, and answer length shows in how long a request stays in flight. Busy rejection still compares the request count with run slots, since an engine's run slots count sequences. See [OpenAI-compatible gateway](../reference/openai-gateway.md#副本选择与重试) for details.

<!-- translation-source-sha256: 95549b2974b02efbc979b0719cd8f2d0bdd4ee70f70cdb543f54b537707e4193 # ADR 0023: The Multi-Replica Inference Gateway Uses Load Balancing and Retries Connection-Level Failures by Default -->

<!-- translation-source-sha256: 1441b700023af2547cc9a333fb392d2f1c018f0a8d7eec9a2015fe4dcc797892 ## Revision (2026-12-10): In-flight Requests Weighted by Cost and Normalized by Run Slots -->
