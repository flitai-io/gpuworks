package store

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
	"gpuworks.ai/gpuworks/internal/server/sshkeys"
)

type ccFixture struct {
	s       *Store
	nodes   []*Node
	alice   uint
	bob     uint
	carol   uint // of tenant 2
	storage uint
}

// newWSFixture is a file store, so that concurrent writers queue as they do in
// a server, with nodes of cards H100 cards each.
func newWSFixture(t *testing.T, cards ...int) ccFixture {
	t.Helper()
	return newWSFixtureWith(t, OpenOptions{}, cards...)
}

func newWSFixtureWith(t *testing.T, opts OpenOptions, cards ...int) ccFixture {
	t.Helper()
	s, err := OpenWith(filepath.Join(t.TempDir(), "ws.db"), bus.New(), opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	f := ccFixture{s: s}
	for n, count := range cards {
		f.nodes = append(f.nodes, f.addNode(t, n, count))
	}
	seedRows(t, s, &Tenant{ID: 2, Slug: "second", Name: "Second"})
	for _, u := range []struct {
		id     *uint
		tenant TenantID
		name   string
	}{{&f.alice, DefaultTenantID, "alice"}, {&f.bob, DefaultTenantID, "bob"}, {&f.carol, 2, "carol"}} {
		row := User{TenantID: u.tenant, Username: u.name}
		if err := s.InTenant(u.tenant).mark(s.DB()).Create(&row).Error; err != nil {
			t.Fatal(err)
		}
		*u.id = row.ID
	}
	storage := Storage{Name: "local-disks", Type: proto.StorageLocal, Enabled: true, Path: "/data"}
	seedRows(t, s, &storage)
	f.storage = storage.ID
	return f
}

func (f ccFixture) addNode(t *testing.T, n, cards int) *Node {
	t.Helper()
	uuid := fmt.Sprintf("cc-node-%d", n)
	if _, err := f.s.RegisterNode(uuid, HashToken(uuid), uuid); err != nil {
		t.Fatal(err)
	}
	f.report(t, uuid, cards, func(i int) string { return fmt.Sprintf("GPU-%d-%d", n, i) })
	node, err := f.s.NodeWithGPUs(uuid)
	if err != nil {
		t.Fatal(err)
	}
	return node
}

func (f ccFixture) report(t *testing.T, uuid string, cards int, ident func(index int) string) {
	t.Helper()
	status := proto.NodeStatus{Sys: proto.SysInfo{Hostname: uuid, GPUVendor: "nvidia", NvidiaDriver: "550.54.15",
		RuntimeDriver: "docker", RuntimePlugin: "NVIDIA Container Toolkit 1.20.0", Runtimes: []string{"docker"}}}
	for i := range cards {
		status.GPUs = append(status.GPUs, proto.GPUInfo{Index: i, UUID: ident(i), Name: "H100", MemoryTotalBytes: 80 << 30,
			ComputeCapability: "9.0", Vendor: "nvidia", ArchID: "sm_90", Healthy: true})
	}
	if err := f.s.UpdateNodeStatus(uuid, status); err != nil {
		t.Fatal(err)
	}
}

func (f ccFixture) claim(count int, nodes ...*Node) ccrow.Claim {
	c := ccrow.Claim{Want: ccrow.Want{Vendor: "nvidia", Model: "H100", Count: count}}
	for _, n := range nodes {
		c.Candidates = append(c.Candidates, ccrow.Candidate{NodeID: n.ID, CPUMillis: 1000, MemoryBytes: 1 << 30, ShmBytes: 1 << 20, NodeMemoryBytes: 1 << 40})
	}
	return c
}

func (f ccFixture) waiting(c ccrow.Claim) ccrow.Claim {
	until := time.Now().Add(time.Hour)
	c.Wait = &until
	return c
}

func (f ccFixture) create(t *testing.T, user uint, name string, claim ccrow.Claim) ccrow.ComputeContainer {
	t.Helper()
	w, err := f.tenant(DefaultTenantID).CreateComputeContainer(ccrow.ComputeContainer{UserID: user, Name: name, Image: "example.com/base:1"}, nil, claim)
	if err != nil {
		t.Fatalf("create %s: %v", name, err)
	}
	return w
}

func (f ccFixture) get(t *testing.T, id string) ccrow.ComputeContainer {
	t.Helper()
	w, err := f.s.GetComputeContainerAcrossTenants(id)
	if err != nil {
		t.Fatal(err)
	}
	return w
}

// reportOf is a node's current report of w in state.
func reportOf(w ccrow.ComputeContainer, state string) ccrow.Report {
	return ccrow.Report{NodeID: w.NodeID, ID: w.ID, State: state, Generation: w.Generation, Binding: w.Binding, Start: w.Start, Container: true}
}

func (f ccFixture) apply(t *testing.T, r ccrow.Report) {
	t.Helper()
	if err := f.s.ApplyComputeContainerReportAcrossTenants(r); err != nil {
		t.Fatal(err)
	}
}

func heldIndexes(w ccrow.ComputeContainer) []int {
	var out []int
	for _, c := range w.Held {
		out = append(out, c.Index)
	}
	return out
}

func TestComputeContainerLifecycleAndStaleReports(t *testing.T) {
	f := newWSFixture(t, 2)
	ten := f.tenant(DefaultTenantID)
	events := f.s.Bus.Subscribe(64, ccrow.TopicDesired)
	defer events.Close()
	w, err := ten.CreateComputeContainer(ccrow.ComputeContainer{UserID: f.alice, Name: "dev", Image: "example.com/base:1",
		Command: []string{"sleep", "inf"}, Ports: []ccrow.Port{{Port: 8888, Name: "lab", Protocol: ccrow.PortHTTP, Visibility: ccrow.VisibilityPrivate}}},
		&ccrow.Volume{Name: "data", StorageID: f.storage}, f.claim(1, f.nodes[0]))
	if err != nil {
		t.Fatal(err)
	}
	if ev := <-events.C(); ev.Key != w.ID || ev.Reason != ccrow.ChangeUpdated || ev.Tenant != uint(DefaultTenantID) {
		t.Fatalf("event = %+v", ev)
	}
	if w.State != proto.ComputeContainerPending || w.NodeID != f.nodes[0].ID || !slices.Equal(heldIndexes(w), []int{0}) || w.VolumeID == "" {
		t.Fatalf("created = %+v", w)
	}
	volume, err := ten.ComputeContainerVolume(w.VolumeID)
	if err != nil || volume.NodeID != f.nodes[0].ID || volume.ComputeContainerID != w.ID {
		t.Fatalf("volume = %+v, %v", volume, err)
	}

	f.apply(t, reportOf(w, proto.ComputeContainerRunning))
	running := f.get(t, w.ID)
	if running.State != proto.ComputeContainerRunning || !running.Created || running.StartedAt == nil {
		t.Fatalf("running = %+v", running)
	}
	f.apply(t, reportOf(w, proto.ComputeContainerSnapshotting))
	f.apply(t, reportOf(w, proto.ComputeContainerRunning))
	if got := f.get(t, w.ID); got.State != proto.ComputeContainerRunning || !got.StartedAt.Equal(*running.StartedAt) {
		t.Fatalf("after an image was saved: %s since %v, started %v", got.State, got.StartedAt, running.StartedAt)
	}
	restarted, err := ten.RestartComputeContainer(w.ID)
	if err != nil || restarted.Start != w.Start+1 {
		t.Fatalf("restart = %+v, %v", restarted, err)
	}
	stale := reportOf(running, proto.ComputeContainerFailed)
	f.apply(t, stale)
	if got := f.get(t, w.ID); got.State != proto.ComputeContainerPending || len(got.Held) != 1 {
		t.Fatalf("a report of an older start changed it: %+v", got)
	}
	other := reportOf(restarted, proto.ComputeContainerFailed)
	other.NodeID++
	f.apply(t, other)
	if got := f.get(t, w.ID); got.State != proto.ComputeContainerPending {
		t.Fatalf("another node's report changed it: %+v", got)
	}

	stopping, err := ten.StopComputeContainer(w.ID, proto.ErrorComputeContainerIdle, "")
	if err != nil || stopping.State != proto.ComputeContainerStopping || len(stopping.Held) != 1 {
		t.Fatalf("stopping = %+v, %v; cards stay until the node confirms", stopping, err)
	}
	if _, err := ten.StartComputeContainer(w.ID, f.claim(1, f.nodes[0])); !errors.Is(err, ccrow.ErrState) {
		t.Fatalf("start while stopping = %v", err)
	}
	f.apply(t, reportOf(stopping, proto.ComputeContainerStopped))
	stopped := f.get(t, w.ID)
	if stopped.State != proto.ComputeContainerStopped || stopped.Code != proto.ErrorComputeContainerIdle || len(stopped.Held) != 0 {
		t.Fatalf("stopped = %+v", stopped)
	}

	started, err := ten.StartComputeContainer(w.ID, f.claim(1, f.nodes[0]))
	if err != nil || started.Binding != 1 {
		t.Fatalf("start on the bound card = %+v, %v", started, err)
	}
	failed := reportOf(started, proto.ComputeContainerFailed)
	failed.Code = proto.ErrorComputeContainerExited
	f.apply(t, failed)
	got := f.get(t, w.ID)
	if got.State != proto.ComputeContainerFailed || got.Desired != proto.ComputeContainerDesiredStopped || len(got.Held) != 0 {
		t.Fatalf("failed = %+v", got)
	}

	removed, err := ten.DeleteComputeContainer(w.ID)
	if err != nil || removed {
		t.Fatalf("delete = %v, %v", removed, err)
	}
	gone := reportOf(f.get(t, w.ID), proto.ComputeContainerStopped)
	gone.Removed = true
	f.apply(t, gone)
	if _, err := ten.ComputeContainer(w.ID); !errors.Is(err, ccrow.ErrNotFound) {
		t.Fatalf("after removal: %v", err)
	}
	if v, err := ten.ComputeContainerVolume(volume.ID); err != nil || v.ComputeContainerID != "" {
		t.Fatalf("the volume outlives it: %+v, %v", v, err)
	}
}

// race runs n of attempt at once and answers their errors.
func race(n int, attempt func(i int) error) []error {
	errs := make([]error, n)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			errs[i] = attempt(i)
		}()
	}
	close(start)
	wg.Wait()
	return errs
}

func TestComputeContainerConcurrentClaimsForTheLastCard(t *testing.T) {
	f := newWSFixture(t, 1)
	errs := race(8, func(i int) error {
		_, err := f.tenant(DefaultTenantID).CreateComputeContainer(
			ccrow.ComputeContainer{UserID: f.alice, Name: fmt.Sprint("w", i), Image: "x"}, nil, f.claim(1, f.nodes[0]))
		return err
	})
	won := 0
	for _, err := range errs {
		var busy *ccrow.BusyError
		switch {
		case err == nil:
			won++
		case !errors.As(err, &busy):
			t.Errorf("loser: %v", err)
		}
	}
	if won != 1 {
		t.Fatalf("%d claims took the one card", won)
	}
}

func TestComputeContainerQuotaHoldsUnderConcurrency(t *testing.T) {
	f := newWSFixture(t, 8)
	claim := f.claim(1, f.nodes[0])
	claim.Quota = ccrow.Quota{MaxCards: 3}
	errs := race(8, func(i int) error {
		_, err := f.tenant(DefaultTenantID).CreateComputeContainer(
			ccrow.ComputeContainer{UserID: f.alice, Name: fmt.Sprint("w", i), Image: "x"}, nil, f.waiting(claim))
		return err
	})
	won := 0
	for _, err := range errs {
		var quota *ccrow.QuotaError
		switch {
		case err == nil:
			won++
		case !errors.As(err, &quota) || quota.Kind != ccrow.QuotaCards:
			t.Errorf("refusal: %v", err)
		}
	}
	cards, _, err := f.tenant(DefaultTenantID).ComputeContainerUsage(f.alice)
	if err != nil || won != 3 || cards != 3 {
		t.Fatalf("won %d, holds %d cards, %v; want 3", won, cards, err)
	}
}

func TestComputeContainerClaimAgainstInstanceCreation(t *testing.T) {
	f := newWSFixture(t, 1)
	ten := f.tenant(DefaultTenantID)
	dep := Deployment{TenantID: DefaultTenantID, OwnerAccountID: f.alice, Name: "svc", ServedName: "svc"}
	if err := ten.mark(f.s.DB()).Create(&dep).Error; err != nil {
		t.Fatal(err)
	}
	for round := range 20 {
		var w ccrow.ComputeContainer
		var claimErr, createErr error
		race(2, func(i int) error {
			if i == 0 {
				w, claimErr = ten.CreateComputeContainer(ccrow.ComputeContainer{UserID: f.alice, Name: fmt.Sprint("w", round), Image: "x"}, nil, f.claim(1, f.nodes[0]))
				return nil
			}
			createErr = f.s.CreateInstances(context.Background(), []*Instance{{TenantID: DefaultTenantID, UUID: fmt.Sprint("i", round),
				DeploymentID: dep.ID, NodeID: f.nodes[0].ID, State: proto.InstPending, GPUIndexes: "[0]"}}, nil)
			return nil
		})
		var busy *ccrow.BusyError
		switch {
		case claimErr == nil && errors.Is(createErr, ErrCardClaimed):
			if _, err := ten.StopComputeContainer(w.ID, "", ""); err != nil {
				t.Fatal(err)
			}
			f.apply(t, reportOf(w, proto.ComputeContainerStopped))
		case createErr == nil && errors.As(claimErr, &busy):
			if err := f.s.DB().Where("uuid = ?", fmt.Sprint("i", round)).Delete(&Instance{}).Error; err != nil {
				t.Fatal(err)
			}
		default:
			t.Fatalf("round %d: claim %v, create %v: want exactly one to hold the card", round, claimErr, createErr)
		}
	}
}

func TestComputeContainerQueueOrder(t *testing.T) {
	f := newWSFixture(t, 2, 1)
	big, small := f.nodes[0], f.nodes[1]
	ten := f.tenant(DefaultTenantID)
	holder := f.create(t, f.alice, "holder", f.claim(1, big))
	// A waiter for two cards reserves the free card of its preferred node.
	waiter := f.create(t, f.alice, "waiter", f.waiting(f.claim(2, big)))
	if waiter.State != proto.ComputeContainerWaiting || len(waiter.Held) != 0 {
		t.Fatalf("waiter = %+v", waiter)
	}
	var busy *ccrow.BusyError
	_, err := ten.CreateComputeContainer(ccrow.ComputeContainer{UserID: f.bob, Name: "late", Image: "x"}, nil, f.claim(1, big))
	if !errors.As(err, &busy) || busy.Ahead != 1 {
		t.Fatalf("a later claim on the reserved node = %v", err)
	}
	// The other node stays open.
	elsewhere := f.create(t, f.bob, "elsewhere", f.claim(1, big, small))
	if elsewhere.NodeID != small.ID {
		t.Fatalf("placed on node %d, want the one nobody waits on", elsewhere.NodeID)
	}
	second := f.create(t, f.bob, "second", f.waiting(f.claim(1, big)))
	if second.State != proto.ComputeContainerWaiting {
		t.Fatalf("second = %+v", second)
	}
	queue, err := f.s.WaitingComputeContainersAcrossTenants()
	if err != nil || len(queue) != 2 || queue[0].ID != waiter.ID || queue[1].ID != second.ID {
		t.Fatalf("queue = %v, %v", queue, err)
	}
	if _, err := ten.StopComputeContainer(holder.ID, "", ""); err != nil {
		t.Fatal(err)
	}
	f.apply(t, reportOf(holder, proto.ComputeContainerStopped))
	if _, err := ten.ClaimWaitingComputeContainer(second.ID, f.claim(1, big)); !errors.As(err, &busy) {
		t.Fatalf("the second in line took a card of the first: %v", err)
	}
	got, err := ten.ClaimWaitingComputeContainer(waiter.ID, f.claim(2, big))
	if err != nil || got.State != proto.ComputeContainerPending || !slices.Equal(heldIndexes(got), []int{0, 1}) || got.WaitSince != nil {
		t.Fatalf("first in line = %+v, %v", got, err)
	}
}

// A waiter that names a card stands in the same line as one asking by model.
func TestComputeContainerQueueKeepsNamedCards(t *testing.T) {
	f := newWSFixture(t, 2)
	node := f.nodes[0]
	ten := f.tenant(DefaultTenantID)
	holder := f.create(t, f.alice, "holder", f.claim(1, node))
	named := f.claim(1, node)
	named.Want.NodeID, named.Want.Indexes = node.ID, []int{0}
	waiter := f.create(t, f.alice, "waiter", f.waiting(named))
	if waiter.State != proto.ComputeContainerWaiting || !slices.Equal(waiter.Want.Indexes, []int{0}) {
		t.Fatalf("waiter = %+v", waiter)
	}
	if _, err := ten.StopComputeContainer(holder.ID, "", ""); err != nil {
		t.Fatal(err)
	}
	f.apply(t, reportOf(holder, proto.ComputeContainerStopped))
	later := f.create(t, f.bob, "later", f.claim(1, node))
	if !slices.Equal(heldIndexes(later), []int{1}) {
		t.Fatalf("a later request by model holds %v, want the card nobody named", heldIndexes(later))
	}
	var busy *ccrow.BusyError
	if _, err := ten.CreateComputeContainer(ccrow.ComputeContainer{UserID: f.bob, Name: "more", Image: "x"}, nil, f.claim(1, node)); !errors.As(err, &busy) {
		t.Fatalf("the named card was given away: %v", err)
	}
	got, err := ten.ClaimWaitingComputeContainer(waiter.ID, named)
	if err != nil || !slices.Equal(heldIndexes(got), []int{0}) {
		t.Fatalf("waiter = %+v, %v", got, err)
	}
}

func TestComputeContainerTenantsAndOwnersAreApart(t *testing.T) {
	f := newWSFixture(t, 2)
	mine := f.create(t, f.alice, "dev", f.claim(1, f.nodes[0]))
	other := f.tenant(2)
	if _, err := other.ComputeContainer(mine.ID); !errors.Is(err, ccrow.ErrNotFound) {
		t.Fatalf("read across tenants = %v", err)
	}
	if _, err := other.StopComputeContainer(mine.ID, "", ""); !errors.Is(err, ccrow.ErrNotFound) {
		t.Fatalf("stop across tenants = %v", err)
	}
	if _, err := other.DeleteComputeContainer(mine.ID); !errors.Is(err, ccrow.ErrNotFound) {
		t.Fatalf("delete across tenants = %v", err)
	}
	if list, total, err := other.ComputeContainers(ccrow.Filter{}); err != nil || total != 0 || len(list) != 0 {
		t.Fatalf("other tenant lists %d: %v", total, err)
	}
	if _, err := other.CreateComputeContainer(ccrow.ComputeContainer{UserID: f.alice, Name: "x", Image: "x"}, nil, f.claim(0, f.nodes[0])); !errors.Is(err, ccrow.ErrNotFound) {
		t.Fatalf("create for another tenant's account = %v", err)
	}
	volume, err := f.tenant(DefaultTenantID).CreateComputeContainerVolume(ccrow.Volume{UserID: f.alice, Name: "v", StorageID: f.storage})
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.tenant(DefaultTenantID).CreateComputeContainer(ccrow.ComputeContainer{UserID: f.bob, Name: "x", Image: "x", VolumeID: volume.ID}, nil, f.claim(0, f.nodes[0]))
	if !errors.Is(err, ccrow.ErrVolumeMissing) {
		t.Fatalf("mounting another owner's volume = %v", err)
	}
	if list, total, err := f.s.ListComputeContainersAcrossTenants(ccrow.Filter{UserID: f.alice}); err != nil || total != 1 || len(list) != 1 {
		t.Fatalf("admin list = %d, %v", total, err)
	}
}

func TestComputeContainerListFindsTextAndStates(t *testing.T) {
	f := newWSFixture(t, 1)
	train := f.create(t, f.alice, "train_a", f.claim(1, f.nodes[0]))
	eval := f.create(t, f.bob, "eval", f.claim(0, f.nodes[0]))
	if _, err := f.tenant(DefaultTenantID).StopComputeContainer(eval.ID, "", ""); err != nil {
		t.Fatal(err)
	}
	stopped, err := f.tenant(DefaultTenantID).ComputeContainer(eval.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name string
		f    ccrow.Filter
		want []string
	}{
		{"name, ignoring case", ccrow.Filter{Search: "TRAIN"}, []string{train.ID}},
		{"id", ccrow.Filter{Search: eval.ID[3:]}, []string{eval.ID}},
		{"image", ccrow.Filter{Search: train.Image}, []string{eval.ID, train.ID}},
		{"a wildcard is text", ccrow.Filter{Search: "%"}, nil},
		{"an underscore is text", ccrow.Filter{Search: "n_a"}, []string{train.ID}},
		{"one state", ccrow.Filter{States: []string{train.State}}, []string{train.ID}},
		{"two states", ccrow.Filter{States: []string{train.State, stopped.State}}, []string{eval.ID, train.ID}},
		{"text of another owner", ccrow.Filter{Search: "eval", UserID: f.alice}, nil},
	} {
		rows, total, err := f.tenant(DefaultTenantID).ComputeContainers(c.f)
		var got []string
		for _, row := range rows {
			got = append(got, row.ID)
		}
		slices.Sort(got)
		slices.Sort(c.want)
		if err != nil || !slices.Equal(got, c.want) || total != int64(len(c.want)) {
			t.Errorf("%s: %v (%d, %v), want %v", c.name, got, total, err, c.want)
		}
	}
}

func TestComputeContainerCardsFollowARenumbering(t *testing.T) {
	f := newWSFixture(t, 2)
	w := f.create(t, f.alice, "dev", f.claim(2, f.nodes[0]))
	// The two cards swap indexes.
	f.report(t, f.nodes[0].UUID, 2, func(i int) string { return fmt.Sprintf("GPU-0-%d", 1-i) })
	got := f.get(t, w.ID)
	want := []ccrow.Card{{Index: 0, Ident: w.Held[1].Ident}, {Index: 1, Ident: w.Held[0].Ident}}
	if !slices.Equal(got.Held, want) {
		t.Fatalf("held = %+v, want %+v", got.Held, want)
	}
}

func TestSSHKeyAccounts(t *testing.T) {
	f := newWSFixture(t)
	key := sshkeys.Key{UserID: f.alice, Name: "laptop", PublicKey: "ssh-ed25519 AAAA", Fingerprint: "SHA256:x"}
	ten := f.tenant(DefaultTenantID)
	added, err := ten.AddSSHKey(key)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ten.AddSSHKey(key); !errors.Is(err, sshkeys.ErrTaken) {
		t.Fatalf("same key twice = %v", err)
	}
	key.UserID = f.carol
	if _, err := f.tenant(2).AddSSHKey(key); err != nil {
		t.Fatalf("the same key on another account: %v", err)
	}
	found, err := f.s.SSHLoginsByFingerprintAcrossTenants("SHA256:x")
	if err != nil || len(found) != 2 {
		t.Fatalf("found = %+v, %v", found, err)
	}
	if err := f.s.DB().Model(&User{}).Where("id = ?", f.carol).Update("disabled_at", time.Now()).Error; err != nil {
		t.Fatal(err)
	}
	found, err = f.s.SSHLoginsByFingerprintAcrossTenants("SHA256:x")
	if err != nil || len(found) != 1 || found[0].UserID != f.alice {
		t.Fatalf("with carol disabled = %+v, %v", found, err)
	}
	if err := f.tenant(2).RemoveSSHKey(f.carol, added.ID); !errors.Is(err, sshkeys.ErrMissing) {
		t.Fatalf("removing another tenant's key = %v", err)
	}
	if err := ten.RemoveSSHKey(f.alice, added.ID); err != nil {
		t.Fatal(err)
	}
}

func TestAnAccountHasSoManySSHKeys(t *testing.T) {
	f := newWSFixture(t, 1)
	ten := f.tenant(DefaultTenantID)
	add := func(user uint, i int) error {
		_, err := ten.AddSSHKey(sshkeys.Key{UserID: user, Name: "k", PublicKey: "ssh-ed25519 A", Fingerprint: fmt.Sprintf("SHA256:%d", i)})
		return err
	}
	for i := range sshkeys.MaxPerAccount {
		if err := add(f.alice, i); err != nil {
			t.Fatal(err)
		}
	}
	if err := add(f.alice, sshkeys.MaxPerAccount); !errors.Is(err, sshkeys.ErrTooMany) {
		t.Fatalf("one more = %v", err)
	}
	if err := add(f.bob, sshkeys.MaxPerAccount); err != nil {
		t.Fatalf("another account's = %v", err)
	}
}

func TestSavedImageIsInTheCatalogAndInUse(t *testing.T) {
	f := newWSFixture(t, 1)
	ten := f.tenant(DefaultTenantID)
	w := f.create(t, f.alice, "dev", f.claim(1, f.nodes[0]))
	f.apply(t, reportOf(w, proto.ComputeContainerRunning))
	asked, err := ten.RequestComputeContainerSnapshot(w.ID, "mine")
	if err != nil {
		t.Fatal(err)
	}
	done := reportOf(asked, proto.ComputeContainerRunning)
	done.Snapshot = &ccrow.SnapshotReport{Seq: asked.Snapshot.Seq, State: proto.ComputeContainerSnapshotSucceeded, Ref: "evil.example/x", ImageID: "sha256:a", SizeBytes: 5}
	f.apply(t, done)
	f.apply(t, done) // a repeat registers nothing twice
	ref := proto.ComputeContainerSnapshotRef(w.ID, asked.Snapshot.Seq)
	var image Image
	if err := f.s.DB().Where("image_ref = ?", ref).First(&image).Error; err != nil {
		t.Fatal(err)
	}
	user := f.create(t, f.bob, "from-saved", f.claim(0, f.nodes[0]))
	if err := f.s.DB().Table("compute_containers").Where("id = ?", user.ID).Update("image", ref).Error; err != nil {
		t.Fatal(err)
	}
	var inUse *InUseError
	if err := f.s.DeleteImage(image.ID); !errors.As(err, &inUse) || inUse.Referrers[len(inUse.Referrers)-1].Kind != "compute_container" {
		t.Fatalf("delete of a used image = %v", err)
	}
	if err := f.s.DB().Table("compute_containers").Where("id = ?", user.ID).Update("image", "other").Error; err != nil {
		t.Fatal(err)
	}
	if err := f.s.DeleteImage(image.ID); err != nil {
		t.Fatal(err)
	}
	var owners int64
	if err := f.s.DB().Table("compute_container_images").Count(&owners).Error; err != nil || owners != 0 {
		t.Fatalf("owner rows left = %d, %v", owners, err)
	}
}

func TestSavedImagesAreListedLimitedAndDeletedByTheirOwner(t *testing.T) {
	f := newWSFixture(t, 1)
	ten := f.tenant(DefaultTenantID)
	w := f.create(t, f.alice, "dev", f.claim(1, f.nodes[0]))
	f.apply(t, reportOf(w, proto.ComputeContainerRunning))
	asked, err := ten.writes().RequestComputeContainerSnapshot(w.ID, "mine", 1)
	if err != nil {
		t.Fatal(err)
	}
	second := f.create(t, f.alice, "more", f.claim(0, f.nodes[0]))
	f.apply(t, reportOf(second, proto.ComputeContainerRunning))
	full := func(when string) {
		t.Helper()
		var quota *ccrow.QuotaError
		if _, err := ten.writes().RequestComputeContainerSnapshot(second.ID, "more", 1); !errors.As(err, &quota) || *quota != (ccrow.QuotaError{Kind: ccrow.QuotaSavedImages, Used: 1, Want: 1, Limit: 1}) {
			t.Fatalf("one more saved image %s = %v", when, err)
		}
	}
	full("while the first is being saved")
	done := reportOf(asked, proto.ComputeContainerRunning)
	done.Snapshot = &ccrow.SnapshotReport{Seq: asked.Snapshot.Seq, State: proto.ComputeContainerSnapshotSucceeded, ImageID: "sha256:a", SizeBytes: 5}
	f.apply(t, done)
	full("once it is saved")

	images, err := ten.SavedImages(f.alice)
	if err != nil || len(images) != 1 {
		t.Fatalf("images = %+v, %v", images, err)
	}
	image := images[0]
	if image.CreatedAt.IsZero() {
		t.Error("the image has no time")
	}
	image.CreatedAt = time.Time{}
	if want := (ccrow.SavedImage{ID: image.ID, TenantID: uint(DefaultTenantID), UserID: f.alice, ComputeContainerID: w.ID, Name: "mine",
		Ref: proto.ComputeContainerSnapshotRef(w.ID, 1), SizeBytes: 5, NodeIDs: []uint{f.nodes[0].ID}}); !reflect.DeepEqual(image, want) {
		t.Fatalf("image = %+v, want %+v", image, want)
	}
	if others, err := ten.SavedImages(f.bob); err != nil || len(others) != 0 {
		t.Fatalf("bob's images = %+v, %v", others, err)
	}
	if all, err := f.s.SavedImagesAcrossTenants(); err != nil || len(all) != 1 {
		t.Fatalf("all images = %+v, %v", all, err)
	}

	if err := f.tenant(2).writes().DeleteSavedImage(image.ID); !errors.Is(err, ccrow.ErrNotFound) {
		t.Fatalf("delete by another tenant = %v", err)
	}
	if err := f.s.DB().Table("compute_containers").Where("id = ?", second.ID).Update("image", image.Ref).Error; err != nil {
		t.Fatal(err)
	}
	var inUse *InUseError
	if err := ten.writes().DeleteSavedImage(image.ID); !errors.As(err, &inUse) {
		t.Fatalf("delete of a used image = %v", err)
	}
	if err := f.s.DB().Table("compute_containers").Where("id = ?", second.ID).Update("image", "x").Error; err != nil {
		t.Fatal(err)
	}
	if err := ten.RemoveSavedImage(image.ID); !errors.Is(err, ccrow.ErrState) {
		t.Fatalf("forgetting an image nobody deleted = %v", err)
	}
	for range 2 { // again changes nothing
		if err := ten.writes().DeleteSavedImage(image.ID); err != nil {
			t.Fatal(err)
		}
	}
	if deleting, err := f.s.DeletingSavedImagesAcrossTenants(); err != nil || len(deleting) != 1 || !deleting[0].Deleting || deleting[0].ID != image.ID {
		t.Fatalf("being deleted = %+v, %v", deleting, err)
	}
	if _, err := ten.CreateComputeContainer(ccrow.ComputeContainer{UserID: f.alice, Name: "late", Image: image.Ref}, nil, f.claim(0, f.nodes[0])); !errors.Is(err, ccrow.ErrImageMissing) {
		t.Fatalf("a compute container from an image being deleted = %v", err)
	}
	if err := ten.RemoveSavedImage(image.ID); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"compute_container_images", "image_versions", "image_nodes"} {
		var left int64
		column := map[string]string{"compute_container_images": "image_id", "image_versions": "id", "image_nodes": "image_version_id"}[table]
		if err := f.s.DB().Table(table).Where(column+" = ?", image.ID).Count(&left).Error; err != nil || left != 0 {
			t.Errorf("%d rows left in %s, %v", left, table, err)
		}
	}
	if _, err := ten.writes().RequestComputeContainerSnapshot(second.ID, "more", 1); err != nil {
		t.Fatalf("saving after the deletion = %v", err)
	}
}

func TestDataVolumesAreLimitedPerAccount(t *testing.T) {
	f := newWSFixture(t, 1)
	ten := f.tenant(DefaultTenantID)
	first, err := ten.writes().CreateComputeContainerVolume(ccrow.Volume{UserID: f.alice, Name: "a", StorageID: f.storage}, 1)
	if err != nil {
		t.Fatal(err)
	}
	full := func(when string, err error) {
		t.Helper()
		var quota *ccrow.QuotaError
		if !errors.As(err, &quota) || quota.Kind != ccrow.QuotaVolumes || quota.Used != 1 {
			t.Fatalf("one more volume %s = %v", when, err)
		}
	}
	another := ccrow.Volume{UserID: f.alice, Name: "b", StorageID: f.storage}
	_, err = ten.writes().CreateComputeContainerVolume(another, 1)
	full("by itself", err)
	claim := f.claim(0, f.nodes[0])
	claim.Quota.MaxVolumes = 1
	_, err = ten.CreateComputeContainer(ccrow.ComputeContainer{UserID: f.alice, Name: "dev", Image: "x"}, &another, claim)
	full("with a compute container", err)
	if err := ten.TrashComputeContainerVolume(first.ID, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	_, err = ten.writes().CreateComputeContainerVolume(another, 1)
	full("with the first in the trash", err)
	if err := ten.PurgeComputeContainerVolume(first.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := ten.writes().CreateComputeContainerVolume(another, 1); err != nil {
		t.Fatalf("after the first was deleted for good = %v", err)
	}
}

func TestNodeDeletionWithComputeContainers(t *testing.T) {
	f := newWSFixture(t, 2)
	w := f.create(t, f.alice, "dev", f.claim(1, f.nodes[0]))
	var inUse *InUseError
	if err := f.s.DeleteNode(f.nodes[0].UUID); !errors.As(err, &inUse) || inUse.Code != "NODE_DELETE_HAS_COMPUTE_CONTAINERS" {
		t.Fatalf("delete = %v", err)
	}
	if _, err := f.s.DeleteNodeLosingComputeContainersAudited(context.Background(), SystemAudit(AuditSourceSeed, "tests.prepare"), f.nodes[0].UUID, false, PlatformProcess); err != nil {
		t.Fatal(err)
	}
	got := f.get(t, w.ID)
	if got.State != proto.ComputeContainerFailed || got.Code != proto.ErrorComputeContainerNodeLost || len(got.Held) != 0 {
		t.Fatalf("after the node went = %+v", got)
	}
	if _, err := f.tenant(DefaultTenantID).StartComputeContainer(w.ID, f.claim(1, f.nodes[0])); !errors.Is(err, ccrow.ErrState) {
		t.Fatalf("start of a lost one = %v", err)
	}
}

// The reads that run per claim, per placement or per sweep use an index.
func TestComputeContainerHotQueryPlans(t *testing.T) {
	f := newWSFixture(t, 1)
	f.create(t, f.alice, "dev", f.claim(1, f.nodes[0]))
	for name, run := range map[string]func() error{
		"fleet claims": func() error { _, err := f.s.CardClaimsByNode(); return err },
		"node claims":  func() error { _, err := f.s.CardClaimsForNode(f.nodes[0].ID); return err },
		"waiting":      func() error { _, err := f.s.WaitingComputeContainersAcrossTenants(); return err },
		"running":      func() error { _, err := f.s.RunningComputeContainersAcrossTenants(); return err },
		"node set":     func() error { _, err := f.s.NodeComputeContainersAcrossTenants(f.nodes[0].ID); return err },
		"owner list": func() error {
			_, _, err := f.tenant(DefaultTenantID).ComputeContainers(ccrow.Filter{UserID: f.alice, Limit: 20})
			return err
		},
		"tenant list": func() error {
			_, _, err := f.tenant(DefaultTenantID).ComputeContainers(ccrow.Filter{Limit: 20})
			return err
		},
		"claim": func() error {
			_, err := f.tenant(DefaultTenantID).CreateComputeContainer(ccrow.ComputeContainer{UserID: f.bob, Name: "w", Image: "x"}, nil, f.waiting(f.claim(1, f.nodes[0])))
			return err
		},
		"keys": func() error { _, err := f.s.SSHLoginsByFingerprintAcrossTenants("SHA256:x"); return err },
	} {
		t.Run(name, func(t *testing.T) {
			var queries []string
			trace := &queryRecorder{Interface: logger.Discard, queries: &queries}
			db, readDB := f.s.db, f.s.readDB
			f.s.db, f.s.readDB = db.Session(&gorm.Session{Logger: trace}), readDB.Session(&gorm.Session{Logger: trace})
			defer func() { f.s.db, f.s.readDB = db, readDB }()
			if err := run(); err != nil {
				t.Fatal(err)
			}
			assertNoTableScans(t, db, name, queries)
		})
	}
}

type queryRecorder struct {
	logger.Interface
	queries *[]string
}

func (r *queryRecorder) Trace(_ context.Context, _ time.Time, fc func() (string, int64), _ error) {
	query, _ := fc()
	*r.queries = append(*r.queries, query)
}
