# ADR 0145: Single-host Mooncake NVLink uses a GPU group exclusive to the deployment

Date: 2026-12-09 · Status: Accepted

## Context

NVIDIA SGLang Mooncake CUDA IPC needs each P/D container to open the other role's GPU buffers. On H20 this failed when each role received only its own compute GPU. Granting both containers the group's devices and limiting each role's compute view enabled handoff.

## Decision

1. The scheduler selects disjoint whole compute GPUs for P and D in one reported NVLink clique. Both containers can access the deployment's exclusive group. `CUDA_VISIBLE_DEVICES` selects each role's compute devices. The runtime grant isolates workloads. The instance launch snapshot records card identities.
2. The instance write transaction checks claims on the node across all tenants. The first instance reserves the group as soon as it is written. This mode is incompatible with Slurm, external card allocation, shared GPU memory, and sleeping. Ordinary instances follow their existing lifecycle and sleep claims, so old ordinary failed rows cannot hold a new group indefinitely.
3. A terminal NVLink instance retains its grant until the agent confirms stop and cleanup. A disconnected node retains the grant, and the server replays cleanup on reconnect. The last holder's confirmation releases the group. `gpu_cleanup_confirmed` records explicit confirmation, and the partial index uses `nvlink_grant_active` when the launch snapshot contains a group whose cleanup is unconfirmed.
4. The server sends `nvlink_cards` only to agents advertising `launch.nvlink_group`. Older agents can still run other modes. The capability and launch field follow the N−2 compatibility window in [ADR 0122](0122-compat-code-support-window.md).
5. NVLink mode requires the host IPC and PID namespaces. The [ADR 0129](0129-container-host-access-refused-by-default.md) security setting governs both, and evaluation reports them separately.
6. A disconnected node retains its grants. Explicit removal retires only the grants on nodes accepted for deletion in the same transaction. Deleting a deployment alone still requires teardown confirmation. Isolate a retired host before reusing its cards.

On 2026-12-15 the maintainer [approved a conservative first version in PR #320](https://github.com/flitai-io/gpuworks/pull/320#issuecomment-7727342683). Host PID and IPC require the global `container_host_access` setting for creation and cloning. Unchanged edits retain a warning. The built-in NVLink profile cannot start with the default setting. Enabling it also permits unrelated workloads to request privileged access and host mounts. On 2026-12-18, a Docker deployment on two H20 GPUs ran one prefill worker and one decode worker. Both used the NVLink transport. Before and after a restart, streaming and non-streaming answers matched on four prompts. The agent released both GPUs after shutdown. [ADR 0146](0146-deployment-scoped-nvlink-namespaces.md) proposes a narrower boundary.

<!-- translation-source-sha256: f02cae4efa36e5fdcb291c54ca36d934e266083095d5675691660eabc219921f # ADR 0145: Single-host Mooncake NVLink uses a GPU group exclusive to the deployment -->

<!-- translation-source-sha256: 0c0b6788a464bb0bdc5ff9b8b7162c52c3975b85ac6055827351b987b030dfc8 ## Context -->

<!-- translation-source-sha256: 52d5a6695a6467e03540a1fdf5e0b761b3495e0ab547c109b9e3430fad10ce40 ## Decision -->
