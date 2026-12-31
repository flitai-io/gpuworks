package app

import (
	"context"
	"time"

	"gpuworks.ai/gpuworks/internal/agent/collector"
	"gpuworks.ai/gpuworks/internal/agent/engine"
)

// Cadence is how often the agent repeats its periodic work. A zero field is
// the production interval, which is what the CLI runs with; a hermetic agent
// sets shorter ones, so that a test of what a round does need not wait for it.
type Cadence struct {
	Liveness time.Duration // running instances' containers (engine)
	Status   time.Duration // the node status report (conn)
	Metrics  time.Duration // metric collection (collector)
}

func (c Cadence) engineOptions() []engine.EngineOption {
	if c.Liveness <= 0 {
		return nil
	}
	return []engine.EngineOption{engine.WithLivenessInterval(c.Liveness)}
}

// collectorRunner is nil for the production interval.
func (c Cadence) collectorRunner() func(context.Context, *collector.Collector) {
	if c.Metrics <= 0 {
		return nil
	}
	return func(ctx context.Context, col *collector.Collector) { col.RunEvery(ctx, c.Metrics) }
}
