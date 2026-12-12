package proxy

import (
	"io"
	"log/slog"
	"slices"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/deploy"
	"gpuworks.ai/gpuworks/internal/server/routingrules"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func quietLog() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// fakeClock is a balancer clock the test moves.
type fakeClock struct{ t time.Time }

func (c *fakeClock) now() time.Time          { return c.t }
func (c *fakeClock) advance(d time.Duration) { c.t = c.t.Add(d) }

func clockedBalancer() (*balancer, *fakeClock) {
	clock := &fakeClock{t: time.Unix(1_800_000_000, 0)}
	b := newBalancer(nil)
	b.now = clock.now
	b.randN = func(int) int { return 0 }
	return b, clock
}

func effective(mutate func(*routingrules.Rules)) *routingrules.Effective {
	r := routingrules.Default()
	if mutate != nil {
		mutate(&r)
	}
	eff := routingrules.Resolve(r, routingrules.Override{})
	return &eff
}

func replicas(rules *routingrules.Effective, slots int, uuids ...string) []candidate {
	out := make([]candidate, 0, len(uuids))
	for _, u := range uuids {
		out = append(out, candidate{instanceUUID: u, nodeUUID: "n", slots: slots, rules: rules})
	}
	return out
}

func leaseN(t *testing.T, b *balancer, candidates []candidate, n int) map[string]int {
	t.Helper()
	got := map[string]int{}
	for range n {
		l, _ := b.pick(candidates, nil, allOnline, admission{})
		if l == nil {
			t.Fatal("pick returned nil")
		}
		got[l.c.instanceUUID]++
	}
	return got
}

func eventCodes(events []routingEvent) []string {
	out := make([]string, 0, len(events))
	for _, e := range events {
		out = append(out, e.instanceUUID+":"+e.code)
	}
	return out
}

// Replicas serving when the gateway first sees a route table are warm; one
// that enters a later table ramps up from the rule's initial concurrency,
// and a request goes to it only while its ramp has room or nothing else can
// take it.
func TestSlowStartRampsAReplicaThatEntersLater(t *testing.T) {
	b, clock := clockedBalancer()
	rules := effective(nil) // 60s from 1
	old := replicas(rules, 32, "a", "b")
	if events := b.observe([]routeGroup{{rules, old}}); len(events) != 0 {
		t.Fatalf("first table: events %v, want the replicas warm", eventCodes(events))
	}
	all := replicas(rules, 32, "a", "b", "new")
	events := b.observe([]routeGroup{{rules, all}})
	if got := eventCodes(events); len(got) != 1 || got[0] != "new:"+routingrules.EventSlowStartBegan {
		t.Fatalf("events %v, want new's slow start", got)
	}
	if p := events[0].params; p["window_seconds"] != 60 || p["initial_concurrency"] != 1 {
		t.Fatalf("event params %v", p)
	}
	// At the start of the window the new replica takes one request, then the
	// warm ones take the rest even though it is the least loaded.
	got := leaseN(t, b, all, 9)
	if got["new"] != 1 {
		t.Fatalf("at 0s: %v, want new to take exactly 1", got)
	}
	// Half way through, its cap is 1 + 31/2 = 16; it is far from it, so it
	// takes requests again as the least loaded.
	clock.advance(30 * time.Second)
	if l, _ := b.pick(all, nil, allOnline, admission{}); l == nil || l.c.instanceUUID != "new" {
		t.Fatalf("at 30s picked %v, want new", l)
	}
	// Only warming replicas left at their caps: nothing is refused.
	b2, _ := clockedBalancer()
	b2.observe([]routeGroup{{rules, nil}})
	only := replicas(rules, 32, "solo")
	b2.observe([]routeGroup{{rules, only}})
	if got := leaseN(t, b2, only, 3); got["solo"] != 3 {
		t.Fatalf("a lone warming replica took %v, want every request", got)
	}
}

func TestSlowStartWithoutSlotsRampsTowardTheBusiestSibling(t *testing.T) {
	b, clock := clockedBalancer()
	rules := effective(func(r *routingrules.Rules) { r.SlowStart.InitialConcurrency = 2 })
	b.observe([]routeGroup{{rules, nil}})
	all := replicas(rules, 0, "a", "new")
	b.observe([]routeGroup{{rules, all}})
	for range 10 {
		b.take(all[0], admission{})
	}
	clock.advance(30 * time.Second) // 2 + (10-2)/2 = 6
	s := b.states["new"]
	if cap, warming := b.softCap(all[1], s, replicaCapacity(all), b.busiest(all), clock.now()); !warming || cap != 6 {
		t.Fatalf("cap %d warming %v, want 6 while ramping toward the sibling's 10", cap, warming)
	}
}

func TestSlowStartOffOrNotApplicableNeverLimits(t *testing.T) {
	b, _ := clockedBalancer()
	off := effective(func(r *routingrules.Rules) { r.SlowStart.Enabled = false })
	b.observe([]routeGroup{{off, nil}})
	all := replicas(off, 32, "a", "new")
	if events := b.observe([]routeGroup{{off, all}}); len(events) != 0 {
		t.Fatalf("slow start off wrote %v", eventCodes(events))
	}
	if got := leaseN(t, b, all, 4); got["new"] != 2 {
		t.Fatalf("slow start off: %v, want an even split", got)
	}
	plain := replicas(nil, 32, "x", "y")
	b.observe([]routeGroup{{nil, plain}})
	if got := leaseN(t, b, plain, 4); got["x"] != 2 || got["y"] != 2 {
		t.Fatalf("no rules: %v, want an even split", got)
	}
}

// An administrator's limit is a soft cap: the replica is passed over while
// a sibling can take the request, and a request that asked to be refused
// when busy counts the limit as the replica's run slots.
func TestAdministratorLimitCapsAReplica(t *testing.T) {
	b, _ := clockedBalancer()
	rules := effective(func(r *routingrules.Rules) { r.SlowStart.Enabled = false })
	all := replicas(rules, 8, "limited", "free")
	all[0].routeLimit = 2
	b.observe([]routeGroup{{rules, all}})
	got := leaseN(t, b, all, 10)
	if got["limited"] != 2 || got["free"] != 8 {
		t.Fatalf("split %v, want 2 on the limited replica and 8 on the other", got)
	}
	// Both full: a request that would rather be refused is.
	if l, busy := b.pick(all, nil, allOnline, admission{rejectBusy: true}); l != nil || !busy {
		t.Fatalf("declared pick = %v busy %v, want refused", l, busy)
	}
	// One that waits still goes somewhere, the least loaded.
	if l, _ := b.pick(all, nil, allOnline, admission{}); l == nil {
		t.Fatal("an undeclared request was refused")
	}
}

func TestPausedReplicasAreNotRoutable(t *testing.T) {
	all := replicas(nil, 8, "a", "b", "c")
	if got := routable(all, nil); &got[0] != &all[0] || len(got) != 3 {
		t.Fatal("nothing left out must return the candidates themselves")
	}
	all[1].routePaused = true
	got := routable(all, map[string]bool{"c": true})
	if len(got) != 1 || got[0].instanceUUID != "a" {
		t.Fatalf("routable %v, want a alone", got)
	}
	all[0].routePaused, all[2].routePaused = true, true
	if got := routable(all, nil); len(got) != 0 {
		t.Fatalf("every replica paused: %v, want none", got)
	}
}

func TestCandidateControlsApplyOnlyWithRules(t *testing.T) {
	in := &store.Instance{ID: 1, UUID: "u", APIPort: 8000, RoutePaused: true, RouteMaxInflight: 3}
	if c := candidateFor(in, "n", "m", 8, false, 0, nil); c.routePaused || c.routeLimit != 0 {
		t.Fatalf("without rules the control applied: %+v", c)
	}
	rules := effective(nil)
	if c := candidateFor(in, "n", "m", 8, false, 0, rules); !c.routePaused || c.routeLimit != 3 || c.rules != rules {
		t.Fatalf("with rules: %+v", c)
	}
}

func TestDeploymentRulesFollowApplicabilityAndOverride(t *testing.T) {
	log := quietLog()
	platform := routingrules.Default()
	one := &store.Deployment{Replicas: 1, NNodes: 1}
	if deploymentRules(platform, one, false) != nil {
		t.Fatal("a single replica got rules")
	}
	if deploymentRules(platform, &store.Deployment{Replicas: 3, NNodes: 1}, true) != nil {
		t.Fatal("a PD deployment got rules")
	}
	if deploymentRules(platform, &store.Deployment{Replicas: 3, NNodes: 2}, false) != nil {
		t.Fatal("a multi-node deployment got rules")
	}
	own := &store.Deployment{Replicas: 3, NNodes: 1}
	own.SetRoutingOverride(routingrules.Override{SlowReplica: &routingrules.SlowReplica{Enabled: true, Preset: routingrules.PresetStrict}})
	eff := deploymentRules(platform, own, false)
	if eff == nil || !eff.SlowReplica.Enabled || eff.SlowReplicaSource != routingrules.SourceDeployment || eff.SlowStartSource != routingrules.SourcePlatform {
		t.Fatalf("effective %+v", eff)
	}
	if got := decodePlatformRules("{", log); got != routingrules.Default() {
		t.Fatalf("unreadable platform rules: %+v, want the defaults", got)
	}
}

// feedTTFT gives each replica n first-token times of ms each.
func feedTTFT(b *balancer, n int, ms map[string]float64) {
	for uuid, v := range ms {
		for range n {
			b.observeTTFT(uuid, time.Duration(v*float64(time.Millisecond)))
		}
	}
}

func TestSlowReplicaKeepsItsShareUntilItRecovers(t *testing.T) {
	b, clock := clockedBalancer()
	rules := effective(func(r *routingrules.Rules) {
		r.SlowStart.Enabled = false
		r.SlowReplica.Enabled = true // standard: 2x, keep 25%
	})
	all := replicas(rules, 32, "a", "b", "c", "slow")
	b.observe([]routeGroup{{rules, all}})
	feedTTFT(b, 25, map[string]float64{"a": 380, "b": 410, "c": 450, "slow": 960})
	events := b.observe([]routeGroup{{rules, all}})
	if got := eventCodes(events); len(got) != 1 || got[0] != "slow:"+routingrules.EventSlowReplicaDetected {
		t.Fatalf("events %v, want slow detected", got)
	}
	if p := events[0].params; p["median_ms"] != 410.0 || p["ratio"] != 2.3 || p["keep_percent"] != 25 {
		t.Fatalf("params %v", p)
	}
	// At equal load per capacity the slow replica takes a quarter of a
	// sibling's share: 100 concurrent leases split about 31/31/31/7.
	got := leaseN(t, b, all, 100)
	if got["slow"] < 6 || got["slow"] > 9 {
		t.Fatalf("split %v, want about 7 on the slow replica", got)
	}
	// Under the threshold again: it recovers only after a minute of it.
	clock.advance(2 * ttftHalf)
	feedTTFT(b, 25, map[string]float64{"a": 400, "b": 400, "c": 400, "slow": 500})
	if events := b.observe([]routeGroup{{rules, all}}); len(events) != 0 {
		t.Fatalf("recovered at once: %v", eventCodes(events))
	}
	clock.advance(routingrules.SlowReplicaRecovery / 2)
	feedTTFT(b, 25, map[string]float64{"a": 400, "b": 400, "c": 400, "slow": 500})
	if events := b.observe([]routeGroup{{rules, all}}); len(events) != 0 {
		t.Fatalf("recovered after 30s: %v", eventCodes(events))
	}
	clock.advance(routingrules.SlowReplicaRecovery / 2)
	feedTTFT(b, 25, map[string]float64{"a": 400, "b": 400, "c": 400, "slow": 500})
	events = b.observe([]routeGroup{{rules, all}})
	if got := eventCodes(events); len(got) != 1 || got[0] != "slow:"+routingrules.EventSlowReplicaRecovered || events[0].params["reason"] != "recovered" {
		t.Fatalf("events %v %v, want recovered", got, events)
	}
}

// With every replica idle the request itself decides: its cost over the
// capacity a replica keeps. Without counting it every score was 0 and a slow
// replica took its even share at low concurrency (gateway A/B, 2026-12-12).
func TestIdleReplicasPreferTheFastAndTheLarge(t *testing.T) {
	b, _ := clockedBalancer()
	b.randN = func(n int) int { return n - 1 } // a tie would land on the last
	rules := effective(func(r *routingrules.Rules) {
		r.SlowStart.Enabled = false
		r.SlowReplica.Enabled = true
	})
	all := replicas(rules, 8, "a", "b", "slow")
	b.state("slow").slow = true
	for range 20 {
		l, _ := b.pick(all, nil, allOnline, admission{})
		if l == nil || l.c.instanceUUID == "slow" {
			t.Fatalf("idle pick went to %v, want a fast replica", l)
		}
		l.release(outcomeOK)
	}
	// Idle replicas of different capacity: the larger one, whichever the
	// tie would have picked.
	mixed := []candidate{{instanceUUID: "large", nodeUUID: "n", slots: 16, rules: rules}, {instanceUUID: "small", nodeUUID: "n", slots: 8, rules: rules}}
	l, _ := b.pick(mixed, nil, allOnline, admission{})
	if l == nil || l.c.instanceUUID != "large" {
		t.Fatalf("idle pick went to %v, want the larger replica", l)
	}
	l.release(outcomeOK)
}

func TestSlowReplicaNeedsSamplesAndARuleThatIsOn(t *testing.T) {
	b, clock := clockedBalancer()
	on := effective(func(r *routingrules.Rules) { r.SlowStart.Enabled = false; r.SlowReplica.Enabled = true })
	all := replicas(on, 32, "a", "b", "slow")
	b.observe([]routeGroup{{on, all}})
	feedTTFT(b, routingrules.SlowReplicaMinSamples-1, map[string]float64{"a": 400, "b": 400, "slow": 2000})
	if events := b.observe([]routeGroup{{on, all}}); len(events) != 0 {
		t.Fatalf("judged on too few samples: %v", eventCodes(events))
	}
	feedTTFT(b, 1, map[string]float64{"a": 400, "b": 400, "slow": 2000})
	if events := b.observe([]routeGroup{{on, all}}); len(events) != 1 {
		t.Fatalf("events %v, want slow detected", eventCodes(events))
	}
	// The rule turned off gives the share back at once.
	off := effective(func(r *routingrules.Rules) { r.SlowStart.Enabled = false })
	events := b.observe([]routeGroup{{off, replicas(off, 32, "a", "b", "slow")}})
	if len(events) != 1 || events[0].params["reason"] != "rule_off" {
		t.Fatalf("events %v, want recovered for the rule", events)
	}
	// A slow replica whose requests dry up is measured again after a minute.
	b.observe([]routeGroup{{on, all}})
	feedTTFT(b, 25, map[string]float64{"a": 400, "b": 400, "slow": 2000})
	b.observe([]routeGroup{{on, all}})
	clock.advance(2 * ttftHalf) // the window empties
	if events := b.observe([]routeGroup{{on, all}}); len(events) != 0 {
		t.Fatalf("recovered without waiting: %v", eventCodes(events))
	}
	clock.advance(routingrules.SlowReplicaRecovery)
	events = b.observe([]routeGroup{{on, all}})
	if len(events) != 1 || events[0].params["reason"] != "no_samples" {
		t.Fatalf("events %v, want recovered for lack of samples", events)
	}
}

// A replica that leaves the route table loses its slow start and slow state;
// one with nothing in flight is forgotten.
func TestObserveForgetsReplicasThatLeft(t *testing.T) {
	b, _ := clockedBalancer()
	rules := effective(nil)
	b.observe([]routeGroup{{rules, nil}})
	all := replicas(rules, 32, "busy", "idle")
	b.observe([]routeGroup{{rules, all}})
	l := b.take(all[0], admission{})
	b.observe(nil)
	if _, ok := b.states["idle"]; ok {
		t.Fatal("an idle replica that left was kept")
	}
	if s := b.states["busy"]; s == nil || s.serving || !s.servingSince.IsZero() {
		t.Fatalf("a busy replica that left: %+v", s)
	}
	l.release(outcomeOK)
	// Coming back is entering again: a new slow start.
	if events := b.observe([]routeGroup{{rules, all}}); len(events) != 2 {
		t.Fatalf("events %v, want both replicas' slow start", eventCodes(events))
	}
}

func TestFailoverAndAffinityPassOverCappedAndSlowReplicas(t *testing.T) {
	rules := effective(func(r *routingrules.Rules) { r.SlowReplica.Enabled = true })
	for _, policy := range []string{deploy.Failover, deploy.PrefixAffinity} {
		b, _ := clockedBalancer()
		b.observe([]routeGroup{{rules, nil}})
		all := replicas(rules, 32, "first", "second")
		key := ""
		if policy == deploy.PrefixAffinity {
			for i := 0; key == ""; i++ {
				k := string(rune('a' + i))
				if mix64(fnv64([]byte(k))^fnv64([]byte("first"))) > mix64(fnv64([]byte(k))^fnv64([]byte("second"))) {
					key = k
				}
			}
		}
		b.observe([]routeGroup{{rules, all}}) // both warming, from 1
		l, _ := b.pickBy(policy, all, key, nil, allOnline, admission{})
		if l == nil || l.c.instanceUUID != "first" {
			t.Fatalf("%s: first pick %v, want the preferred replica", policy, l)
		}
		l, _ = b.pickBy(policy, all, key, nil, allOnline, admission{})
		if l == nil || l.c.instanceUUID != "second" {
			t.Fatalf("%s: with the preferred one at its ramp, picked %v, want the other", policy, l)
		}
		b2, _ := clockedBalancer()
		b2.observe([]routeGroup{{rules, all}})
		b2.state("first").slow = true
		if l, _ := b2.pickBy(policy, all, key, nil, allOnline, admission{}); l == nil || l.c.instanceUUID != "second" {
			t.Fatalf("%s: preferred replica slow, picked %v", policy, l)
		}
	}
}

func TestViewsStateTheFirstThatApplies(t *testing.T) {
	b, clock := clockedBalancer()
	rules := effective(func(r *routingrules.Rules) { r.SlowReplica.Enabled = true })
	b.observe([]routeGroup{{rules, nil}})
	all := replicas(rules, 32, "paused", "cooling", "warming", "slow", "limited", "serving")
	all[0].routePaused = true
	all[4].routeLimit = 8
	b.observe([]routeGroup{{rules, all}})
	clock.advance(time.Minute) // every slow start over
	b.state("warming").servingSince = clock.now().Add(-10 * time.Second)
	b.state("cooling").cooldownUntil = clock.now().Add(time.Second)
	b.state("slow").slow = true
	b.take(all[5], admission{cost: 8})
	views := b.views(all)
	want := []routingrules.ReplicaState{routingrules.StatePaused, routingrules.StateCooling, routingrules.StateSlowStart, routingrules.StateSlow, routingrules.StateLimited, routingrules.StateServing}
	for i, v := range views {
		if v.State != want[i] {
			t.Errorf("%s: state %s, want %s", v.InstanceUUID, v.State, want[i])
		}
	}
	if v := views[2]; v.SlowStartRemainingSeconds != 50 || v.Cap != 6 {
		t.Errorf("warming view %+v, want 50s left at cap 6", v)
	}
	if v := views[3]; v.KeepPercent != 25 {
		t.Errorf("slow view %+v", v)
	}
	if v := views[4]; v.Limit != 8 || v.Cap != 8 {
		t.Errorf("limited view %+v", v)
	}
	if v := views[5]; v.Inflight != 1 || v.Load != 0.25 {
		t.Errorf("serving view %+v, want 1 in flight at load 8/32", v)
	}
	if _, ok := b.states["serving-not-routed"]; ok {
		t.Fatal("views created state")
	}
}

func TestTTFTWindowKeepsTheLastMinute(t *testing.T) {
	var w ttftWindow
	start := time.Unix(0, 0)
	w.add(100, start)
	w.add(300, start.Add(10*time.Second))
	if mean, n := w.mean(start.Add(20 * time.Second)); mean != 200 || n != 2 {
		t.Fatalf("mean %v n %d", mean, n)
	}
	w.add(500, start.Add(40*time.Second)) // second bucket
	if mean, n := w.mean(start.Add(50 * time.Second)); mean != 300 || n != 3 {
		t.Fatalf("over both buckets: mean %v n %d", mean, n)
	}
	if mean, n := w.mean(start.Add(70 * time.Second)); mean != 500 || n != 1 {
		t.Fatalf("after the first bucket aged out: mean %v n %d", mean, n)
	}
	if _, n := w.mean(start.Add(3 * time.Minute)); n != 0 {
		t.Fatalf("after two idle minutes n = %d", n)
	}
}

// A prefix affinity key stays on its replica while the deployment is quiet
// (up to affinityFloor units) and overflows once taking the request would
// put that replica well above the deployment's load over capacity.
func TestAffinityOverflowsByLoadOverCapacity(t *testing.T) {
	b, _ := clockedBalancer()
	pair := func(first, second int) []candidate {
		return []candidate{{instanceUUID: "home", nodeUUID: "n", slots: first}, {instanceUUID: "other", nodeUUID: "n", slots: second}}
	}
	key := ""
	for i := 0; key == ""; i++ {
		k := "conv-" + string(rune('a'+i))
		if mix64(fnv64([]byte(k))^fnv64([]byte("home"))) > mix64(fnv64([]byte(k))^fnv64([]byte("other"))) {
			key = k
		}
	}
	all := pair(8, 8)
	var got []string
	for range 5 {
		l, _ := b.pickAffinity(all, key, nil, allOnline, admission{})
		got = append(got, l.c.instanceUUID)
	}
	if want := []string{"home", "home", "home", "home", "other"}; !slices.Equal(got, want) {
		t.Fatalf("leases %v, want four on the key's replica, then overflow", got)
	}
	// Long prompts each cost the most a request can (9), yet a conversation
	// keeps its replica until that replica holds the same four requests:
	// one long request in flight must not push the next turn elsewhere.
	b3, _ := clockedBalancer()
	got = got[:0]
	for range 5 {
		l, _ := b3.pickAffinity(all, key, nil, allOnline, admission{cost: costMaxUnits})
		got = append(got, l.c.instanceUUID)
	}
	if want := []string{"home", "home", "home", "home", "other"}; !slices.Equal(got, want) {
		t.Fatalf("long leases %v, want four on the key's replica, then overflow", got)
	}
	// A key on a large replica overflows later: with 32 slots against 8,
	// 12 requests are not yet 1.5 times the deployment's load.
	b2, _ := clockedBalancer()
	big := pair(32, 8)
	for i := range 12 {
		if l, _ := b2.pickAffinity(big, key, nil, allOnline, admission{}); l.c.instanceUUID != "home" {
			t.Fatalf("request %d went to %s, want the key's 32-slot replica", i+1, l.c.instanceUUID)
		}
	}
}
