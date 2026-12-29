# ADR 0132: The server decides model directory registration from the facts the agent reports; force passes everything but a refusal list, the findings it goes past are only logged, a registered directory is checked again before deletion, and `model.register_path` is not kept

Date: 2026-12-07 · Status: proposed (GWKS-199) · Revised 2026-12-25 to distinguish registration from deletion · Added format recognition principles on 2026-12-27

## Context

A model directory already on a node is registered through three entry points: `POST /api/v1/models/local`, `POST /api/v1/models/{id}/register-path`, and `POST /api/v1/storages/{id}/import` for shared storage. Until now the agent's `model.register_path` both checked and decided in one call: when it recognized exactly one complete model entry, the directory was readable and no download was unfinished, it returned the path, size and metadata; otherwise it returned an English error. For older agents without it, the server had a fallback that read `config.json` and the README through `fs.read_file`.

GWKS-199 hit a directory the recognition rules misjudge: GPUWorks has no validation contract for the component classes of a pipeline such as Qwen-Image, so an intact directory could not be registered, and the operator had no way around it. The recognition rules keep changing, and each misjudgment would wait for a new release before the directory could be registered.

Meanwhile, a registered directory is removed whole on deletion (the agent's `rpcModelEvict`, or `storage.remove` on shared storage); the deletion code does not tell a directory GPUWorks downloaded from one an operator registered.

## Decision

1. **The agent only reports facts.** The new RPC `model.inspect_dir` returns `modelmetadata.DirInspection`: the path, size, recognition report and every finding (`check`, `path`, `detail`). It answers even when the directory's content has problems, and returns an error only when the directory cannot be inspected (missing, not a directory, outside the given storage).
2. **The server decides.** All three entry points use `admitModelDir` and the rules below. A refusal returns `MODEL_DIRECTORY_REJECTED` with the findings in `findings`. The console offers forced registration only when `forceable` is true.
3. **Force passes everything but a refusal list.** With `force`, only the checks `forceRefuses` lists still refuse: an empty directory (`empty_model_directory`), an unfinished download (`unfinished_download`), and a known component of another model (`model_component`). Every other finding, including a check this release does not know, passes as a warning. A check joins the list only when the operator can clear it in the directory without GPUWorks changing (deleting a leftover `.part`), when registering past it can never make sense (no bytes in the directory), or when another model already owns that directory.
4. **The findings gone past are not stored.** They come back with the registration (`registration_findings`), and the server log records a warning with the node, path and checks gone past. A registration that goes past findings does not rewrite the model's existing metadata. For a complete directory, `force` changes nothing. If all declared files are present and the only finding is `unknown_task`, registration refreshes metadata in either mode.
5. **A registered or imported directory is checked again before deletion.** Both deletion entry points (`DELETE /api/v1/models/{id}/nodes/{uuid}` and `DELETE /api/v1/models/{id}/storages/{storage_id}`) first call `model.inspect_dir` on a registered or imported directory still on disk: when it is still one complete model it is deleted as before; when it is not, only the record is deleted, the files are kept and the response carries `files_kept: true`; when the directory is no longer there (the agent answers `PATH_NOT_FOUND`), only the record is deleted; when the check fails, the response is 409 and nothing is deleted. A directory GPUWorks wrote itself (download, copy, cache) is not checked. A local check retains parent model context within the selected storage root. On a shared storage the check and the removal go through the same online writer that can inspect. An older agent without `model.inspect_dir` cannot tell whose directory it is, so when the node, or every writer of the shared storage, runs an older agent the response is 409 `AGENT_UPGRADE_REQUIRED` and nothing is deleted: a shared-storage import and its deletion may go through different nodes, and an agent may be rolled back, so "an older agent can never have accepted a forced registration" does not hold.
6. **Upgrade guidance.** If the agent lacks `model.inspect_dir`, the server returns `AGENT_UPGRADE_REQUIRED` without falling back to `model.register_path` or individual file reads. An agent that supports declaration checks reports `checks_component_declarations` alongside its findings even if parsing fails. Without this capability, an older agent may report only unverified components or inferred missing files, or fail to identify an entry because it could not read the pipeline manifest. When a manual override is available, the server adds `agent_upgrade_recommended` to the ordinary refusal and preserves the original findings and the override. The capability alone does not establish that the files are present.

### Recognize new layouts, limit refusals, and keep a manual override

Registration records a model's location. The inference engine decides whether it can run when it loads the model. Registration and storage scans use the same file checks. The table assumes a readable path within the permitted scope. When several rows apply, the most restrictive one wins.

| Finding | Registration decision |
|---|---|
| One independent model entry with its declared files present | Register normally |
| Unknown Python component class | Check the component directory and weight index. The class name alone does not block registration |
| New file layout | Register normally when an entry is identifiable and its declared dependencies are present |
| Only files inferred from a class by GPUWorks are missing | Register normally |
| A declared component directory is missing or empty, or an indexed shard is missing | Report the missing path and allow forced registration |
| No entry or multiple entries | Ask the operator to check the selected directory and allow forced registration |
| Empty directory, unfinished download, or a component owned solely by another model | Always refuse |

Stateless components such as Sentence Transformers’ `Normalize` need no files. A scan marks a native Wan2.2 model incomplete if an expert directory contains only configuration. Forced registration remains available. Expert data may use other filenames or reside in subdirectories.

For example, the agent must still read a Qwen-Image encoder's weight index even when its class has no matching rule. An unrelated weight file cannot satisfy an indexed shard. Numeric arrays used as pipeline settings do not define components. An explicit local `subfolder` determines where to check the component and which directory the pipeline owns. When `pretrained_model_name_or_path` matches the local owner and model name or the Hub cache repository ID, the agent checks the local subfolder. A local directory with the same name cannot satisfy a dependency on another repository. When exports coexist, prefer the component library’s standard index, then its variant index. The component library’s loose weights take precedence over indexes from other libraries. Optimizer and adapter indexes do not identify component weights.

**Keep the deletion threshold.** When only the declared files can be verified, the agent retains `incomplete` and reports `declared_files_present` as positive evidence. An absent field provides no such evidence. Registration can accept these entries. Deletion still rechecks `Complete()` and keeps the directory and files when it cannot establish full completeness.

### Two principles for adding weight formats

1. **Keep format-specific decisions out of the shared parser.** Register each format through a `Rule`. Rules report entries, component ownership, files and findings. The parser merges entries, excludes dependent components, then reads metadata and infers tasks. Each new format keeps its own decisions in its rule.
2. **Use the format contract and files on disk.** A particular publisher's repository name, shard count, filenames or directory names cannot establish the layout on their own. Report missing shards when a header or index establishes that they are missing. Where evidence is insufficient, keep the result unknown and preserve the existing manual override.

For example, the DSW rule reads headers in the current directory or its immediate children. It uses the model, source, rank and group size to identify a set of weights. Grouping immediate children requires at least two valid shards with distinct ranks and the same model, source and group size. A single partial download stays in its own directory and can be registered with force. A naming pattern may suggest a missing file's location but cannot establish ownership on its own. Recognizing a group does not verify every auxiliary file the engine needs or change per-rank deployment under [ADR 0076](0076-rank-scoped-weights.md).

The shared parser reads an entry's optional relative `FallbackConfig` path only when the root has no `config.json` and exactly one entry remains. DSW supplies this path only when the shard directories contain a single configuration. A model can still register without a configuration. Its capabilities stay unknown when task evidence is missing.

## Trade-offs

- **A refusal list, not an allow list**: force exists for the recognition rules being wrong. An allow list would take a code change and a release for each new misjudgment, which defeats the point of a workaround. The cost is that a directory really missing files (such as a shard its index lists) can be forced too; what is missing is listed as a warning, and the engine reports the error at deployment.
- **Registration trade-off.** The engine may still find an undeclared vocabulary missing or reject a layout at load time. We accept that risk so a new component need not wait for a GPUWorks release. The server owns registration policy. Collecting new file evidence also requires an agent upgrade.
- **Findings not stored**: under "add persisted facts with care", the findings gone past live only in the response and the log. Showing them on the model detail for good is a separate decision.
- **Checking again before deletion, rather than only unregistering every registered directory**: deleting an ordinarily registered complete model behaves as before. The cost is one more RPC when deleting a registered directory, and GPUWorks never removes a parent directory registered with force; the operator cleans it up. Boundary: a parent directory with one model's files directly at its root and other models in subdirectories inspects as complete and is still deleted whole; such a directory can be registered without `force` too, this predates the decision, and ownership and overlap between directories are handled separately. A parent directory holding models only in subdirectories (one or several) and an HF cache root inspect as incomplete, and their files are kept. The check and the removal are two RPCs; content put into the directory in between is removed with it. Another cost: while a node still runs an older agent, the files of a registered or imported directory cannot be deleted until its agent is upgraded.
- **Not keeping `model.register_path` under [ADR 0122](0122-compat-code-support-window.md)**: only a server older than the agent calls it. [Upgrade and compatibility](../how-to/upgrade-and-compatibility.md#版本不一致时会怎样) asks to upgrade the server first for "old server + new agent", the compute node page marks an agent newer than the server as "Pending alignment", and the console's agent upgrade targets the server's version. Keeping it would keep the old single-entry decision in the agent, a second copy of the registration rule there, which is exactly what decisions 1 and 2 remove. Compatibility handling for older agents follows the registry and support window checks in the accepted ADR 0122. The cost is that during a server rollback, the old server's registrations on new agents fail with "unknown method" until the agents align.

## Verification

- `TestEntryFallbackConfig` covers root configuration precedence, ambiguous entries, component filtering, path scope and diagnostic sources.
- `TestDSWScanAndOwnership`, `TestDSWGroupEvidence` and `TestDSWMissingRank` cover renamed weights, flat and split layouts, conflicting and missing shards, and component ownership.
- `TestAdmissionByMode`: the decision for one set of directories in both modes, including a check this release does not know; `forceable` agrees with the decision under `force`.
- `TestForceRefusesWhatItsListNames`: adding one item to `forceRefuses` is enough for a forced registration to refuse it.
- `TestEntryPointsAdmitThroughTheDirectoryCheck`: all three entry points inspect once and register or refuse by the same decision, writing no record on refusal.
- `TestForcedRegistrationKeepsExistingMetadata`: a registration going past findings does not rewrite existing metadata.
- `TestInspectingWithAnOlderAgentAsksForAnUpgrade` covers agents without the inspection RPC. `TestAdmissionOldPipelineReport` and `TestInspectDirDeclarationWire` cover older responses, upgrade guidance, forced registration and omitted fields.
- `TestManifestRegistrationAndRemoval`, `TestScanManifestDeclarations`, and `TestDirectoryRemovalRechecksOperatorFilesBeforeDeleting` cover ordinary registration, scanning, missing shards, and deletion safeguards. A failed inspection preserves both the record and files.
- `TestForceRegistrationThroughRealAgent` (real agent): forced registration and refusal; after forcing a parent directory holding two models and deleting it, the directory and its files are still there.

<!-- translation-source-sha256: 6f2f061f396cfa688c826a05fcedef77c8077f2ed07064dff18634ee0d509c36 # ADR 0132: The server decides model directory registration from the facts the agent reports; force passes everything but a refusal list, the findings it goes past are only logged, a registered directory is checked again before deletion, and `model.register_path` is not kept -->

<!-- translation-source-sha256: 05d1a9e9474efc38c203e82f8f0197b1bd93a96763804f02782ebc08e7955c6f ## Context -->

<!-- translation-source-sha256: e582cbcf61c7468b42413d658401fb1fb851391eb9a7291761ae152634f560ad ## Decision -->

<!-- translation-source-sha256: 71ba05f3173756b1c215aebf9cde28a1fb79e665f2025c28f86636bf27d8d347 ### Recognize new layouts, limit refusals, and keep a manual override -->

<!-- translation-source-sha256: b67eedd69d932b8941fcb28e7b165667edcbc5ca48be933f14d93a9da420c6e3 ### Two principles for adding weight formats -->

<!-- translation-source-sha256: 8aaee15fb528b96050a475df55e0223431eecb549e025886169c839959daf982 ## Trade-offs -->

<!-- translation-source-sha256: 02c199838055196c06fbc089987158efcee866625d558d680a7656c27556d411 ## Verification -->
