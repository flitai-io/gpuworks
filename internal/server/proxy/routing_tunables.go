package proxy

import "time"

const (
	routeRefreshInterval = 2 * time.Second
	// routeEventRebuildGap is the least time between two rebuilds events
	// start: a fleet redeploying fires instance events by the thousand, and
	// rebuilding on each read every deployment and instance nonstop. A
	// request in the gap that misses the table falls back to its own
	// name-scoped store lookup.
	routeEventRebuildGap = 500 * time.Millisecond
	engineGaugeMaxAge    = 30 * time.Second
	// kvPenaltyFrom and kvPenaltyMax shape the KV cache usage penalty
	// (kvPenalty): none up to kvPenaltyFrom, kvPenaltyMax request units
	// when the cache is full.
	kvPenaltyFrom = 0.8
	kvPenaltyMax  = 8
	// costBytesPerUnit and costMaxUnits shape a request's cost
	// (routing_cost.go): one unit plus one per costBytesPerUnit of body, at
	// most costMaxUnits.
	costBytesPerUnit = 8 << 10
	costMaxUnits     = 9
	// affinityFloor is how many requests a replica holds in flight for a
	// prefix affinity key before it can count as loaded well above the
	// average (pickAffinity).
	affinityFloor       = 4
	retryMaxAttempts    = 3
	retryWindow         = 10 * time.Second
	cooldownBase        = 5 * time.Second
	cooldownMax         = 60 * time.Second
	bodyMemoryThreshold = 1 << 20
	bodyMemoryBudget    = 256 << 20
)
