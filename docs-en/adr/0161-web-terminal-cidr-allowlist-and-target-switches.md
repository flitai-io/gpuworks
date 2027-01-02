# ADR 0161: Web Terminal Source CIDR Allowlist and Separate Host/Container Switches

Date: 2027-01-02 · Status: Accepted; extends [ADR 0104](0104-audit-events.md) (auditing compute-container terminal refusals) and unifies policy enforcement for [ADR 0173](0173-native-compute-containers.md) compute-container browser terminals

## Context

Previously, the platform-level Web Terminal policy (`settings` key `terminal`, struct `store.TerminalSettings`) provided only a single master kill switch (`enabled`) plus concurrency and timeout limits. Production hardening requires two finer-grained controls:

1. **Source network restriction**: allow the console to be reached from corporate or public networks while restricting Web Terminal access to specific bastion, VPN, or operations CIDRs (IPv4/IPv6). Behind a reverse proxy, the client IP must be resolved through `TrustedProxies` so an untrusted caller cannot spoof `X-Forwarded-For`.
2. **Independent host and container switches**: operators frequently allow inference or compute container shells for daily debugging while disabling node host shells at the platform level, without editing `server.yaml` (`webterm_max_mode`) and restarting every server host (`webterm_max_mode` remains an immutable machine-level ceiling).
3. **Unified architecture**: browser Web Terminals exist on both node endpoints (`GET /api/v1/nodes/{uuid}/terminal`, `target=host|container`) and compute-container endpoints (`GET /api/v1/compute-containers/{id}/terminal`, container target). Both must share one policy evaluation and enforcement path to avoid fragmented security boundaries (compute-container TCP/SSH access remains governed by its separate SSH gateway and key/network policies).

## Decision

1. **Backward-compatible persisted policy model (no new table or migration).**
   - Extend `store.TerminalSettings` (still stored as a single typed opaque JSON snapshot under `settings.key = "terminal"`, per ADR 0032) with three fields:
     - `host_enabled` (`bool`, default `true`)
     - `container_enabled` (`bool`, default `true`)
     - `allowed_cidrs` (`[]string`, default empty slice, meaning unrestricted)
   - Keep `enabled` as the master kill switch. Effective toggles are `EffectiveHostEnabled() = Enabled && HostEnabled` and `EffectiveContainerEnabled() = Enabled && ContainerEnabled`.
   - Backward compatibility and partial-update overlay: existing stored JSON rows that omit `host_enabled`, `container_enabled`, or `allowed_cidrs` inherit the defaults (`true`, `true`, `[]`). `PUT /api/v1/settings/terminal` overlays the request body onto the currently persisted policy (falling back to defaults only when the stored row is corrupt so repair still works), so partial payloads such as an emergency kill switch `{"enabled":false}` preserve configured `allowed_cidrs` and target switches without triggering false step-up refusals; an explicit `"allowed_cidrs": []` still clears the allowlist.

2. **CIDR canonicalization, limit, and exact loosening detection (`internal/server/webterm/cidr.go`).**
   - Accept IPv4/IPv6 CIDRs and bare IPs (normalized to `/32` or `/128`), mask host bits to canonical prefixes, unmap IPv4-in-IPv6 (`::ffff:a.b.c.d`), reject zoned addresses and invalid syntax, deduplicate entries, and enforce `MaxAllowedCIDRs = 64`.
   - Validation failures return typed product errors: `400 TERMINAL_CIDR_INVALID` (`params: {entry}`) or `400 TERMINAL_CIDR_LIMIT` (`params: {max}`).
   - When `allowed_cidrs` is non-empty, admission fails closed on empty, `"unknown"`, or unparseable client IPs.
   - `CIDRsLoosened(old, next)` merges IPv4 and IPv6 prefixes into sorted 128-bit intervals and checks exact coverage to detect whether `next` admits any address that `old` did not (including clearing a non-empty allowlist, widening masks, or adding uncovered ranges).

3. **Unified Web Terminal admission order and typed preflight DTO (`checkTerminalPolicy`).**
   - Both `GET /api/v1/nodes/{uuid}/terminal` and `GET /api/v1/compute-containers/{id}/terminal` resolve the caller IP via `sessionPolicy.Proxies.ClientAddr(r)` and run the same ordered policy check:
     1. Terminal service unavailable → `503`
     2. Master switch off (`!enabled`) → `403 WEBTERM_DISABLED`
     3. Client IP outside `allowed_cidrs` → `403 WEBTERM_SOURCE_NOT_ALLOWED` (`params: {client_ip, target}`)
     4. Target switch off → `403 WEBTERM_HOST_DISABLED` or `403 WEBTERM_CONTAINER_DISABLED`
     5. `server.yaml` `webterm_max_mode` ceiling → `403 WEBTERM_RESTRICTED_BY_SERVER_CONFIG`
   - `webterm.Manager.Begin` and `Admits` also enforce `ClientAddr` and target switches as defense in depth.
   - `GET /api/v1/nodes/{uuid}/terminal/settings` returns a typed `dto.TerminalPreflight` struct (replacing `map[string]any`) carrying `host_enabled`, `container_enabled`, `allowed_cidrs`, `client_ip`, `source_allowed`, and per-target `reason_code` fields; the UI displays and localizes server verdicts without re-implementing policy rules.

4. **Step-up protection on loosening and selective live-session termination on tightening.**
   - When `high_risk_action_verification_mode` is enabled, `PUT /api/v1/settings/terminal` requires step-up authentication (`403 STEP_UP_REQUIRED`) whenever `enabled`, `host_enabled`, or `container_enabled` transitions `false → true`, or when `allowed_cidrs` is widened or cleared (`webterm.CIDRsLoosened`). Tightening any switch or narrowing the allowlist never requires step-up.
   - After persisting `terminal` settings, `webterm.Manager.DisconnectWhere` immediately terminates only live sessions that are no longer permitted by the updated policy (`TERMINAL_DISABLED_BY_POLICY`), leaving compliant sessions alive (for example, turning off `host_enabled` kicks only host sessions while keeping container sessions open).
   - Saving an `allowed_cidrs` list that excludes the caller's own IP is permitted (so administrators can configure bastion ranges ahead of time), with clear UI guidance warning against self-lockout.

5. **Refusal auditing across all browser Web Terminal routes.**
   - `audit_refusals.go` includes `GET /api/v1/compute-containers/{id}/terminal` alongside `GET /api/v1/nodes/{uuid}/terminal` (ADR 0104), so every policy refusal on either route records the actor, resolved `client_addr`, `peer_addr`, object (`node` or `compute_container`), and exact error code (`WEBTERM_SOURCE_NOT_ALLOWED`, `WEBTERM_HOST_DISABLED`, `WEBTERM_CONTAINER_DISABLED`, `WEBTERM_DISABLED`).

## Consequences

- Upgrades require no database migration and preserve existing behavior by default.
- Node and compute-container Web Terminals enforce identical switch, CIDR, and refusal-audit semantics without logic drift, while compute-container SSH keeps its independent gateway and key/network controls.
- In a multi-member control-plane cluster, saving `terminal` settings immediately disconnects non-compliant local sessions on the handling member, while other members enforce the updated policy on new admissions and subsequent session access rechecks.

<!-- translation-source-sha256: 932d7725ca8979302e57f2b87d22e2cac9625d4293b814f9063b729789da21e4 # ADR 0161: Web Terminal Source CIDR Allowlist and Separate Host/Container Switches -->

<!-- translation-source-sha256: 0f892ef4b3e1550837760998ae13136593af274e95ef7279aee905e43a33f070 ## Context -->

<!-- translation-source-sha256: efa8a8e07ddaa4eee14a893b3908ad97060f3d1819b3005c6d862b81d9da01f3 ## Decision -->

<!-- translation-source-sha256: 5f70fdbdaa8a281d67fc583d1d88811e3aa884106de7dbdc88e80ce9f7263eef ## Consequences -->
