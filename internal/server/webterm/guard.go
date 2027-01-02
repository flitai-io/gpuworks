package webterm

import "time"

// Guard combines the embedded quantized command model with the bounded
// cooldown and fan-out tracker for server-wide web terminal protection.
type Guard struct {
	model   *Model
	tracker *Tracker
	now     func() time.Time
}

// NewGuard constructs a Guard backed by the embedded quantized model.
func NewGuard(clock func() time.Time) *Guard {
	m, err := LoadEmbedded()
	if err != nil {
		panic("webterm guard: failed to load embedded model: " + err.Error())
	}
	if clock == nil {
		clock = time.Now
	}
	return &Guard{
		model:   m,
		tracker: NewTracker(clock),
		now:     clock,
	}
}

// Model returns the embedded command scoring model.
func (g *Guard) Model() *Model {
	if g == nil {
		return nil
	}
	return g.model
}

// Tracker returns the cooldown and cross-node fan-out tracker.
func (g *Guard) Tracker() *Tracker {
	if g == nil {
		return nil
	}
	return g.tracker
}

// NewSession allocates per-session input gating state.
func (g *Guard) NewSession() *SessionState {
	if g == nil {
		return NewSession(nil, nil)
	}
	return NewSession(g.model, g.now)
}
