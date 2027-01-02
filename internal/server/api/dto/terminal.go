package dto

// TerminalPreflight is the typed response of
// GET /api/v1/nodes/{uuid}/terminal/settings. Keeping it as a named DTO
// guarantees stable wire fields and avoids opaque response maps.
type TerminalPreflight struct {
	Enabled             bool     `json:"enabled"`
	HostEnabled         bool     `json:"host_enabled"`
	ContainerEnabled    bool     `json:"container_enabled"`
	AllowedCIDRs        []string `json:"allowed_cidrs,omitempty"`
	ClientIP            string   `json:"client_ip,omitempty"`
	SourceAllowed       bool     `json:"source_allowed"`
	MaxMode             string   `json:"max_mode"`
	HostAllowed         bool     `json:"host_allowed"`
	HostReason          string   `json:"host_reason"`
	HostReasonCode      string   `json:"host_reason_code"`
	HostFix             string   `json:"host_fix"`
	HostStepUpRequired  bool     `json:"host_step_up_required,omitempty"`
	StepUpMethods       []string `json:"step_up_methods,omitempty"`
	StepUpPasswordSet   *bool    `json:"step_up_password_set,omitempty"`
	StepUpMFAEnrolled   *bool    `json:"step_up_mfa_enrolled,omitempty"`
	ContainerAllowed    bool     `json:"container_allowed"`
	ContainerReasonCode string   `json:"container_reason_code"`
	ContainerFix        string   `json:"container_fix"`
	IdleTimeoutMin      int      `json:"idle_timeout_min"`
	MaxPerNode          int      `json:"max_per_node"`
	MaxGlobal           int      `json:"max_global"`
	ActiveTotal         int      `json:"active_total"`
	ActiveNode          int      `json:"active_node"`
	CanOpen             bool     `json:"can_open"`
	Reason              string   `json:"reason"`
	ReasonCode          string   `json:"reason_code"`
	ContainerSupported  bool     `json:"container_supported"`
	ContainerReason     string   `json:"container_reason"`
	ContainerRuntime    string   `json:"container_runtime"`
	ContainerCapability string   `json:"container_capability"`
	GuardMode           string   `json:"guard_mode,omitempty"`
	GuardAuthMode       string   `json:"guard_auth_mode,omitempty"`
	RetryAfter          int64    `json:"retry_after,omitempty"`
}
