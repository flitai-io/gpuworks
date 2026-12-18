//go:build linux && dqlite

package app

import (
	"context"
	"slices"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/cluster"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func TestMaterialPeersUnboundOutcomeIsPendingNonClosing(t *testing.T) {
	err := &store.MaterialPeersUnboundError{Configured: 3, Bound: 1}
	got := materialPassOutcomeOf(err)
	if got != passPendingPeersUnbound {
		t.Fatalf("materialPassOutcomeOf(MaterialPeersUnboundError) = %q, want %q", got, passPendingPeersUnbound)
	}
	if materialReplicationFailureInvalidates(err) {
		t.Fatal("pending_peers_unbound must not immediately close the bound member")
	}
}

type decisionFakeMembershipDB struct {
	members   []cluster.Member
	leader    cluster.Member
	proofs    []cluster.QuorumProof
	proofIdx  int
	ops       []string
}

func (f *decisionFakeMembershipDB) Members(context.Context) ([]cluster.Member, error) {
	return slices.Clone(f.members), nil
}

func (f *decisionFakeMembershipDB) Leader(context.Context) (cluster.Member, error) {
	return f.leader, nil
}

func (f *decisionFakeMembershipDB) QuorumProof(context.Context) (cluster.QuorumProof, error) {
	if len(f.proofs) == 0 {
		return cluster.QuorumProof{LeaderID: f.leader.ID, Term: 1}, nil
	}
	idx := f.proofIdx
	if idx >= len(f.proofs) {
		idx = len(f.proofs) - 1
	}
	f.proofIdx++
	return f.proofs[idx], nil
}

func (f *decisionFakeMembershipDB) Transfer(_ context.Context, id uint64) error {
	f.ops = append(f.ops, "transfer")
	for _, m := range f.members {
		if m.ID == id {
			f.leader = m
		}
	}
	return nil
}

func (f *decisionFakeMembershipDB) Assign(_ context.Context, id uint64, role string) error {
	f.ops = append(f.ops, "assign:"+role)
	for i := range f.members {
		if f.members[i].ID == id {
			f.members[i].Role = role
		}
	}
	return nil
}

func (f *decisionFakeMembershipDB) Remove(_ context.Context, id uint64) error {
	f.ops = append(f.ops, "remove")
	f.members = slices.DeleteFunc(f.members, func(m cluster.Member) bool { return m.ID == id })
	return nil
}

func TestMembershipChangeDecision23TermCommitRetriesAndDecision24StepDown(t *testing.T) {
	// Decision 23: if term changes across the term barrier commit, the barrier
	// is committed again in the new term before calling Remove.
	db := &decisionFakeMembershipDB{
		members: []cluster.Member{
			{ID: 1, Address: "10.0.0.1:9001", Role: "voter"},
			{ID: 2, Address: "10.0.0.2:9001", Role: "voter"},
			{ID: 3, Address: "10.0.0.3:9001", Role: "voter"},
			{ID: 4, Address: "10.0.0.4:9001", Role: "spare"},
		},
		leader: cluster.Member{ID: 1, Address: "10.0.0.1:9001", Role: "voter"},
		proofs: []cluster.QuorumProof{
			{LeaderID: 1, Term: 5},
			{LeaderID: 2, Term: 6}, // term changed during first commit!
			{LeaderID: 2, Term: 6},
			{LeaderID: 2, Term: 6}, // stable on second commit!
		},
	}
	barriers := 0
	mc := MembershipChange{
		db:     db,
		retire: RetiredByVoteRule,
		online: func(context.Context, cluster.Member) bool { return true },
		commitTerm: func(context.Context) error {
			barriers++
			db.ops = append(db.ops, "commit_term")
			return nil
		},
	}
	if err := mc.Remove(t.Context(), 4, "", false); err != nil {
		t.Fatalf("Remove with term change: %v", err)
	}
	if barriers != 2 || !slices.Equal(db.ops, []string{"commit_term", "commit_term", "remove"}) {
		t.Fatalf("barriers=%d ops=%v, want 2 commits then remove", barriers, db.ops)
	}

	// Decision 24: removing the current leader steps down leadership to another
	// answering voter BEFORE committing term barrier and calling Remove.
	db2 := &decisionFakeMembershipDB{
		members: []cluster.Member{
			{ID: 1, Address: "10.0.0.1:9001", Role: "voter"},
			{ID: 2, Address: "10.0.0.2:9001", Role: "voter"},
			{ID: 3, Address: "10.0.0.3:9001", Role: "voter"},
			{ID: 4, Address: "10.0.0.4:9001", Role: "spare"},
		},
		leader: cluster.Member{ID: 1, Address: "10.0.0.1:9001", Role: "voter"},
	}
	mc2 := MembershipChange{
		db:     db2,
		retire: RetiredByVoteRule,
		online: func(context.Context, cluster.Member) bool { return true },
		commitTerm: func(context.Context) error {
			db2.ops = append(db2.ops, "commit_term")
			return nil
		},
	}
	if err := mc2.Remove(t.Context(), 1, "", false); err != nil {
		t.Fatalf("Remove leader: %v", err)
	}
	if !slices.Equal(db2.ops, []string{"transfer", "commit_term", "remove"}) || db2.leader.ID == 1 {
		t.Fatalf("leader remove ops=%v leader=%+v", db2.ops, db2.leader)
	}

	// Decision 22/24: Replace demotes an unresponsive voter BEFORE promoting the
	// successor so no 4-voter state with a dead voter ever occurs.
	db3 := &decisionFakeMembershipDB{
		members: []cluster.Member{
			{ID: 1, Address: "10.0.0.1:9001", Role: "voter"},
			{ID: 2, Address: "10.0.0.2:9001", Role: "voter"},
			{ID: 3, Address: "10.0.0.3:9001", Role: "voter"},
			{ID: 4, Address: "10.0.0.4:9001", Role: "spare"},
		},
		leader: cluster.Member{ID: 1, Address: "10.0.0.1:9001", Role: "voter"},
	}
	mc3 := MembershipChange{
		db:     db3,
		retire: RetiredByVoteRule,
		online: func(_ context.Context, m cluster.Member) bool { return m.ID != 3 }, // voter 3 is dead
		commitTerm: func(context.Context) error {
			db3.ops = append(db3.ops, "commit_term")
			return nil
		},
	}
	if err := mc3.Replace(t.Context(), 3, 4, "", false); err != nil {
		t.Fatalf("Replace dead voter: %v", err)
	}
	wantOps := []string{"commit_term", "assign:spare", "commit_term", "assign:voter", "commit_term", "remove"}
	if !slices.Equal(db3.ops, wantOps) {
		t.Fatalf("replace dead voter ops=%v, want %v", db3.ops, wantOps)
	}
}
