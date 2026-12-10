# ADR 0146: Whether a Member Can Serve Is Answered by One Snapshot Only: readyz, Business Admission and the Member's Health Answers Are All Derived from One Owner of the Serving State

Date: 2026-12-10 · Status: proposed (carries out the owner and snapshot of [ADR 0109](0109-member-serving-state.md) decisions 1–4 that were never implemented, and revises its decisions 3 and 4 and [ADR 0106](0106-follower-readiness-follows-the-forward-path.md) decision 2; revises the handover of [ADR 0125](0125-storage-stalls-against-the-election-timeout.md) decision 9 so that the headroom handover of 0109 decision 7 and CPU starvation share it; the request hold bound and the shape of coded refusals are decided by ADR 0147, not here)

## Background

ADR 0109 decisions 1–4 say: one owner per member process produces one immutable snapshot; readyz, business admission and the authenticated `/api/v1/healthz` are pure functions of that snapshot; a path is classified once, at the outermost layer. None of this was implemented; the repository has no `internal/server/memberstate`. The later additions (decisions 9–15, 17, 18) were all built on today's structure, so "can this member serve right now" is decided in a dozen places, each reading its own inputs on its own clock:

- **"Is there a leader" has two sources.** readyz reads the judgement of the member's own database node (`NodeLeader.Lost` in `cluster/node_leader.go`, hold H = max(election timeout, 2 s), `app/member_readiness_dqlite.go:73-90`); business requests read the forwarder's observation (`observedLeader`, `member_forward.go:434-441`, a `FindLeader` every 500 ms, fresh for 3 s × tier). The observation belongs to the forwarder, a new forwarder is built for every business generation (`member_runtime_dqlite.go:192`), and `lendMemberState` lends the new generation the route and clock verdicts but not the observation (`:254-264`). So while the node knows a leader and the observation is missing or stale, readyz answers 200 and business 503 `no_known_leader` (GWKS-906, GWKS-960).
- **The authenticated healthz does network I/O on the request.** `memberHealthAnswers` goes through `memberService(ctx, true)` → `LocalSchedulingLeader` → `db.Leader` → `client.FindLeader`, bounded only by the request's context (`app/member_service_http.go:65-75,134`, `store/runtime_dqlite.go:248-251`, `cluster/database_process_linux.go:164`). On a minority member it hangs until the prober times out; once the material proof closes, the gate first waits up to 3 s before refusing it (`business_handler_gate.go:104-110`) (GWKS-963).
- **The expiry of a material proof is discovered and handled by whoever reads it.** When `eligibleForResult` is called past the deadline by the first request that reads it (readyz included), it runs the invalidation callback synchronously on that request's goroutine (`material_eligibility.go:196-201,223-231`), and the callback takes the business generation's phase lock (`closed_business_generation.go:54`). So readyz's answer path can wait for a lock; one readyz also takes the proof's lock up to four times.
- **"The member route is in use" is judged from a field set on a goroutine.** `routeReadyForReopening` answers true when `!f.routed()` (`cluster_upgrade_hold.go:327-330`); `routed()` requires `f.server != nil`, which is set in `ServeMemberSessions`, run on a goroutine (`cluster_session_route.go:87-91`, `member_forward.go:195-211`); activation judges the reopening at the same moment through `setBusinessHandler` → `noteOpen` (`member_business_activation_dqlite.go:93`). Before the route serves, a reopening can end without a single probe (GWKS-971); in the same window `forwardTarget` tells a member that does not lead to serve the request itself (`member_forward.go:413-415`).
- **A run of refusals is ended by any request that completes.** `serving` calls `served()` when a request enters the business handler, `relayedAnswer` when the leader's answer arrives (`business_refusal.go:170-178`, `cluster_upgrade_hold.go:358-361`), without looking at when the request was admitted; when a request admitted before the close completes, the log says "business served again after refusals" and refusals go on (GWKS-897).
- **How long a member waits on the cluster for one business request is unbounded.** The business listener has no write timeout, there is no `TimeoutHandler`, and the request's context has no deadline (the only `WriteTimeout` in the repository is the enrollment listener's, `app/enrollment_server.go:222`). Apart from the gate's 3 s, a request waits in these places bounded only by its context: the one slot of writer admission (`cluster/transaction_connector_linux.go:63-103`, held through COMMIT); the 4 connections of `database/sql` (`database_process_linux.go:126`); the leader search when connecting (the wrapper abandons the client call only on a stop cut; when the caller's own context ends it still waits for the client to return, `transaction_connector_linux.go:158-176`; the client's backoff between attempts ignores the context); the answers to BEGIN and statements. A paused database helper is not seen by the 3 s liveness limit of SQL connections (ADR 0109 decision 18), since the kernel keeps acknowledging (GWKS-927, first path); after a kill -9 of the leader, requests on the newly elected leader still search for a leader at the client's backoff pace (GWKS-927, second path).
- **Every authenticated request queues behind writer admission.** `ManagementSessionByHash` goes through `s.reader()`, which on the replicated store is `db` (`store/store.go:171-176`, `store/replicated.go:87`); the queued pool takes the writer slot for every transaction first (`store/replicated_writer.go:29-33` → `cluster/writer_admission.go:15-30`), read-only ones too; it takes no context and runs on `context.Background()` (`store/session.go:64-75`). So requests that only read member-local databases, such as log search and metric queries, also wait behind one slow BEGIN (GWKS-1029, GWKS-931 is of the same kind).
- **Cluster wait errors have no common answer.** `writeErr` maps only `ErrBusinessWritesClosed`, `ErrStaleSchedulingGeneration` and checkpoint busy to 503, with the generic code and without `X-Gpuworks-Refusal` or `Retry-After` (`api/responses.go:42-75`); a context timeout, no leader and a lost connection get whatever status each handler chooses. The settings write has its own 4 s budget (`api/settings_write_retry.go:24-45`); when the first attempt already times out it returns `DeadlineExceeded`, which `settingsStoreErrorStatus` does not treat as a lost connection, so the answer is 500 and the cause is logged only at Debug (`settings_read_retry.go:85-99`, `settings_error_diagnostic.go:14`) (GWKS-899).
- **Storage headroom (0109 decision 7) is not implemented; CPU starvation does not trigger a handover.** The stall handover of ADR 0125 decision 9 is triggered only by the helper's `health` role record (`cluster/storage_stalls.go:173-219`), written from measurements read once a minute (ADR 0125 decision 2, `roleStatsEvery`). A leader whose CPU was limited to 5 % logged no handover line at all (GWKS-827, retest of 2026-12-09); the process's own pause detection (`internal/stallwatch`) judges by timer gaps of seconds, while quota throttling delays goroutines by about one quota period each time, which it does not see (inference, not tested).
- **A crash of the helper leaves the whole replicated database behind.** The helper is started with `exec.Command`, only `Pdeathsig` and credentials set (`cluster/database_supervisor_linux.go:182-199`); the service unit has no `LimitCORE=` (`selfinstall/unit.go:77-104`); the only `RLIMIT_CORE` of 0 in the repository is the plugins' (`pluginexec/prepare_unix.go:46`) (GWKS-1023).

The common flaw: 0109 designed "one owner publishes, everyone else reads"; what exists is "everyone asks, judges and sets a time limit for itself". Two answers at the same instant can contradict each other; a new reader either asks the database once more or sets one more time limit.

## Decision

1. **One owner of the serving state per member process publishes one immutable snapshot (carries out 0109 decision 1).** A new package `internal/server/memberstate`, without build tags, depending only on the standard library and `cluster/storagetier`, guarded by a rule in `scripts/check_architecture.sh` (of the same kind as `featuregate_deps`). The owner belongs to the member runtime (`memberRuntime`), is built before the first business generation, and the snapshot carries on when a generation is withdrawn and installed again.

   The snapshot's fields and their one producer:

   | Field | Producer |
   |---|---|
   | `Self`, `Leader`, `ObservedAt`, `ObservationSeq`, `LeaderFresh` | One leader observation loop (500 ms, 2 s per attempt), moved from the forwarder to the owner; the forwarder, healthz and `store`'s leader hint all read it and no longer each run `FindLeader` |
   | `NodeLeader` (the node verdict of 0109 decision 14) | Role records and the local query, today's `nodeLeadership`; which source changed it, and to what, is logged at Debug each time, edges at Info |
   | `Routed` | The `routesMemberSessions` conclusion when the forwarder is built, published once; `RouteServing` is published when `ServeMemberSessions` starts serving |
   | `Route`, `ClockOffset` | The probe of 0106 and the clock samples of 0109 decision 12, the two owners lent to every generation today |
   | `ProofValidUntil`, `ProofRefusal`, `ProofMargin` | The material proof worker, on each success or invalidation; **expiry is published by the owner's timer**, and the invalidation callback runs on the owner's own goroutine, not on a reader's |
   | `Generation` | Published by the gate's `setBusinessHandler` when a handler is installed or withdrawn; the business generation's activation code is unchanged |
   | `Hold` (the upgrade reopening, the grace window) | Today's `upgradeHold` and `proofGrace` |
   | `Reads` | The background reader of 0109 decision 14 |
   | `StorageHeadroom`, `Starved` | The sampling of decision 4 |

   Readers only call `Load()`. The snapshot lives in memory only; no persisted fact is added. `BeginSchedulingLeadership` is the real fence and keeps querying the database's role live (0109 decision 2); it does not read the snapshot.

2. **readyz, business admission and the member answers are all derived from the same snapshot.** `memberstate` provides three pure functions whose only inputs are the snapshot, the current time and the path class: `Ready(s, now)`, `Decide(s, now, class)`, `MemberAnswers(s, now)`. readyz, the gate, `memberServiceHandler`, the forward `wrap`, the authenticated healthz, the agent connect relay and the route half of the reopening call them, and their own judgements are deleted. Answering readyz and healthz does no I/O and takes no lock that is held across I/O. Rules that change from today:
   1. **One leader fact.** `Decide` still requires `LeaderFresh`. Besides the node verdict of 0109 decision 14, `Ready` requires of a `Routed` member that a leader has been observed since the process started, and that the last successful observation is no older than the freshness period plus H. The observation belongs to the process, so rebuilding a generation no longer resets it (the rebuild case of GWKS-960 disappears); a member that has just started and observed no leader yet answers 503 `no_known_leader` (the startup case). The window in which readyz answers 200 while business answers 503 `no_known_leader` is thereby bounded by H, and no longer depends on when the node verdict is cleared (GWKS-906). An ordinary election ends within the freshness period and does not take the whole entry pool out for this (the reason of 0106 decision 2 still holds).
   2. **Whether the route is in use is judged once.** `Routed` is fixed at construction; the route half of the reopening answers true only when `!Routed`, and false while `Routed` and this generation has no counted probe yet (GWKS-971). A member that is `Routed`, does not lead and whose route does not serve yet does not handle business requests itself; it answers 503 `forward_not_ready` (an existing code).
   3. **The authenticated healthz answers from the snapshot.** `schedulable` comes from the snapshot's `DatabaseRole` without asking the database; while the gate does not admit business it answers the closed refusal of 0109 decision 4 **at once**, without waiting for a reopening (GWKS-963).
   4. **A run of refusals is ended only by a request admitted after the run began.** The outermost entry puts the admission instant into the request's context; `served(admittedAt)` and the end of a reopening count only requests whose `admittedAt` is later than the start of the run (GWKS-897).
   5. **readyz's latency is visible.** A readyz that takes more than 1 s from accepting the connection to writing the answer is logged at Warn, with the time of each stage. With no lock left on the answer path, this line decides whether the 2–4 s left in GWKS-951 are spent before or after the request reaches the handler.

   The three intended exceptions of 0109 stay (decisions 3, 7, 10, 14): inside the readiness margin readyz answers `proof_headroom` first while business is still served; while the node judges the majority lost, readyz answers `no_known_leader` first; when no member has room, only `business_write` gets 507. In the third trigger of GWKS-907, "business is still accepted while readyz answers 503 `proof_headroom`" is the first exception and by design; the business requests held then are bounded by ADR 0147 decision 4.

3. **The hold bound and coded refusals are decided by ADR 0147; this member's serving state gives it three inputs.** ADR 0147 defines the one refusal type `messages.Refusal` (written by `writeErr`: 503, body `{code,error,params,retryable}`, `Retry-After`, `X-Gpuworks-Refusal`) and the hold bound (W = 5 s, only on waits before work starts, that is writer admission and `BEGIN`; the boundary puts the deadline into the request's context; when it runs out the answer is `CLUSTER_DATABASE_BUSY`; `COMMIT` is never cut). This ADR defines no second shape or bound; the refusals of decision 2 are all produced as that type. The three items below belong to the serving state, and 0147 depends on them:
   - **Session checks do not queue behind writes.** `ManagementSessionByHash` and the renewal take the request's context; the check runs in a read-only transaction. Today the queued pool takes the writer slot for read-only transactions too (`store/replicated_writer.go:29-33` → `cluster/writer_admission.go:15-30`); that changes so that read-only transactions do not: they do not write and need not queue with writes, use the same connection pool (4 connections), and are not checked by `writerGuard`. So no authenticated request (including log searches and metric queries that only read member-local databases) waits behind one slow `BEGIN` any more (GWKS-1029).
   - **The leader search follows this member's node role.** When this member's node is elected or sees a new leader (an edge of the snapshot's `NodeLeader`), a leader search waiting in the client's backoff ends at once and tries again, without waiting for the client's backoff (GWKS-927, second path: this member is already the new leader while requests still search for a leader at the backoff pace). Abandoning the client call when the caller's context ends is the mechanism of 0147's hold bound and is implemented with 0147.
   - **Losing leadership has one signal.** The stream scope of 0147 decision 6 (ending the streams this member opened while it led, once it no longer leads) reads the snapshot's `DatabaseRole` and `RoleEpoch`, and does not start a leader observation of its own.

4. **One handover, three triggers (revises 0125 decision 9, carries out 0109 decision 7).** The handover of ADR 0125 decision 9 (`cluster/stall_handover.go`) becomes a general handover: the same five-minute interval, one attempt at a time, handing over only while this member still leads; no handover while the maintenance phase is not `serving` (the stall handover does not check this today; added for it too); logging on edges only. Three triggers:
   - **A stall past the election timeout:** today's trigger, unchanged.
   - **Data-directory headroom `critical`:** 0109 decision 7 implemented as written (a `statfs` plus the newest snapshot's size every 10 s, two levels, hysteresis over two samples, `MEMBER_STORAGE_LOW`/`MEMBER_STORAGE_CRITICAL`, the healthz summary, `cluster status`, the diagnostic check `member_storage_headroom`, the banner). The target must answer `ok`. With no `ok` voter to hand to, the attempt's result is "kept, nowhere to hand to", and that conclusion turns on the 507 and the ingest throttling of 0109 decision 7; it is no longer a boolean.
   - **CPU starvation:** every 1 s, read `cpu.stat` of the cgroup that the server and the helper are each in (found through `/proc/<pid>/cgroup`, cgroup v2); throttled time of at least half of H within the last H counts as starved, published as the snapshot's `Starved`. A server limited to 5 % can still make this read. Only cgroup v2 is supported; otherwise detection is off and logged once.
   - **The target is judged the same way for all three triggers:** a member that stalled within five minutes, is starved now, or whose headroom is `critical` is not chosen; the headroom trigger additionally requires the target to be `ok`. The answer of `/_member/stalls` gains `starved_now` and the headroom level.
   - **Boundary:** the handover decides only to whom this member hands over; the election is decided by the helper and can still pick a starved member. When two of three members starve at once, every commit needs a starved member to confirm it, which no handover removes; the proposal is to put that case outside the expectation of E15, for the product owner to confirm (see "Open").

5. **The helper leaves no core file.** When the cluster runtime starts, before it starts the helper, the server sets its own `RLIMIT_CORE` to 0, which the helper inherits, so there is no race between starting the helper and limiting it; the service unit gets `LimitCORE=0`. Members already installed do not have their unit rewritten and are covered by the server's own setting. The kernel does not cut a piped `core_pattern` by `RLIMIT_CORE`, so full protection needs the helper to set `PR_SET_DUMPABLE=0` itself; see the enterprise follow-ups below.

### Enterprise follow-ups (not in this repository)

- The helper also fixes the liveness limit of its end of SQL connections at 3 s, by the ALPN `gpuworks-dqlite-sql` (the helper half of 0109 decision 18, the rest of GWKS-907).
- The helper calls `prctl(PR_SET_DUMPABLE, 0)` at start (GWKS-1023).
- A starved node does not campaign, or steps down soon (the part of GWKS-827 where elections land on a starved member).

### Tickets resolved and not resolved

- Resolved by this ADR: GWKS-906, 960, 963, 971, 897 (decision 2); GWKS-1029 and the leader-search part of the second path of GWKS-927 (decision 3; the hold bound itself comes from ADR 0147); GWKS-829, 827 (decision 4, except the election half of 827); GWKS-1023 (decision 5, except `PR_SET_DUMPABLE`).
- GWKS-951: decision 2 removes the locks from the answer path; whether the remaining time is spent outside the server is decided by the log of decision 2.5, not guessed here.
- GWKS-907, GWKS-913: the stall handover and the server end's 3 s liveness limit are implemented; the remaining helper half is an enterprise follow-up, and the requests still held are bounded by ADR 0147 decision 4.
- The rest of GWKS-927, GWKS-931, GWKS-899: the hold bound and the mapping of refusals are decided by ADR 0147 (decisions 3 and 4) and are not repeated here.
- GWKS-1026: the MCP tools list does not touch the cluster itself; the only cluster waits before a request is answered are management authentication (the session check behind the writer slot, or two pool reads once the platform token cache entry is older than one minute) and one pool read of the `mcp_enabled` setting (taking no context). The 5.27 s 200 is of the same kind as GWKS-1029 and is covered by decision 3's session check and 0147's hold bound, not fixed separately; the code does not show which wait it was, and this ADR does not guess.
- GWKS-910: the controller stopping when the material proof expires is the design of 0109 decision 9; why renewals kept failing for about 70 s cannot be seen from the code (`membership_unconfirmed` is a consequence of failed renewals: the confirmed member list is updated only by a successful renewal); it needs the goroutine stacks of the stall report on the leader at that time, and this ADR does not resolve it.

### Decisions reversed or revised

- 0106 decision 2, 0109 decision 3, "readyz still answers 200 when no leader is observed": changed to answer 200 only within the freshness period plus H after the last observation; a `Routed` member that has never observed a leader answers 503.
- 0109 decision 4, "one difference in timing" (the authenticated healthz waits up to 3 s to see whether the proof reopens): removed; healthz answers at once.
- The observer of 0109 decision 1 moves to the process (the original text already said so; the code had one per generation).
- 0125 decision 9: the handover is made general, the target judgement gains "starved now" and headroom, and the handover gains the maintenance check.

### What business code no longer needs to know

- No reader judges "can this member serve" or asks for the leader any more: readyz, the gate, healthz, forwarding and the relay read the snapshot's pure functions; a new reader can only read the snapshot.
- Leader-only workers and plugins do not need to know about headroom, starvation or stalls: the handover gives the leadership away, and they end with the term (0109 decision 2).

## Rejected alternatives

- **readyz answers 503 as soon as `LeaderFresh` turns false.** The reason of 0106 decision 2: every member passes the freshness period during an election, and the whole entry pool is taken out.
- **readyz and business keep their own leader sources, and only the two windows are aligned.** Each source is cleared at its own time (the node verdict by role records and the local query, the observation refreshed by `FindLeader`), so aligned numbers drift apart again with the next change; GWKS-906 is exactly the node verdict being cleared again after the observation went stale.

## Trade-offs and Cost (at 1000 Nodes / 3000 Instances)

- Leader observation goes from one per generation, plus one per authenticated healthz, plus one per scheduling transaction, to one per process (500 ms); the request path no longer calls `FindLeader`.
- The new periodic work does not depend on the number of nodes or requests: two `cpu.stat` reads every 1 s and one `statfs` every 10 s per member.
- Session checks leave the writer queue, so every authenticated request waits for the writer slot once less; read-only transactions share the 4 connections with writes, and writes still have one slot.
- Cost: minority members and members that have just started leave the entry sooner; a follower whose process has just started is not ready until it first observes a leader (usually under 1 s).

## Verification

- **Pure functions** (untagged): a table of `Ready`, `Decide` and `MemberAnswers` over the values of every snapshot field; the invariants "when `Ready` is true, `Decide` does not refuse, except in the places listed above" and "the window in which readyz answers 200 while business answers `no_known_leader` is no longer than H".
- **Outer-chain contract test** (tagged): readyz, the gate, healthz and forwarding driven by the same set of snapshots, asserting status, `X-Gpuworks-Refusal`, `Retry-After` and body cell by cell.
- **Cases with the real helper** (tagged, failing on master first):
  - kill -9 of the leader: once the new leader's own node is elected, requests on it that are searching for a leader connect within one retry, without waiting for the client's backoff (GWKS-927, second path);
  - a write transaction holding the writer slot for long: an authenticated log search and the MCP tools list answer within 1 s (GWKS-1029, GWKS-1026);
  - a minority member: the authenticated healthz answers within 1 s (GWKS-963);
  - a follower rebuilding its business generation: the observation is kept and readyz does not turn 503 because of the rebuild; a process that has just started and observed no leader answers readyz 503 (GWKS-960);
  - the route not serving yet at activation: the reopening does not end before the first counted probe (GWKS-971).
- **Unit**: a request admitted before the close does not end the run of refusals when it completes (GWKS-897); headroom sampling (injected `statfs` and snapshot file) levels and hysteresis; the starvation judgement from `cpu.stat` reads (injected file); the handover's target judgement for the three triggers, the maintenance phase and the three results; `RLIMIT_CORE` read back as 0 from `/proc/<pid>/limits` of this process and of the child.
- **Expected changes**: the exact unit-text test of `selfinstall` (`TestRenderUnitSupplementaryGroupsGolden`) gains a `LimitCORE=0` line, following decision 5. No other existing assertion is loosened.
- At least one mutant per behavioural fix, run in a separate workspace, failing first.
- Real hosts: the scenarios above are retested with the reproduction steps of the original tickets.

## Implementation

Mostly one commit per ticket:
1. The `memberstate` package, the owner and publication by each producer, the old judgements unchanged, the contract tests running against the pure functions;
2. Readers switched to the snapshot one by one, the per-generation observation and each reader's own judgement deleted (GWKS-906, 960, 963, 971, 897, the GWKS-951 log);
3. Session checks and the leader search following the node role (GWKS-1029, this part of GWKS-927);
4. The general handover and headroom (GWKS-829), CPU starvation (GWKS-827);
5. Core files (GWKS-1023).

The activation and close code of the business generation (the split between the member management plane and the business plane happens elsewhere) is not changed by this ADR; the owner only needs a generation to be published once through the gate when it is installed and withdrawn.

## Open

- Whether two of three members starving at once is within the expectation of E15. Proposal: it is not; the expectation covers one member only, and the matrix records windows with two starved members as outside the definition. Needs the product owner's confirmation.
- ADR 0147's hold bound covers only writer admission and `BEGIN`. What was held in the first path of GWKS-927 (reads already sent while the helper was paused), in GWKS-1029 and in GWKS-1026 were reads; a read cut short has run nothing. The proposal is that 0147 extend the same bound to a read's waits before it starts (the leader search when connecting, taking a connection); that is for 0147 to decide.

## Consequences

- "Can it serve" has one answer; a new feature no longer adds a poll or a time limit.
- When readyz says ready, business is served or forwarded to a reachable leader; the only exceptions are the ones 0109 lists, each with a bound.
- A leader gives up its leadership when its disk is nearly full or its CPU is starved, provided a healthy member is there to take it.

<!-- translation-source-sha256: e03876fb3690f90ff09952b25b83c05bee4f87b59c59f9cfd1809111de69b27a # ADR 0146: Whether a Member Can Serve Is Answered by One Snapshot Only: readyz, Business Admission and the Member's Health Answers Are All Derived from One Owner of the Serving State -->

<!-- translation-source-sha256: cf62e650ebb8db227aa37efbf01e9751080b54bceffec1a9a0122e6e02db24aa ## Background -->

<!-- translation-source-sha256: 606da12a873cfca0fbbdfc7696bea7b1e1b9d08de15091e144b061fc4447380c ## Decision -->

<!-- translation-source-sha256: 359b55e04568fa584fa3e45b66b5ce999990e8c2cdf345d45df33be27a39dd7b ### Enterprise follow-ups (not in this repository) -->

<!-- translation-source-sha256: 20cd6bb4c1ba7591aa6b3daf57b8cc66eef627e66a7834189e339bb2ce769377 ### Tickets resolved and not resolved -->

<!-- translation-source-sha256: cfd3c52da9d6bfd1058d03e15bdcf4fd4bea3360d8f33e96cf4e1036a1d6b17f ### Decisions reversed or revised -->

<!-- translation-source-sha256: 71ef98519f17c79c7ffdfa289c43a93f455f8b7b78f99a9dcc5540d0e0d4ff2a ### What business code no longer needs to know -->

<!-- translation-source-sha256: 0501dd624ec4f6454856730c98aab0b1bd3c246b099eee4c4270b291d42c99a0 ## Rejected alternatives -->

<!-- translation-source-sha256: 8a3a1930472e8fb28e5524f161cac07d0988a5f03d8754379ee7d5001ca7f754 ## Trade-offs and Cost (at 1000 Nodes / 3000 Instances) -->

<!-- translation-source-sha256: f44535e8cf4742e167505c24ec133474b177e9c4c1349b83150ac8cfeb7da8ac ## Verification -->

<!-- translation-source-sha256: 9460842e92022c4e7216f0077c718944557b59d877f3b2124a40c5c756e9a78f ## Implementation -->

<!-- translation-source-sha256: ea62ee2bbc146545b01b43029c1d2d27dc1d27e8937e4bc82e9c0a39717fdb80 ## Open -->

<!-- translation-source-sha256: 39ae84f47e0ffdc4559fee464f3ef8083d84ceb2528ffaf3e2602c5f79fd9049 ## Consequences -->
