package dto

// SecuritySettings are the platform-wide security switches (store.SecurityPolicy).
type SecuritySettings struct {
	// PlaygroundPreviewNetwork lets the playground HTML preview make network
	// requests; off by default.
	PlaygroundPreviewNetwork bool `json:"playground_preview_network"`
	// InferenceOpenAccess lets /v1 accept a request that presents no API key.
	// Off by default: the gateway requires a key unless an administrator
	// explicitly opens it.
	InferenceOpenAccess bool `json:"inference_open_access"`
	// ContainerHostAccess lets a deployment's own container options take host
	// access (ADR 0129). Off by default: such docker args and mounts are
	// refused unless an administrator allows them.
	ContainerHostAccess bool `json:"container_host_access"`
	// AllowContainerHostAccess is the read-only ceiling from server.yaml; when
	// false, ContainerHostAccess cannot be enabled through the management API.
	AllowContainerHostAccess bool `json:"allow_container_host_access"`
	// WebTermMaxMode is the read-only web terminal ceiling from server.yaml
	// ("host", "container", or "off").
	WebTermMaxMode string `json:"webterm_max_mode"`
	// ConsoleUpgrade is the read-only console upgrade policy from server.yaml
	// ("signed_only", "off", or "all").
	ConsoleUpgrade string `json:"console_upgrade"`
	// HighRiskActionVerificationMode is the platform step-up authentication policy for high-risk
	// operations ("off", "password", "totp", or "password_and_totp").
	HighRiskActionVerificationMode string `json:"high_risk_action_verification_mode"`
	// HighRiskActionVerificationModes are the values
	// high_risk_action_verification_mode may be set to under server.yaml's
	// high_risk_action_verification_min_mode.
	HighRiskActionVerificationModes []string `json:"high_risk_action_verification_modes"`
	// WebTermGuardMode controls live command risk guard in web terminals
	// ("enforce", "observe", or "off"). Defaults to "enforce".
	WebTermGuardMode string `json:"webterm_guard_mode"`
	// WebTermGuardModes are the values webterm_guard_mode may be set to under
	// server.yaml's webterm_guard_min_mode.
	WebTermGuardModes []string `json:"webterm_guard_modes"`
	// WebTermGuardAuthMode selects which factors verify a held risky command
	// ("auto", "password", "totp", or "password_and_totp"). Defaults to "auto".
	WebTermGuardAuthMode string `json:"webterm_guard_auth_mode"`
	// WebTermGuardAuthModes are the values webterm_guard_auth_mode may be set
	// to under server.yaml's high_risk_action_verification_min_mode.
	WebTermGuardAuthModes []string `json:"webterm_guard_auth_modes"`
	// RequireMFAForPrivileged requires accounts holding high-sensitivity
	// platform permissions (nodes.terminal, nodes.access) to enroll a second
	// factor; unenrolled accounts must enroll on sign-in (ADR 0160).
	RequireMFAForPrivileged bool `json:"require_mfa_for_privileged"`
}

// StepUpVerifyResponse is returned by POST /api/v1/auth/step-up when the
// caller's fresh verification succeeds.
type StepUpVerifyResponse struct {
	VerifiedUntil string `json:"verified_until"`
	TTLSeconds    int    `json:"ttl_seconds"`
	Mode          string `json:"mode"`
}
