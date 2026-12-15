# ADR 0146: Share PID and IPC namespaces within one NVLink deployment

Date: 2026-12-15 · Status: Proposed

## Context

[ADR 0145](0145-nvlink-pd-exclusive-gpu-grants.md) permits host PID and IPC through a global policy. Only the local prefill and decode workers need to share these namespaces.

## Proposal

An agent with a new negotiated capability would create a dedicated infrastructure container with private PID and shareable IPC for each tenant, deployment, node and launch generation. Give it no GPU, host mounts or host privileges. Join both workers to its immutable container ID with `--ipc=container:<id>` and `--pid=container:<id>`. Keep the exclusive GPU reservation and per-role compute masks. A worker restart must not destroy its peer’s namespaces.

The agent must verify ownership and generation before each join. Reject overrides and unsupported runtimes. Never fall back to host namespaces. If the anchor exits, drain both workers before creating a new generation. Reconcile after an agent restart and remove the anchor only after both workers exit. Confirm cleanup before releasing the GPU group.

## Acceptance

With host access disabled, verify H20 streaming, worker restarts and anchor loss. Check that a second tenant cannot join, that host processes are invisible and that no orphaned anchor or premature GPU release survives a failed launch. Existing deployments retain their original policy until explicitly recreated.

<!-- translation-source-sha256: d84e4c9b7c740d16d9d345994258f5c3d2067e337c8dbce00e7f035cf9f03c55 # ADR 0146: Share PID and IPC namespaces within one NVLink deployment -->

<!-- translation-source-sha256: 6795fbfc11dad8e0a2e9b2c33649d891964029aeb188194719f14767324d94a0 ## Context -->

<!-- translation-source-sha256: a096a87baa57bb4b8137e19014708a7021c90a84664d9c2604d824b4ec42dbd4 ## Proposal -->

<!-- translation-source-sha256: 2f981f7682391cc0ce93e123c49d18d95a5faa29c6b3dc59d10b3cd9ebe30231 ## Acceptance -->
