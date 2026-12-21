# ADR 0132: The server decides model directory registration from the facts the agent reports; force passes everything but a refusal list, the findings it goes past are only logged, a registered directory is checked again before deletion, and `model.register_path` is not kept

Date: 2026-12-07 · Status: proposed (GWKS-199)

## Context

A model directory already on a node is registered through three entry points: `POST /api/v1/models/local`, `POST /api/v1/models/{id}/register-path`, and `POST /api/v1/storages/{id}/import` for shared storage. Until now the agent's `model.register_path` both checked and decided in one call: when it recognized exactly one complete model entry, the directory was readable and no download was unfinished, it returned the path, size and metadata; otherwise it returned an English error. For older agents without it, the server had a fallback that read `config.json` and the README through `fs.read_file`.

GWKS-199 hit a directory the recognition rules misjudge: GPUWorks has no validation contract for the component classes of a pipeline such as Qwen-Image, so an intact directory could not be registered, and the operator had no way around it. The recognition rules keep changing, and each misjudgment would wait for a new release before the directory could be registered.

Meanwhile, a registered directory is removed whole on deletion (the agent's `rpcModelEvict`, or `storage.remove` on shared storage); the deletion code does not tell a directory GPUWorks downloaded from one an operator registered.

## Decision

1. **The agent only reports facts.** The new RPC `model.inspect_dir` returns `modelmetadata.DirInspection`: the path, size, recognition report and every finding (`check`, `path`, `detail`). It answers even when the directory's content has problems, and returns an error only when the directory cannot be inspected (missing, not a directory, outside the given storage).
2. **The server decides.** All three entry points decide through `admitModelDir`: without `force` only a complete directory is registered (exactly one complete model entry, not empty, no unfinished download); otherwise it returns `MODEL_DIRECTORY_REJECTED`, whose `findings` param lists every finding and whose `forceable` says whether retrying with `force` would register it. The console offers forced registration only when `forceable` is true.
3. **Force passes everything but a refusal list.** With `force`, only the checks `forceRefuses` lists still refuse: an empty directory (`empty_model_directory`) and an unfinished download (`unfinished_download`). Every other finding, including a check this release does not know, passes as a warning. A check joins the list only when the operator can clear it in the directory without GPUWorks changing (deleting a leftover `.part`), or when registering past it can never make sense (no bytes in the directory).
4. **The findings gone past are not stored.** They come back with the registration (`registration_findings`), and the server log records a warning with the node, path and checks gone past. A registration that goes past findings does not rewrite the model's existing metadata. For a complete directory, `force` changes nothing.
5. **A registered or imported directory is checked again before deletion.** Both deletion entry points (`DELETE /api/v1/models/{id}/nodes/{uuid}` and `DELETE /api/v1/models/{id}/storages/{storage_id}`) first call `model.inspect_dir` on a registered or imported directory still on disk: when it is still one complete model it is deleted as before; when it is not, only the record is deleted, the files are kept and the response carries `files_kept: true`; when the directory is no longer there (the agent answers `PATH_NOT_FOUND`), only the record is deleted; when the check fails, the response is 409 and nothing is deleted. A directory GPUWorks wrote itself (download, copy, cache) is not checked. On a shared storage the check and the removal go through the same online writer that can inspect. An older agent without `model.inspect_dir` cannot tell whose directory it is, so when the node, or every writer of the shared storage, runs an older agent the response is 409 `AGENT_UPGRADE_REQUIRED` and nothing is deleted: a shared-storage import and its deletion may go through different nodes, and an agent may be rolled back, so "an older agent can never have accepted a forced registration" does not hold.
6. **`model.register_path` is not kept.** A new server meeting an older agent asks for an upgrade with `AGENT_UPGRADE_REQUIRED` instead of falling back to reading files. A new agent no longer answers `model.register_path`.
7. **Check directory ownership first.** On one node or within one shared storage, model paths must be disjoint and outside `.gpuworks`. This applies to transfers, caches and registration. Even with `force`, only recognition findings can be bypassed. Check deployment references before deletion. For a legacy registration or import that overlaps another record or occupies a reserved directory, drop that registration alone, skip inspection and removal RPCs and return `files_kept: true`. A conflicting managed copy returns 409 with both files and records intact. Unregister the overlapping directory and verify ownership before retrying. For two managed copies, back up the files, verify the paths and remove the stale model record first. Withdrawing a cache task alone does not remove files.

## Trade-offs

- **A refusal list, not an allow list**: force exists for the recognition rules being wrong. An allow list would take a code change and a release for each new misjudgment, which defeats the point of a workaround. The cost is that a directory really missing files (such as a shard its index lists) can be forced too; what is missing is listed as a warning, and the engine reports the error at deployment.
- **Deciding on the server**: the recognition rules change often, and on the server only one place has to be upgraded; the facts the agent reports (which files exist, what was recognized) are more stable than the rules. The cost is one more RPC, and registration requiring an agent upgrade.
- **Findings not stored**: under "add persisted facts with care", the findings gone past live only in the response and the log. Showing them on the model detail for good is a separate decision.
- **Ownership boundaries.** Decision 5 still applies to exclusive directories. Unregistered descendants are invisible to the ownership check. Files added between inspection and removal can still be removed. Paths are normalized against node storage roots without resolving symlinks or mount aliases.
- **Not keeping `model.register_path` under [ADR 0122](0122-compat-code-support-window.md)**: only a server older than the agent calls it. [Upgrade and compatibility](../how-to/upgrade-and-compatibility.md#版本不一致时会怎样) asks to upgrade the server first for "old server + new agent", the compute node page marks an agent newer than the server as "Pending alignment", and the console's agent upgrade targets the server's version. Keeping it would keep the old single-entry decision in the agent, a second copy of the registration rule there, which is exactly what decisions 1 and 2 remove. ADR 0122 is still proposed, and its registry file and check are not implemented yet. The cost is that during a server rollback, the old server's registrations on new agents fail with "unknown method" until the agents align.

## Verification

- `TestAdmissionByMode`: the decision for one set of directories in both modes, including a check this release does not know; `forceable` agrees with the decision under `force`.
- `TestForceRefusesWhatItsListNames`: adding one item to `forceRefuses` is enough for a forced registration to refuse it.
- `TestEntryPointsAdmitThroughTheDirectoryCheck`: all three entry points inspect once and register or refuse by the same decision, writing no record on refusal.
- `TestForcedRegistrationKeepsExistingMetadata`: a registration going past findings does not rewrite existing metadata.
- `TestInspectingWithAnOlderAgentAsksForAnUpgrade`: an older agent gets `AGENT_UPGRADE_REQUIRED`.
- Deletion: a registered or imported directory that inspects incomplete gets no deletion RPC, its record is deleted and `files_kept` is true; a complete one is deleted as before; a downloaded directory is not checked; an older agent's is deleted as before; a failed check returns 409 and keeps the record.
- `TestForceRegistrationThroughRealAgent` (real agent): forced registration and refusal; after forcing a parent directory holding two models and deleting it, the directory and its files are still there.
- `TestDeletingOverlappingModelDirectoriesDoesNotCallAgent` and `TestModelDirectoryCacheRemovalAndUpsert` cover unregistering, managed copies and cache deletion retries.

<!-- translation-source-sha256: 53f138992f20d96f1585ff5187e40b8e7f904876dd4441f8d55d89fd99cda791 # ADR 0132: The server decides model directory registration from the facts the agent reports; force passes everything but a refusal list, the findings it goes past are only logged, a registered directory is checked again before deletion, and `model.register_path` is not kept -->

<!-- translation-source-sha256: 05d1a9e9474efc38c203e82f8f0197b1bd93a96763804f02782ebc08e7955c6f ## Context -->

<!-- translation-source-sha256: ecb9be342b34cdbb66deb93a6328b0fbbb094e27e1095dc1db732ab7a09bda02 ## Decision -->

<!-- translation-source-sha256: 5dc06eac2295356940c390d0a6a2d27535a7d6db60dad34531db93c8317ef0c9 ## Trade-offs -->

<!-- translation-source-sha256: bde1725d2a9ee83afbce3d3cc1a956675999bb8243a518d9c91374e4af116255 ## Verification -->
