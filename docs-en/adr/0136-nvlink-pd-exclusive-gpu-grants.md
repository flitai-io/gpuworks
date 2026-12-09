# ADR 0136: Single-host Mooncake NVLink uses a GPU group exclusive to the deployment

Date: 2026-12-09 · Status: Proposed

## Context

NVIDIA SGLang Mooncake CUDA IPC needs each P/D container to open the other role's GPU buffers. On H20 this failed when each role received only its own compute GPU. Granting both containers the group's devices and limiting each role's compute view enabled handoff.

## Decision

1. The scheduler selects disjoint whole compute GPUs for P and D in one reported NVLink clique. Both containers can access the deployment's exclusive group. `CUDA_VISIBLE_DEVICES` selects each role's compute devices. The runtime grant isolates workloads. The instance launch snapshot records card identities.
2. The instance write transaction checks claims on the node across all tenants. The first instance reserves the group as soon as it is written. This mode is incompatible with Slurm, external card allocation, shared GPU memory, and sleeping. Ordinary instances follow their existing lifecycle and sleep claims, so old ordinary failed rows cannot hold a new group indefinitely.
3. A terminal NVLink instance retains its grant until the agent confirms stop and cleanup. A disconnected node retains the grant, and the server replays cleanup on reconnect. The last holder's confirmation releases the group. `gpu_cleanup_confirmed` records explicit confirmation, and the partial index uses `nvlink_grant_active` when the launch snapshot contains a group whose cleanup is unconfirmed.
4. The server sends `nvlink_cards` only to agents advertising `launch.nvlink_group`. Older agents can still run other modes. The capability and launch field follow the N−2 compatibility window in [ADR 0122](0122-compat-code-support-window.md).
5. NVLink mode requires the host IPC and PID namespaces. The [ADR 0129](0129-container-host-access-refused-by-default.md) security setting governs both, and evaluation reports them separately. Cross-host RDMA uses the host RDMA compute network without sharing GPU groups.

<!-- translation-source-sha256: d0da6e14d1a6c5bada7ea25b1950f9a3e72ab0bfd415a871af96b68b1e7648df # ADR 0136: Single-host Mooncake NVLink uses a GPU group exclusive to the deployment -->

<!-- translation-source-sha256: 0c0b6788a464bb0bdc5ff9b8b7162c52c3975b85ac6055827351b987b030dfc8 ## Context -->

<!-- translation-source-sha256: 227a14b5fe40bf93ebd9a8779dd0dbb99527da5a744c7701da7d390d549f2d56 ## Decision -->
