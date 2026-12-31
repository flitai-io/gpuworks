package computecontainer

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
)

const (
	eventBuffer = 256
	passEvery   = 15 * time.Second // the queue, pushes that failed, volumes' and images' files
	// claimEvery bounds how often changes make the queue be gone through: a
	// fleet's reports come by the hundred.
	claimEvery = time.Second
	// requeueEvery is how often every waiting compute container is claimed for, also
	// without free cards in sight: the store then moves one whose node went
	// away to another.
	requeueEvery = time.Minute
	idleEvery    = time.Minute
	// usageWindow is how old a card's sample may be: agents that report late
	// are not taken for missing ones.
	usageWindow = 2 * time.Minute
)

// topics are what Run hears of.
var topics = []string{ccrow.Topic, ccrow.TopicDesired}

// Run moves compute containers on by themselves until ctx ends: it sends changes to
// nodes, gives cards that came free to whoever waits, and stops the idle. On
// a cluster it runs on the leader. An event of b that is lost is made up for by the
// passes and the nodes' next full state.
func (s *Service) Run(ctx context.Context, b *bus.Bus) {
	sub := b.Subscribe(eventBuffer, topics...)
	defer sub.Close()
	var files sync.WaitGroup
	defer files.Wait()
	files.Go(func() { s.keepFiles(ctx, b, "move the files of data volumes", s.settleVolumes) })
	files.Go(func() {
		s.keepFiles(ctx, b, "move compute containers", func(ctx context.Context) error { return s.startMoves(ctx, &files) })
	})
	files.Go(func() { s.keepFiles(ctx, b, "remove deleted saved images", s.removeImages) })
	files.Go(func() { s.keepFiles(ctx, b, "push saved images", s.pushImages) })
	pass, idle := time.NewTicker(passEvery), time.NewTicker(idleEvery)
	defer pass.Stop()
	defer idle.Stop()
	unsent, changed := map[string]bool{}, map[string]bool{}
	// The members of a set change together: read once for all of them.
	send := func(ids map[string]bool) {
		seen := map[string]*peers{}
		for _, id := range slices.Sorted(maps.Keys(ids)) {
			delete(ids, id)
			delete(unsent, id)
			if err := s.push(id, seen); err != nil {
				unsent[id] = true
				s.warn(ctx, "send a compute container to its node", err, "compute_container", id)
			}
		}
	}
	claim := time.NewTicker(claimEvery)
	defer claim.Stop()
	var denied *proto.ComputeContainerNetwork
	s.networksChanged(ctx, &denied)
	freed := true // cards or entry ports may have come free since the last pass
	var requeued time.Time
	hear := func(ev bus.Event) {
		switch {
		case ev.Topic == ccrow.TopicDesired:
			changed[ev.Key] = true
		case ev.Reason == ccrow.ChangeDeleted:
			delete(unsent, ev.Key)
			s.live.Forget(ev.Key)
			freed = true
		default:
			freed = true
		}
	}
	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-sub.C():
			for heard := 1; ok; heard++ {
				hear(ev)
				if heard == eventBuffer || len(sub.C()) == 0 {
					break
				}
				ev, ok = <-sub.C()
			}
			if !ok {
				return
			}
			send(changed)
		case <-claim.C:
			if freed {
				freed = false
				all := s.Now().Sub(requeued) >= requeueEvery
				if all {
					requeued = s.Now()
				}
				s.claimWaiting(ctx, all)
				s.assignEntryPorts(ctx)
				s.networksChanged(ctx, &denied)
			}
		case <-pass.C:
			send(maps.Clone(unsent))
			freed = true // inference may have given cards back
			s.networksChanged(ctx, &denied)
		case <-idle.C:
			s.sweepIdle(ctx)
		}
	}
}

// claimWaiting goes through the queue once, first come first. The store keeps
// the order: a later request gets a card only if no earlier one needs it. It
// is asked about the whole queue at once, so that a pass over a full site
// costs one look at its cards, and only the compute containers a claim would do
// something for are claimed for. Without all, those are the ones some node
// seems to have the cards for.
func (s *Service) claimWaiting(ctx context.Context, all bool) {
	waiting, err := s.Store.WaitingComputeContainersAcrossTenants()
	if err != nil {
		s.warn(ctx, "read the compute containers that wait for GPUs", err)
		return
	}
	if len(waiting) == 0 {
		return
	}
	policy := s.Store.ComputeContainerPolicy()
	pass := s.WithStore(&passStore{Store: s.Store}, s.InTenant)
	claims := map[string]ccrow.Claim{}
	var asked []ccrow.ComputeContainer
	ended := map[string]bool{} // sets
	for _, cc := range waiting {
		if ctx.Err() != nil {
			return
		}
		if cc.WaitDeadline != nil && !s.Now().Before(*cc.WaitDeadline) {
			err := s.endWait(cc, ended)
			s.warn(ctx, "end a compute container's wait", err, "compute_container", cc.ID)
			continue
		}
		if cc.Set != nil {
			continue // its module claims for all members
		}
		claim, ok, err := pass.waitingClaim(ctx, policy, cc, all)
		s.warn(ctx, "plan the claim of a waiting compute container", err, "compute_container", cc.ID)
		if ok {
			claims[cc.ID] = claim
			asked = append(asked, cc)
		}
	}
	claimable, err := s.Store.ClaimableComputeContainersAcrossTenants(claims)
	s.warn(ctx, "find which waiting compute containers can have GPUs", err)
	for _, cc := range asked {
		if ctx.Err() != nil {
			return
		}
		if claimable[cc.ID] {
			s.warn(ctx, "claim GPUs for a waiting compute container", s.claimFor(cc, claims[cc.ID]), "compute_container", cc.ID)
		}
	}
}

// endWait stops cc, whose deadline is over. A set that waits as a whole stops as
// one, those in ended have already; members that run while cc waits go on.
func (s *Service) endWait(cc ccrow.ComputeContainer, ended map[string]bool) error {
	const why = "the GPUs asked for did not come free in time"
	t := s.InTenant(cc.TenantID)
	whole := false
	if cc.Set != nil {
		sets, err := s.Store.SetMembersAcrossTenants([]string{cc.Set.ID})
		if err != nil {
			return err
		}
		whole = !slices.ContainsFunc(sets[cc.Set.ID], func(m ccrow.ComputeContainer) bool { return m.State != proto.ComputeContainerWaiting })
	}
	if cc.Set != nil && ended[cc.Set.ID] {
		return nil
	}
	if !whole {
		_, err := t.StopComputeContainer(cc.ID, proto.ErrorComputeContainerWaitTimeout, why)
		return err
	}
	ended[cc.Set.ID] = true
	return t.StopComputeContainerSet(cc.Set.ID, proto.ErrorComputeContainerWaitTimeout, why)
}

// waitingClaim is what cc would claim now; ok is false when there is nothing
// to ask and it waits until its deadline.
func (s *Service) waitingClaim(ctx context.Context, policy ccrow.Policy, cc ccrow.ComputeContainer, all bool) (claim ccrow.Claim, ok bool, err error) {
	if s.hostOpen(cc.Privileged) != nil {
		return claim, false, nil //nolint:nilerr // It waits for as long as the security settings forbid it.
	}
	volume, err := s.volumeOf(cc)
	if err != nil {
		return claim, false, err
	}
	p, err := s.plan(ctx, policy, cc, volume, cc.Want, origin{})
	if err != nil || len(p.candidates) == 0 || (!all && !p.free) {
		return claim, false, err
	}
	quota, err := s.quota(cc.TenantID, cc.UserID, policy)
	if err != nil {
		return claim, false, err
	}
	return ccrow.Claim{Want: p.want, Candidates: p.candidates, Quota: quota}, true, nil
}

func (s *Service) claimFor(cc ccrow.ComputeContainer, claim ccrow.Claim) error {
	_, err := s.InTenant(cc.TenantID).ClaimWaitingComputeContainer(cc.ID, claim)
	var busy *ccrow.BusyError
	var over *ccrow.QuotaError
	if errors.As(err, &busy) || errors.As(err, &over) || errors.Is(err, ccrow.ErrState) {
		return nil // not its turn, over its quota for now, or no longer waiting
	}
	return err
}

// sweepIdle notes which running compute containers are idle and stops the
// ones whose time is over. Their owners are told by Show.
func (s *Service) sweepIdle(ctx context.Context) {
	policy := s.Store.ComputeContainerPolicy()
	if policy.Idle() == 0 {
		return
	}
	running, err := s.Store.RunningComputeContainersAcrossTenants()
	if err != nil {
		s.warn(ctx, "read the running compute containers", err)
		return
	}
	usage := s.usageReader(ctx, running)
	changed := map[string]*time.Time{}
	why := fmt.Sprintf("it was idle for %d hours", policy.IdleHours)
	var due []ccrow.ComputeContainer // members of sets
	for _, cc := range running {
		step := Idle(policy, cc, usage(cc), s.Now().UTC())
		switch {
		case step.Set:
			changed[cc.ID] = step.Since
		case step.Stop && cc.Set != nil:
			due = append(due, cc)
		case step.Stop:
			_, err := s.InTenant(cc.TenantID).StopComputeContainer(cc.ID, proto.ErrorComputeContainerIdle, why)
			s.warn(ctx, "stop an idle compute container", err, "compute_container", cc.ID)
		}
	}
	for set, cc := range setsToStop(running, due) {
		s.warn(ctx, "stop an idle set of compute containers", s.InTenant(cc.TenantID).StopComputeContainerSet(set, proto.ErrorComputeContainerIdle, why), "set", set)
	}
	if len(changed) > 0 {
		s.warn(ctx, "note which compute containers are idle", s.Store.SetComputeContainersIdleAcrossTenants(changed), "count", len(changed))
	}
}

// usageReader measures the compute containers of running.
func (s *Service) usageReader(ctx context.Context, running []ccrow.ComputeContainer) func(ccrow.ComputeContainer) Usage {
	seen := map[uint]bool{}
	for _, cc := range running {
		if len(cc.Held) > 0 {
			seen[cc.NodeID] = true
		}
	}
	names, err := s.Store.ComputeContainerNodeNames(slices.Collect(maps.Keys(seen)))
	s.warn(ctx, "name the nodes of running compute containers", err)
	var cards map[string]map[int]float64
	if len(names) > 0 {
		cards, err = s.Metrics.GPUPercent(ctx, s.Now().Add(-usageWindow))
		s.warn(ctx, "read the use of the GPUs", err)
	}
	return func(cc ccrow.ComputeContainer) Usage {
		u := Usage{Cards: len(cc.Held)}
		if st, ok := s.live.get(cc.ID); ok {
			u.CPUPercent = st.CPUPercent
		}
		for _, c := range cc.Held {
			if v, ok := cards[names[cc.NodeID].UUID][c.Index]; ok {
				u.GPUPercent = append(u.GPUPercent, v)
			}
		}
		return u
	}
}
