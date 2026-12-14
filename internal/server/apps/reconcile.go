package apps

import (
	"context"
	"strings"
	"time"

	"gpuworks.ai/gpuworks/internal/server/apps/approw"
	"gpuworks.ai/gpuworks/internal/server/bus"
)

// retryAfter is how long a failed send waits before it is tried again.
var retryAfter = 5 * time.Second

// Node state reasons on the "node" topic (store.SetNodeState).
const (
	nodeOnlineReason  = "state:online"
	nodeOfflineReason = "state:offline"
)

// Run sends instances to their nodes as they change and follows nodes going
// offline and coming back, until ctx ends. Among control-plane members only
// the scheduling leader runs it. A node that connects gets every instance
// in its full desired state (NodeAppStates); Run sends what changes after.
func (s *Service) Run(ctx context.Context) {
	if s.bus == nil {
		return
	}
	s.serve(ctx, s.subscribe())
}

// subscribe is Run's subscription: app changes and node changes.
func (s *Service) subscribe() *bus.Subscription {
	return s.bus.Subscribe(1024, approw.Topic, "node", instanceTopic)
}

// serve is Run on a subscription already made.
func (s *Service) serve(ctx context.Context, sub *bus.Subscription) {
	defer sub.Close()
	retry := time.NewTimer(time.Hour)
	retry.Stop()
	defer retry.Stop()
	failed := map[string]bool{}
	armed := false
	// Job runs on nodes gone too long end (sweepJobRuns), counted from no
	// earlier than now.
	watching := time.Now()
	sweep := time.NewTicker(jobSweepEvery)
	defer sweep.Stop()
	// Waiting runs are claimed for on a coalesced pass after a change that
	// may have freed cards, and every waitPassEvery (passWaiting).
	waitTick := time.NewTicker(waitPassMin)
	defer waitTick.Stop()
	lastPass, freed := time.Time{}, true
	for {
		select {
		case <-ctx.Done():
			return
		case ev := <-sub.C():
			freed = freed || mayFreeCards(ev)
			if ev.Topic != instanceTopic {
				s.event(ev, failed)
			}
		case now := <-waitTick.C:
			if freed || now.Sub(lastPass) >= waitPassEvery {
				freed, lastPass = false, now
				s.passWaiting(now)
				s.passWorkspaces(now)
			}
		case <-s.removals.wake:
			if err := s.sendRemovals(); err != nil {
				s.log.Warn("tell nodes to remove deleted containers", "err", err)
				failed[removalsRetryKey] = true
			}
		case now := <-sweep.C:
			s.sweepJobRuns(now, watching)
		case <-retry.C:
			armed = false
			for key := range failed {
				if ctx.Err() != nil {
					return
				}
				if err := s.retryKey(key); err == nil {
					delete(failed, key)
				}
			}
		}
		if len(failed) > 0 && !armed {
			retry.Reset(retryAfter)
			armed = true
		}
	}
}

// instanceTopic is the bus topic of inference instances: one that ends or
// moves may free cards a waiting job run wants.
const instanceTopic = "instance"

// mayFreeCards reports whether a change may have freed cards: a job run's
// status, cancel or deletion, any inference instance change.
func mayFreeCards(ev bus.Event) bool {
	if ev.Topic == instanceTopic {
		return true
	}
	if ev.Topic == approw.Topic && workspaceFreesCards(ev.Key, ev.Reason) {
		return true
	}
	if ev.Topic != approw.Topic || !strings.HasPrefix(ev.Key, "jobrun:") {
		return false
	}
	return ev.Reason == approw.ChangeJobRunStatus || ev.Reason == approw.ChangeJobRunCanceled || ev.Reason == approw.ChangeJobRunDeleted
}

// event acts on one change. An instance created, started, stopped,
// restarted, re-keyed or given new content is sent to its node; a status
// report or a state the server set needs nothing sent; a deleted instance
// is removed through the removals Delete records (sendRemovals). A node's state change moves its instances between
// node_offline and pending. A send that fails is retried (failed).
func (s *Service) event(ev bus.Event, failed map[string]bool) {
	switch ev.Topic {
	case approw.Topic:
		if strings.HasPrefix(ev.Key, "catalog:") {
			s.entries.Forget()
			return
		}
		if strings.HasPrefix(ev.Key, workspaceKeyPrefix) {
			s.workspaceEvent(ev.Key, ev.Reason, failed)
			return
		}
		if strings.HasPrefix(ev.Key, "jobrun:") {
			s.jobEvent(ev.Key, ev.Reason, failed)
			return
		}
		switch ev.Reason {
		case approw.ChangeCreated, approw.ChangeDesired, approw.ChangeKey, approw.ChangeContent:
			if err := s.push(ev.Key); err != nil {
				s.log.Warn("send app instance to its node", "app", ev.Key, "err", err)
				failed[ev.Key] = true
			}
		case approw.ChangeDeleted:
			delete(failed, ev.Key)
		}
	case "node":
		var online bool
		switch ev.Reason {
		case nodeOnlineReason:
			online = true
		case nodeOfflineReason:
		default:
			return
		}
		if err := s.nodeState(ev.Key, online); err != nil {
			s.log.Warn("follow node state for its app instances", "node", ev.Key, "err", err)
		}
	}
}

// retryKey sends again what a failed event was about: a job run, an
// instance, a workspace, or the removals not yet told.
func (s *Service) retryKey(key string) error {
	if key == removalsRetryKey {
		return s.sendRemovals()
	}
	if id, ok := strings.CutPrefix(key, workspaceKeyPrefix); ok {
		return s.pushWorkspace(id)
	}
	if id, ok := strings.CutPrefix(key, "jobrun:"); ok {
		return s.pushJobRun(id)
	}
	return s.push(key)
}
