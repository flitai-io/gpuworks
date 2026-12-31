package store

import (
	"errors"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
)

// A pass asks about the whole queue at once, and answers as the claims would:
// a claim it leaves out changes nothing.
func TestClaimableAnswersAsTheClaimsWould(t *testing.T) {
	f := newWSFixture(t, 2, 2)
	ten := f.tenant(DefaultTenantID)
	one, two := f.nodes[0], f.nodes[1]
	first := f.create(t, f.alice, "first", f.claim(2, one))
	second := f.create(t, f.alice, "second", f.claim(1, two))
	both := f.claim(2, one, two)
	big := f.create(t, f.bob, "big", f.waiting(both))
	over := f.claim(1, one, two)
	over.Quota.MaxCards = 1
	late := f.create(t, f.bob, "late", f.waiting(both))
	claims := map[string]ccrow.Claim{big.ID: both, late.ID: both}

	check := func(when string, want ...string) {
		t.Helper()
		got, err := f.s.ClaimableComputeContainersAcrossTenants(claims)
		if err != nil || len(got) != len(want) {
			t.Fatalf("%s: claimable = %v, %v, want %v", when, got, err, want)
		}
		for _, id := range want {
			if !got[id] {
				t.Fatalf("%s: claimable = %v, want %v", when, got, want)
			}
		}
	}
	check("a full site")
	for id, claim := range claims {
		var busy *ccrow.BusyError
		if _, err := ten.ClaimWaitingComputeContainer(id, claim); !errors.As(err, &busy) {
			t.Fatalf("a claim left out = %v", err)
		}
	}
	release := func(w ccrow.ComputeContainer) {
		t.Helper()
		if _, err := ten.StopComputeContainer(w.ID, "", ""); err != nil {
			t.Fatal(err)
		}
		f.apply(t, reportOf(f.get(t, w.ID), proto.ComputeContainerStopped))
	}
	// The first in line gets the two cards; the one behind it may not take
	// them.
	release(first)
	check("two cards free", big.ID)
	// Over its quota, a waiter that keeps a node is claimed for, to give it up.
	over.Want.Count = 2
	claims[big.ID] = ccrow.Claim{Want: over.Want, Candidates: over.Candidates, Quota: ccrow.Quota{MaxCards: 1}}
	check("over quota", big.ID)
	var quota *ccrow.QuotaError
	if _, err := ten.ClaimWaitingComputeContainer(big.ID, claims[big.ID]); !errors.As(err, &quota) {
		t.Fatalf("claim over quota = %v", err)
	}
	// Its wait node gone from the candidates, a waiter moves.
	claims = map[string]ccrow.Claim{big.ID: f.claim(2, two)}
	check("moved", big.ID)
	release(second)
	claims = map[string]ccrow.Claim{late.ID: both, "cc-000000000000": both}
	check("an unknown id and a free node", late.ID)
}

// Requests of one person keep no more free cards from others than that person
// could have at once; the rest still take what is free in their turn.
func TestWaitersKeepNoMoreThanTheirOwnersQuota(t *testing.T) {
	f := newWSFixture(t, 2, 2, 2)
	ten := f.tenant(DefaultTenantID)
	taken := []ccrow.ComputeContainer{}
	for i, n := range f.nodes {
		taken = append(taken, f.create(t, f.bob, "taken-"+string(rune('a'+i)), f.claim(2, n)))
	}
	limited := func(n *Node) ccrow.Claim {
		c := f.claim(2, n)
		c.Quota = ccrow.Quota{MaxCards: 2}
		return c
	}
	first := f.create(t, f.alice, "first", f.waiting(limited(f.nodes[0])))
	second := f.create(t, f.alice, "second", f.waiting(limited(f.nodes[1])))
	free := func(i int) {
		t.Helper()
		if _, err := ten.StopComputeContainer(taken[i].ID, "", ""); err != nil {
			t.Fatal(err)
		}
		f.apply(t, reportOf(f.get(t, taken[i].ID), proto.ComputeContainerStopped))
	}
	// second keeps nothing, so a pass has nothing to do for it, and what came
	// free on its node is there for a new request.
	claims := map[string]ccrow.Claim{first.ID: limited(f.nodes[0]), second.ID: limited(f.nodes[1])}
	if got, err := f.s.ClaimableComputeContainersAcrossTenants(claims); err != nil || len(got) != 0 {
		t.Fatalf("claimable while all is taken = %v, %v", got, err)
	}
	free(1)
	if got := f.create(t, f.bob, "new", f.claim(1, f.nodes[1])); len(got.Held) != 1 {
		t.Fatalf("a node kept beyond the quota: %+v", got)
	}
	free(0)
	var busy *ccrow.BusyError
	if _, err := ten.CreateComputeContainer(ccrow.ComputeContainer{UserID: f.bob, Name: "barges", Image: "example.com/base:1"}, nil, f.claim(2, f.nodes[0])); !errors.As(err, &busy) {
		t.Fatalf("the first request keeps its node: %v", err)
	}
	// Cards free for it are its own to take, before the first even.
	free(2)
	if got, err := ten.ClaimWaitingComputeContainer(second.ID, limited(f.nodes[2])); err != nil || len(got.Held) != 2 {
		t.Fatalf("the second request = %+v, %v", got, err)
	}
}

func TestADisabledOwnersRequestGetsNothing(t *testing.T) {
	f := newWSFixture(t, 1)
	ten := f.tenant(DefaultTenantID)
	holder := f.create(t, f.bob, "holder", f.claim(1, f.nodes[0]))
	waiter := f.create(t, f.alice, "waiter", f.waiting(f.claim(1, f.nodes[0])))
	by := SystemAudit(AuditSourceSeed, "tests.prepare")
	if _, err := f.s.DisableUser(by, f.alice); err != nil {
		t.Fatal(err)
	}
	if _, err := ten.StopComputeContainer(holder.ID, "", ""); err != nil {
		t.Fatal(err)
	}
	f.apply(t, reportOf(holder, proto.ComputeContainerStopped))
	claims := map[string]ccrow.Claim{waiter.ID: f.claim(1, f.nodes[0])}
	if got, err := f.s.ClaimableComputeContainersAcrossTenants(claims); err != nil || !got[waiter.ID] {
		t.Fatalf("it has a node to give up: %v, %v", got, err)
	}
	if _, err := ten.ClaimWaitingComputeContainer(waiter.ID, claims[waiter.ID]); !errors.Is(err, ErrUserDisabled) {
		t.Fatalf("claim = %v", err)
	}
	if got, err := f.s.ClaimableComputeContainersAcrossTenants(claims); err != nil || len(got) != 0 {
		t.Fatalf("and is left alone then: %v, %v", got, err)
	}
	if _, err := f.s.EnableUser(by, f.alice); err != nil {
		t.Fatal(err)
	}
	if got, err := ten.ClaimWaitingComputeContainer(waiter.ID, claims[waiter.ID]); err != nil || len(got.Held) != 1 {
		t.Fatalf("enabled again = %+v, %v", got, err)
	}
}
