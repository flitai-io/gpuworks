package testenv

import agentapp "gpuworks.ai/gpuworks/internal/agent/app"

// WithCadence shortens the periodic work of a node's agent, for a test of
// what a round does. The production intervals stay the default, so a test
// that must not depend on a round (one that asserts an event arrives without
// waiting for it) sees none by accident.
func WithCadence(c agentapp.Cadence) NodeOption {
	return func(o *nodeOptions) { o.cadence = c }
}
