package messages

// Host security boundary product error codes: machine-level ceilings declared
// in server.yaml that Web API callers cannot raise, plus Web Terminal policy
// termination causes. Every refusal names the blocking ceiling and what the
// operator must change to allow the action.
const (
	// ErrorWebTermDisabled refuses opening any web terminal while the platform
	// web terminal master switch (terminal.enabled) is off.
	ErrorWebTermDisabled = "WEBTERM_DISABLED"
	// ErrorWebTermHostDisabled refuses opening a host web terminal while
	// terminal.host_enabled is off. Params: target.
	ErrorWebTermHostDisabled = "WEBTERM_HOST_DISABLED"
	// ErrorWebTermContainerDisabled refuses opening a container web terminal
	// while terminal.container_enabled is off. Params: target.
	ErrorWebTermContainerDisabled = "WEBTERM_CONTAINER_DISABLED"
	// ErrorWebTermSourceNotAllowed refuses opening a web terminal when the
	// client IP resolved via TrustedProxies is not in terminal.allowed_cidrs.
	// Params: client_ip, target.
	ErrorWebTermSourceNotAllowed = "WEBTERM_SOURCE_NOT_ALLOWED"
	// ErrorTerminalCIDRInvalid refuses an unparseable IP or CIDR entry in
	// terminal.allowed_cidrs. Params: entry.
	ErrorTerminalCIDRInvalid = "TERMINAL_CIDR_INVALID"
	// ErrorTerminalCIDRLimit refuses a terminal.allowed_cidrs list that
	// exceeds the maximum entry count. Params: max.
	ErrorTerminalCIDRLimit = "TERMINAL_CIDR_LIMIT"
	// ErrorWebTermRestrictedByServerConfig refuses opening a web terminal when
	// server.yaml's webterm_max_mode ("off" or "container") does not allow the
	// requested target ("host" or "container"). Params: target, max_mode.
	ErrorWebTermRestrictedByServerConfig = "WEBTERM_RESTRICTED_BY_SERVER_CONFIG"
	// ErrorWebTermDisabledOnNode refuses opening a web terminal (or ends one)
	// when the target is disabled by the node agent's local web-terminal policy.
	// Params: target, node_uuid, fix.
	ErrorWebTermDisabledOnNode = "WEBTERM_DISABLED_ON_NODE"
	// ErrorTerminalNodeWindowExpired ends an active web terminal session when
	// the node agent's temporary web-terminal allow window expires.
	ErrorTerminalNodeWindowExpired = "TERMINAL_NODE_WINDOW_EXPIRED"
	// ErrorTerminalDisabledByPolicy ends an active web terminal session when
	// the platform kill switch is turned off or server.yaml no longer allows
	// the target.
	ErrorTerminalDisabledByPolicy = "TERMINAL_DISABLED_BY_POLICY"
	// ErrorTerminalDisconnectedByAdmin ends an active web terminal session
	// explicitly terminated by an administrator.
	ErrorTerminalDisconnectedByAdmin = "TERMINAL_DISCONNECTED_BY_ADMIN"
	// ErrorContainerHostAccessLockedByServerConfig refuses enabling
	// container_host_access through the management API (or applying an
	// untrusted catalog/template with host access) while server.yaml's
	// allow_container_host_access is false. Params: config_key.
	ErrorContainerHostAccessLockedByServerConfig = "CONTAINER_HOST_ACCESS_LOCKED_BY_SERVER_CONFIG"
	// ErrorConsoleUpgradeDisabledByServerConfig refuses a console-initiated
	// server upgrade when server.yaml sets console_upgrade: off. Params: mode.
	ErrorConsoleUpgradeDisabledByServerConfig = "CONSOLE_UPGRADE_DISABLED_BY_SERVER_CONFIG"
	// ErrorConsoleUpgradeSignatureRequired refuses an uploaded release archive
	// that carries no RELEASE.sig while server.yaml sets console_upgrade to
	// signed_only (the default). Params: mode.
	ErrorConsoleUpgradeSignatureRequired = "CONSOLE_UPGRADE_SIGNATURE_REQUIRED"
	// ErrorConsoleUpgradeSignatureInvalid refuses an uploaded release archive
	// whose RELEASE.sig fails Ed25519 verification or does not match the
	// extracted executables, platform, release id or edition. Params: reason.
	ErrorConsoleUpgradeSignatureInvalid = "CONSOLE_UPGRADE_SIGNATURE_INVALID"
	// ErrorStepUpRequired refuses a high-risk operation until the signed-in
	// session completes fresh step-up verification via POST /api/v1/auth/step-up.
	// Params: methods, action.
	ErrorStepUpRequired = "STEP_UP_REQUIRED"
	// ErrorStepUpMFANotEnrolled refuses a TOTP step-up action (or enabling a
	// TOTP step-up policy) when the signed-in account has not enrolled TOTP.
	// Params: action.
	ErrorStepUpMFANotEnrolled = "STEP_UP_MFA_NOT_ENROLLED"
	// ErrorStepUpPasswordNotSet refuses a password step-up action (or enabling
	// a password step-up policy) when the signed-in account has no local
	// password (for example, an SSO-only account). Params: action.
	ErrorStepUpPasswordNotSet = "STEP_UP_PASSWORD_NOT_SET"
	// ErrorHighRiskVerificationModeInvalid refuses an unknown high_risk_action_verification_mode value in
	// PATCH /api/v1/security/settings. Params: mode.
	ErrorHighRiskVerificationModeInvalid = "HIGH_RISK_ACTION_VERIFICATION_MODE_INVALID"
	// ErrorSecuritySettingLockedByServerConfig refuses a console setting looser
	// than its floor in server.yaml. Params: setting, config_key, min_mode.
	ErrorSecuritySettingLockedByServerConfig = "SECURITY_SETTING_LOCKED_BY_SERVER_CONFIG"
	// ErrorSecuritySettingRenamed refuses a security setting sent under its
	// former name, which would otherwise change nothing. Params: old, new.
	ErrorSecuritySettingRenamed = "SECURITY_SETTING_RENAMED"
	// ErrorWebTermGuardModeInvalid refuses an unknown webterm_guard_mode value.
	// Params: mode.
	ErrorWebTermGuardModeInvalid = "WEBTERM_GUARD_MODE_INVALID"
	// ErrorWebTermGuardAuthModeInvalid refuses an unknown webterm_guard_auth_mode
	// value. Params: mode.
	ErrorWebTermGuardAuthModeInvalid = "WEBTERM_GUARD_AUTH_MODE_INVALID"
	// ErrorWebTermGuardCooldown refuses opening a terminal while exponential
	// backoff is active after a high-risk guard termination. Params: retry_after.
	ErrorWebTermGuardCooldown = "WEBTERM_GUARD_COOLDOWN"
	// ErrorWebTermGuardFanout refuses opening a host terminal when too many
	// distinct nodes were opened in a short window. Params: retry_after.
	ErrorWebTermGuardFanout = "WEBTERM_GUARD_FANOUT"
	// ErrorTerminalTerminatedByGuard ends a live terminal session when an
	// unmistakable intrusion command or repeated verification failure occurs.
	// Params: retry_after.
	ErrorTerminalTerminatedByGuard = "TERMINAL_TERMINATED_BY_GUARD"
	// ErrorWebTermGuardPasteTooLarge rejects an oversized paste frame that
	// exceeds the guard paste limit. Params: max_kb.
	ErrorWebTermGuardPasteTooLarge = "WEBTERM_GUARD_PASTE_TOO_LARGE"
)
