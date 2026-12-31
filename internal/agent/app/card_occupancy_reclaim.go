package app

import (
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
)

// The process list can be older than the teardown. Record the platform's
// holdings before the query, even if the vendor tool subsequently failed.
// leftAt is the first poll that saw all our instances gone from this card.
func (u cardUsage) withHolders(held bool, asked time.Time) cardUsage {
	if held {
		u.held, u.leftAt = true, time.Time{}
	} else if u.held && u.leftAt.IsZero() {
		u.leftAt = asked
	}
	return u
}

func (u cardUsage) listPredatesLeaving(listed time.Time) bool {
	return u.held && (u.leftAt.IsZero() || listed.Before(u.leftAt))
}

// A whole-card instance can have any number of workers. Once the instance
// leaves, its processes still occupy the device until they actually exit.
// Only the same PID and name can keep that identity on a later reading.
func engineProcesses(rows []proto.CardProcess, previous *cardUsage) processSet {
	engines := make(processSet)
	for _, p := range rows {
		key := processKey(p)
		if p.PID > 0 && (previous == nil || previous.engines[key] || previous.own[key]) {
			engines[key] = true
		}
	}
	return engines
}

// When all remaining holders were our own departing engines, the first
// complete empty reading releases the card. Other users keep their normal
// release delay, even if our engines left at the same time.
func (u cardUsage) onlyLeavingEngines() bool {
	for _, p := range u.foreign {
		key := processKey(p)
		if !u.engines[key] && !u.own[key] {
			return false
		}
	}
	return len(u.foreign) > 0
}
