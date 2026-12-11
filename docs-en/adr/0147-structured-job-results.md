# ADR 0147: Structured Job Results: One Bounded Result File, Kept in Typed Tables; the Exit Code Stays the Verdict

Date: 2026-12-02 · Status: Accepted; supplements [ADR 0142](0142-job-runs-hold-cards-through-their-own-rows.md) and [ADR 0143](0143-job-runs-over-several-nodes.md)

## Context

The job runs of ADR 0142 record only an exit code and logs; the app's own page shows the results. Yet the questions an app such as the acceptance tests answers have the platform's shape: which machine, which card, which check did not pass; the console's node page wants each card's latest acceptance verdict, and an administrator wants the bandwidth at a glance in the run list. Having the platform parse each app's own results (what ADR 0003 removed) will not do, nor will letting apps keep arbitrary JSON on the platform (the storage rules forbid catch-all pockets). The format: [Result file](../reference/app-format.md#结果文件).

## Decision

1. **The contract is one bounded result file.** The agent binds a directory of each run's (each rank's, over several nodes) own into the container and sets `GPUWORKS_RESULT_FILE`; before it exits the job may write schema 1: a verdict (`pass`, `warn`, `fail`), a headline (an `{en, zh}` label, a value, a unit), and at most 256 checks (an `id`, one of the five check statuses, an `entity` (the node, a card by its **host** index, or a link), an UPPER_SNAKE code of the app's with at most 16 string parameters, at most 16 measured values, an `{en, zh}` title). The file is at most 64 KiB, strings at most 256 bytes, unknown keys refused. The JSON Schema is `docs/reference/app-result.schema.json`, held equal to the parser by tests.
2. **The agent reads and bounds; the server checks.** Once the container exited the agent reads the file (a regular file only, no symbolic link followed; above 64 KiB it reports only `too_large`) and sends it with the final status; the server checks it with `appspec.ParseResult` and stores it, in the transaction that ends the rank, in typed tables: `app_job_run_results` (one row per rank: the verdict, the headline's label, value and unit, whether it agrees with the exit code, or why the file was refused and where), `app_job_run_checks` (one row per check: its sequence, `id`, status, entity kind, card index, code and title) and `app_job_run_check_values` (parameters and measured values). There is no JSON column; results are deleted with their run and kept as long as it is.
3. **The exit code stays the verdict.** The file only explains. A verdict that disagrees with the exit code (exit 0 with `fail`, or another code with `pass` or `warn`) is kept as reported and flagged `consistent: false`. A file that does not pass leaves the run ending by its exit code, with an `APP_JOB_RESULT_INVALID` warning (the reason and the field at fault).
4. **The shapes read back.** Reading a run carries each rank's full result; a run over several nodes has as its `result` the worst verdict of its ranks with rank 0's headline. A listing carries only the verdict and the headline, read for all its runs in one query by run ID, with no per-row query. The node read model `GET /api/v1/nodes/{uuid}/job-results` gives, by card, the checks of the newest run that reported any about it, walking the `(node_id, created_at)` index with a bounded read.
5. **Apps report host card numbers.** The platform sets `GPUWORKS_GPU_INDEXES` (the host indexes, in the order the container sees its cards) and `GPUWORKS_NODE_NAME` in a job, so the card numbers an app reports are the console's.

## Trade-offs

- **Typed tables, not the file as written.** The platform queries checks by card and node, which a JSON column cannot serve and the storage rules forbid; the cost is a migration for a format change. The schema carries a version, and a new version is a new reading.
- **The exit code decides, the result explains.** A badly written result file cannot turn a successful run into a failure or make a failure look like a pass; the cost is that the two can disagree, so the disagreement is kept and flagged.
- **Strict and bounded.** Unknown keys are refused and sizes and counts bounded, so apps do not use the platform as storage for anything; the cost is that apps write to the schema.
- **The agent does not parse.** Checking happens in one place, the server, and the agent's releases do not depend on the format; the cost is that a file that does not pass still travels to the server (at most 64 KiB).

## Consequences

- The job run DTO gains `result`, `result_warnings` and each rank's `result`; the node page can show each card's latest acceptance verdict.
- A job that writes no result file works as before; the platform does not require one.

<!-- translation-source-sha256: a9d9edc17aed5580353f7806cc8268aacd5c47180a839b73b3edeafec9feabe4 # ADR 0147: Structured Job Results: One Bounded Result File, Kept in Typed Tables; the Exit Code Stays the Verdict -->

<!-- translation-source-sha256: 8571a01f69150da57644c8cffab417f499e7a91389bce58b3ecab4c875a4012c ## Context -->

<!-- translation-source-sha256: 16ca5866205ebbe2281025b4b67797ea7eb24bb09fe7ed0819c9ab69e26f6b76 ## Decision -->

<!-- translation-source-sha256: c5042eb099870a6cc73a5eba682acc9676a4d0154a9396b99572c9f30bea3760 ## Trade-offs -->

<!-- translation-source-sha256: fe28f7c344da4be440b8b6df0c6fa77b7632cb7b6f991bcbdeb7cfd78447ff6d ## Consequences -->
