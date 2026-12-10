package memberstate

import (
	"reflect"
	"testing"
)

type lifetime string

const (
	// process: kept while generations come and go.
	process lifetime = "process"
	// generation: a business generation's own; zero again when it goes.
	generation lifetime = "generation"
	// derived: computed by the owner at every publish.
	derived lifetime = "derived"
	// signal: the channels of one snapshot.
	signal lifetime = "signal"
)

// snapshotFields is the lifetime of every Snapshot field (ADR 0146 decision
// 1.3). A new field is added here with its lifetime, and a generation field
// is cleared by clearGeneration.
var snapshotFields = map[string]lifetime{
	"Self":             process,
	"Leader":           process,
	"LeaderEpoch":      derived,
	"Term":             process,
	"ObservedAt":       process,
	"ObservationSeq":   process,
	"StepDownFence":    process,
	"ContentSeq":       derived,
	"ContentSince":     derived,
	"SessionsVersion":  derived,
	"SessionsSince":    derived,
	"LeaderFresh":      derived,
	"LeaderHeld":       derived,
	"DatabaseRole":     derived,
	"RoleEpoch":        derived,
	"Timing":           process,
	"Route":            process,
	"ClockOffset":      process,
	"Maintenance":      process,
	"Startup":          process,
	"StorageHeadroom":  process,
	"NodeLeader":       process,
	"Generation":       process,
	"ProofAdmitUntil":  process,
	"ProofBridgeUntil": process,
	"ProofRefusal":     process,
	"ProofMargin":      process,
	"Hold":             process,
	"Starved":          process,
	"PeerHeadroom":     process,
	"Reads":            generation,
	"Routed":           generation,
	"RouteServing":     generation,
	"RouteCounted":     generation,
	"superseded":       signal,
	"changed":          signal,
	"leaderChanged":    signal,
}

func TestEverySnapshotFieldIsClassified(t *testing.T) {
	typ := reflect.TypeFor[Snapshot]()
	seen := map[string]bool{}
	for i := range typ.NumField() {
		name := typ.Field(i).Name
		seen[name] = true
		if _, ok := snapshotFields[name]; !ok {
			t.Errorf("Snapshot.%s has no lifetime in snapshotFields", name)
		}
	}
	for name := range snapshotFields {
		if !seen[name] {
			t.Errorf("snapshotFields names %s, which Snapshot does not have", name)
		}
	}
}

// Withdrawing a generation leaves every generation field zero in the same
// publish, and keeps the observation, its sequence and every process fact.
func TestWithdrawingAGenerationLeavesNoGenerationFacts(t *testing.T) {
	o, clock, _ := newTestOwner(t)
	serving(o, clock)
	observe(o, self)
	o.SetRoute(RouteUp)
	o.SetStorageHeadroom(StorageHeadroom{Level: HeadroomOK})
	o.SetPeerAnswer(other, PeerAnswer{Headroom: HeadroomOK, AnsweredAt: clock.now()})
	o.SetReads(1, Reads{Done: true, OK: true, FinishedAt: clock.now()})
	o.SetRouted(1, true)
	o.SetRouteServing(1, true)
	o.SetRouteCounted(1, self)
	before := o.Load()
	v := reflect.ValueOf(*before)
	for name, life := range snapshotFields {
		if life == generation && v.FieldByName(name).IsZero() {
			t.Fatalf("the test did not set generation field %s", name)
		}
	}
	if !o.WithdrawGeneration(1) {
		t.Fatal("the installed generation was not withdrawn")
	}
	after := reflect.ValueOf(*o.Load())
	for name, life := range snapshotFields {
		switch life {
		case generation:
			if !after.FieldByName(name).IsZero() {
				t.Errorf("generation field %s survived the withdrawal", name)
			}
		case process:
			if name == "Generation" {
				continue
			}
			if !reflect.DeepEqual(after.FieldByName(name).Interface(), v.FieldByName(name).Interface()) {
				t.Errorf("process field %s changed with the withdrawal", name)
			}
		}
	}
	if g := o.Load().Generation; g.Installed || g.Seq != 1 {
		t.Fatalf("generation after the withdrawal: %+v", g)
	}
	// The next generation starts from zero, with the observation in place.
	o.InstallGeneration(2)
	if s := o.Load(); s.Routed || s.Reads != (Reads{}) || s.ObservationSeq != before.ObservationSeq || !s.DatabaseRole {
		t.Fatalf("the next generation: %+v", s)
	}
}
