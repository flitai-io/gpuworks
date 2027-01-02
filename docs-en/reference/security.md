# Security Defaults Checklist

## Management Sessions and API Tokens

The management API uses persistent sessions: the browser stores an opaque HttpOnly cookie, and the Bearer JWT is bound to the same session. Every authentication check queries the session and the user's current permissions. The database stores only the SHA256 hash of the random credential.

Session invalidation is handled as follows:

- Changing a password and revoking all management sessions happen in the same transaction. Signing out revokes the session associated with the credential submitted for that sign-out.
- Credentials issued before the upgrade that are not bound to a session require you to sign in again.
- SSE rechecks the session before forwarding messages. SSE and terminals also close invalidated connections through revocation events and checks every second; terminal data frames do not trigger a database query for every frame.
- After a separate process runs `reset-password`, connections also close on the next check.
- Requests that have already been authenticated and executed are not retroactively rolled back.

The credentials accepted by each entry point and their uses are:

- `/v1` requires a separate API key by default: a request without a key, or with an invalid or revoked one, returns 401, and that holds when the database contains no keys at all. Keyless access exists only when an administrator explicitly turns on the `inference_open_access` security setting (off by default); with it on, a request without a key is served anonymously, a request that presents a key is still verified, and an unreadable setting counts as off. See [OpenAI-Compatible Gateway](openai-gateway.md#认证).
- A per-node token (a separate token for each node) is used only for that node's connection and bootstrap (initial onboarding). It is not injected into the public `/install.sh`.
- The management API and MCP also accept platform API tokens (`gwp_`): only SHA-256 hashes are stored, and operations use the owning user's current role with the token's scope applied on top (read-only by default). Tokens can have an expiration and can be revoked; no token can manage tokens. MCP is disabled by default and must be enabled by an administrator.

## Administrator Password

Creating or changing an administrator password (install, first start, Change password in the console, `reset-password`) follows one set of rules:

- 8–128 Unicode characters and at most 512 bytes; no mix of case, digits or symbols is required, and Chinese text or a phrase of a few words is accepted.
- Whole passwords matching the blocklist (ignoring case and preserving digits, spaces and symbols), whole-value repetitions and sequences (such as `12345678` or `qwertyui`) are rejected. The list is short and is not a database of breached passwords.
- Control characters are not allowed. Existing passwords are not affected and keep working.

Changing and recovering:

- While you can sign in, choose **Change password** in the account menu at the top right of the console. It changes only your own password and asks for the current one; checking the current password shares the login throttle.
- Afterwards all of the user's management sessions end; platform API tokens and API keys keep working. When `initial-credentials` records this user, the server tries to delete it (`reset-password` does the same).
- For a forgotten password, an administrator runs `gpuworks reset-password` on the server; without `--password` it prompts twice in the terminal without echo, which keeps the password out of command history.
- An account can enroll an authenticator app (TOTP) under "Two-factor authentication" in the account menu, which also issues 10 one-time recovery codes (single-use, regenerable with a TOTP code); password sign-in then also asks for a verification or recovery code, see [Two-factor authentication](api.md#两步验证). Administrators can enable `require_mfa_for_privileged` under "Settings → Security" to require accounts holding `nodes.terminal` or `nodes.access` to enroll two-factor authentication (enabling requires the caller to have TOTP enrolled; unenrolled covered accounts must finish TOTP enrollment during sign-in before entering the console, and cannot remove their last primary factor while the policy is active). When the device is lost and no recovery code is available, an administrator resets the account's two-factor authentication on the accounts page; for a local administrator an operator runs `gpuworks reset-password` (which also removes all second factors and recovery codes).
- Administrators can enable step-up authentication for high-risk actions under "Settings → Security" (`high_risk_action_verification_mode`: `off` by default, or `password` / `totp` / `password_and_totp`, never below `high_risk_action_verification_min_mode` in `server.yaml`; named `step_up_mode` in 26.13 and earlier). When enabled, opening a host web terminal, loosening security/terminal/outbound/auth/session/MCP policies, upgrading the server or plugins (including enable, rollback, and overrides), rotating/importing the platform SSH key, creating a `write` platform token, granting admin, linking an external identity, or resetting another user's password/MFA requires fresh verification via `POST /api/v1/auth/step-up` (valid for 5 minutes within the same login session); tightening switches, disconnecting terminals, and routine deployments are never gated. Because step-up requires an interactive login session, enabling `high_risk_action_verification_mode` blocks `write` platform API tokens and MCP `change_api` from invoking those guarded loosening routes. Step-up state is held per server process in memory; if a cluster entry spreads requests across multiple members without session affinity, a request hitting another member will prompt again.
- The console of the experience mode cannot change its password; the main console manages it under **Settings › General › Feature experience mode**.

## Credential Encryption and Installation Files

AI service/cloud provider credentials (AI/provider) are encrypted with the server's AES-GCM secretbox. The master secret is read only from `master.key` in the data directory (generated on first startup).

### Agent Installation

- The install script downloads the agent to a temporary file and then replaces it atomically. The systemd unit and state directory are created with minimum permissions. `identity.json` is deleted only during uninstall.
- The agent's startup configuration (including the node token) is stored only in `<state>/gpuworks-agent.conf`, with permissions 0600, and is written from standard input through `gpuworks-agent configure`.
- The systemd unit, nohup's `agent-restart.sh`, and the launchd plist contain only `run --state <directory>`. The token does not appear in `ps`, `systemctl cat`, or the plist. This configuration file is deleted with the agent during uninstall.
- The offline package `/dl/gpuworks-agent.run` is publicly downloadable (like other `/dl/` files) and contains no token; the token is supplied only on the command line that runs it.

### Control Plane Installation and Upgrades

- In Linux systemd mode, `gpuworks install` runs the unit as the dedicated system user `gpuworks` by default. It explicitly falls back to root only when `--service-user root` is specified.
- The initial password is passed only through `<data>/initial-credentials` (`0600` by default; `0660` for the trusted Linux platform group). The unit file is globally readable, so the password is never written to it.
- `gpuworks upgrade` verifies the release package's sha256 before replacing it atomically. If the health check fails, it rolls back to the pre-upgrade snapshot.
- Console upgrades are governed by `console_upgrade` in `server.yaml` (default `signed_only`): online channel upgrades verify the signed release index, and browser-uploaded archives must pass embedded official Ed25519 signature (`RELEASE.sig`) and binary hash verification before the staged binary is executed (archives published before this change carry no `RELEASE.sig`; install them with `sudo gpuworks upgrade --archive <file>` on the host or temporarily set `console_upgrade: all` in `server.yaml`). Setting `console_upgrade: off` disables all console upgrades (`403 CONSOLE_UPGRADE_DISABLED_BY_SERVER_CONFIG`), requiring host CLI upgrades.
- The server neither stores nor infers its own external address. The address in node installation commands is supplied explicitly by the caller (browser, API caller, or `--server`); see [ADR 0025](../adr/0025-server-holds-no-external-address.md).
- Both installation and upgrades write audit records to `<data>/install-history.jsonl` (`0600` by default; `0660` for installations shared with the trusted Linux platform group).

## Host Access from Inference Containers

The docker arguments and mounts written by anyone who can create a deployment (a member is enough) cannot, by default, give the container access to the node itself: `--privileged`, host namespaces, capabilities beyond docker's defaults, loosened security profiles, host devices, and mounts of host system directories such as `/etc`, `/var/run` and `/var/lib` are all refused. The full list is in [Items That Take Host Access](deployment-launch-sources.md#取得宿主访问的项), and the rationale in [ADR 0129](../adr/0129-container-host-access-refused-by-default.md).

- `allow_container_host_access` in `server.yaml` (default `false`) acts as a machine-level ceiling: while `false`, `container_host_access` cannot be enabled from the console (`403 CONTAINER_HOST_ACCESS_LOCKED_BY_SERVER_CONFIG`), and host-access items introduced by custom user templates (`user`) or unsigned browser-uploaded official catalogs are also refused. Only after a server operator sets `allow_container_host_access: true` and restarts the server can a platform administrator allow host access under "Settings → Security". Upgrade note: sites that already had `container_host_access` enabled and sites using custom templates with host-access items keep running existing deployments (and built-in templates are unaffected), but must add `allow_container_host_access: true` to `server.yaml`, restart the server, and ensure the security switch is on to keep creating or cloning deployments with host-access items (see [Upgrades and Version Compatibility](../how-to/upgrade-and-compatibility.md)). The same switches decide whether a platform administrator can create and start [privileged compute containers](../explanation/compute-containers.md#特权容器).
- The switch allows nothing for deployments outside the default tenant: any host path, named volume or host access item is refused, and an edit does not keep an existing one. Accounts of those tenants also start evaluations from the server only, not from a node (403 `BENCHMARK_NODE_ORIGIN_NOT_ALLOWED`).
- Such arguments brought by trusted built-in templates (`upstream`) still apply and are only warned about in evaluation.
- Deployments that already carry these items are not affected by the switch and keep running; members may keep them when editing but cannot add new ones, and a clone is refused.
- Mounts are judged by the path as written; a symlink on the node pointing at a protected directory is not caught.
- Among a deployment's environment keys, the switches a vendor's runtime reads to hand over host devices (such as `NVIDIA_MOFED=enabled`) share the same setting as these items; the Ascend options that change host state (`ASCEND_VNPU_SPECS`, `ASCEND_RUNTIME_OPTIONS`) are refused whatever the setting says; card selection keys are only warned about, and the agent makes them unread. See [Environment Variables Vendor Runtimes Read](deployment-launch-sources.md#厂商运行时读取的环境变量).

## Directory Permissions for udocker/runveil

When a root agent runs udocker/runveil as the dedicated user (`udocker`), the state directory contains both the patched PRoot and runtime-mounts that this user must execute or access, and the agent's private identity and logs.

Before each use of the runtime, the agent checks whether the dedicated user can “traverse” (x) the state directory, meaning it can pass through the directory to access files for which it has permission. **If the directory is already traversable, it is left unchanged**, and the permission-granting checks below are skipped.

Only when traversal is unavailable and extra permissions are needed does the agent check the state directory's ownership and write permissions. If the directory is not owned by the agent or is writable by the group or others, it reports an error without making changes. If the checks pass, it grants only traversal permission on the state directory itself, without permission to list the directory or write to it:

| State Directory Group Permissions | Agent Action |
|---|---|
| The group has no permissions, or is already the dedicated user's primary group | Change the group to the dedicated user's primary group and add g+x; directories created by the agent change from 0700 to 0710 |
| The group already has its own permissions and is not the dedicated user's primary group | Keep the group unchanged and add only o+x; 0750 becomes 0751 |

Parent directories are normally managed by operations staff; the agent checks them but does not modify them. AutoDL containers have one exception: when a root agent prepares a path for a non-root runtime user, and either the configured path or its resolved symlink target lies under `/root`, the agent may add only the required search bit (g+x or o+x) to `/root`, provided it is root-owned and not writable by group or others. This does not grant directory listing or write access, and other parent directories remain unchanged. For other parent directories that cannot be traversed, udocker initialization logs only a warning: image management and runveil troubleshooting commands remain available, but starting a workload fails. Preparing runtime-mounts, however, reports an error.

Private files retain their own 0600 permissions.

## Network Connections and Terminal Access

- `X-Forwarded-For` is trusted only for explicitly configured IPs/CIDRs and is used to record the source address of agent connections. TLS is usually terminated by a trusted reverse proxy.
- server_dial uses an HMAC challenge derived from the node token. Temporary preflight/peer ports use a one-time token and a TTL (validity period), and close when finished.
- Service network forwarding is enabled when the node has a service network. The agent listens on port `19443` of the service IP:
  - It uses TLS 1.3, with keys derived from the node token through HMAC. The gateway verifies a pinned public key and does not rely on a CA.
  - Every connection must first present `HMAC(node token, instance UUID)` and can forward only to a loopback port of an instance running on that node.
  - Tokens are not stored in the database or displayed in the UI. Inference engine ports remain published only on `127.0.0.1`.
  - Regenerating the node token rotates the TLS keys and all instance tokens together.
- The gateway's Playground entry point returns 404 for paths outside the API contract. Public `/v1` does not perform this check and lets the engine handle them; see [OpenAI-Compatible Gateway](openai-gateway.md#支持的操作). Sleeping or unavailable instances return 503. Logs redact external commands and credentials.
- Web terminals (node host, inference container, and compute container terminals) are subject to `webterm_max_mode` in `server.yaml` (`off` / `container` / `host`, default `host`), per-node agent sovereignty (`--enable-web-terminal-host` / `--enable-web-terminal-container` and the `gpuworks-agent web-terminal` hot-control CLI over the `0600` `<state>/agent.sock`, both enabled by default), the platform kill switch (`enabled`), independent host/container switches (`host_enabled` / `container_enabled`, both default `true`), a source CIDR allowlist (`allowed_cidrs`, up to 64 IPv4/IPv6 CIDRs, default empty = unrestricted, matched against the client IP resolved through `TrustedProxies`, refusing with 403 `WEBTERM_SOURCE_NOT_ALLOWED` and recording an audit event), concurrency limits, idle timeouts, and audit policies (see [ADR 0161](../adr/0161-web-terminal-cidr-allowlist-and-target-switches.md)). Turning off the kill switch or either target switch, or narrowing `allowed_cidrs`, immediately disconnects active sessions that are no longer permitted (`TERMINAL_DISABLED_BY_POLICY`) while leaving compliant sessions open; loosening any switch or widening/clearing `allowed_cidrs` requires step-up authentication when `high_risk_action_verification_mode` is enabled; disabling on the node or expiring a temporary allow window immediately terminates matching sessions (`TERMINAL_NODE_WINDOW_EXPIRED` / `WEBTERM_DISABLED_ON_NODE`); the admin disconnect endpoints (`disconnect-all` / single `disconnect`) act on active sessions held by the server member handling the request (`TERMINAL_DISCONNECTED_BY_ADMIN`).
- Live Web Terminal command risk guard is enabled in `enforce` mode by default (configured under **Settings → Security** via `webterm_guard_mode`: `enforce` / `observe` / `off`, and `webterm_guard_auth_mode`: `auto` / `password` / `totp` / `password_and_totp`; loosening either setting is gated by `high_risk_action_verification_mode`, and `webterm_guard_mode` cannot go below `webterm_guard_min_mode` in `server.yaml`, which defaults to `enforce`, so edit that file and restart before choosing observe or off):
  - Ordinary single keystrokes pass straight to the PTY for native echo, while submit newlines and multi-line/large pastes (`> 4 KiB` deep-scanned; hard cap `64 KiB` returns `WEBTERM_GUARD_PASTE_TOO_LARGE`) are evaluated before reaching the PTY using de-obfuscation, segment splitting, and an embedded quantized pure-Go model. Suspicious commands that show a specific risk (such as piping a remote script into a shell, changing `authorized_keys`, reading a credential file, reading the control plane's `master.key`, archiving or copying `/opt/gpuworks` or its data directory to another machine, or turning off the firewall) pause for in-session verification (cancelling sends `Ctrl+U` to clear the prompt). Running a reverse shell or a crypto miner, sending out the agent credential, 3 failed verifications in a row, or cancelling 3 suspicious commands within 5 minutes terminates the session (`TERMINAL_TERMINATED_BY_GUARD`), clears cached step-up state, and applies exponential backoff (`1m -> 5m -> 15m -> 60m`, starting at 5 minutes for an attack command; `WEBTERM_GUARD_COOLDOWN`, covering node and compute container terminals). Searching for, stopping, quarantining, or deleting such programs (for example `ps aux | grep xmrig`, `systemctl stop xmrig`, or `mv /tmp/xmrig /root/quarantine/`) is not affected, and neither is archiving the installation directory on the same machine. The server log and audit events record only the outcome, reasons, and score, never the command.
  - Cross-node fan-out rate limiting tracks distinct host nodes opened per user within 5 minutes (with `high_risk_action_verification_mode` on, >4 requires one new step-up verification, which covers the rest of that burst; >8 refuses with `WEBTERM_GUARD_FANOUT`).
  - Agents report whether a program is reading hidden input with the backward-compatible `TermEcho` terminal frame (`0x04`, 1-byte flag; older agents omit it safely), which pauses command buffering and inspection while a `sudo`/`ssh` password is typed; full-screen programs (alternate screen) pause it too.
  - The guard sees only the keys the browser sends. It stops slips, bad pastes, and plain attack commands, and is not a security boundary: commands recalled from history, input inside full-screen programs such as `tmux`, and the contents of script files are not inspected. To limit who can run commands, use `webterm_max_mode`, the node's local policy, and account permissions.

For security model tradeoffs (reliance on reverse proxy TLS, token visibility in target processes, and trust boundaries), see [Security Model](../explanation/security-model.md). Production deployments should also back up the database and master key, and rotate the admin password/API key.

<!-- translation-source-sha256: c9ce93fd4823244e35879da7e24461e9a84ffec265a5fcfbcd2ec63319e6ebcb # Security Defaults Checklist -->

<!-- translation-source-sha256: aac3119b73509a682a6ec67c6f42ef53ec1fdfa62b50855dc07acf49b1423697 ## Management Sessions and API Tokens -->

<!-- translation-source-sha256: d78ba4fed09c9d08e525bb38f7fd559da95d337ef77ab891f217587c54ae3630 ## Administrator Password -->

<!-- translation-source-sha256: bb990b7fda19035c050662b07f523381206c5e0c76b29c7cb2e23a7b4d71adb1 ## Credential Encryption and Installation Files -->

<!-- translation-source-sha256: 582510246b3bea0f808e8375b784ba9f6999a3cc1002313cdafa4cf3102eddc4 ### Agent Installation -->

<!-- translation-source-sha256: a5b0ca4f1004529de5d2b56ed5ab759470dd2584cf97d5c1b686adf552ab7c48 ### Control Plane Installation and Upgrades -->

<!-- translation-source-sha256: f04aa29bb80d1ea102c19e96663c6fadc8c8d4460fdbacc6602a1d118b91a91f ## Host Access from Inference Containers -->

<!-- translation-source-sha256: fd0c5424e439da2be0e3d92acedded1073cc6c0326c12004f973de495eab8d24 ## Directory Permissions for udocker/runveil -->

<!-- translation-source-sha256: 7a4f72f4a90e19f1b7c2f7f29192f587fb636c48aab3ca157a5f0f53d429868e ## Network Connections and Terminal Access -->
