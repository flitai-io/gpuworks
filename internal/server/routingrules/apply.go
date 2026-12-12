package routingrules

import (
	"sort"
	"time"
)

// Applicable reports whether these rules, the per-replica routing controls
// and the routing views apply to a deployment: one that asks for more than
// one replica, each on one node, and is not prefill/decode disaggregated. A
// disaggregated deployment's prefill side is picked by its own rules, and a
// multi-node replica is reached through its leader on a path these rules do
// not watch yet. It is the one place this is decided; the API hands the
// console the answer.
func Applicable(desiredReplicas, nodesPerReplica int, disaggregated bool) bool {
	return desiredReplicas > 1 && nodesPerReplica <= 1 && !disaggregated
}

// RampCap is how many concurrent requests a replica serving for elapsed may
// take under s, rising linearly from InitialConcurrency to target over the
// window; limiting is false once s no longer limits it (off, the window is
// over, or the target is no more than the start).
func (s SlowStart) RampCap(elapsed time.Duration, target int) (cap int, limiting bool) {
	window := time.Duration(s.WindowSeconds) * time.Second
	if !s.Enabled || window <= 0 || elapsed >= window || elapsed < 0 || target <= s.InitialConcurrency {
		return target, false
	}
	cap = s.InitialConcurrency + int(float64(target-s.InitialConcurrency)*float64(elapsed)/float64(window))
	return max(cap, s.InitialConcurrency), true
}

// Remaining is how much of the window is left after elapsed.
func (s SlowStart) Remaining(elapsed time.Duration) time.Duration {
	return max(0, time.Duration(s.WindowSeconds)*time.Second-elapsed)
}

// SlowReplicaMinSamples is how many first-token times a replica must have in
// its window before it is compared: fewer say nothing about it.
const SlowReplicaMinSamples = 20

// IsSlow reports whether a replica whose mean time to first token is own is
// slow among siblings whose median is others.
func (s SlowReplica) IsSlow(own, others float64) bool {
	threshold, _ := s.Resolved()
	return others > 0 && own >= threshold*others
}

// KeepFraction is the share of its requests a slow replica keeps, 0..1.
func (s SlowReplica) KeepFraction() float64 {
	_, keep := s.Resolved()
	return float64(keep) / 100
}

// ReplicaState is what the gateway is doing with a replica's requests, as
// the routing views show it; one state, the first that applies in the order
// below.
type ReplicaState string

const (
	// StatePaused: an administrator stopped new requests to it.
	StatePaused ReplicaState = "paused"
	// StateCooling: it failed to take requests and is skipped for a while.
	StateCooling ReplicaState = "cooling"
	// StateSlowStart: it became ready lately and takes few requests yet.
	StateSlowStart ReplicaState = "slow_start"
	// StateSlow: it answers much slower than its siblings and keeps a
	// smaller share.
	StateSlow ReplicaState = "slow"
	// StateLimited: an administrator capped its concurrent requests.
	StateLimited ReplicaState = "limited"
	// StateServing: none of the above.
	StateServing ReplicaState = "serving"
)

// ReplicaView is the gateway's word on one replica it routes to: plain data
// for the routing views, read from the serving gateway's memory.
type ReplicaView struct {
	InstanceUUID string       `json:"instance_uuid"`
	State        ReplicaState `json:"state"`
	// Inflight is the requests the gateway is serving on it; RunSlots its
	// launch's run slots (0 when unstated); Cap what it may take now under
	// slow start or an administrator's limit (0 for no cap below RunSlots).
	Inflight int `json:"inflight"`
	RunSlots int `json:"run_slots"`
	Cap      int `json:"cap"`
	// Load is its in-flight cost over its capacity (routing_cost.go).
	Load float64 `json:"load"`
	// SlowStartRemainingSeconds is what is left of its slow start.
	SlowStartRemainingSeconds int `json:"slow_start_remaining_seconds"`
	// TTFTMs is its mean time to first token over the comparison window,
	// TTFTSamples how many requests that is from, and TTFTRatio that over
	// its siblings' median (0 when not compared).
	TTFTMs      float64 `json:"ttft_ms"`
	TTFTSamples int     `json:"ttft_samples"`
	TTFTRatio   float64 `json:"ttft_ratio"`
	// KeepPercent is the share a slow replica keeps.
	KeepPercent int `json:"keep_percent"`
	// Paused and Limit are the administrator's controls in force.
	Paused bool `json:"paused"`
	Limit  int  `json:"limit"`
}

// Event codes the gateway writes to a deployment's timeline when its routing
// of a replica changes, and the console localizes. Params: see each.
const (
	// EventSlowStartBegan: the replica became ready and ramps up. Params:
	// window_seconds, initial_concurrency.
	EventSlowStartBegan = "ROUTING_SLOW_START_BEGAN"
	// EventSlowReplicaDetected: the replica is slow and keeps a smaller
	// share. Params: ttft_ms, median_ms, ratio, keep_percent.
	EventSlowReplicaDetected = "ROUTING_SLOW_REPLICA_DETECTED"
	// EventSlowReplicaRecovered: the replica gets its full share again.
	// Params: reason ("recovered": under the threshold for the recovery
	// time; "no_samples": too few requests to compare; "rule_off").
	EventSlowReplicaRecovered = "ROUTING_SLOW_REPLICA_RECOVERED"
	// EventControlChanged: an administrator changed the replica's routing
	// control. Params: mode ("normal", "limit", "pause"), limit, user.
	EventControlChanged = "ROUTING_CONTROL_CHANGED"
)

// EventCodes are every routing event code, for a timeline read. A cooling
// replica writes none: failures can come by the hundred, and its state shows
// it.
var EventCodes = []string{EventSlowStartBegan, EventSlowReplicaDetected, EventSlowReplicaRecovered, EventControlChanged}

// EventKind is the timeline kind of routing events.
const EventKind = "routing"

// TTFTSample is one replica's mean time to first token over the comparison
// window and how many requests it is from.
type TTFTSample struct {
	MeanMs float64
	N      int
}

// Comparison is how one replica compares with its siblings: Compared when
// it and at least one sibling have SlowReplicaMinSamples or more, Median
// its siblings' median, Ratio its mean over that median.
type Comparison struct {
	Compared bool
	Median   float64
	Ratio    float64
}

// Compare compares each sample with the median of the others that have
// enough requests. It is the one place this comparison is made: the gateway
// judges its replicas by it, and the settings preview says what a rule
// would do by it.
func Compare(samples []TTFTSample) []Comparison {
	var qualifying []float64
	for _, s := range samples {
		if s.N >= SlowReplicaMinSamples {
			qualifying = append(qualifying, s.MeanMs)
		}
	}
	sort.Float64s(qualifying)
	out := make([]Comparison, len(samples))
	if len(qualifying) < 2 {
		return out
	}
	for i, s := range samples {
		if s.N < SlowReplicaMinSamples {
			continue
		}
		median := medianWithout(qualifying, s.MeanMs)
		out[i] = Comparison{Compared: median > 0, Median: median}
		if median > 0 {
			out[i].Ratio = s.MeanMs / median
		}
	}
	return out
}

// medianWithout is the median of sorted with one value equal to own taken
// out.
func medianWithout(sorted []float64, own float64) float64 {
	rest := make([]float64, 0, len(sorted))
	skipped := false
	for _, v := range sorted {
		if !skipped && v == own {
			skipped = true
			continue
		}
		rest = append(rest, v)
	}
	if len(rest) == 0 {
		return 0
	}
	mid := len(rest) / 2
	if len(rest)%2 == 1 {
		return rest[mid]
	}
	return (rest[mid-1] + rest[mid]) / 2
}
