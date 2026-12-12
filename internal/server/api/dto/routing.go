package dto

import "gpuworks.ai/gpuworks/pkg/localization"

// RoutingPolicyOption is one routing policy of GET /api/v1/routing-policies.
type RoutingPolicyOption struct {
	Value       string            `json:"value"`
	Label       localization.Text `json:"label"`
	Description localization.Text `json:"description"`
}

// Gateway routing: the rules a platform administrator sets for
// multi-replica deployments, a deployment's own, an administrator's control
// of one replica, and what the serving gateway is doing with each replica.
// Every value the console shows or bounds an input by comes from here.

// RoutingSlowStart is a slow start rule (routingrules.SlowStart).
type RoutingSlowStart struct {
	Enabled            bool `json:"enabled"`
	WindowSeconds      int  `json:"window_seconds"`
	InitialConcurrency int  `json:"initial_concurrency"`
}

// RoutingSlowReplica is a slow replica rule (routingrules.SlowReplica): a
// preset's threshold and kept share are written out.
type RoutingSlowReplica struct {
	Enabled     bool    `json:"enabled"`
	Preset      string  `json:"preset"`
	Threshold   float64 `json:"threshold"`
	KeepPercent int     `json:"keep_percent"`
}

// RoutingRules are the platform's routing rules.
type RoutingRules struct {
	SlowStart   RoutingSlowStart   `json:"slow_start"`
	SlowReplica RoutingSlowReplica `json:"slow_replica"`
}

// RoutingOverride is what a deployment sets for itself: an absent rule
// follows the platform's.
type RoutingOverride struct {
	SlowStart   *RoutingSlowStart   `json:"slow_start,omitempty"`
	SlowReplica *RoutingSlowReplica `json:"slow_replica,omitempty"`
}

// RoutingRange bounds a numeric value.
type RoutingRange struct {
	Min     float64 `json:"min"`
	Max     float64 `json:"max"`
	Default float64 `json:"default"`
}

// RoutingPreset is a slow replica sensitivity preset and its values.
type RoutingPreset struct {
	Value       string  `json:"value"`
	Threshold   float64 `json:"threshold"`
	KeepPercent int     `json:"keep_percent"`
}

// RoutingDictionary is the bounds and presets of the rules, for the
// console's inputs.
type RoutingDictionary struct {
	WindowSeconds      RoutingRange    `json:"window_seconds"`
	InitialConcurrency RoutingRange    `json:"initial_concurrency"`
	Threshold          RoutingRange    `json:"threshold"`
	KeepPercent        RoutingRange    `json:"keep_percent"`
	Presets            []RoutingPreset `json:"presets"`
	// RecoverySeconds is how long a slow replica stays under its threshold
	// before it gets its full share again; MinSamples how many requests a
	// replica needs in its minute to be compared.
	RecoverySeconds int `json:"recovery_seconds"`
	MinSamples      int `json:"min_samples"`
	// LimitMax bounds a replica's concurrency limit when its run slots are
	// unknown; its run slots bound it otherwise.
	LimitMax int `json:"limit_max"`
}

// RoutingOverrideRow is a deployment that sets routing rules of its own.
type RoutingOverrideRow struct {
	DeploymentID uint            `json:"deployment_id"`
	Name         string          `json:"name"`
	Override     RoutingOverride `json:"override"`
}

// GatewayRoutingSettings is GET/PUT /api/v1/gateway-routing; Overrides are
// the caller's deployments that set rules of their own.
type GatewayRoutingSettings struct {
	Rules      RoutingRules         `json:"rules"`
	Dictionary RoutingDictionary    `json:"dictionary"`
	Overrides  []RoutingOverrideRow `json:"overrides"`
}

// RoutingJudgement is what a slow replica rule would do with one replica as
// the gateway measures it now.
type RoutingJudgement struct {
	DeploymentID uint    `json:"deployment_id"`
	Deployment   string  `json:"deployment"`
	InstanceUUID string  `json:"instance_uuid"`
	TTFTMs       float64 `json:"ttft_ms"`
	MedianMs     float64 `json:"median_ms"`
	Ratio        float64 `json:"ratio"`
	Compared     bool    `json:"compared"`
	Slow         bool    `json:"slow"`
	KeepPercent  int     `json:"keep_percent"`
}

// GatewayRoutingPreview is POST /api/v1/gateway-routing/preview: how many of
// the caller's deployments the platform's slow replica rule would apply to
// (those not setting their own) and the replicas it would find slow now.
type GatewayRoutingPreview struct {
	Deployments int                `json:"deployments"`
	Slow        []RoutingJudgement `json:"slow"`
}

// DeploymentRoutingPreview is POST /api/v1/deployments/{id}/routing/rules/preview.
type DeploymentRoutingPreview struct {
	Replicas []RoutingJudgement `json:"replicas"`
}

// RoutingEffective is a deployment's rules in force and where each comes
// from ("platform" or "deployment").
type RoutingEffective struct {
	RoutingRules
	SlowStartSource   string `json:"slow_start_source"`
	SlowReplicaSource string `json:"slow_replica_source"`
}

// RoutingReplica is the serving gateway's word on one replica
// (routingrules.ReplicaView), with where it runs and its share of the
// deployment's requests over the last five minutes (null before any).
type RoutingReplica struct {
	InstanceUUID              string   `json:"instance_uuid"`
	NodeName                  string   `json:"node_name"`
	GPUIndexes                []int    `json:"gpu_indexes"`
	State                     string   `json:"state"`
	SharePct                  *float64 `json:"share_pct"`
	Inflight                  int      `json:"inflight"`
	RunSlots                  int      `json:"run_slots"`
	Cap                       int      `json:"cap"`
	Load                      float64  `json:"load"`
	SlowStartRemainingSeconds int      `json:"slow_start_remaining_seconds"`
	TTFTMs                    *float64 `json:"ttft_ms"`
	TTFTSamples               int      `json:"ttft_samples"`
	TTFTRatio                 *float64 `json:"ttft_ratio"`
	KeepPercent               int      `json:"keep_percent"`
	// Control is the administrator's routing control: mode "normal",
	// "limit" or "pause", and the limit.
	Control RoutingControl `json:"control"`
}

// RoutingControl is an administrator's routing control of one replica;
// PUT /api/v1/instances/{uuid}/routing takes it with force.
type RoutingControl struct {
	Mode  string `json:"mode"`
	Limit int    `json:"limit,omitempty"`
}

// RoutingEvent is one routing change of a replica, newest first: a code of
// routingrules.EventCodes and its params.
type RoutingEvent struct {
	TimeMS       int64              `json:"time_ms"`
	InstanceUUID string             `json:"instance_uuid"`
	Code         string             `json:"code"`
	Params       RoutingEventParams `json:"params"`
}

// RoutingEventParams are a routing event's params; each code sets its own
// (routingrules.EventCodes), the rest are absent.
type RoutingEventParams struct {
	WindowSeconds      int     `json:"window_seconds,omitempty"`
	InitialConcurrency int     `json:"initial_concurrency,omitempty"`
	TTFTMs             float64 `json:"ttft_ms,omitempty"`
	MedianMs           float64 `json:"median_ms,omitempty"`
	Ratio              float64 `json:"ratio,omitempty"`
	KeepPercent        int     `json:"keep_percent,omitempty"`
	Reason             string  `json:"reason,omitempty"`
	Mode               string  `json:"mode,omitempty"`
	Limit              int     `json:"limit,omitempty"`
	User               string  `json:"user,omitempty"`
}

// RoutingObservation is what the gateway does with a deployment's
// replicas: each replica's state, each replica's share of requests per
// time bucket over the range (percent; labels.instance names it), and the
// newest routing changes.
type RoutingObservation struct {
	Replicas []RoutingReplica `json:"replicas"`
	Share    []MonitorSeries  `json:"share"`
	Events   []RoutingEvent   `json:"events"`
}

// DeploymentRouting is GET /api/v1/deployments/{id}/routing. Applicable
// says the rules, controls and views apply to the deployment (more than one
// single-node replica, not prefill/decode disaggregated); when false only
// Applicable and Policy are set.
type DeploymentRouting struct {
	Applicable bool              `json:"applicable"`
	Policy     string            `json:"policy"`
	Rules      *RoutingEffective `json:"rules,omitempty"`
	Override   *RoutingOverride  `json:"override,omitempty"`
	// Platform is the platform's rules, which a rule the deployment does
	// not set follows.
	Platform    *RoutingRules       `json:"platform,omitempty"`
	Observation *RoutingObservation `json:"observation,omitempty"`
	// Dictionary is the bounds and presets the rules editor and the
	// replica control take.
	Dictionary *RoutingDictionary `json:"dictionary,omitempty"`
}

// RoutingControlRequest is PUT /api/v1/instances/{uuid}/routing: the
// control, and force to pause the last replica taking requests.
type RoutingControlRequest struct {
	Mode  string `json:"mode"`
	Limit int    `json:"limit,omitempty"`
	Force bool   `json:"force,omitempty"`
}
