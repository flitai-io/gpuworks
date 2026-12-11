# ADR 0146: An Administrator Grants an App's Permissions Item by Item; Apps Manage Their Own Instance's Job Runs Through the Platform API

Date: 2026-12-02 · Status: Accepted; revises [ADR 0140](0140-apps-as-installed-compose-files.md) items 1 and 4, supplements [ADR 0142](0142-job-runs-hold-cards-through-their-own-rows.md) and [ADR 0144](0144-apps-call-apps-through-the-platform.md)

## Context

Up to ADR 0144 one user action in an app could map to one atomic action on the platform only: the console starting one job run, or an app calling another app's API. An app such as the acceptance tests wants "a suite": several parameter sets, cards and machines run one after another or together, and a report against thresholds. Building suites, presets, thresholds and "run all" into the platform would make the platform know particular apps (what ADR 0140 item 2 rules out); handing an app an administrator's API key for the management API would let it reach everything it should not.

At the same time apps ask for more and more: the model gateway, calls to other apps, the sandbox, pages on the console's origin, and now starting their own job runs and privileged containers. There was a single "trusted" switch, which in fact decided only the entry mode; every other capability was given as soon as the file declared it. An administrator could neither see nor decide, item by item, what an app may do. The format: [App Format](../reference/app-format.md#权限); how to use it: [Approving an app's permissions](../how-to/run-apps.md#批准应用的权限).

## Decision

1. **Permissions are a closed list read from the file.** `appspec.Capabilities` is the one reading, used by lint, the import preview and the import: the risky `console_origin`, `gateway`, `calls`, `sandbox`, `platform.jobs`, `privileged`, and the informational `data`, `gpus`, `multi_node`, `host_network`, `api`, `pages`. A new kind of permission changes this list; it is never an opening for one app.
2. **An administrator grants them item by item, and an app gets what it declares and is granted.** Grants are kept per app in `app_grants(app, capability)` (platform data, typed rows, no JSON column). An import's `grants` must cover every risky permission the file declares but `console_origin` (not granting that only gives the app an entry port of its own), or it answers 409 `APP_GRANTS_MISSING` listing the missing ones; a name that is no permission, or one the file does not declare, answers 400 `APP_GRANT_INVALID`. A successful import replaces the app's grants by "granted and declared"; other grants for the same file are a change, and the instances get a new generation. A new version that declares another risky permission needs it granted again. `POST /api/v1/app-catalog/preview` changes nothing and tells the administrator what would happen: the problems, the permissions with today's grants, the permissions added, and what happens to each instance (`restart`, `none`, `blocked`).
3. **Every enforcement point asks the grant, not just the declaration.** The entry mode (`EntryMode` decides by the `console_origin` grant), the `/v1` gateway, `/apps` calls, the sandbox, the platform API and privileged containers; a permission declared and not granted makes rendering the desired state and running a job fail with `APP_GRANT_MISSING`, and requests answer 403 with that code; one not declared keeps its earlier code. `trusted` is no longer stored: migration 324 turns an existing row's `trusted` into the `console_origin` grant, grants the other risky permissions it declares (an administrator installed it under the old rule), and drops the column; a catalog entry keeps `trusted` as a read-only derived field (`console_origin` granted), so existing consumers keep working.
4. **Built-in apps are granted automatically.** An app shipped with the platform is granted everything it declares, an upgrade's new permissions included: it is reviewed and released with the platform, so trusting the platform trusts it; asking the administrator to approve built-in apps again on every upgrade would only train clicking through.
5. **The platform API: an app manages its own instance's job runs only.** A resident service that declares `x-gpuworks.platform: [jobs]` and is granted `platform.jobs` gets `GPUWORKS_PLATFORM_URL` (`/platform` on the same node-local endpoint as `/v1` and `/apps`; the agent is unchanged) and `GPUWORKS_PLATFORM_TOKEN`. The routes are a subset of the console's job routes and go through the same service methods (`apps.Service`'s start, list, cancel, delete, groups, options), with no second validation or claim; each request is scoped to the caller's own instance, and another instance's run reads as one that does not exist. The handler is a package of its own, `internal/server/appplatform`, on narrow interfaces; `app` only wires it.
6. **The token is derived per instance and generation and confined to `/platform`.** `gwplat_` + `hex(HMAC-SHA256(HMAC-SHA256(master.key, "gpuworks app platform v1"), "app-platform:<instance ID>:<generation>"))`: the apps token's derivation under another label, no new stored secret, invalid with each new generation. It is valid only on streams from the instance's node; `/v1` and `/apps` refuse it, and neither the apps token nor a gateway key is valid below `/platform`.
7. **On whose behalf.** A run an app starts is `created_via: app`; when the app forwards the identity header it received (`X-GPUWorks-On-Behalf-Of`), the platform verifies it with the instance's identity secret, valid for 10 minutes after it was issued (longer than the header's own 60 seconds: an app may hold a user's request a little before acting), and it must be this instance's and an account's; then that account is `created_by`. A run the console starts is `console` with the session's user. Both are typed columns (migration 325).
8. **Bounded.** 20 requests a second per instance (bursts of 40), at most 64 runs started through the API that have not ended, bodies of 256 KiB; one access log line per request, never a token, query or body. The AI assistant cannot reach these routes: they are not under `/api/v1`, only on the node-local endpoint.
9. **Privileged containers are a permission to grant.** `privileged: true` on a service only declares it; once granted, the agent runs the container with `--privileged` on docker and nerdctl (a typed field of the workload spec; any other runtime refuses with `APP_PRIVILEGED_UNSUPPORTED`). Device grants and card claims are unchanged: a privileged job claims only the cards it is given, but its container sees every device of the host and can change the host.

## Trade-offs

- **Apps drive suites, not the platform.** The platform gives "run one job" and "a name for a set of runs" (run groups, with no order inside); suites, presets, thresholds, "run all" and reports live in the app, which evolves at its own pace. The cost: each app writes its own orchestration; the platform offers no workflow engine.
- **Item-by-item grants, not one trust switch.** An administrator sees what an app asks and may give part of it (`console_origin` may be withheld); the cost is a step more at import and a list of permissions to keep as a contract.
- **The platform API is a subset of the console's, on the caller's own instance.** No administrator key for apps and no cross-instance access; the cost is that an app cannot orchestrate another app's jobs, which would be designed separately if needed.
- **Privileges are granted, not forbidden.** Some tests (reading the kernel log, changing GPU clocks) need them, and forbidding them only drives people around the platform; the cost is that granting them trusts the app with the host, which the documentation and the grant dialog say plainly.
- **Acting for a user by forwarding the identity header, not by a new credential.** The header is signed with this instance's own secret, so the platform can verify it; the 10-minute window gives an app some slack without making a header copied from a log useful for long.

## Not built

- Queueing: a busy card is still 409 and the app retries; the platform does not wait for cards on an app's behalf.
- Events and subscriptions: apps poll runs and groups.
- Cross-instance and cross-app access: the platform API acts on the caller's own instance only.
- Tenancy, signing and publisher identity: this version has administrators and one tenant; grants are kept per app, and a split by tenant later is new columns or tables, with the interface unchanged.

## Extension level

Per [ADR 0084](0084-extension-levels-and-table-kind-registry.md): what opens is "what an app may ask of the platform" and "what an app may do with the platform".

- Level now: L2, data open. The permission list, the grant checks, the platform API's routes and limits are in the core; an app file only declares and an administrator only grants. The target level is the same.
- Criterion 3 (hot path?): every platform API request; the decision is in the core, on instance facts cached in memory by the apps topic's generation, with no out-of-process decision.
- Criterion 4 (runs code on a container or host, grants devices?): privileged containers do. They take effect only once an administrator grants them item by item, and still go through the agent's device grants and card claims; the platform never decides privileges for an app.
- Criterion 6 (unchanged for a platform that uses none of it?): an app that declares no platform API and no `privileged` behaves as before; installed apps keep their capabilities through the migration.

## Consequences

- An import request changes from `{compose, trusted}` to `{compose, grants}`; an old client that sends `trusted` is refused for a key the request does not declare and must send `grants`.
- Job runs gain `created_via`, `created_by`, `group` and cards by rule; retention deletes whole groups (see [App Format](../reference/app-format.md#平台-api) and [Running a job](../how-to/run-apps.md#执行分组)).
- Installed apps keep running after the upgrade; built-in apps get their new permissions as they are upgraded.

<!-- translation-source-sha256: 9988c032ed3851c0e01e221e924d2ff86cc3f8544e7a2bd9d1dff0adfbc8febd # ADR 0146: An Administrator Grants an App's Permissions Item by Item; Apps Manage Their Own Instance's Job Runs Through the Platform API -->

<!-- translation-source-sha256: d965430176d3e64cfc91156385af3b3873b0dbe210458300c2fb5e80b27c9038 ## Context -->

<!-- translation-source-sha256: 28dccb40483d08ac371b238fdca5cedb1f255c5641332b1346234753e8a0bfd2 ## Decision -->

<!-- translation-source-sha256: 5c2f30601f782e67940441d4e54835d6406d25103b22c2529906fd654c3e8028 ## Trade-offs -->

<!-- translation-source-sha256: 06670220502e77b146fa42e64dc3b7782bbe1600c171401b047eff92ed3ccf0d ## Not built -->

<!-- translation-source-sha256: 243e5014f5adadd06e0f3b6c926521ef955c6a20eca5b48ec2e54142a1de72b6 ## Extension level -->

<!-- translation-source-sha256: 71ab6f2882343e1ca79d7f2a350100dccc8f3d34eeda17798d02875f07f1d887 ## Consequences -->
