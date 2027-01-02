# ADR 0160: One-Time MFA Recovery Codes, Mandatory Privileged Enrollment, and Out-of-Band Recovery

Date: 2026-12-31 · Status: Accepted; extends [ADR 0143](0143-multi-factor-sign-in.md), defines the boundary with [ADR 0136](0136-tenant-accounts-sign-in-and-compatibility.md) (tenant account sign-in), and adds `MFARecoveryCode` to [ADR 0094](0094-tenant-as-ownership-scope.md) decision 9

## Context

[ADR 0143](0143-multi-factor-sign-in.md) implemented two-step TOTP sign-in, self-service enrollment and removal, administrator MFA reset, and `gpuworks reset-password` clearing, leaving **one-time recovery codes** and **mandatory MFA for privileged accounts** as follow-up work. This ADR completes both capabilities:

1. Users who lose or replace their authenticator device need one-time recovery codes issued automatically upon TOTP enrollment, redeemable once during the second sign-in step, and regenerable with their current password and TOTP code.
2. Operators need a platform security policy switch requiring accounts with high-sensitivity permissions (`nodes.terminal` or `nodes.access`) to have two-factor authentication enabled: unenrolled accounts must finish TOTP enrollment during sign-in before any session is created, receive their one-time recovery codes once, and enrolled accounts under the policy cannot remove their last primary factor.
3. This ADR also defines how these rules interact with multi-tenant accounts and sign-in under [ADR 0136](0136-tenant-accounts-sign-in-and-compatibility.md).

## Decisions

1. **Recovery codes join the existing MFA method list and per-method material model.**
   - `internal/server/mfa` adds `MethodRecoveryCode = "recovery_code"` after `MethodTOTP` in `mfa.Methods()`, along with `mfa.IsPrimary(Method)` (`totp` is currently the only primary factor; `recovery_code` is a backup factor attached to a primary factor).
   - A new tenant-owned table `mfa_recovery_codes` (entity `MFARecoveryCode`, carrying `factor_id`, `tenant_id`, `code_hash`, `used_at`) has a unique index on `(tenant_id, factor_id, code_hash)` and never stores plaintext codes. Each code is 10 Crockford Base32 characters (`XXXXX-XXXXX`, 50 bits of entropy), hashed with SHA-256 under the `"gpuworks-mfa-recovery-v1:"` domain prefix.
   - Enabling TOTP (self-service or forced sign-in enrollment) atomically generates 10 recovery codes in the same transaction and returns `recovery_codes` once in the success response; no subsequent status endpoint ever returns plaintext codes.
   - Signing in with `method: "recovery_code"` consumes the domain-separated hash via a single atomic conditional update `UPDATE mfa_recovery_codes SET used_at = ? WHERE tenant_id = ? AND factor_id = ? AND code_hash = ? AND used_at IS NULL`, guaranteeing that concurrent submissions of the same code succeed at most once. When 0 unused codes remain, `recovery_code` is omitted from subsequent sign-in `methods`.
   - `POST /api/v1/auth/mfa/recovery-codes/regenerate` (management session, `{code, current_password}`, where `code` must be a primary TOTP code rather than a recovery code to prevent an attacker with one stolen recovery code from minting a fresh set) revokes all previous codes and issues 10 new codes in one transaction, recording audit action `auth.mfa_recovery_codes_regenerate`.
   - Recovery codes cannot be removed independently (`POST /api/v1/auth/mfa/recovery_code/remove` returns `409 MFA_METHOD_NOT_REMOVABLE`). Removing the last primary factor or resetting MFA cascade-deletes all recovery codes and their factor row in the same transaction.

2. **Platform security policy requiring MFA for high-sensitivity accounts.**
   - `store.SecurityPolicy` adds `require_mfa_for_privileged` (default `false`), managed through `GET/PATCH /api/v1/security/settings`.
   - High-sensitivity permissions are defined in one place, `internal/server/auth.HighSensitivityMFAActions()` (`nodes.terminal` and `nodes.access`), evaluated by `auth.RequiresPrivilegedMFA(claims)` via `claims.May` rather than hardcoded role checks. The console performs no policy computation of its own and renders `required_by_policy` and per-method `can_remove` returned by `GET /api/v1/auth/mfa`.
   - Anti-lockout and loosening guards: toggling `require_mfa_for_privileged` from `false` to `true` requires the caller to have a primary TOTP factor enrolled (`403 STEP_UP_MFA_NOT_ENROLLED` otherwise); toggling it from `true` to `false` counts as loosening security policy and is gated by `high_risk_action_verification_mode`.
   - Removing the last primary factor of an account bound by the policy returns `409 MFA_REQUIRED_BY_POLICY` (and `GET /api/v1/auth/mfa` reports `can_remove: false`). An unenrolled account calling remove still receives `409 MFA_NOT_ENROLLED`.

3. **Forced TOTP enrollment during sign-in (`next_step: "mfa_enroll"`).**
   - `mfa_challenges` adds a `purpose` column (`verify` or `enroll`, default `verify`). The two purposes are strictly isolated: `POST /api/v1/auth/login/mfa` accepts only `purpose="verify"` tickets, and the forced-enrollment routes accept only `purpose="enroll"` tickets.
   - When `require_mfa_for_privileged` is `true`, the account satisfies `RequiresPrivilegedMFA`, and it has no primary factor enrolled, `POST /api/v1/auth/login` creates **no session and sets no Cookie** after verifying the password; instead it issues a 10-minute `purpose="enroll"` ticket and returns HTTP 200 `{next_step: "mfa_enroll", methods: ["totp"], ticket, expires_at}`, recording `auth.password_accepted` (with no `credential_ref`).
   - Two unauthenticated ticket-scoped routes join `platformRecoveryRoutes`, `notManagementAuthenticated`, `route_sessions`, and `route_effects`:
     - `POST /api/v1/auth/login/mfa/totp/enrollment`: `{ticket, tenant?}` → validates the `enroll` ticket in the target tenant and returns a fresh TOTP secret, `otpauth://` URI, and sealed enrollment token without writing to the database; records `auth.mfa_enroll_start`.
     - `POST /api/v1/auth/login/mfa/totp`: `{ticket, token, code, tenant?}` → verifies the ticket and TOTP code, writes the TOTP factor and 10 recovery codes while consuming the `enroll` ticket in one transaction, opens the management session, sets the session Cookie, and returns `{token, user, recovery_codes}`; records `auth.mfa_enroll_confirm` with the new session's `credential_ref`. Invalid codes count toward the ticket's 5-attempt cap and the account's login throttle.
   - An account with a primary TOTP factor whose recovery codes are exhausted still goes through normal `next_step: "mfa"` and never falls back to `mfa_enroll`.

4. **Core compatibility marker raised to `mfa` version 2.**
   - Migration 358 creates `mfa_recovery_codes`, adds `mfa_challenges.purpose`, and raises the core `mfa` marker from version 1 to version 2 (`internal/server/extpkg/compat` updated to 2) in the same transaction. Older server releases do not understand `mfa_recovery_codes` or `purpose="enroll"` tickets (and could misinterpret an enrollment ticket as a verification ticket) and therefore refuse to open the database (`PLUGIN_STATE_TOO_NEW`).

5. **Out-of-band recovery remains intact.**
   - Standalone or single-member replicated database: `gpuworks reset-password` clears the account's `mfa_factors`, TOTP secret, `mfa_recovery_codes`, and pending `verify`/`enroll` challenges in the same transaction as the password reset. Even when `require_mfa_for_privileged` is enabled, the recovered account enters `next_step: "mfa_enroll"` on its next sign-in and binds a new authenticator without deadlocking.
   - Control-plane clusters: `gpuworks admin-session` (root + `SO_PEERCRED`, 15-minute non-renewable session) remains the out-of-band host entry when cluster business is closed; another administrator can still reset a user's MFA via `POST /api/v1/users/{id}/mfa/reset`.

6. **Relationship with ADR 0136 (tenant account sign-in).**
   - **Tenant scoping and slug propagation**: Following ADR 0136 decisions 3 and 3.1, all new schema objects (`mfa_recovery_codes`, `mfa_challenges.purpose`) are strictly tenant-scoped via `tenant_id`. Both forced-enrollment sign-in routes accept an optional `tenant` slug (defaulting to the default tenant) and look up/consume tickets strictly inside the resolved tenant.
   - **Scope of high-sensitivity enforcement**: Under ADR 0101 decisions 1, 3, and 5 and ADR 0136 decision 1.2, `nodes.terminal` and `nodes.access` are platform-scoped administrator actions. Consequently, `auth.RequiresPrivilegedMFA` evaluates to `true` only for default-tenant platform administrators; default-tenant members and non-default tenant administrators/members do not hold those actions and are not forced by this toggle (while still able to enroll TOTP and use recovery codes voluntarily).
   - **Identity connector invariant**: Consistent with ADR 0085 and ADR 0143 decision 7, sign-in through external identity connectors delegates second-factor checks to the identity provider, and external identities never produce platform administrators (ADR 0085 decision 5), so connector sign-in does not enter `next_step: "mfa_enroll"`.
   - **Out-of-band recovery across tenants**: Per ADR 0094 decision 7.3, `gpuworks reset-password` operates on default-tenant accounts only; a non-default tenant account that loses both its authenticator and recovery codes is reset via `POST /api/v1/users/{id}/mfa/reset` by its tenant administrator or by a platform administrator with `?tenant_id=` (ADR 0136 decision 2).

## Tradeoffs

- **50-bit Crockford Base32 + domain-separated SHA-256 instead of bcrypt/argon2.** Recovery codes are high-entropy machine-generated secrets rather than human-chosen passwords. Combined with the login throttle and 5-attempt ticket cap, domain-separated SHA-256 prevents both online and offline brute force without incurring 10 slow password hashes per verification on the control-plane CPU budget.
- **Regeneration requires a TOTP code, not a recovery code.** Requiring the primary factor stops an attacker who obtains one recovery code plus the password from minting 10 fresh codes for persistence; a user who has truly lost their authenticator signs in with a recovery code and then resets via an administrator or `reset-password`.
- **No plaintext codes in audit events and no persisted policy flag on `users`.** Audit rows record only action, account, and result code; policy applicability is derived live from `SecurityPolicy` and caller permissions so policy changes take effect immediately without stale flags.
- **New persisted facts**: `mfa_recovery_codes` (code hashes and consumption timestamps) and `mfa_challenges.purpose` (ticket purpose). Neither can be derived from existing data; `mfa_recovery_codes` carries `tenant_id` and is listed in ADR 0094 decision 9.

## Consequences

- Migration 358 creates `mfa_recovery_codes`, adds `mfa_challenges.purpose`, and advances the core `mfa` marker to version 2 in one transaction.
- New product error codes `MFA_REQUIRED_BY_POLICY` and `MFA_METHOD_NOT_REMOVABLE`, plus audit action `auth.mfa_recovery_codes_regenerate`, with English and Chinese UI messages.
- The console sign-in page handles `next_step: "mfa_enroll"` forced enrollment and `recovery_code` login input; the account MFA modal shows one-time recovery codes (copy/download), remaining count, regeneration, and policy lock explanations; **Settings → Security** exposes the `require_mfa_for_privileged` toggle.

## Implementation Status

Decisions 1 through 6 are implemented.

<!-- translation-source-sha256: 3aff97a91d1659ac614afddbdba285f40b4cb07832c3748e8bf1276deb5970e8 # ADR 0160: One-Time MFA Recovery Codes, Mandatory Privileged Enrollment, and Out-of-Band Recovery -->

<!-- translation-source-sha256: 0ee9a04953c49756964a5c135bf5c7adc61724ee33a4b7e2e48d889acdd6cffe ## Context -->

<!-- translation-source-sha256: 04339d7bff59a78d8d6c3f08c536417ec95a249e7c197a1205003e78d8775da4 ## Decisions -->

<!-- translation-source-sha256: 676e24aada29164b33b67f906c3cbe74324c371a3b2331f935ae0e55da447500 ## Tradeoffs -->

<!-- translation-source-sha256: aa6395f2c14222fb60791cef7a345f8523310f236adf82ae4ec352ccea3ece8f ## Consequences -->

<!-- translation-source-sha256: 58244922318a00139efea3198e0a0e8ea78f77010c84313b8401d9820d27cf50 ## Implementation Status -->
