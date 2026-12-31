package computecontainer

import "context"

// What Run does by the clock, for the tests that go through a real store.

func (s *Service) SweepIdle(ctx context.Context)    { s.sweepIdle(ctx) }
func (s *Service) ClaimWaiting(ctx context.Context) { s.claimWaiting(ctx, true) }
