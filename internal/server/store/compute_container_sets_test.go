package store

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
)

// place is all cards of n for the member at pos.
func (f ccFixture) place(pos int, n *Node) ccrow.Place {
	c := f.claim(len(n.GPUs), n)
	c.Want.NodeID = n.ID
	return ccrow.Place{Pos: pos, Want: c.Want, Candidate: c.Candidates[0], Address: fmt.Sprintf("10.0.0.%d", n.ID), RDMA: true,
		Env: []ccrow.Env{{Name: "RANK", Value: fmt.Sprint(pos)}}}
}

func (f ccFixture) places(nodes ...*Node) (c ccrow.SetClaim) {
	for pos, n := range nodes {
		c.Places = append(c.Places, f.place(pos, n))
	}
	return c
}

func (f ccFixture) createSet(set string, user uint, claim ccrow.SetClaim) error {
	var members []ccrow.ComputeContainer
	for _, p := range claim.Places {
		members = append(members, ccrow.ComputeContainer{UserID: user, Name: fmt.Sprintf("%s-%d", set, p.Pos), Image: "example.com/base:1",
			Env: []ccrow.Env{{Name: "MINE", Value: "1"}}, Set: &ccrow.Member{ID: set, Module: "acme", Pos: p.Pos}})
	}
	return f.tenant(DefaultTenantID).writes().CreateComputeContainerSet(members, make([]*ccrow.Volume, len(members)), 0, claim)
}

// members are the members of set with all their rows.
func (f ccFixture) members(t *testing.T, set string) []ccrow.ComputeContainer {
	t.Helper()
	rows, err := f.s.SetMembersAcrossTenants([]string{set})
	if err != nil {
		t.Fatal(err)
	}
	return rows[set]
}

func states(list []ccrow.ComputeContainer) (out []string) {
	for _, cc := range list {
		out = append(out, cc.State)
	}
	return out
}

func soon() *time.Time { at := time.Now().Add(time.Hour); return &at }

func TestASetHasAllItsNodesOrNone(t *testing.T) {
	f := newWSFixture(t, 2, 2, 2)
	f.create(t, f.bob, "single", f.claim(1, f.nodes[1]))
	var busy *ccrow.BusyError
	if err := f.createSet("train", f.alice, f.places(f.nodes[0], f.nodes[1])); !errors.As(err, &busy) {
		t.Fatalf("a set with one node taken: %v", err)
	}
	if got := f.members(t, "train"); len(got) != 0 {
		t.Fatalf("it left %d members", len(got))
	}
	if err := f.createSet("train", f.alice, f.places(f.nodes[0], f.nodes[2])); err != nil {
		t.Fatal(err)
	}
	got := f.members(t, "train")
	for i, n := range []*Node{f.nodes[0], f.nodes[2]} {
		m := got[i]
		if m.NodeID != n.ID || len(m.Held) != 2 || m.State != proto.ComputeContainerPending || m.Set == nil || m.Set.Pos != i ||
			m.Set.Address != fmt.Sprintf("10.0.0.%d", n.ID) || !m.Set.RDMA || len(m.Set.Env) != 1 || len(m.Env) != 1 {
			t.Errorf("member %d: %+v, set %+v", i, m, m.Set)
		}
	}
	// They are not the owner's own compute containers.
	if cards, n, err := f.s.InTenant(DefaultTenantID).ComputeContainerUsage(f.alice); err != nil || cards != 0 || n != 0 {
		t.Errorf("usage: %d cards, %d containers, %v", cards, n, err)
	}
	for _, tc := range []struct {
		notOf []string
		want  int64
	}{{nil, 3}, {[]string{"acme"}, 1}, {[]string{"other"}, 3}} {
		if _, total, err := f.s.ListComputeContainersAcrossTenants(ccrow.Filter{NotOf: tc.notOf}); err != nil || total != tc.want {
			t.Errorf("listed without %v: %d, %v", tc.notOf, total, err)
		}
	}
	if nodes, err := f.s.SetNodesAcrossTenants(); err != nil || len(nodes) != 2 {
		t.Errorf("nodes with a set: %v, %v", nodes, err)
	}
}

func TestASetNeedsAnIDOfItsOwn(t *testing.T) {
	f := newWSFixture(t, 1, 1)
	if err := f.createSet("train", f.alice, f.places(f.nodes[0])); err != nil {
		t.Fatal(err)
	}
	if err := f.createSet("train", f.bob, f.places(f.nodes[1])); !errors.Is(err, ccrow.ErrState) {
		t.Fatalf("a second set of the same ID: %v", err)
	}
	if n := len(f.members(t, "train")); n != 1 {
		t.Errorf("%d members", n)
	}
}

func TestASetWaitsForItsNodesAndKeepsThem(t *testing.T) {
	f := newWSFixture(t, 2, 2)
	single := f.create(t, f.bob, "single", f.claim(1, f.nodes[1]))
	claim := f.places(f.nodes[0], f.nodes[1])
	claim.Wait = soon()
	if err := f.createSet("train", f.alice, claim); err != nil {
		t.Fatal(err)
	}
	for _, m := range f.members(t, "train") {
		if m.State != proto.ComputeContainerWaiting || len(m.Held) != 0 {
			t.Fatalf("member %d is %s with %d cards", m.Set.Pos, m.State, len(m.Held))
		}
	}
	// A later request gets neither the free node nor the free card.
	var busy *ccrow.BusyError
	for _, n := range f.nodes {
		if _, err := f.tenant(DefaultTenantID).CreateComputeContainer(ccrow.ComputeContainer{UserID: f.bob, Name: "late", Image: "i"}, nil, f.claim(1, n)); !errors.As(err, &busy) || busy.Ahead != 1 {
			t.Errorf("a later request on node %d: %v (%+v)", n.ID, err, busy)
		}
	}
	tenant := f.s.InTenant(DefaultTenantID)
	if err := tenant.ClaimWaitingComputeContainerSet("train", claim); !errors.As(err, &busy) {
		t.Fatalf("claim while one is taken: %v", err)
	}
	if _, err := f.tenant(DefaultTenantID).StopComputeContainer(single.ID, "", ""); err != nil {
		t.Fatal(err)
	}
	f.apply(t, reportOf(f.get(t, single.ID), proto.ComputeContainerStopped))
	if err := tenant.ClaimWaitingComputeContainerSet("train", claim); err != nil {
		t.Fatal(err)
	}
	for _, m := range f.members(t, "train") {
		if m.State != proto.ComputeContainerPending || len(m.Held) != 2 || len(m.Set.Env) != 1 {
			t.Errorf("member %d is %s with %d cards", m.Set.Pos, m.State, len(m.Held))
		}
	}
	if err := tenant.ClaimWaitingComputeContainerSet("train", claim); !errors.Is(err, ccrow.ErrState) {
		t.Errorf("claim for a set that has its nodes: %v", err)
	}
}

func TestMembersStartOnceAllAreReady(t *testing.T) {
	f := newWSFixture(t, 1, 1)
	if err := f.createSet("train", f.alice, f.places(f.nodes...)); err != nil {
		t.Fatal(err)
	}
	told := f.s.Bus.Subscribe(16, ccrow.TopicDesired)
	defer told.Close()
	count := func() (n int) {
		for {
			select {
			case <-told.C():
				n++
			case <-time.After(50 * time.Millisecond):
				return n
			}
		}
	}
	prepared := func(m ccrow.ComputeContainer) ccrow.Report {
		r := reportOf(m, proto.ComputeContainerPrepared)
		r.Container = false
		return r
	}
	members := f.members(t, "train")
	f.apply(t, prepared(members[0]))
	if n := count(); n != 0 {
		t.Errorf("%d nodes told while one is not ready", n)
	}
	f.apply(t, prepared(members[1]))
	if n := count(); n != 2 {
		t.Errorf("%d nodes told once all are ready", n)
	}
}

func TestASetChangesAsOne(t *testing.T) {
	f := newWSFixture(t, 1, 1)
	set := f.tenant(DefaultTenantID).writes()
	if err := f.createSet("train", f.alice, f.places(f.nodes...)); err != nil {
		t.Fatal(err)
	}
	for _, m := range f.members(t, "train") {
		f.apply(t, reportOf(m, proto.ComputeContainerRunning))
	}
	order := func(o ccrow.SetOrder) {
		t.Helper()
		if err := set.ChangeComputeContainerSet("train", o); err != nil {
			t.Fatalf("%s: %v", o.Change, err)
		}
	}
	order(ccrow.SetOrder{Change: ccrow.SetKeep, KeepUntil: soon()})
	order(ccrow.SetOrder{Change: ccrow.SetRestart})
	for _, m := range f.members(t, "train") {
		if m.Start != 2 || m.KeepUntil == nil || m.State != proto.ComputeContainerPending {
			t.Errorf("after a restart: start %d, kept until %v, %s", m.Start, m.KeepUntil, m.State)
		}
	}
	order(ccrow.SetOrder{Change: ccrow.SetStop})
	if err := set.ChangeComputeContainerSet("train", ccrow.SetOrder{Change: ccrow.SetRestart}); !errors.Is(err, ccrow.ErrState) {
		t.Errorf("restart of a set being stopped: %v", err)
	}
	if err := set.StartComputeContainerSet("train", f.places(f.nodes...)); !errors.Is(err, ccrow.ErrState) {
		t.Errorf("start of a set being stopped: %v", err)
	}
	for _, m := range f.members(t, "train") {
		f.apply(t, reportOf(m, proto.ComputeContainerStopped))
	}
	if err := set.StartComputeContainerSet("train", f.places(f.nodes[1], f.nodes[0])); err == nil {
		t.Error("containers started on nodes they are not on")
	}
	if err := set.StartComputeContainerSet("train", f.places(f.nodes...)); err != nil {
		t.Fatal(err)
	}
	if err := f.tenant(2).writes().ChangeComputeContainerSet("train", ccrow.SetOrder{Change: ccrow.SetDelete}); !errors.Is(err, ccrow.ErrNotFound) {
		t.Errorf("another tenant's delete: %v", err)
	}
	order(ccrow.SetOrder{Change: ccrow.SetDelete})
	for _, m := range f.members(t, "train") {
		r := reportOf(m, proto.ComputeContainerDeleting)
		r.Removed = true
		f.apply(t, r)
	}
	if left := f.members(t, "train"); len(left) != 0 {
		t.Errorf("%v left", states(left))
	}
}

func TestTheMachinesOfAnOwnersSetsAreLimited(t *testing.T) {
	f := newWSFixture(t, 1, 1, 1)
	claim := f.places(f.nodes[0], f.nodes[1])
	claim.MaxMachines = 2
	if err := f.createSet("one", f.alice, claim); err != nil {
		t.Fatal(err)
	}
	more := f.places(f.nodes[2])
	more.MaxMachines = 2
	var quota *ccrow.QuotaError
	if err := f.createSet("two", f.alice, more); !errors.As(err, &quota) || quota.Kind != ccrow.QuotaMachines || quota.Used != 2 {
		t.Errorf("a third machine: %v", err)
	}
	if err := f.createSet("two", f.bob, more); err != nil {
		t.Errorf("another account's: %v", err)
	}
}

func TestAMemberGetsAnotherNode(t *testing.T) {
	f := newWSFixture(t, 1, 1, 1)
	audited := f.tenant(DefaultTenantID).writes()
	claim := f.places(f.nodes[0], f.nodes[1])
	if err := f.createSet("train", f.alice, claim); err != nil {
		t.Fatal(err)
	}
	for _, m := range f.members(t, "train") {
		f.apply(t, reportOf(m, proto.ComputeContainerRunning))
	}
	before := f.members(t, "train")
	same := ccrow.Replacement{Place: f.place(0, f.nodes[0])}
	if err := audited.ReplaceComputeContainerSetMember("train", same); !errors.Is(err, ccrow.ErrState) {
		t.Errorf("replaced by the node it is on: %v", err)
	}
	r := ccrow.Replacement{Place: f.place(0, f.nodes[2]), Env: map[int][]ccrow.Env{1: {{Name: "RANK", Value: "1"}, {Name: "MASTER", Value: "10.0.0.3"}}}}
	if err := audited.ReplaceComputeContainerSetMember("train", r); err != nil {
		t.Fatal(err)
	}
	after := f.members(t, "train")
	if len(after) != 2 || after[0].ID == before[0].ID || after[0].NodeID != f.nodes[2].ID || after[0].Name != "train-0" || len(after[0].Env) != 1 {
		t.Fatalf("members: %+v", after)
	}
	if after[1].ID != before[1].ID || after[1].Binding != before[1].Binding+1 || len(after[1].Set.Env) != 2 {
		t.Errorf("the other one: binding %d, environment %v", after[1].Binding, after[1].Set.Env)
	}
	old := f.get(t, before[0].ID)
	if old.Set != nil || old.Desired != proto.ComputeContainerDesiredDeleted || old.Name == "train-0" || len(old.Held) != 1 {
		t.Errorf("the old one: %+v", old)
	}
}

// The node of the one that was replaced may be away for long: its cards count as
// little against what the owner has alone as before.
func TestAReplacedMemberIsStillASetsAndNotItsOwners(t *testing.T) {
	f := newWSFixture(t, 1, 1, 1, 1)
	if err := f.createSet("train", f.alice, f.places(f.nodes[0], f.nodes[1])); err != nil {
		t.Fatal(err)
	}
	for _, m := range f.members(t, "train") {
		f.apply(t, reportOf(m, proto.ComputeContainerRunning))
	}
	old := f.members(t, "train")[0]
	if err := f.tenant(DefaultTenantID).writes().ReplaceComputeContainerSetMember("train", ccrow.Replacement{Place: f.place(0, f.nodes[2])}); err != nil {
		t.Fatal(err)
	}
	if left := f.get(t, old.ID); len(left.Held) != 1 {
		t.Fatalf("the old one holds %v until its node says that it is gone", left.Held)
	}
	if rows, _, err := f.s.ListComputeContainersAcrossTenants(ccrow.Filter{NotOf: []string{"acme"}}); err != nil || len(rows) != 1 || rows[0].ID != old.ID {
		t.Errorf("nobody can see what holds the machine: %+v, %v", rows, err)
	}
	claim := f.claim(1, f.nodes[3])
	claim.Quota.MaxCards = 1
	if row := f.create(t, f.alice, "alone", claim); row.State != proto.ComputeContainerPending {
		t.Errorf("one card of one allowed: %s", row.State)
	}
}

func TestTheVolumeOfASetIsInUseWhileOneMemberIsLeft(t *testing.T) {
	f := newWSFixture(t, 1, 1)
	if err := f.createSet("train", f.alice, f.places(f.nodes[0], f.nodes[1])); err != nil {
		t.Fatal(err)
	}
	members := f.members(t, "train")
	db := acrossTenants(f.s.DB()).db
	volumeOf := func(id string) string {
		var row ComputeContainer
		if err := db.Where("id = ?", id).First(&row).Error; err != nil {
			t.Fatal(err)
		}
		return row.VolumeID
	}
	if err := db.Model(&ComputeContainer{}).Where("id = ?", members[0].ID).Update("volume_id", "vol-shared").Error; err != nil {
		t.Fatal(err)
	}
	if err := deleteComputeContainersTx(db, []string{members[0].ID}); err != nil {
		t.Fatal(err)
	}
	if got := volumeOf(members[1].ID); got != "vol-shared" {
		t.Errorf("the one that is left has the volume %q", got)
	}
	// One each: a member keeps its own.
	if err := f.createSet("own", f.alice, f.places(f.nodes[0])); err == nil {
		first := f.members(t, "own")[0]
		if err := db.Model(&ComputeContainer{}).Where("id = ?", first.ID).Updates(map[string]any{"set_id": "train", "set_pos": 7, "volume_id": "vol-own"}).Error; err != nil {
			t.Fatal(err)
		}
		if err := deleteComputeContainersTx(db, []string{members[1].ID}); err != nil {
			t.Fatal(err)
		}
		if got := volumeOf(first.ID); got != "vol-own" {
			t.Errorf("its own volume became %q", got)
		}
	} else {
		t.Error(err)
	}
}

func TestOldContainersAreInNoSet(t *testing.T) {
	f := newWSFixture(t, 1)
	old := f.create(t, f.alice, "old", f.claim(0, f.nodes[0]))
	db := acrossTenants(f.s.DB()).db
	statements := []string{"DROP INDEX idx_compute_containers_set", "DROP TABLE compute_container_set_envs"}
	for _, column := range []string{"set_id", "set_module", "set_pos", "set_address", "set_rdma"} {
		statements = append(statements, "ALTER TABLE compute_containers DROP COLUMN "+column)
	}
	for _, statement := range statements {
		if err := db.Exec(statement).Error; err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if err := addComputeContainerSets(db); err != nil {
			t.Fatal(err)
		}
	}
	if got := f.get(t, old.ID); got.Set != nil {
		t.Errorf("set %+v", got.Set)
	}
	if err := f.createSet("new", f.alice, f.places(f.nodes[0])); err != nil {
		t.Error(err)
	}
}
