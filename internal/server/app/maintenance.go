package app

import (
	"context"
	"time"

	"gpuworks.ai/gpuworks/internal/server/store"
)

// eventRetentionLoop bounds the deployment event timeline. Events are history
// and are deliberately kept when their deployment is deleted, so this is what
// stops the table growing for the life of the installation. The bounds (180
// days / 50 GiB by default) are operator-tunable in settings; while they are
// the default, at most 700,000 events are kept as well.
//
// It runs only on the scheduling leader (business_workers.go), sweeps once
// when the term begins and then every six hours by the monotonic clock, or
// five minutes after a sweep that failed: a large backlog takes an hour or
// more, and one failed write in it must not leave the rest for six hours. The
// age cutoff is read from this member's wall clock at each sweep
// (eventRetentionClock), so a leader whose clock is off moves the cutoff by
// as much; a follower's clock never enters it.
func (a *App) eventRetentionLoop(ctx context.Context) {
	now := a.eventRetentionClock
	if now == nil {
		now = time.Now
	}
	store.RepeatEventSweep(ctx, 6*time.Hour, 5*time.Minute, func() error {
		n, err := a.termStore.SweepEventRetention(ctx, now())
		if err != nil {
			// What it removed before it stopped is kept; the next sweep goes on.
			if ctx.Err() != nil {
				a.log.Info("event retention sweep stopped with the server", "removed", n)
			} else {
				a.log.Warn("event retention sweep failed", "removed", n, "err", err)
			}
			return err
		}
		if n > 0 {
			a.log.Info("event retention sweep", "removed", n)
		}
		return nil
	})
}

func (a *App) staleLoop(ctx context.Context) {
	t := time.NewTicker(a.cfg.StaleCheckInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			// Nodes with a live session heartbeat within 90s stay online.
			_ = a.termStore.MarkStaleOffline(ctx, a.cfg.StaleAfter)
		}
	}
}
