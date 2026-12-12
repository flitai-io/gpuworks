package api

import (
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/deployment"
)

// The routing rules on the wire (dto) and in the use cases
// (deployment.Routing*), both ways.

func routingSlowStartDTO(s deployment.RoutingSlowStart) dto.RoutingSlowStart {
	return dto.RoutingSlowStart{Enabled: s.Enabled, WindowSeconds: s.WindowSeconds, InitialConcurrency: s.InitialConcurrency}
}

func routingSlowStartOf(s dto.RoutingSlowStart) deployment.RoutingSlowStart {
	return deployment.RoutingSlowStart{Enabled: s.Enabled, WindowSeconds: s.WindowSeconds, InitialConcurrency: s.InitialConcurrency}
}

// routingSlowReplicaDTO writes a preset's values out.
func routingSlowReplicaDTO(s deployment.RoutingSlowReplica) dto.RoutingSlowReplica {
	s = s.Normalized()
	return dto.RoutingSlowReplica{Enabled: s.Enabled, Preset: string(s.Preset), Threshold: s.Threshold, KeepPercent: s.KeepPercent}
}

func routingSlowReplicaOf(s dto.RoutingSlowReplica) deployment.RoutingSlowReplica {
	return deployment.RoutingSlowReplica{Enabled: s.Enabled, Preset: deployment.RoutingPreset(s.Preset), Threshold: s.Threshold, KeepPercent: s.KeepPercent}
}

func routingRulesDTO(r deployment.RoutingPlatformRules) dto.RoutingRules {
	return dto.RoutingRules{SlowStart: routingSlowStartDTO(r.SlowStart), SlowReplica: routingSlowReplicaDTO(r.SlowReplica)}
}

func routingRulesOf(r dto.RoutingRules) deployment.RoutingPlatformRules {
	return deployment.RoutingPlatformRules{SlowStart: routingSlowStartOf(r.SlowStart), SlowReplica: routingSlowReplicaOf(r.SlowReplica)}
}

func routingOverrideDTO(o deployment.RoutingOverride) dto.RoutingOverride {
	var out dto.RoutingOverride
	if o.SlowStart != nil {
		s := routingSlowStartDTO(*o.SlowStart)
		out.SlowStart = &s
	}
	if o.SlowReplica != nil {
		s := routingSlowReplicaDTO(*o.SlowReplica)
		out.SlowReplica = &s
	}
	return out
}

func routingOverrideOf(o dto.RoutingOverride) deployment.RoutingOverride {
	var out deployment.RoutingOverride
	if o.SlowStart != nil {
		s := routingSlowStartOf(*o.SlowStart)
		out.SlowStart = &s
	}
	if o.SlowReplica != nil {
		s := routingSlowReplicaOf(*o.SlowReplica)
		out.SlowReplica = &s
	}
	return out
}

func routingEffectiveDTO(e deployment.RoutingEffective) dto.RoutingEffective {
	return dto.RoutingEffective{RoutingRules: routingRulesDTO(e.Rules), SlowStartSource: string(e.SlowStartSource), SlowReplicaSource: string(e.SlowReplicaSource)}
}

func routingRangeDTO(r deployment.RoutingRange) dto.RoutingRange {
	return dto.RoutingRange{Min: r.Min, Max: r.Max, Default: r.Default}
}

func routingDictionaryDTO(d deployment.RoutingDictionary) dto.RoutingDictionary {
	out := dto.RoutingDictionary{WindowSeconds: routingRangeDTO(d.WindowSeconds), InitialConcurrency: routingRangeDTO(d.InitialConcurrency),
		Threshold: routingRangeDTO(d.Threshold), KeepPercent: routingRangeDTO(d.KeepPercent), RecoverySeconds: d.RecoverySeconds, MinSamples: d.MinSamples, LimitMax: d.LimitMax,
		Presets: make([]dto.RoutingPreset, 0, len(d.Presets))}
	for _, p := range d.Presets {
		out.Presets = append(out.Presets, dto.RoutingPreset{Value: string(p.Preset), Threshold: p.Threshold, KeepPercent: p.KeepPercent})
	}
	return out
}

func routingJudgementsDTO(js []deployment.RoutingJudgement) []dto.RoutingJudgement {
	out := make([]dto.RoutingJudgement, 0, len(js))
	for _, j := range js {
		out = append(out, dto.RoutingJudgement{DeploymentID: j.DeploymentID, Deployment: j.Deployment, InstanceUUID: j.InstanceUUID, TTFTMs: j.TTFTMs,
			MedianMs: j.MedianMs, Ratio: j.Ratio, Compared: j.Compared, Slow: j.Slow, KeepPercent: j.KeepPercent})
	}
	return out
}

func routingControlDTO(paused bool, limit int) dto.RoutingControl {
	c := deployment.RoutingControlOf(paused, limit)
	return dto.RoutingControl{Mode: string(c.Mode), Limit: c.Limit}
}
