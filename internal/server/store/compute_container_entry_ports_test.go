package store

import (
	"errors"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
)

func TestEntryPortsAreHeldWhileAComputeContainerRuns(t *testing.T) {
	f := newWSFixture(t, 0)
	pool := ccrow.EntryPool{Protocol: ccrow.PortHTTP, First: 20000, Last: 20001}
	report := func(id, state string) {
		t.Helper()
		w := f.get(t, id)
		f.apply(t, ccrow.Report{NodeID: w.NodeID, ID: id, State: state, Generation: w.Generation, Binding: w.Binding, Start: w.Start, Container: true})
	}
	assign := func(pool ccrow.EntryPool) {
		t.Helper()
		if err := f.s.AssignComputeContainerEntryPortsAcrossTenants(pool); err != nil {
			t.Fatal(err)
		}
	}
	make := func(name string) ccrow.ComputeContainer {
		t.Helper()
		w := f.create(t, f.alice, name, f.claim(0, f.nodes[0]))
		for _, p := range []ccrow.Port{{Port: 80, Name: "web", Protocol: ccrow.PortHTTP}, {Port: 5432, Name: "db", Protocol: ccrow.PortTCP}} {
			if _, err := f.tenant(DefaultTenantID).AddComputeContainerPort(w.ID, p); err != nil {
				t.Fatal(err)
			}
		}
		return w
	}
	entry := func(w ccrow.ComputeContainer) int {
		t.Helper()
		got, err := f.s.GetComputeContainerAcrossTenants(w.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range got.Ports {
			if p.Port == 5432 && p.EntryPort != 0 {
				t.Fatalf("a TCP port holds %d", p.EntryPort)
			}
			if p.Port == 80 {
				return p.EntryPort
			}
		}
		return 0
	}
	a, b, c := make("a"), make("b"), make("c")
	if assign(pool); entry(a)+entry(b)+entry(c) != 0 {
		t.Fatal("ports given to compute containers that do not run")
	}
	for _, w := range []ccrow.ComputeContainer{a, b, c} {
		report(w.ID, proto.ComputeContainerRunning)
	}
	assign(pool)
	var without ccrow.ComputeContainer
	held := map[int]string{}
	for _, w := range []ccrow.ComputeContainer{a, b, c} {
		if e := entry(w); e == 0 {
			without = w
		} else {
			held[e] = w.ID
		}
	}
	if len(held) != 2 || held[20000] == "" || held[20001] == "" || without.ID == "" {
		t.Fatalf("held = %v", held)
	}
	// One more port that nothing listens on is given to nobody.
	wider := ccrow.EntryPool{Protocol: ccrow.PortHTTP, First: pool.First, Last: pool.Last + 1}
	unserved := wider
	unserved.Unserved = []int{wider.Last}
	if given, err := freeEntryPorts(f.s.reader(), unserved); err != nil || len(given) != 0 {
		t.Fatalf("a port nothing serves was given: %v %v", given, err)
	}
	if given, err := freeEntryPorts(f.s.reader(), wider); err != nil || len(given) != 1 || given[0].EntryPort != wider.Last {
		t.Fatalf("the port once it is served: %v %v", given, err)
	}
	// With the pool used up, asking again plans nothing, so nothing is written.
	if given, err := freeEntryPorts(f.s.reader(), pool); err != nil || len(given) != 0 {
		t.Fatalf("a full pool still gives %v %v", given, err)
	}
	if id, port, err := f.s.ComputeContainerBehindEntryPortAcrossTenants(20001); err != nil || id != held[20001] || port != 80 {
		t.Fatalf("behind 20001: %s %d %v", id, port, err)
	}
	for _, e := range []int{0, 20002} {
		if _, _, err := f.s.ComputeContainerBehindEntryPortAcrossTenants(e); !errors.Is(err, ccrow.ErrNotFound) {
			t.Fatalf("behind %d: %v", e, err)
		}
	}
	// One that stops makes room for the one that waits.
	if _, err := f.tenant(DefaultTenantID).StopComputeContainer(held[20000], "", ""); err != nil {
		t.Fatal(err)
	}
	report(held[20000], proto.ComputeContainerStopped)
	if assign(pool); entry(without) != 20000 {
		t.Fatalf("the one that waited has %d", entry(without))
	}
	// Another pool moves everyone.
	if assign(ccrow.EntryPool{Protocol: ccrow.PortHTTP, First: 30000, Last: 30009}); entry(without) < 30000 {
		t.Fatalf("still at %d", entry(without))
	}
	// The pool of TCP ports gives to those alone.
	web := entry(without)
	assign(ccrow.EntryPool{Protocol: ccrow.PortTCP, First: 40000, Last: 40009})
	for _, p := range f.get(t, without.ID).Ports {
		if tcp := p.Protocol == ccrow.PortTCP; tcp != (p.EntryPort >= 40000) || (!tcp && p.EntryPort != web) {
			t.Errorf("%s port %d has %d", p.Protocol, p.Port, p.EntryPort)
		}
	}
}

// Which port a compute container is given follows from what it is, not from
// what else runs, so it comes back to its address.
func TestEntryPortsAreTheSameAgainAfterAStop(t *testing.T) {
	pool := ccrow.EntryPool{Protocol: ccrow.PortHTTP, First: 20000, Last: 20099}
	port := ComputeContainerPort{ComputeContainerID: "cc-0123456789ab", Port: 8888}
	want := preferredEntry(pool, port)
	if want < pool.First || want > pool.Last || want != preferredEntry(pool, port) {
		t.Fatalf("preferred = %d", want)
	}
	one := ccrow.EntryPool{Protocol: ccrow.PortHTTP, First: 20000, Last: 20000}
	if got := preferredEntry(one, port); got != one.First {
		t.Fatalf("preferred of a single port = %d", got)
	}
	if got := nextFree(pool, want, map[int]bool{want: true, pool.First: true}); got != want {
		t.Fatalf("free, yet given %d", got)
	}
	// Taken at the end of the pool, the search goes on from its start.
	if got := nextFree(pool, pool.Last, map[int]bool{pool.First + 1: true}); got != pool.First+1 {
		t.Fatalf("going round = %d", got)
	}

	f := newWSFixture(t, 0)
	report := func(id, state string) {
		t.Helper()
		w := f.get(t, id)
		f.apply(t, ccrow.Report{NodeID: w.NodeID, ID: id, State: state, Generation: w.Generation, Binding: w.Binding, Start: w.Start, Container: true})
		if err := f.s.AssignComputeContainerEntryPortsAcrossTenants(pool); err != nil {
			t.Fatal(err)
		}
	}
	w := f.create(t, f.alice, "a", f.claim(0, f.nodes[0]))
	if _, err := f.tenant(DefaultTenantID).AddComputeContainerPort(w.ID, ccrow.Port{Port: 80, Name: "web", Protocol: ccrow.PortHTTP}); err != nil {
		t.Fatal(err)
	}
	report(w.ID, proto.ComputeContainerRunning)
	before := f.get(t, w.ID).Ports[0].EntryPort
	if _, err := f.tenant(DefaultTenantID).StopComputeContainer(w.ID, "", ""); err != nil {
		t.Fatal(err)
	}
	report(w.ID, proto.ComputeContainerStopped)
	if held := f.get(t, w.ID).Ports[0].EntryPort; held != 0 {
		t.Fatalf("stopped, yet holding %d", held)
	}
	if _, err := f.tenant(DefaultTenantID).StartComputeContainer(w.ID, f.claim(0, f.nodes[0])); err != nil {
		t.Fatal(err)
	}
	report(w.ID, proto.ComputeContainerRunning)
	if after := f.get(t, w.ID).Ports[0].EntryPort; before == 0 || after != before {
		t.Fatalf("was at %d, came back at %d", before, after)
	}
}
