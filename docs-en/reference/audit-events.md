# Audit Event Storage and Hash Chain

A build that keeps audit events stores each event as one row of the table `audit_events` in the main database, and the rows form one hash chain ([ADR 0104](../adr/0104-audit-events.md)). This page is the exact description of the table, the encoding of the chain and the rules for verifying it, for tools that compute the hashes again elsewhere.

Only a build that compiles in a module which enables audit has this table ([Extension Points](../dev/extensions.md)). Other builds do not have it and refuse to open a database that does (`AUDIT_REQUIRED`). The replicated database does not support audit events yet. So far the only successful writes that leave audit events are creating, changing and deleting request priority classes, choosing the default one, `PUT /api/v1/settings/{key}`, signing in and out ([see below](#登录与登出)), what users change of their own account ([see below](#用户对自己账号的改动)), what administrators change of accounts ([see below](#管理员对账号的改动)), changes and refused sign-ins from identity connectors through `host.accounts` ([see below](#外部身份与目录同步)), what platform administrators change of tenants ([see below](#平台管理员对租户的改动)), changes of platform tokens and API keys ([see below](#平台令牌与-api-key)), and account or credential writes from system sources ([see below](#系统来源)); the routes of extensions are described [below](#扩展的路由), and refused and failed writes under [Refused and failed requests](#被拒绝与失败的请求). The core itself has no route or page that reads them: compiled modules read and show them through the Host ([Reading audit events](../dev/extensions.md#审计事件的读取)). Nothing prunes them on a schedule yet.

## What a row holds

A fact that is absent is stored as NULL, never as an empty string; only `actor_name` is not nullable, and is an empty string when no name is known. Text is cleaned before it is written: invalid UTF-8 and control characters become U+FFFD, and names, identifiers and addresses over their limit are cut after a whole character. Limits are in bytes. Each column takes only the one SQLite storage class the table gives (integer, text or BLOB, and NULL for a nullable column), which CHECK constraints on the table ensure; `id`, `at`, `tenant_id`, `actor_user_id` and `hash_version` must be above 0.

| Column | Type and limit | Content |
|---|---|---|
| `id` | integer | The position in the chain: the `id` of the row before plus one; the first row is 1 |
| `at` | integer | When it happened, UTC Unix milliseconds |
| `tenant_id` | integer | The tenant of the object; the default tenant for platform data |
| `actor_kind` | text | One of `session`, `platform_token`, `api_key`, `system`, `extension`, `enrollment_token`, `cluster_member` |
| `actor_user_id` | integer, nullable | The user id of the actor; only the first three kinds have one |
| `actor_name` | text, 255 | The username at the time, or the name of the system source, extension or cluster; an empty string when none is known |
| `on_behalf_of` | text, 64, nullable | Who sent the request for the user: `assistant` (the AI assistant), `mcp` (an MCP client), or the compiled module writing on behalf of a signed-in user (kept behind an agent when one is already acting); empty when the user sent it. The server sets it by the entry the request came through, never from a request header |
| `action` | text, 128 | The action, such as `deployments.delete` |
| `object_kind`, `object_id`, `object_name` | text, 128, 128 and 255, nullable | The kind of the object, its stable identifier and its name at the time |
| `result` | text | `ok`, `refused` or `failed` |
| `code` | text, 64, nullable | The product error code, always present when `result` is not `ok` |
| `retention_days_before`, `retention_days_after` | integer, nullable | The retention days before and after a change; only `audit.retention_set` has them |
| `request_id` | text, 128, nullable | The request id, the same as in the access log line of the request, and not repeated after a restart or between cluster members; a write the AI assistant or an MCP client makes has the id of the request the user or the client sent |
| `client_addr`, `peer_addr` | text, 64, nullable | The client's address, and the proxy's as well when a trusted proxy forwarded the request; the same as the access log fields of these names |
| `credential_ref` | text, 64, nullable | A reference to the credential used, without any secret, the same as `credential` in the access log: `s:` and an identifier for a session, the prefix for a platform token |
| `anchor_hash` | 32 bytes, nullable | The `hash` of the last row a prune deleted; only the anchor of a prune has it |
| `hash_version` | integer | The encoding version of this row, 1 today |
| `prev_hash`, `hash` | 32 bytes each | The hash of the row before, and of this row |

A settings change has the object kind `setting`, and the key of the setting as identifier and name; no column holds the value of the setting.

## Refused and failed requests

When a signed-in caller (a session or a platform token) sends a request to a write route of the core or of an extension and it is refused or fails, it leaves one event that is not `ok`. `GET /api/v1/nodes/{uuid}/terminal`, `GET /api/v1/compute-containers/{id}/terminal`, and inviting, removing and replacing members on the cluster enrollment listener are included:

- A 4xx answer is recorded as `refused` and a 5xx answer as `failed`; `code` is the error code of the answer, or the generic code of the status when the answer has none or one that breaks the rules for codes. The text and the parameters of the error are not recorded.
- The object is the one the path of the request names, and nobody looked it up: it may not exist or may belong to another tenant, so there is no `object_name` and the event is filed in the caller's tenant. When the value in the path does not look like an identifier of such an object (for example a whole API key pasted into it), or such objects have no kind of their own yet, the event has no object. The events of extension routes never have one.
- A request that wrote its `ok` event and failed afterwards keeps both, with the same `request_id`.
- Not recorded: a 401 and other refusals before sign-in (except refused sign-ins that name an account, [see below](#登录与登出)), refusals while the whole platform is restricted, routes that leave no event by rule (except removed routes that only answer 410), requests whose client left before the answer (except an unknown outcome, see below), and the routes of extensions that need no sign-in. The access log has them.

## Signing in and out

The events of signing in and out are filed in the account's tenant. Their object is the account (`object_kind` is `user`), and so is their actor:

| Action | When |
|---|---|
| `auth.sign_in` | A sign-in with a password or through an identity source opened a session |
| `auth.password_accepted` | The password was right and a second factor or forced sign-in enrollment is still needed; there is no session yet, so there is no `credential_ref` |
| `auth.mfa_sign_in` | A sign-in completed with a second factor opened a session |
| `auth.sign_out` | A sign-out ended a session. Nothing is recorded when the session was already gone |

- **Credential reference**: the sign-in, the sign-out and every write made with the session in between have the same `credential_ref`, so a write leads to its sign-in and to the address of that sign-in.
- **A refused sign-in** is recorded as `refused` with the `code` `INVALID_CREDENTIALS`, `USER_DISABLED`, `ACCOUNT_LOCKED`, `TENANT_DISABLED`, `LOCAL_PASSWORD_DISABLED` or `LOGIN_THROTTLED`, and has no `credential_ref`. Nobody has proved who they are at that point: the actor means "somebody at this address tried to sign in as this account", not that its owner did.
- **A refused second step** has the action `auth.mfa_sign_in`; the sign-in ticket names the account, and `code` can also be `MFA_CODE_INVALID`. Whoever gets this far has already given the right password.
- **What leaves no event**: a username or a tenant that does not exist (people often type a password into the username field, and recording it would store the password in the table), and a sign-in ticket that is invalid or expired. The answer to a sign-in does not say whether the account exists, and whether there is an event does not change the answer.
- **A throttled sign-in** is refused before its account is read. To record it, the server looks the account up once by username, and makes the same single look-up for a username or a tenant that does not exist, so the time of the answer does not tell whether they do. The look-ups are limited by client address: 20, then 1 every 10 seconds; and in all: 60, then 1 a second. What is over the limit is neither looked up nor recorded, and is counted as `rate_limited` whether or not the username exists.
- When the session was opened but the token of the answer could not be signed, the server ends the session: that leaves one `ok` event each for the sign-in and the sign-out, and one `failed` event.

## What users change of their own account

The actor and the object are both the account, and the event is filed in its tenant:

| Action | When |
|---|---|
| `auth.password` | The user changed their own password, which ends every session of the account (no sign-out is recorded for them) |
| `auth.mfa_enroll_start` | The user started to add an authenticator app (self-service or forced during sign-in): the answer gives the new secret and nothing in the database has changed yet. The event is appended before the answer, within at most 2 seconds; when it cannot be stored, the answer stays the same and the event is counted as lost |
| `auth.mfa_enroll_confirm` | The user finished adding it with a code (during forced sign-in enrollment, also opens the session and carries the new `credential_ref`) |
| `auth.mfa_recovery_codes_regenerate` | The user regenerated one-time recovery codes with their password and TOTP code |
| `auth.mfa_remove` | The user removed their second factor |
| `auth.notices_read` | The user marked notices as read. Nothing is recorded when all of them were read before |

The old and the new password, the secret and the address of the authenticator app, the enrollment token, the sign-in ticket, the verification codes, and the recovery codes are not written to any column. When such a request is refused or fails, it is recorded as described [above](#被拒绝与失败的请求), without an object.

## What administrators change of accounts

The actor is the administrator and the object is the account that was changed. The event is filed in the account's tenant: when a platform administrator changes an account of another tenant with `?tenant_id=`, the event is in that tenant's record, with the platform administrator as its actor.

| Action | When |
|---|---|
| `users.create` | An account was created |
| `users.disable`, `users.enable` | The account was disabled or enabled. Nothing is recorded when it already was |
| `users.lock` | The account was locked, or the reason or the end of its lock changed. Nothing is recorded when both are those of the lock in force |
| `users.unlock` | The account was unlocked; also when the lock had expired and only what was left of it was cleared. Nothing is recorded when there was no lock |
| `users.grant_admin`, `users.revoke_admin` | The account was made an administrator of its tenant, or no longer is one. Nothing is recorded when it already was so |
| `users.reset_password` | The password of the account was reset |
| `users.reset_mfa` | The second factors of the account were removed. Nothing is recorded when it had none |
| `users.revoke_api_keys` | One event if any active key was revoked or the account lost self-service recovery, even when the newly revoked count is zero |
| `users.set_display_name` | The display name of the account changed. Nothing is recorded when it is the same as before |
| `users.link_identity`, `users.unlink_identity` | An external identity was linked or unlinked |
| `users.set_compute_container_quota`, `users.reset_compute_container_quota` | The account was given a compute container quota of its own, or went back to the site default |

- These names are for audit only: who is allowed is still decided by the action `users.manage` ([ADR 0101](../adr/0101-action-authorization.md)).
- Disabling, locking, resetting the password and removing the second factors end every session of the account. That is part of the same event; no sign-out is recorded.
- Passwords, the text of the display name, API keys, the reason and the end of a lock, and the source and the subject of an external identity are not written to any column.
- A refused or failed request has the same action name and is filed in the administrator's own tenant, as described [above](#被拒绝与失败的请求).

## External identities and directory sync

When an identity connector changes an account through `host.accounts` (`Host.Accounts` and `Host.AccountsFor`), the actor is the connector module (`actor_kind = extension`, `actor_name` set to the module name), the object is that account, and the event is filed in the account's tenant:

| Operation | Action | When |
|---|---|---|
| Provision on sign-in, create in `Upsert` | `users.create` | A new external account was created |
| Rename in `Upsert` | `users.rename` | The linked account's username changed. Nothing is recorded when it is the same |
| Display name in `Upsert` | `users.set_display_name` | The linked account's display name changed. Nothing is recorded when it is the same; changing both username and display name in one `Upsert` leaves two events |
| `Disable`, `Enable` | `users.disable`, `users.enable` | The account was disabled or enabled. Nothing is recorded when it already was |
| `Lock`, `Unlock` | `users.lock`, `users.unlock` | The account was locked or unlocked. Nothing is recorded when nothing was written |
| `RevokeSessions` | `auth.sign_out` | Active sessions of the account ended. Nothing is recorded when there were none |

- Calls through `Host.AccountsFor(ctx)` carry the request's `request_id`, `client_addr` and `peer_addr` (resolved under trusted proxy rules) and count as the request's audit report, so the core does not add a route-level `ok` event beside them. `Host.CompleteSignIn` uses it automatically; a background directory sync without a request (`Host.Accounts()`) leaves the request id and addresses empty.
- A directory sync that changes nothing leaves no event. When a write returns an unknown commit outcome (`CLUSTER_WRITE_OUTCOME_UNKNOWN`), the adapter appends one `failed` event directly, naming the account if known before the write or otherwise the identity source (`identity_source`).
- **Refused connector sign-ins** (action `auth.sign_in`, result `refused`):
  - A linked account that is disabled or locked (`USER_DISABLED`, `ACCOUNT_LOCKED`): the actor is the connector module, the object is the account, and the event is filed in the account's tenant.
  - A linked account whose tenant is disabled (`TENANT_DISABLED`): recorded when the ticket is redeemed at `GET /api/v1/auth/complete`, with the account (`session`) as actor and object, in the account's tenant.
  - An unlinked identity refused with `TENANT_DISABLED`, `IDENTITY_NOT_PROVISIONED` or `IDENTITY_USERNAME_TAKEN`: the actor is the connector module, the object is the identity source (`object_kind = identity_source`, `object_id` and `object_name` set to the source name), and the event is filed in the view's tenant; when the tenant does not exist (`TENANT_NOT_FOUND`, or a view of a missing tenant), it is filed in the default tenant. Unlinked refusals share the per-tenant and overall sign-in rate budgets, keyed by client address (or module and source name when there is no address).
  - Refusals at the identity source (`IDENTITY_SIGN_IN_FAILED`, `RefuseSignIn`), invalid tickets or handles, and ordinary database errors (other than an unknown commit outcome) leave no event.
- External identity subjects and proposed usernames for accounts that were not created are never written to any column.

## What platform administrators change of tenants

The actor is the platform administrator and the object is the tenant, named by its slug. A tenant is platform data, so the event is filed in the default tenant.

| Action | When |
|---|---|
| `tenants.create` | A tenant was created |
| `tenants.rename` | The display name of the tenant changed. Nothing is recorded when it is the same as before |
| `tenants.disable`, `tenants.enable` | The tenant was disabled or enabled. Nothing is recorded when it already was |

- A tenant created together with its first administrator leaves another `tenants.create` whose object is that account, filed in the new tenant: the new tenant's record so begins with who created its administrator. The two events are stored together.
- These names are for audit only: who is allowed is still decided by the action `tenants.manage` ([ADR 0101](../adr/0101-action-authorization.md)).
- Disabling a tenant ends all of its sessions. That is part of the same event; no sign-out is recorded.
- The display name of the tenant, the reason of a disable, and the password and the display name of the first administrator are not written to any column.
- A refused or failed request has the same action name and is filed in the actor's own tenant, as described [above](#被拒绝与失败的请求).

## Platform tokens and API keys

The event is filed in the credential's tenant:

| Object kind | Action | When |
|---|---|---|
| `platform_token` | `platform_tokens.manage` | A platform token was created or revoked. The object identifier is the token id and the name is the token name; the token value, its hash and its prefix are not written to any column |
| `api_key` | `apikeys.manage` | An API key was created (including with a priority binding), its scope changed, or it was revoked. The object identifier is the key prefix and the name is the key name; the full key and its hash are not written to any column |
| `api_key` | `apikeys.rename` | Renamed the token. No event for an unchanged name |
| `api_key` | `apikeys.enable` | Re-enabled the current credential. No event if already enabled |
| `api_key` | `apikeys.rotate` | Two events share one `request_id`, first for the retired prefix and then for the new one. Follow the pair to trace a rotation even when names match |
| `api_key` | `priority_classes.assign` | The priority binding of an API key changed |

- Creating an API key with a priority binding runs in one transaction: an invalid priority creates no key and leaves one refused event; a valid one leaves one `ok` event of `apikeys.manage`.
- Setting the same scope or priority again, repeating a revocation without changing recovery rights, or a concurrent delete of a platform token that is already gone leaves no event.
- A refused or failed request is filed in the actor's own tenant, as described [above](#被拒绝与失败的请求); a request with a full API key pasted into the path has no object.

## System sources

Writes the platform makes without an HTTP request are recorded with `actor_kind = system`, `actor_name` set to the source name, and empty `request_id`, `client_addr` and `peer_addr`:

| Source | Action | When |
|---|---|---|
| `seed` | `users.create` | The first start created the initial administrator account (filed in the default tenant). Later starts leave no event |
| `seed` | `apikeys.manage` | A default API key was created for an empty key set. Nothing is recorded when a key already exists |
| `reset_password` | `auth.password` | Offline `gpuworks reset-password` reset an account's password and removed its second factors |
| `admin_session` | `auth.sign_in` | A local administrator session was issued over the local socket (carries the new session's `credential_ref`); the caller's free-text `actor` stays in the log line and is not written to any column |
| `retention` | `audit.trim` / `audit.trim_size` | A starting anchor written in the same transaction when the leader trims expired or over-limit rows in batches (object is the last deleted `audit_event`, carrying `anchor_hash`) |
| `restore` | `audit.restore` | A restore marker appended when restoring a backup that carries the `audit` marker (object is the restored chain head `audit_event`, or none when empty), explaining that subsequent `id`s resume from the backup head |

- `gpuworks reset-password` and `serve` share the same audit setting and audit storage. When the event is stored in the main database and cannot be written, the password change rolls back and the command fails; when a separate storage cannot keep it, the password change stands, the command logs a warning and succeeds.
- The initial password, the new password, the default API key and their hashes are not written to any column.

## Extension routes

When a write route of an extension (a compiled module or a plugin package) answers 2xx and the extension neither recorded an event itself nor said that nothing changed, the server adds one `ok` event:

- The action is the one the route declares; when it declares none, or one that is not the extension's own name, it is `<extension>.<method in lower case>`, such as `acme.post`. There is no object.
- Routes that need a sign-in: the actor is the caller, the event is filed in the caller's tenant, and there is no limit.
- Routes that need no sign-in: `actor_kind` is `extension`, `actor_name` is the extension's name, and the event is filed in the default tenant with the client's address. The limits in the table below apply; what is over them is dropped and counted as `rate_limited`. Only successes are recorded: refusals, failures, unknown outcomes and requests whose client left midway are neither recorded nor counted.
- A compiled module can declare on a route why its successes leave no event (a POST that only computes, or a chunk of a session that is audited itself). Its refusals and failures are recorded all the same.
- A compiled module can also record its own events via `Tables().WriteAudited(ctx, host.ModuleAudit(ctx, action), fn)` (same transaction on the main storage, one attempt after commit on a separate storage; returning no objects marks unchanged) or `host.AppendAudit(ctx, event)` (one attempt of at most 2 seconds, counted on failure; the module must not undo its work for an append error). Actions must carry the `<module>.` prefix (`AUDIT_ACTION_NOT_OWNED`), non-empty object kinds must be `<module>.<type>` (`AUDIT_OBJECT_KIND_NOT_OWNED`), and a named tenant must exist (`TENANT_NOT_FOUND`); all three checks run whether audit is enabled or not. The core derives the actor from `ctx`: the caller with `on_behalf_of` set to the module (keeping `assistant`/`mcp` when already set) on signed-in requests, and the module itself (`actor_kind = extension`) on public routes and background goroutines. Both raise the request mark (including on public routes) to suppress the route-level `ok`; `AppendAudit` with `refused` or `failed` also sets `notOK`.

This event is appended after the extension's write, within at most 2 seconds; it is lost when the server crashes between the two.

## Events that were not recorded

When an event cannot be stored, what happens to the write depends on where the event goes:

- **An event in the same transaction as the write** (a change in the main database, with the events in the main database too): the whole write is rolled back with it, the request gets an error, and the change is not in effect. This is not a lost event, and no metric counts it.
- **An event appended after the write has taken effect**: when the append fails or takes more than 2 seconds, neither the write nor the answer of the request changes; the server logs one Error line and counts the event in the metric `gpuworks_audit_dropped_total{reason}`. On a single server this applies to the settings stored in `server.yaml` (`auth_policy` and `session_policy`); when the events are in a storage outside the main database, it applies to every write.

When a write request answers 2xx without having recorded an event, the answer does not change either: the server logs one Error line and counts the request in the metric `gpuworks_audit_unreported_total`. Management write routes under `/api/v1` that do not record audit events yet count in it as well; routes that leave no event by rule (a closed list: inference, probes, requests that only compute and the like, [ADR 0104](../adr/0104-audit-events.md) decision 4) do not.

A value of 0 does not mean that nothing is missing. The following requests currently leave no event and do not count in it either: writes of batches and files on `/v1`; cluster invitations, enrollment and changes of members; calls between cluster members; `gpuworks admin-session` on the local socket; and the GETs that act (opening a node's terminal, downloading a file from a storage).

Both counters start with the process and are sampled once a minute. Only a build that keeps audit events has these two metrics; the metric catalog of other builds does not list them.

A request that was refused or failed changed nothing, so its event is kept with best effort only: it waits in memory for about a second and is then appended together with others, once, within at most 2 seconds. What cannot be stored is dropped and counted in `gpuworks_audit_dropped_total`; it is not tried again, nor written elsewhere for later. A crash loses at most what was still waiting. A write whose outcome is unknown (`CLUSTER_WRITE_OUTCOME_UNKNOWN`) may have taken effect; its `failed` event neither waits nor is limited, and is appended directly, once, also when the client has left. This holds in three cases only: the write itself reports an unknown commit outcome; the request was refused after it had already sent a commit, a node call or an outbound call; or it had sent one when its client left without an answer, and it neither recorded an event nor said that nothing changed. A request that was refused before it sent anything and is still answered with this code, and this code answered by a plugin package itself, are handled as ordinary failures.

A script that keeps failing or a password spray causes many such events, and anyone can call the routes that need no sign-in, so there are limits, and what is over them is dropped and counted as `rate_limited`:

| Event | Each | Per tenant | In total |
|---|---|---|---|
| Refusal of a signed-in caller, by account | 20, then 1 every 10 seconds | 100, then 3 a second | 200, then 10 a second |
| Failed sign-in, by account | 20, then 1 every 10 seconds | 30, then 1 every 5 seconds | 60, then 1 a second |
| Refused enrollment, by cluster | 20, then 1 every 10 seconds | none, it is platform data | 30, then 1 every 5 seconds |
| Success of an extension route that needs no sign-in, by client address (IPv6 by /64) | 20, then 1 every 10 seconds | none, filed in the default tenant | 60, then 1 every 2 seconds |

The `reason` of `gpuworks_audit_dropped_total` has six values:

| `reason` | Meaning |
|---|---|
| `append_failed` | The storage refused the append, or the outcome of its commit is unknown |
| `append_timeout` | The append did not finish within 2 seconds |
| `invalid` | The event breaks the rules for its content, a mistake in the server's code |
| `rate_limited` | Over the limits above |
| `buffer_full` | The storage is too slow, and 1000 refusals and failures were already waiting |
| `shutdown` | Still waiting when the server stopped, and not in the last batch |

## Hash and encoding

`hash = SHA-256(prev_hash ‖ enc(row))`. The `prev_hash` of the first row is 32 zero bytes; that of each later row is the `hash` of the row before it. An installation has one chain, which links the rows of all tenants in the order they were written.

`enc(row)` is the canonical encoding. Version 1 writes, in this order:

1. one byte for the version, `0x01`;
2. `id`, `at`, `tenant_id`;
3. `actor_kind`, `actor_user_id`, `actor_name`, `on_behalf_of`;
4. `action`, `object_kind`, `object_id`, `object_name`;
5. `result`, `code`;
6. `retention_days_before`, `retention_days_after`;
7. `request_id`, `client_addr`, `peer_addr`, `credential_ref`;
8. `anchor_hash`.

How each value is written:

- **An integer**: 8 bytes, big-endian, two's complement.
- **A text**: its length in bytes as 4 bytes, big-endian, then the UTF-8 bytes stored in the database, without Unicode normalization.
- **`anchor_hash`**: its 32 raw bytes.
- **A nullable column**: one byte first, `0x00` for NULL with nothing after it, or `0x01` followed by the value. NULL and an empty string therefore encode differently.

The columns `hash_version`, `prev_hash` and `hash` are not in the encoding. Version 1 does not change once released. A new column takes a new version number, and existing rows are still verified with their own version.

## Verification rules

Check the rows one by one in ascending `id`, from the row with the lowest:

- **The start**: when the `id` of the first row is 1, its `prev_hash` must be 32 zero bytes. When it is higher, the default tenant must have the anchor of a prune (`action` is `audit.trim` or `audit.trim_size`, `object_kind` is `audit_event`, and `object_id` is the `id` of the first row minus one), and the `prev_hash` of the first row must equal its `anchor_hash`.
- **Each later row**: its `id` must be that of the row before plus one, its `prev_hash` must equal the `hash` of the row before, and its hash computed again must equal the stored `hash`.
- **Storage classes**: each value must be of the storage class of its column (`typeof()` in SQL), and the values of the three hash columns must be 32 bytes long. The converted value alone is not enough: the BLOB `'1'` reads as the integer 1 and an empty BLOB as NULL, and the hash computed again stays the same.

A row that does not match is a break. One break does not make every row after it a break: the check goes on from the `hash` stored in that row, so two separate changes are each reported. `VerifyAuditChain` of the store checks by these rules:

- One call checks at most 100,000 rows and lists the `id` of each break; it stops at 1000 breaks. The next call goes on from the row where the last one stopped.
- When it goes on, it reads that row again; if the row is gone or its hash has changed, that is a break too.
- A page that shows a break is read once more, and what the second read shows is what is reported.
- When a prune deletes rows between two reads before they were checked, the check goes on from the new start and gives the number of rows deleted unchecked.
- The result carries the time of the oldest row, and the time and action of the start anchor with the number of rows that prune left, to compare with the configured retention days.

It returns `AUDIT_NOT_ENABLED` when audit is not enabled, and `AUDIT_STORAGE_UNSUPPORTED` when the events are in a storage without a hash chain.

## Rows with a wrong storage class

Anyone who can change the database file can turn the CHECK constraints off and write a value of another storage class. Such a row does not make a read fail:

- **The verification** counts it as a break. When its `hash` is not 32 bytes long, the next row is compared with 32 zero bytes, and a row appended later links to 32 zero bytes as well. A row whose `id` is not above 0 has no place in the chain; the call that starts at the oldest row reports that there are such rows as the break `0`.
- **A prune** counts it as a row that does not match, and its anchor records the failure. A row whose `at` is not a positive integer has no time: it does not stop the prune, is deleted together with expired rows that follow it, and is kept when there are none. Rows whose `id` is not above 0 are not pruned.
- **A query** still lists it: a text column shows the bytes stored, and a number column whose value is not such a number shows it as absent (0). A filter on a column does not match a value of another storage class, so a row whose `tenant_id` was changed to a BLOB appears only in the list of all tenants. Rows whose `at` is not a positive integer are listed in SQLite's order, in which a text or a BLOB comes after every time. A query does not mark which row is damaged; the verification reports that.

## Pruning

Audit retention days are stored in the dedicated setting key `audit_retention_days` (default 180 days, range 30–1825, isolated from community `data_retention`). Trimming runs only in the leader's `opsstats` maintenance loop (single-node SQLite and replicated `dqlite` alike):

- **Age trimming**: deletes only from the oldest end in ascending `id`, at most 200 rows per transaction, stopping at the first row that has not expired. A row behind it with an earlier `at` (written after a backward clock jump) waits until the earlier row expires. The last row of the chain is never deleted. A row whose `at` is more than an hour ahead of now is deleted together with expired rows that follow it, and kept when none follow.
- **Clock-jump guard**: on Linux the leader compares wall time against `CLOCK_BOOTTIME` (which includes suspend time). If wall time advances more than an hour ahead of elapsed boot time within a term, age trimming pauses and reports `AUDIT_TRIM_PAUSED{clock_jump_seconds}` in both retention status and logs until the skew drops within an hour, a new term begins, or 24 steady hours elapse and reset the baseline.
- **Size trimming and warnings**: core constants `AuditMaxRows = 500,000` and `AuditWarnRows = 350,000` (measured on the real 9-index schema at ~433 B/row realistic and ~2.77 KB/row long-text so the database stays under the 3 GiB limit of a cluster backup). Reaching the warning line surfaces `AUDIT_SIZE_NEAR_LIMIT{rows, limit_rows}`. When rows still exceed the cap after age trimming (or while age trimming is paused for clock skew), full 200-row batches are deleted from the oldest end until rows are at or below the cap, writing `audit.trim_size` anchors and surfacing `AUDIT_TRIMMED_EARLY{retention_days, kept_days, last_trim_at}` for the configured retention window. Storage without `TrimBySize` omits row limits and row/byte estimates.
- **Anchors and damage**: each batch appends one anchor in the same transaction (`system`/`retention`, action `audit.trim` or `audit.trim_size`, object set to the last deleted row, `anchor_hash` set to its `hash`). Before deleting, the batch is re-verified against the prior anchor; on mismatch, deletion proceeds but the anchor records `result = failed` and `code = AUDIT_CHAIN_BROKEN`, which verification lists separately.

## Streaming export and restore marker

- **Streaming export**: supports `ndjson` and `csv`. An unfiltered platform time-range NDJSON export resolves a contiguous `[from_id, to_id)` range via `(at, id)` (with a +1 hour future-clock guard), streams all columns in ascending `id` order (hex chain columns and explicit `null` values), and finishes with a summary line `{"summary":true,"count":...,"from_id":...,"to_id":...,"first_id":...,"last_id":...,"last_hash":...}` that an independent verifier can check standalone; adjacent exports join end-to-end when the earlier `to_id` equals the later `from_id`. If concurrent trimming overtakes the export, streaming aborts with an error and omits the summary line. Tenant exports cover only the caller's tenant and strip chain columns and `peer_addr`; filtered exports and CSV cannot be verified standalone.
- **Backup restore marker**: cluster restores append `audit.restore` in the same transaction as `TakeRestoredImage` whenever the restored image carries the `audit` marker. Single-node restores write and fsync `.audit-restore-pending` in the data directory before replacing database files; the next write-capable open (server startup, maintenance command, SQLite conversion, or cluster initialization) idempotently appends `audit.restore` before any other audit row and removes the marker file (removing it without appending if the restored database lacks the `audit` marker).

## What the hash chain cannot detect

The chain detects changes made without computing the hashes again: a row in the middle that was changed, deleted or moved. It has no key, so the table alone does not show these three:

- **The newest rows deleted**: nothing follows the end of the chain to compare with.
- **A change followed by computing the rest of the chain again**: anyone who can write the database can do this.
- **The oldest rows deleted and a forged anchor added**: a verification trusts the anchor.

The first two are found with a chain head kept outside the database (the `id` and `hash` of the last row of a verification): in later verifications the `hash` of that `id` must be the same. The third is found only with a copy of the events kept outside the database. Restoring a backup also takes the chain back to its head at the time of the backup, and later rows use those `id`s again.

<!-- translation-source-sha256: 74532f77f8a3c9886df0b5f02c7aecccfd1ad3f3393a9ced5cee478e439a424e # Audit Event Storage and Hash Chain -->

<!-- translation-source-sha256: 818f65183e9b9196941b182b7644c10d571ee781fb5d41fed85a8663ace071dc ## What a row holds -->

<!-- translation-source-sha256: 5f4ca530c802752b6b32e91b4be5a498e76963e254b65ac29aafcc6c5cd9f091 ## Refused and failed requests -->

<!-- translation-source-sha256: b31f3794b7074819aa3f59138698aebe857c7c86916db8e8dd7014c68fd2ea05 ## Signing in and out -->

<!-- translation-source-sha256: 27c9f69e59780b0fba0a2bc6348939b11e6f367705cb8de8a48835da20b8fa9b ## What users change of their own account -->

<!-- translation-source-sha256: d4e6adc8c4b9d93e991a244c85e72738a8c93e98ff90ddb53553faf0174894ea ## What administrators change of accounts -->

<!-- translation-source-sha256: 8cd8f6f191cbda5231f4c4498b9f3aa0808e397263dffc80403de3a9889943fc ## External identities and directory sync -->

<!-- translation-source-sha256: d464bd6ce5a4c5f3cddd5b295975d159ce1c499c5c624143cd757e166b61ab96 ## What platform administrators change of tenants -->

<!-- translation-source-sha256: 2b4cb795dc2bb899ba7e42be346158065be0c37889fe9e6061294f92033e1ce0 ## Platform tokens and API keys -->

<!-- translation-source-sha256: a747c116e457bb34c0ec44882c1c7026ab542ca20065f1eb03c7261dd4972817 ## System sources -->

<!-- translation-source-sha256: eb3dee4026c58918c76378dda8170a8f234e5959744c42b9464089837bade44b ## Extension routes -->

<!-- translation-source-sha256: aa1edb4654c056fb5c8a04afc84fb641bf78d4df710362b7f29c6dcf5f387ed5 ## Events that were not recorded -->

<!-- translation-source-sha256: 9e88e70ac48237810fce3a766da7ad1bfb10fae2b768c75803c5d25c155f078b ## Hash and encoding -->

<!-- translation-source-sha256: b3adbd92993437222a873895817a7fd1714002f87684de769ba166105f19221c ## Verification rules -->

<!-- translation-source-sha256: 397a1c57775070a2da33292028741910ff363d9dfdf5bddaf62fd90959d1538d ## Rows with a wrong storage class -->

<!-- translation-source-sha256: cdd01858ab3bc180a54aa226f27e37e375ef9a333294286abf32b244c28179d9 ## Pruning -->

<!-- translation-source-sha256: 4ecec3147f394dabeb658a7836ed27e4e170dcf5c4d85ed8db1581e5622eeb15 ## Streaming export and restore marker -->

<!-- translation-source-sha256: f30a4784588220682473a3e8e7f73e30c51387e9cc9fa80bc2ef8b4c0aaefbec ## What the hash chain cannot detect -->
