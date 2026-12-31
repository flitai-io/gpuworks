package controller

import (
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/store"
)

// Persisted DrainStartedAt and DrainDeadline survive controller restarts and
// honor drainMin (3s) even for a 0s deadline, while cutting at deadline with
// timedOut=true and exact duration/in-flight count (ADR 0159).
func TestPersistedDrainDeadlineBoundsAndRestart(t *testing.T) {
	started := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	deadline := started.Add(15 * time.Minute)
	now := started
	probe := staticDrainProbe{"inst-long": 2, "inst-zero": 1}

	c := New(nil, nil, nil)
	c.now = func() time.Time { return now }
	c.Configure(WithInstanceViews(probe, nil))

	zeroDeadline := started
	draining := []store.Instance{
		{UUID: "inst-long", DrainStartedAt: &started, DrainDeadline: &deadline},
		{UUID: "inst-zero", DrainStartedAt: &started, DrainDeadline: &zeroDeadline},
	}

	// Before drainMin, even a 0s deadline waits so the gateway drops the route.
	now = started.Add(drainMin - time.Millisecond)
	if got := c.drainedUnitOutcomes(1, draining); len(got) != 0 {
		t.Fatalf("before drainMin: got %+v, want none", got)
	}

	// At drainMin, the 0s deadline cuts with timedOut=true and inFlight=1.
	now = started.Add(drainMin)
	got := c.drainedUnitOutcomes(1, draining)
	if len(got) != 1 || got[0].inst.UUID != "inst-zero" || !got[0].timedOut || got[0].inFlight != 1 || got[0].duration != drainMin {
		t.Fatalf("at drainMin: got %+v, want inst-zero timedOut=true inFlight=1 duration=%s", got, drainMin)
	}

	// Simulate a fresh controller after restart 14m59s into the 15m drain:
	// inst-long must still wait 1s rather than restarting its 5m/15m timer.
	c2 := New(nil, nil, nil)
	c2.now = func() time.Time { return now }
	c2.Configure(WithInstanceViews(probe, nil))
	longOnly := draining[:1]

	now = started.Add(15*time.Minute - time.Second)
	if got := c2.drainedUnitOutcomes(1, longOnly); len(got) != 0 {
		t.Fatalf("1s before persisted deadline after restart: got %+v, want none", got)
	}

	now = started.Add(15 * time.Minute)
	got = c2.drainedUnitOutcomes(1, longOnly)
	if len(got) != 1 || got[0].inst.UUID != "inst-long" || !got[0].timedOut || got[0].inFlight != 2 || got[0].duration != 15*time.Minute {
		t.Fatalf("at persisted deadline after restart: got %+v, want inst-long timedOut=true inFlight=2 duration=15m", got)
	}
}

// On HA failover, the 60s leader-term idle window still holds drains before
// their persisted deadline, but once the deadline passes the cutoff wins and
// marks inFlightUnknown=true so events never falsely claim 0 in flight (ADR 0159).
func TestPersistedDrainDeadlineOverridesTermIdleWindow(t *testing.T) {
	started := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	deadline := started.Add(2 * time.Minute)
	failoverAt := started.Add(110 * time.Second) // 10s before deadline
	now := failoverAt

	c := New(nil, nil, nil)
	c.now = func() time.Time { return now }
	c.watchingSince = failoverAt
	c.Configure(WithInstanceViews(WithTermDrainIdleWindow(staticDrainProbe{}, DefaultTermDrainIdleWindow), nil))

	draining := []store.Instance{{UUID: "inst-ha", DrainStartedAt: &started, DrainDeadline: &deadline}}

	// Before deadline (even though local InFlight == 0), term idle window holds it.
	now = started.Add(119 * time.Second)
	if got := c.drainedUnitOutcomes(1, draining); len(got) != 0 {
		t.Fatalf("before deadline inside term window: got %+v, want none", got)
	}

	// At deadline (still inside the 60s term window), deadline wins with inFlightUnknown=true.
	now = deadline
	got := c.drainedUnitOutcomes(1, draining)
	if len(got) != 1 || got[0].inst.UUID != "inst-ha" || !got[0].timedOut || !got[0].inFlightUnknown || got[0].duration != 2*time.Minute {
		t.Fatalf("at deadline inside term window: got %+v, want timedOut=true inFlightUnknown=true duration=2m", got)
	}
}
