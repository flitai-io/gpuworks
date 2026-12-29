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
