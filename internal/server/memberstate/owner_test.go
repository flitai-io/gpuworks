package memberstate

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/cluster/storagetier"
)

const self, other, third = 2, 1, 3

// testClock is the owner's clock and its one timer, both moved by the test.
type testClock struct {
	mu    sync.Mutex
	at    time.Time
	timer *testTimer
}

type testTimer struct {
	at      time.Time
	fn      func()
	stopped bool
}

func (t *testTimer) Stop() bool {
	was := !t.stopped
	t.stopped = true
	return was
}

func (c *testClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.at
}

func (c *testClock) afterFunc(d time.Duration, fn func()) interface{ Stop() bool } {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.timer = &testTimer{at: c.at.Add(d), fn: fn}
	return c.timer
}

func (c *testClock) advance(d time.Duration) {
	c.mu.Lock()
	c.at = c.at.Add(d)
	c.mu.Unlock()
}

// fire runs the pending timer when its moment has come; it reports whether
// it ran.
func (c *testClock) fire() bool {
	c.mu.Lock()
	timer := c.timer
	due := timer != nil && !timer.stopped && !c.at.Before(timer.at)
	if due {
		timer.stopped = true
	}
	c.mu.Unlock()
	if due {
		timer.fn()
	}
	return due
}

func newTestOwner(t *testing.T) (*Owner, *testClock, *bytes.Buffer) {
	t.Helper()
	out := &bytes.Buffer{}
	clock := &testClock{at: time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)}
	o := New(self, storagetier.Standard, slog.New(slog.NewTextHandler(out, &slog.HandlerOptions{Level: slog.LevelDebug})))
	o.now, o.afterFunc = clock.now, clock.afterFunc
	o.current.Load().ContentSince = clock.now()
	return o, clock, out
}

func observe(o *Owner, leader uint64) bool {
	return o.Observed(o.BeginObservation(), leader, 0)
}

// After every publish, whichever producer made it, the stored role is the
// computed role at the publish, and RoleEpoch advances exactly when the role
// turns false (ADR 0146 decision 1.2).
func TestStoredRoleIsTheComputedRoleAfterEveryPublish(t *testing.T) {
	o, clock, _ := newTestOwner(t)
	proof := o.NewProofProducer()
	steps := []struct {
		name string
		do   func()
	}{
		{"observe self", func() { observe(o, self) }},
		{"proof", func() { o.SetProof(proof, Proof{AdmitUntil: clock.now().Add(time.Minute)}) }},
		{"step down", func() { o.SteppedDown(0) }},
		{"observe self after the step-down", func() { observe(o, self) }},
		{"observe another member", func() { observe(o, other) }},
		{"observe self again", func() { observe(o, self) }},
		{"headroom", func() { o.SetStorageHeadroom(StorageHeadroom{Level: HeadroomLow}) }},
		{"the observation goes stale", func() { clock.advance(4 * time.Second); clock.fire() }},
		{"route", func() { o.SetRoute(RouteUp) }},
		{"observe self once more", func() { observe(o, self) }},
	}
	wasRole, epoch := false, uint64(0)
	for _, step := range steps {
		step.do()
		s := o.Load()
		if s.DatabaseRole != Role(s, clock.now()) {
			t.Fatalf("%s: stored role %t, computed %t", step.name, s.DatabaseRole, Role(s, clock.now()))
		}
		if wasRole && !s.DatabaseRole {
			epoch++
		}
		if s.RoleEpoch != epoch {
			t.Fatalf("%s: RoleEpoch %d, want %d", step.name, s.RoleEpoch, epoch)
		}
		wasRole = s.DatabaseRole
	}
	if epoch != 3 {
		t.Fatalf("the steps lost the role %d times, want 3", epoch)
	}
}

// A step-down ends this member's role at once, without a new observation:
// within the fresh window no now makes it lead, and Decide refuses
// no_known_leader. An attempt begun before it that names this member is
// dropped; one naming another member counts; one begun after restores the
// role. A step-down record of an earlier term sets no fence.
func TestAStepDownFencesTheObservationsBegunBeforeIt(t *testing.T) {
	o, clock, _ := newTestOwner(t)
	serving(o, clock)
	observe(o, self)
	before := o.BeginObservation()
	o.SteppedDown(0)
	s := o.Load()
	if s.ObservationSeq > s.StepDownFence || s.Leader != self {
		t.Fatalf("fence %d, observation %d, leader %d", s.StepDownFence, s.ObservationSeq, s.Leader)
	}
	for _, after := range []time.Duration{0, time.Second, s.Timing.Fresh} {
		now := clock.now().Add(after)
		if Role(s, now) || LeaderFreshAt(s, now) {
			t.Fatalf("+%s: role %t fresh %t after a step-down", after, Role(s, now), LeaderFreshAt(s, now))
		}
		if d := Decide(s, now, ClassBusinessRead); d.Refusal != RefusalNoKnownLeader {
			t.Fatalf("+%s: %+v, want no_known_leader", after, d)
		}
	}
	if o.Observed(before, self, 0) {
		t.Fatal("an attempt begun before the step-down made this member lead again")
	}
	if !HoldsSessions(o.Load()) {
		t.Fatal("a step-down ended the hold on the sessions")
	}
	if !o.Observed(o.BeginObservation(), self, 0) || !o.Load().DatabaseRole {
		t.Fatal("an observation begun after the step-down did not restore the role")
	}

	o2, _, _ := newTestOwner(t)
	fenced := o2.BeginObservation()
	o2.SteppedDown(0)
	if !o2.Observed(fenced, other, 0) || o2.Load().Leader != other {
		t.Fatal("an attempt naming another member was dropped by the fence")
	}

	o3, _, _ := newTestOwner(t)
	o3.Observed(o3.BeginObservation(), self, 7)
	if o3.SteppedDown(6) || !o3.Load().DatabaseRole {
		t.Fatal("a step-down of an earlier term ended the role")
	}
	if !o3.SteppedDown(7) || o3.Load().DatabaseRole {
		t.Fatal("a step-down of the current term did not end the role")
	}
}

// An observation that returns after a later one does not take the leader
// back.
func TestALateObservationDoesNotRollTheLeaderBack(t *testing.T) {
	o, _, _ := newTestOwner(t)
	first, second := o.BeginObservation(), o.BeginObservation()
	o.Observed(second, third, 0)
	if o.Observed(first, other, 0) || o.Load().Leader != third {
		t.Fatalf("leader %d after a late answer", o.Load().Leader)
	}
	if o.Observed(o.BeginObservation(), 0, 0) || o.Load().Leader != third {
		t.Fatal("a failed observation changed the leader")
	}
	if o.ObservationsStarted() != 3 {
		t.Fatalf("%d attempts started, want 3", o.ObservationsStarted())
	}
}

// Superseded closes on every publish, Changed only when the content changed,
// LeaderChanged only when SessionsVersion advanced; a republish of the same
// content keeps the same Changed. A channel is closed only after the new
// snapshot is in place.
func TestPublishClosesTheChannelsByWhatChanged(t *testing.T) {
	o, _, _ := newTestOwner(t)
	closed := func(c <-chan struct{}) bool {
		select {
		case <-c:
			return true
		default:
			return false
		}
	}
	first := o.Load()
	observe(o, other)
	second := o.Load()
	if !closed(first.Superseded()) || !closed(first.Changed()) || !closed(first.LeaderChanged()) {
		t.Fatal("the first observation did not close every channel")
	}
	if second.SessionsVersion != first.SessionsVersion+1 || second.ContentSeq != first.ContentSeq+1 {
		t.Fatalf("versions %d/%d -> %d/%d", first.SessionsVersion, first.ContentSeq, second.SessionsVersion, second.ContentSeq)
	}
	observe(o, other)
	third := o.Load()
	if !closed(second.Superseded()) || closed(second.Changed()) || third.Changed() != second.Changed() {
		t.Fatal("a republish of the same content changed the content channel")
	}
	if third.ContentSeq != second.ContentSeq || third.ObservationSeq == second.ObservationSeq {
		t.Fatalf("a republish moved ContentSeq %d -> %d", second.ContentSeq, third.ContentSeq)
	}
	o.SetStorageHeadroom(StorageHeadroom{Level: HeadroomOK})
	fourth := o.Load()
	if !closed(third.Changed()) || closed(third.LeaderChanged()) || fourth.SessionsVersion != third.SessionsVersion {
		t.Fatal("a headroom sample moved the leadership version")
	}

	// Whoever wakes on a channel reads the new snapshot.
	woke := make(chan *Snapshot)
	go func() {
		<-fourth.Superseded()
		woke <- o.Load()
	}()
	o.SetRoute(RouteDown)
	if got := <-woke; got == fourth || got.Route != RouteDown {
		t.Fatal("a woken subscriber read the old snapshot")
	}
}

// The owner's timer publishes the stale and the out-of-hold edges; the
// answers do not wait for it.
func TestTheTimerPublishesTheEdgesTheAnswersDoNotWaitFor(t *testing.T) {
	o, clock, _ := newTestOwner(t)
	serving(o, clock)
	observe(o, self)
	s := o.Load()
	fresh, hold := s.Timing.Fresh, s.Timing.Hold
	clock.advance(fresh + time.Millisecond)
	if Role(s, clock.now()) || Decide(s, clock.now(), ClassBusinessRead).Refusal != RefusalNoKnownLeader {
		t.Fatal("the answer waited for the timer")
	}
	if !o.Load().DatabaseRole {
		t.Fatal("the role edge was published before the timer")
	}
	if !clock.fire() {
		t.Fatal("no timer at the end of the fresh window")
	}
	stale := o.Load()
	if stale.DatabaseRole || stale.LeaderFresh || !stale.LeaderHeld || stale.RoleEpoch != 1 || stale.SessionsVersion <= s.SessionsVersion {
		t.Fatalf("after the fresh window: %+v", stale)
	}
	clock.advance(hold - fresh)
	if !clock.fire() {
		t.Fatal("no timer at the end of the hold")
	}
	if released := o.Load(); released.LeaderHeld || released.LeaderEpoch != stale.LeaderEpoch+1 || HoldsSessions(released) {
		t.Fatalf("after the hold: held %t epoch %d", released.LeaderHeld, released.LeaderEpoch)
	}
	if !LostSessions(stale, o.Load()) {
		t.Fatal("leaving the hold did not lose the sessions")
	}
}

// The proof's admission follows now across its deadlines, whatever the
// owner published.
func TestTheProofAdmitsByNowNotByPublishes(t *testing.T) {
	o, clock, _ := newTestOwner(t)
	serving(o, clock)
	observe(o, self)
	now := clock.now()
	p := o.NewProofProducer()
	o.SetProof(p, Proof{AdmitUntil: now.Add(10 * time.Second), BridgeUntil: now.Add(20 * time.Second), Margin: 3 * time.Second})
	// The leader as observed at each moment asked about: only the proof's
	// deadlines move the answers.
	at := func(d time.Duration) (*Snapshot, time.Time) {
		s := *o.Load()
		s.ObservedAt = now.Add(d)
		return &s, now.Add(d)
	}
	if ready, r := Ready(at(0)); !ready {
		t.Fatalf("not ready with the margin left: %q", r)
	}
	if ready, r := Ready(at(8 * time.Second)); ready || r != RefusalProofHeadroom {
		t.Fatalf("inside the margin: %t %q", ready, r)
	}
	if s, when := at(15 * time.Second); Decide(s, when, ClassBusinessRead).Action != Serve {
		t.Fatalf("while the renewal bridges: %+v", Decide(s, when, ClassBusinessRead))
	}
	if ready, r := Ready(at(15 * time.Second)); ready || r != RefusalProofHeadroom {
		t.Fatalf("readiness while bridged: %t %q", ready, r)
	}
	if s, when := at(20 * time.Second); Decide(s, when, ClassBusinessRead).Refusal != RefusalProofExpired {
		t.Fatalf("past both: %+v", Decide(s, when, ClassBusinessRead))
	}
}

// A superseded proof worker and a withdrawn generation publish nothing.
func TestSupersededProducersPublishNothing(t *testing.T) {
	o, clock, _ := newTestOwner(t)
	old := o.NewProofProducer()
	current := o.NewProofProducer()
	if o.SetProof(old, Proof{AdmitUntil: clock.now().Add(time.Hour)}) || !o.Load().ProofAdmitUntil.IsZero() {
		t.Fatal("a superseded proof worker published")
	}
	if !o.SetProof(current, Proof{AdmitUntil: clock.now().Add(time.Hour)}) {
		t.Fatal("the current proof worker could not publish")
	}
	o.InstallGeneration(1)
	o.InstallGeneration(2)
	if o.SetRouted(1, true) || o.WithdrawGeneration(1) || o.Load().Routed || !o.Load().Generation.Installed {
		t.Fatal("a replaced generation published")
	}
	if !o.WithdrawGeneration(2) || o.SetRouteServing(2, true) {
		t.Fatal("a withdrawn generation published")
	}
}

// NodeLeader's Epoch advances on Known turning true and on another leader;
// IdentityEpoch only when the node names another non-zero leader than the
// last it named, across a span without one. Each publish has a Debug line
// with its source, and a change of Known an Info line.
func TestNodeLeaderEpochs(t *testing.T) {
	o, _, out := newTestOwner(t)
	steps := []struct {
		in                NodeLeaderInput
		epoch, identities uint64
	}{
		{NodeLeaderInput{Known: true, Leader: other}, 1, 0},
		{NodeLeaderInput{Known: false}, 1, 0},
		{NodeLeaderInput{Known: true, Leader: other}, 2, 0},
		{NodeLeaderInput{Known: true, Leader: third}, 3, 1},
		{NodeLeaderInput{Known: true, Leader: third}, 3, 1},
		{NodeLeaderInput{Known: false, NoMajority: true}, 3, 1},
		{NodeLeaderInput{Known: true, Leader: self}, 4, 2},
	}
	for i, step := range steps {
		o.SetNodeLeader("query", step.in)
		v := o.Load().NodeLeader
		if v.Epoch != step.epoch || v.IdentityEpoch != step.identities {
			t.Fatalf("step %d: epoch %d identity %d, want %d %d", i, v.Epoch, v.IdentityEpoch, step.epoch, step.identities)
		}
	}
	text := out.String()
	if strings.Count(text, `msg="member database node leader verdict" source=query`) != len(steps) {
		t.Fatalf("not one Debug line per publish:\n%s", text)
	}
	if got := strings.Count(text, `level=INFO msg="member database node leader verdict changed"`); got != 5 {
		t.Fatalf("%d Info lines for 5 changes of Known:\n%s", got, text)
	}
}

// Watch delivers the state at subscription, then each change in order on
// one goroutine, merging what it did not get to; it ends with its context.
func TestWatchDeliversLevelThenEdges(t *testing.T) {
	o, _, _ := newTestOwner(t)
	ctx, cancel := context.WithCancel(t.Context())
	calls := make(chan [2]*Snapshot, 16)
	done := o.Watch(ctx, func(prev, cur *Snapshot) { calls <- [2]*Snapshot{prev, cur} })
	first := <-calls
	if first[0] != nil || first[1] == nil {
		t.Fatal("the first call is not the level")
	}
	observe(o, other)
	second := <-calls
	if second[0] != first[1] || second[1].Leader != other {
		t.Fatal("the change was not delivered against the last snapshot")
	}
	observe(o, other)
	select {
	case got := <-calls:
		t.Fatalf("a republish woke the subscriber: %+v", got)
	case <-time.After(50 * time.Millisecond):
	}
	cancel()
	<-done
}

// serving publishes a member that serves with a proof that admits.
func serving(o *Owner, clock *testClock) {
	o.SetStartup(StartupServing)
	o.SetMaintenance(MaintenanceServing)
	o.InstallGeneration(1)
	o.SetProof(o.NewProofProducer(), Proof{AdmitUntil: clock.now().Add(time.Hour)})
	o.SetNodeLeader("test", NodeLeaderInput{Known: true, Leader: self})
}
