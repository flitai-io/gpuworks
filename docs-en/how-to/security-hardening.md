# Build a Secure and Trustworthy Production Environment

This guide is for platform architects, operations leads, and security engineers deploying and operating GPUWorks in production. It explains the security design philosophy and overall trust architecture, then walks through actionable hardening practices across networking, authentication and sign-in, control-plane machine-level configuration, compute-node sovereignty and container isolation, and audit and incident response.

For detailed reverse-proxy and TLS templates on single servers or clusters, see [Production Deployment](deploy-production.md). For the full inventory of security defaults and trust boundaries, see [Security Defaults Checklist](../reference/security.md) and [Security Model and Trust Boundaries](../explanation/security-model.md).

## Design Philosophy: Preventing Cross-Boundary Escalation Without Breaking Usability

GPUWorks security design follows four core principles:

1. **Do not fight equal privilege; stop cross-boundary escalation and blast-radius expansion**: Once an attacker holds `root` on the server host, defenses inside the server process cannot stop them; once an attacker holds `root` on a compute node, `gpuworks-agent` on that node cannot stop local `root`. What matters is guarding every boundary crossing: a leaked inference API key must never touch the control plane, a stolen browser session must not open a host shell or weaken policies without fresh verification, and even a compromised web administrator password must not escalate effortlessly into server code execution or `root` across every GPU node in the fleet.
2. **Close all escalation paths together to avoid the weakest-link effect**: Blocking Web Terminal alone achieves little if an attacker with web admin access can still enable privileged containers or upload an unsigned archive to replace the server binary. GPUWorks closes all three host-escalation paths—host Web Terminal, container host access, and console upgrades—behind host-`root`-owned ceilings in `server.yaml`.
3. **Tightening is always frictionless; only loosening or elevation prompts for verification**: Disabling Web Terminal, disconnecting active terminal sessions, disabling MCP, tightening outbound or session policies, revoking tokens, disabling plugins, and routine model deployments never ask for extra verification so incident containment stays instantaneous. Only loosening policies, opening a host terminal, or elevating privileges triggers step-up authentication.
4. **Tiered defaults protect upgrades for existing users**: High-risk capabilities not needed for routine inference default to strict—mandatory `/v1` API keys, `allow_container_host_access: false`, and `console_upgrade: signed_only`. Workflow-sensitive controls stay smooth out of the box and tighten with a single setting—`webterm_max_mode: host`, `high_risk_action_verification_mode: off`, and node terminals enabled by default.

The diagram below illustrates how GPUWorks separates control across three planes (Web console, control-plane `server.yaml`, and node-local CLI) so compromised web credentials cannot raise host or node ceilings:

![Three Separate Control Planes: Why UI Cannot Raise Ceilings](../assets/diagrams/security/en/security-escalation.png)

## Overall Security Architecture and Three Trust Boundaries

GPUWorks ships as two static single binaries: the `gpuworks` control plane and `gpuworks-agent` on each GPU node. Three explicit trust boundaries separate network ingress, the control plane, compute nodes, and inference containers—while staying candid about where software boundaries stop (once an attacker holds `root` on a host, software running on that host is no longer a boundary):

![Three Trust Boundaries in GPUWorks](../assets/diagrams/security/en/security-architecture.png)

> **Mandatory 5-Item Baseline for Public and High-Risk Environments**
>
> GPUWorks defaults to smooth out-of-the-box setup on trusted intranets. Before exposing `/v1` inference publicly or running in multi-team, internet-reachable environments, complete all five items:
>
> 1. **Separate ports and configure `trusted_proxies`**: Split management and `/v1` inference onto separate listeners, place the console behind VPN, bastion, or IP-allowlisted HTTPS proxy, and list proxy source IPs in `trusted_proxies` so brute-force throttling does not lock out all admins.
> 2. **Enforce TOTP 2FA and step-up re-authentication**: Enroll TOTP for every administrator and set `high_risk_action_verification_mode` to `totp` or `password_and_totp` under Settings → Security.
> 3. **Disable Web Terminal on both server and compute nodes**: Set `webterm_max_mode: off` in `server.yaml` and restart the server; on compute nodes, pass `--enable-web-terminal-host no --enable-web-terminal-container no` at install time, or run `sudo gpuworks-agent web-terminal --disable-host --disable-container` live on existing nodes (if container troubleshooting is still needed, tighten the server to at most `container`, disable host terminals on nodes, and grant `--enable-host 30m` only during troubleshooting).
> 4. **Keep host access off and lock console upgrades**: Leave `allow_container_host_access: false` and set `console_upgrade: off` on public servers (or at minimum keep the default `signed_only`, never `all`).
> 5. **Issue least-privilege tokens and review audit logs**: Scope platform tokens to minimum permissions, review audit logs regularly, and keep the 30-second containment runbook at hand.

## Network Architecture and Traffic Isolation

![Minimum Exposure Topology for Public Networks](../assets/diagrams/security/en/security-network.png)

### Separating Console, Agent, and Inference Listeners

Avoid binding the management console, node onboarding, and public inference gateway together on `0.0.0.0`. Split `listen.console`, `listen.agent`, and `listen.gateway` explicitly in `server.yaml`. The server binds only the listed interface addresses and answers `404` on paths not served by that listener:

```yaml
listen:
  # Office ops network or VPN NIC only: Web UI, management API, and Playground
  console:
    - 10.10.0.10:8800
  # Compute-node management network NIC only: /api/v1/agent/connect, /install.sh, /dl/*
  agent:
    - 10.20.0.10:8800
  # Application / DMZ network NIC only: /v1 and /serve/*
  gateway:
    - 172.16.0.10:8800
```

The server always keeps a local `127.0.0.1` maintenance listener for local upgrades, health checks, and same-host commands, preventing accidental lockouts without exposing maintenance routes externally. See [Configuration Reference](../reference/configuration.md#监听规则).

### Ingress HTTPS and Preserving Real Client IP Addresses

Production deployments must use HTTPS, either with native TLS 1.2+ via `tls_cert_file` and `tls_key_file` in `server.yaml`, or behind an L7 reverse proxy or L4 load balancer.

Whichever ingress topology you use, **the ingress must pass the real client IP to GPUWorks**:

- **L7 reverse proxy**: Configure Nginx or your cloud L7 gateway to forward `X-Forwarded-For`, `X-Forwarded-Host`, `X-Forwarded-Proto`, and `X-Forwarded-Port`, and list only the proxy's source IP or controlled subnet in `trusted_proxies` in `server.yaml`—never `0.0.0.0/0`. If the proxy rewrites the external address and clients omit `Sec-Fetch-Site`, register exact browser origins in `trusted_origins` to prevent `403 MANAGEMENT_ORIGIN_REJECTED` on management writes.
- **L4 TCP passthrough**: Enable PROXY protocol v2 on both ends for HAProxy `mode tcp` or network load balancers by setting `proxy_protocol_from` in `server.yaml` and adding `send-proxy-v2` and `check-send-proxy` on HAProxy backend lines.

Login brute-force throttling tracks failures by both **account** and **client IP**: five failures from one address return `429 LOGIN_THROTTLED` with exponential backoff up to 15 minutes. If the ingress does not pass real client IPs, every administrator behind that proxy shares a single throttle bucket, so five typos from one client lock out everyone and access logs lose real source addresses. See [Production Deployment](deploy-production.md#反代与-tls) for complete templates.

### Encrypted Node Links, Outbound Anti-SSRF, and Compute-Container Isolation

- **Agent transport and service-network encryption**: Agents dial out over dual-lane WSS + yamux (`ctrl` and `data`), requiring no inbound ports on compute nodes. Restricted networks can use `server_dial` with per-node token HMAC challenges. When a service network is configured, the gateway connects to node port `19443` over TLS 1.3 with pinned keys and per-instance HMAC tokens; inference engine ports remain bound strictly to `127.0.0.1` on the node.
- **Control-plane outbound anti-SSRF**: Before making outbound HTTP calls, the server validates every DNS answer, pins the connection to the validated IP, re-checks every redirect hop, and permanently blocks cloud metadata `169.254.169.254`, link-local, and reserved addresses. High-sensitivity intranets should enable `outbound_restrict_private_hosts: true` under Settings → Security or in `server.yaml` and list only required internal hosts in `outbound_allow_private_hosts`.
- **Compute-container HTTP isolation**: When exposing Jupyter, TensorBoard, or other container web apps, prefer wildcard-domain routing such as `https://*.apps.example.com` on a different hostname from the console. Port-pool mode shares cookies across ports on the same hostname, allowing untrusted container pages to read sibling container cookies or interfere with console sign-in cookies.

## Authentication, Sign-In, and Privilege Convergence

### Persistent Sessions, Passwords, and Two-Factor Authentication

The management console uses server-side persistent sessions with `HttpOnly` opaque cookies, adding `Secure` automatically on HTTPS entries. Every request verifies session validity and current role against the store:

- Configure `session_idle_timeout` and `session_max_lifetime` in `server.yaml`; background read polling and SSE heartbeats do not extend idle timeouts.
- Changing a password or running `sudo gpuworks reset-password` atomically revokes all active management sessions for that user and disconnects live SSE streams and Web Terminals.
- New and updated passwords accept 8–128 Unicode characters, encouraging passphrases while rejecting common weak passwords, repeated strings, and sequential patterns. All administrators should enroll TOTP under Account → Two-factor authentication.

### Enterprise SSO and the Local-Admin Escape Hatch

When integrating external identity connectors, tighten local password and provisioning policies in `server.yaml`:

```yaml
auth:
  # local_admin: only local administrators can sign in with passwords; all other users sign in via SSO
  local_password: local_admin
  external:
    # existing: allow only external identities explicitly linked by an administrator
    provision: existing
```

GPUWorks never auto-merges external identities by username or email, preventing account takeover from misconfigured identity providers. Keeping `local_password: local_admin` preserves local password login for the bootstrap local administrator so operators retain recovery access even during an SSO outage.

### Step-up Authentication for High-Risk Actions

Administrators can enable step-up authentication under Settings → Security (`password`, `totp`, or `password_and_totp`).

![Checkpoints on Three High-Risk Paths](../assets/diagrams/security/en/security-stepup.png)

Key behaviors and boundaries:

- **Guarded actions**: Opening a host Web Terminal; loosening security, terminal, outbound, auth, session, or MCP policies; upgrading the server or plugins (including enable, rollback, and overrides); rotating or importing the platform SSH key; creating a `write` platform token; granting admin; linking external identities; and resetting another user's password or MFA.
- **Independent factor expiry and anti-lockout**: One verification covers 5 minutes of actions within the same session, with password and TOTP expiries tracked independently so verifying one factor never stretches the other. Before switching modes, the server verifies that the caller already has a local password or TOTP enrolled so administrators cannot lock themselves out.
- **Not turned off from the console**: The setting lives in the database, and while it asks only for the password, whoever stole the password can turn it off first. With `high_risk_action_verification_min_mode` in `server.yaml`, the console cannot loosen it below that.
- **Blocking token bypass**: Once `high_risk_action_verification_mode` is enabled, guarded loosening routes require an interactive login session, blocking `write` platform API tokens and MCP write tools from invoking them.
- **Cluster note**: Step-up state lives in each server member's memory; if a cluster ingress spreads requests across members without session affinity, a request landing on another member prompts again.

### Strict Separation of Credential Classes

| Credential Class | Plane | Boundary & Best Practice |
|---|---|---|
| Management login session | Web Console & management API | Interactive human use; bounded by idle/max lifetime, TOTP, and step-up |
| Platform API token `gwp_` | Automation, CI/CD, MCP | Stored as SHA-256 only; effective permission is user role intersected with scope; defaults to `read`; always set expiry; no token can manage tokens |
| Inference API key | `/v1` data plane & batch API | Enforced by default; scope to specific deployments; keep `inference_open_access` off in production |

## Control-Plane Machine-Level Hard Configuration

Switches stored in the database are convenient for daily operations, but an attacker with web admin credentials can toggle them back on. GPUWorks keeps five machine-level limits in host-`root`-owned `server.yaml`, which the web UI and API can read but not loosen, taking effect on server restart:

```yaml
# Maximum Web Terminal mode: off | container | host (default: host)
webterm_max_mode: container

# Floor of the Web Terminal command guard: enforce | observe | off (default: enforce)
webterm_guard_min_mode: enforce

# Floor of the verification before high-risk actions: off | password | totp | password_and_totp (default: off)
# Have every administrator enroll two-factor authentication before a value with totp
high_risk_action_verification_min_mode: totp

# Allow console container_host_access and host-access options from untrusted templates (default: false)
allow_container_host_access: false

# Console upgrade policy: off | signed_only | all (default: signed_only)
console_upgrade: signed_only
```

### Signed Console Upgrades for Both Online and Air-Gapped Sites

- Both online upgrades and air-gapped single-file browser uploads share the same Ed25519 trust chain: official `.tar.gz` archives embed `RELEASE.sig`, so offline operators upload one archive as before without managing separate signature files.
- Because the open-source repository contains only the public key, the running server rejects self-built or forged archives before executing them.
- Developers testing local builds can run `sudo gpuworks upgrade --archive <file>` on the host or set `console_upgrade: all` on dev servers without touching signing keys.

### Real-Time Terminal Kill Switch and Host Least Privilege

- **1-second disconnect**: The session guard re-checks login session validity, the terminal kill switch, and `webterm_max_mode` every second. Turning off the console kill switch syncs across cluster members and disconnects all live host, inference-container, and compute-container terminals within 1 second; the active-sessions view also supports per-session and disconnect-all controls.
- **Non-root service user and key permissions**: Linux systemd installations run under the dedicated non-`root` `gpuworks` system user by default; `<data>/master.key`, the database, and initial credentials enforce `0600` permissions and tighten existing files on startup and upgrade.
- **Storage path guards and plugin isolation**: `storage_denied_paths` blocks sensitive host directories such as `/etc`, `/proc`, `/sys`, `/dev`, `/var/run`, and `/var/lib/docker` by default. When running third-party plugins, configure `require_isolation: landlock`, `deny_permissions`, and `auto_approve_unchanged: false` under `plugins` in `server.yaml`; see [Plugin Trust and Site Policy](../reference/configuration.md#插件的信任与站点策略).

## Compute-Node Sovereignty and Container Isolation

### SSH-Free Onboarding and Credential Hygiene

GPUWorks supports SSH-free node onboarding via a one-time install command where the agent connects outward to the control plane—no node SSH passwords stored in the database and no platform SSH public key required on nodes. Each node's per-node token lives solely in `0600` `<state>/gpuworks-agent.conf`, never in `ps`, systemd unit files, or restart scripts.

### Agent-Side Local Terminal Sovereignty and Hot-Toggle CLI

For shared or high-sensitivity compute nodes, local operators keep final authority over terminal access in two steps:

1. **Declare baseline at install time**: Pass `--enable-web-terminal-host=no --enable-web-terminal-container=yes` during installation. Future reinstalls or upgrades preserve existing local flags unless explicitly overridden.
2. **Hot-toggle without restarting the agent**: Adjust local policy live over the `0600` `<state>/agent.sock` Unix socket without editing files, restarting `gpuworks-agent`, or interrupting running inference containers:

```bash
# Temporarily allow host and container terminals for 30 minutes (in-memory timer; auto-closes and disconnects on expiry)
sudo gpuworks-agent web-terminal --enable-host 30m --enable-container 30m

# Permanently disable host terminal and allow container terminal (disconnects in memory first, then persists)
sudo gpuworks-agent web-terminal --disable-host --enable-container forever

# Inspect active local terminal policy and remaining temporary grant
sudo gpuworks-agent web-terminal status
```

### Container Escape Redlines and Multi-Tenant Boundaries

- **Custom host-access refusal**: Under `allow_container_host_access: false`, `--privileged`, host namespaces, extra capabilities, loosened security profiles, host devices, sensitive host directory mounts, and device-exposing vendor environment variables are refused across custom deployment overrides, cloned deployments, and web-imported custom templates; see [Deployment Launch Sources](../reference/deployment-launch-sources.md#取得宿主访问的项).
- **Built-in trusted template redline**: Official built-in templates embedded in the binary or synced via signed channels are guarded by automated tests that prohibit `--privileged` and host-escape options, permitting only a tiny audited set of engine requirements; existing running deployments are unaffected.
- **Non-default tenant isolation**: Non-default tenants are unconditionally refused host path mounts, named volumes, host-access options, and node-originated benchmarks regardless of console switches.
- **Playground sandbox**: Model-generated HTML previews execute inside an opaque-origin `iframe` sandbox without `allow-same-origin` and with network requests blocked by CSP by default, preventing access to console sessions.

## Tiered Hardening Blueprints

Choose the baseline that matches your team's compliance requirements:

| Dimension | Tier A: Team Dev / Internal Trial | Tier B: Standard Production (Recommended) | Tier C: Financial / High-Sensitivity Zone |
|---|---|---|---|
| **Network & TLS** | Intranet or reverse-proxy HTTPS | Mandatory HTTPS + 3-plane `listen` + real client IP | Native TLS 1.2+ or isolated proxy + physical NIC split |
| **Sign-In & Identity** | Strong password + admin TOTP | Enterprise SSO + TOTP for all admins + `session_idle_timeout: 8h` | `local_password: local_admin` + `provision: existing` + `session_idle_timeout: 2h` |
| **Step-up Mode** | `off` or `password` | `totp` or `password_and_totp` | `password_and_totp` |
| **`webterm_max_mode`** | `host` | `container` | `off` |
| **`webterm_guard_min_mode`** | `enforce` | `enforce` | `enforce` |
| **`high_risk_action_verification_min_mode`** | `off` | `totp` | `password_and_totp` |
| **Agent Local Terminal** | Defaults enabled | `--enable-web-terminal-host=no` at install | Both disabled; `30m` local grant only during troubleshooting |
| **`allow_container_host_access`** | `false` | `false` | `false` |
| **`console_upgrade`** | `signed_only` | `signed_only` | `off` (host CLI upgrades only) |
| **Outbound Private Policy** | `false` | Enable with exact allowlist as needed | `outbound_restrict_private_hosts: true` + minimal allowlist |
| **`/v1` Inference Gateway** | Mandatory API keys | Mandatory API keys + deployment scoping | Mandatory API keys + regular rotation + dedicated listener |

### Recommended Tier B `server.yaml` Reference

```yaml
listen:
  console:
    - 10.10.0.10:8800        # Office ops network / VPN only
  agent:
    - 10.20.0.10:8800        # Compute-node network only
  gateway:
    - 172.16.0.10:8800       # Application / API gateway network only

data_dir: /opt/gpuworks/server/data

# Exact source IP/CIDR of your reverse proxy; never 0.0.0.0/0
trusted_proxies:
  - 10.10.0.5/32

session_idle_timeout: 8h
session_max_lifetime: 72h

# Machine-level anti-escalation limits
webterm_max_mode: container
webterm_guard_min_mode: enforce
# once every administrator has enrolled TOTP
high_risk_action_verification_min_mode: totp
allow_container_host_access: false
console_upgrade: signed_only

# Recommended when integrated with enterprise SSO
auth:
  local_password: local_admin
  external:
    provision: existing

usage_report: false
```

Restart the server, confirm under Settings → Security that `inference_open_access` and `playground_preview_network` stay off, enroll TOTP for administrators, and enable `high_risk_action_verification_mode`.

## Audit, Key Backup, and Incident Containment

### Audit Trail and Key Backups

- **Complete write audit log**: Every management write route and sensitive read appends to the hash-chained audit store without recording plaintext passwords, secrets, sensitive request bodies, or external identity subjects; see [Audit Event Storage and Hash Chain](../reference/audit-events.md). Set audit retention under Settings → Data retention according to compliance policy.
- **Back up critical assets**: Maintain encrypted off-host backups of `<data>/master.key` and the control-plane database. Losing `master.key` makes encrypted cloud credentials, AI keys, and the platform SSH private key unrecoverable. Review `<data>/install-history.jsonl` periodically to audit control-plane installs and upgrades.

### 30-Second Containment Runbook on Suspected Compromise

All containment actions below are tightening actions and never prompt for step-up authentication:

1. **Clear live terminals in 1 second**: Turn off the Web Terminal kill switch or click Disconnect All under Settings → Terminal to drop every active session cluster-wide within 1 second. If the control plane itself is suspect, run `sudo gpuworks-agent web-terminal --disable-host --disable-container` directly on affected nodes.
2. **Revoke all sessions atomically**: Change the compromised account's password or run `sudo gpuworks reset-password` on the server host to revoke all active management sessions and drop live SSE streams and terminals.
3. **Audit persistent credentials**: Revoke suspicious `gwp_` tokens under Platform API Tokens, check Accounts for unexpected administrators or linked external identities, and rotate the platform SSH key and affected per-node tokens if needed.

<!-- translation-source-sha256: 8d58f16ca62b837933f2e3215ce359e2bc93c7ab94d320b746cea14f636bff4b # Build a Secure and Trustworthy Production Environment -->

<!-- translation-source-sha256: e410be53391e6785ba50a8fb05c17269473252eada09e853e9157dc769358410 ## Design Philosophy: Preventing Cross-Boundary Escalation Without Breaking Usability -->

<!-- translation-source-sha256: a7864c0b2396c0aaabf78a9fc8ff03fb6a4408f65c832f726da6ba73f2bd0b80 ## Overall Security Architecture and Three Trust Boundaries -->

<!-- translation-source-sha256: db9b063e272108358c0ab1d41344828c5d9f1a9ad5a1301effd4cab8387f4a72 ## Network Architecture and Traffic Isolation -->

<!-- translation-source-sha256: 8efdc080faeb24890ddb956e5379278c65fe29491f43c8a8469d95985b396004 ### Separating Console, Agent, and Inference Listeners -->

<!-- translation-source-sha256: 1fdaf9856e038b6581b9ab3d3f285600604329326270e521e20023f898459973 ### Ingress HTTPS and Preserving Real Client IP Addresses -->

<!-- translation-source-sha256: 549ddb55a04e2ede345ddd897f94030281d20e9d6d7942eae2cc6f4e8b728101 ### Encrypted Node Links, Outbound Anti-SSRF, and Compute-Container Isolation -->

<!-- translation-source-sha256: d20ea2bceb9e15f47908a3baf1356495df912ae1122e0520afe2cf638fa896fa ## Authentication, Sign-In, and Privilege Convergence -->

<!-- translation-source-sha256: def48c175b81eb9b950e416578413eb39ff93d23bca909812c0636f7efe6f768 ### Persistent Sessions, Passwords, and Two-Factor Authentication -->

<!-- translation-source-sha256: 6ccfe4a15d2cbf5e4049a550a26dcb2b3cb3c4365544f899b07c659c26da97fb ### Enterprise SSO and the Local-Admin Escape Hatch -->

<!-- translation-source-sha256: 66a2f6d5add247f93612dccb15d61743267cdf3cdb30581c986097ac8a645954 ### Step-up Authentication for High-Risk Actions -->

<!-- translation-source-sha256: 8e024f87003465719728a484578b25e91c4d3cb6daff9868887c258c3c43fa45 ### Strict Separation of Credential Classes -->

<!-- translation-source-sha256: 22d8c73c04f0f539c890c2f87950f220ada2c4f7893c7977f0a1ac5f67b967b2 ## Control-Plane Machine-Level Hard Configuration -->

<!-- translation-source-sha256: 68330ddab47266a5bdb4c0d206281f8807390b14f5aecad0b5e72c8911878f1d ### Signed Console Upgrades for Both Online and Air-Gapped Sites -->

<!-- translation-source-sha256: eee16f38e518aec8a722f8eade809fe2863ed219332f5fd10529f85a50f0efcb ### Real-Time Terminal Kill Switch and Host Least Privilege -->

<!-- translation-source-sha256: a528b05740b7b7c6b28885219067eb517223b96475b2e13e2735f4944aca5617 ## Compute-Node Sovereignty and Container Isolation -->

<!-- translation-source-sha256: ddfb41fe9c32be1415731202db042b853d7fc167d7dc6986c37ed7dccd4219ba ### SSH-Free Onboarding and Credential Hygiene -->

<!-- translation-source-sha256: 7a3525b9f39c2337a59b631a0632fa2b486a49869128fee255eaa2a370a77959 ### Agent-Side Local Terminal Sovereignty and Hot-Toggle CLI -->

<!-- translation-source-sha256: 00773aa082e9c457ad5fb8e335a7418accd24b664718009d9b9f23e10332f0f2 ### Container Escape Redlines and Multi-Tenant Boundaries -->

<!-- translation-source-sha256: 843ac70c3f278265e24746864a84153f2c3515deef237a4cf17cdde2bf560a11 ## Tiered Hardening Blueprints -->

<!-- translation-source-sha256: 25763b0354686bce1437bc6bea133022550cfb73428eeca3d5656912019de206 ### Recommended Tier B `server.yaml` Reference -->

<!-- translation-source-sha256: 641edfc71ec9639cf28d6726ad60463d8f35e9d3ef3da3cd8ae72252c1912816 ## Audit, Key Backup, and Incident Containment -->

<!-- translation-source-sha256: 2352e5ba872edefb161bb33a16b8a244749b9b3d14946a2618b2478616f87ba1 ### Audit Trail and Key Backups -->

<!-- translation-source-sha256: a9276c78f16d959aa8b369f92f43870645e1476f6540291af5a54eb8d2f344f6 ### 30-Second Containment Runbook on Suspected Compromise -->

<!-- translation-localized-code-block: b899013c203ee6b964f323581d0cbdc7f1080b7637c4214229052722fe4c5227 eb87a8833e8948f8ff076496cc6921adba0000f60bfd687032cc393b3d773b05 -->

<!-- translation-localized-code-block: b3f6630d706d64aa0c0230a7f07cf32ee8945573d4cbcb3b9c24fa093af2cbfc e2aad380fcb3491d687481f686e5e4f17ccebeb89e4358cb55e6413d28f2c63c -->

<!-- translation-localized-code-block: 2827bc3a60a0a7c5af3e318b6e52f9ceb0f115a422c23466fc4a5371f4cb2983 84bd497dbb6f63d77027104844f2ded3b2cbab6093f4ae2b71ba68eb9ae20b96 -->

<!-- translation-localized-code-block: 38f47568617e053cd778ea594690522072f1daa1a59398293cc6be96d1d5e413 fc9a5135789dd7b5397e4feef9757facbcb2b0d65c669a310c032c6fab4405e0 -->

<!-- translation-localized-code-block: b6956650e78ba18e2b1549be207c2b3842b620304d6b3c8bfffac5a80fc2f0d6 74cf3c9f440f39cf9fb78637c1ea2616c1ec22b3fc5d3c42799c858b5e6a6835 -->
