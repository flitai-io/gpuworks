package store

import "gpuworks.ai/gpuworks/internal/server/routingrules"

// deploymentRoutingRules is the routing rules a deployment sets for itself
// (routingrules.Override), one typed column per value: a group of
// Deployment's columns, not an entity. A rule whose Set column is false
// follows the platform's, and its other columns are zero. Callers go
// through Deployment.RoutingOverride and SetRoutingOverride.
type deploymentRoutingRules struct {
	SlowStartSet                bool    `gorm:"column:routing_slow_start_set;not null;default:false"`
	SlowStartEnabled            bool    `gorm:"column:routing_slow_start_enabled;not null;default:false"`
	SlowStartWindowSeconds      int     `gorm:"column:routing_slow_start_window_seconds;not null;default:0"`
	SlowStartInitialConcurrency int     `gorm:"column:routing_slow_start_initial_concurrency;not null;default:0"`
	SlowReplicaSet              bool    `gorm:"column:routing_slow_replica_set;not null;default:false"`
	SlowReplicaEnabled          bool    `gorm:"column:routing_slow_replica_enabled;not null;default:false"`
	SlowReplicaPreset           string  `gorm:"column:routing_slow_replica_preset;size:16;not null;default:''"`
	SlowReplicaThreshold        float64 `gorm:"column:routing_slow_replica_threshold;not null;default:0"`
	SlowReplicaKeepPercent      int     `gorm:"column:routing_slow_replica_keep_percent;not null;default:0"`
}

// deploymentRoutingColumns are deploymentRoutingRules' columns, written
// together.
var deploymentRoutingColumns = []string{
	"routing_slow_start_set", "routing_slow_start_enabled", "routing_slow_start_window_seconds", "routing_slow_start_initial_concurrency",
	"routing_slow_replica_set", "routing_slow_replica_enabled", "routing_slow_replica_preset", "routing_slow_replica_threshold", "routing_slow_replica_keep_percent",
}

// RoutingOverride is the routing rules d sets for itself.
func (d *Deployment) RoutingOverride() routingrules.Override {
	return d.Routing.override()
}

// SetRoutingOverride sets the routing rules d sets for itself, in memory; a
// preset's values are written out (routingrules.Override.Normalized).
func (d *Deployment) SetRoutingOverride(o routingrules.Override) {
	d.Routing = routingRulesOf(o)
}

func (r deploymentRoutingRules) override() routingrules.Override {
	var o routingrules.Override
	if r.SlowStartSet {
		o.SlowStart = &routingrules.SlowStart{Enabled: r.SlowStartEnabled, WindowSeconds: r.SlowStartWindowSeconds, InitialConcurrency: r.SlowStartInitialConcurrency}
	}
	if r.SlowReplicaSet {
		o.SlowReplica = &routingrules.SlowReplica{Enabled: r.SlowReplicaEnabled, Preset: routingrules.Preset(r.SlowReplicaPreset),
			Threshold: r.SlowReplicaThreshold, KeepPercent: r.SlowReplicaKeepPercent}
	}
	return o
}

func routingRulesOf(o routingrules.Override) deploymentRoutingRules {
	o = o.Normalized()
	var r deploymentRoutingRules
	if s := o.SlowStart; s != nil {
		r.SlowStartSet, r.SlowStartEnabled, r.SlowStartWindowSeconds, r.SlowStartInitialConcurrency = true, s.Enabled, s.WindowSeconds, s.InitialConcurrency
	}
	if s := o.SlowReplica; s != nil {
		r.SlowReplicaSet, r.SlowReplicaEnabled, r.SlowReplicaPreset, r.SlowReplicaThreshold, r.SlowReplicaKeepPercent = true, s.Enabled, string(s.Preset), s.Threshold, s.KeepPercent
	}
	return r
}
