package dto

// BackgroundDebugPolicyUpdate replaces the installation's rolling policy.
type BackgroundDebugPolicyUpdate struct {
	Enabled          *bool `json:"enabled"`
	RetentionMinutes int   `json:"retention_minutes"`
	ServerMaxMiB     int   `json:"server_max_mib"`
	AgentMaxMiB      int   `json:"agent_max_mib"`
}

type BackgroundDebugPolicy struct {
	Enabled          bool                  `json:"enabled"`
	RetentionMinutes int                   `json:"retention_minutes"`
	ServerMaxMiB     int                   `json:"server_max_mib"`
	AgentMaxMiB      int                   `json:"agent_max_mib"`
	LocalApplyFailed bool                  `json:"local_apply_failed,omitempty"`
	Limits           BackgroundDebugLimits `json:"limits"`
}

type BackgroundDebugLimits struct {
	MinRetentionMinutes int `json:"min_retention_minutes"`
	MaxRetentionMinutes int `json:"max_retention_minutes"`
	MinCapacityMiB      int `json:"min_capacity_mib"`
	MaxServerMiB        int `json:"max_server_mib"`
	MaxAgentMiB         int `json:"max_agent_mib"`
}
