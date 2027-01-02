package computecontainer_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/computecontainer"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccentry"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// connected are nodes whose agents can do all but what is in lacks, by node.
type connected struct{ lacks map[string]string }

func (n connected) HasCap(node, capability string) bool      { return n.lacks[node] != capability }
func (connected) PushToNode(string, proto.StateUpdate) error { return nil }
func (connected) CallNode(context.Context, string, string, any) (json.RawMessage, error) {
	return nil, errors.New("no calls")
}
func (connected) OpenComputeContainerTunnel(context.Context, string, string, int) (net.Conn, error) {
	return nil, errors.New("no tunnel")
}
func (connected) ImagePullPlan(uint, string, []string) ([]proto.ImagePullCandidate, error) {
	return nil, nil
}

// setSite is three nodes of two cards, a storage they share and one each has
// for itself, and a module with sets.
type setSite struct {
	st            *store.Store
	nodes         []uint
	shared, local uint
	config        computecontainer.Config
	svc           *computecontainer.Service
	sets          *computecontainer.Sets
	alice, bob    computecontainer.Caller
}

func newSetSite(t *testing.T) *setSite {
	t.Helper()
	st, err := store.OpenWith(filepath.Join(t.TempDir(), "s.db"), bus.New(), store.OpenOptions{Audit: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	x := &setSite{st: st}
	create := func(row any) {
		t.Helper()
		if err := st.DB().Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	shared, local := store.Storage{Name: "nas", Type: proto.StorageNFS, Enabled: true, Path: "/nas", AllNodes: true}, store.Storage{Name: "disk", Type: proto.StorageLocal, Enabled: true, Path: "/data", AllNodes: true}
	create(&shared)
	create(&local)
	x.shared, x.local = shared.ID, local.ID
	for i := range 3 {
		uuid := fmt.Sprintf("node-%d", i)
		n, err := st.RegisterNode(uuid, store.HashToken(uuid), uuid)
		if err != nil {
			t.Fatal(err)
		}
		status := proto.NodeStatus{Sys: proto.SysInfo{Hostname: uuid, GPUVendor: "nvidia", CPUCores: 64, MemTotalKB: 256 << 20, RuntimeDriver: "docker", Runtimes: []string{"docker"}}}
		for c := range 2 {
			status.GPUs = append(status.GPUs, proto.GPUInfo{Index: c, UUID: fmt.Sprintf("GPU-%d-%d", i, c), Name: "H200", MemoryTotalBytes: 141 << 30, Vendor: "nvidia", Healthy: true})
		}
		if err := st.UpdateNodeStatus(uuid, status); err != nil {
			t.Fatal(err)
		}
		for _, storage := range []uint{shared.ID, local.ID} {
			create(&store.StorageNodeState{StorageID: storage, NodeID: n.ID, State: proto.StorageStateReady, Writable: true})
		}
		x.nodes = append(x.nodes, n.ID)
	}
	// Every look at the fleet is a new one: the clock leaps past what one serves.
	clock := time.Now()
	x.config = computecontainer.Config{Now: func() time.Time { clock = clock.Add(3 * time.Second); return clock }, Store: st, InTenant: computecontainer.InTenant(st.InTenant), Nodes: connected{},
		ServerPorts: func() []int { return nil }, HostKey: func(id string) (string, error) { return ccentry.ContainerHostKey("master", id) },
		NodeAddresses: func(ids []uint) (map[uint][]string, error) {
			out := map[uint][]string{}
			for _, id := range ids {
				out[id] = []string{fmt.Sprintf("192.0.2.%d", id)}
			}
			return out, nil
		}}
	x.svc = computecontainer.New(x.config)
	x.sets = x.svc.SetsOf("acme")
	x.alice, x.bob = x.caller(t, "alice"), x.caller(t, "bob")
	return x
}

func (x *setSite) caller(t *testing.T, name string) computecontainer.Caller {
	t.Helper()
	u := store.User{TenantID: store.DefaultTenantID, Username: name, PasswordHash: "x", Role: "user"}
	if err := x.st.DB().Create(&u).Error; err != nil {
		t.Fatal(err)
	}
	return computecontainer.Caller{TenantID: 1, UserID: u.ID, Writes: computecontainer.WritesIn(x.st.AuditedComputeContainers(store.SystemAudit(store.AuditSourceSeed, "tests.prepare")).InTenant)}
}

func (x *setSite) orders(nodes ...int) (out []computecontainer.MemberOrder) {
	for pos, n := range nodes {
		out = append(out, computecontainer.MemberOrder{Pos: pos, NodeID: x.nodes[n], Address: fmt.Sprintf("10.0.0.%d", n), Env: []ccrow.Env{{Name: "NODE_RANK", Value: fmt.Sprint(pos)}, {Name: "OWN", Value: "module"}}})
	}
	return out
}

func (x *setSite) create(id string, change func(*dto.ComputeContainerCreateRequest), wait bool, nodes ...int) error {
	req := dto.ComputeContainerCreateRequest{Name: id, Image: "example.com/base:1", Env: map[string]string{"OWN": "user"}}
	if change != nil {
		change(&req)
	}
	return x.sets.Create(context.Background(), x.alice, computecontainer.NewSet{ID: id, Request: req, Orders: x.orders(nodes...), SetLimits: computecontainer.SetLimits{Wait: wait}})
}

func (x *setSite) members(t *testing.T, c computecontainer.Caller, id string) []computecontainer.Member {
	t.Helper()
	sets, err := x.sets.Members(c, id)
	if err != nil {
		t.Fatal(err)
	}
	return sets[id]
}

// body is what node is told of its only compute container.
func (x *setSite) body(t *testing.T, node int) proto.ComputeContainer {
	t.Helper()
	bodies, _, err := x.svc.NodeState(x.nodes[node])
	if err != nil || len(bodies) != 1 {
		t.Fatalf("node %d is told of %d compute containers: %v", node, len(bodies), err)
	}
	return bodies[0]
}

func (x *setSite) report(t *testing.T, node int, state string) {
	t.Helper()
	b := x.body(t, node)
	if err := x.st.ApplyComputeContainerReportAcrossTenants(ccrow.Report{NodeID: x.nodes[node], ID: b.ID, State: state, Generation: b.Generation, Binding: b.Binding, Start: b.Start,
		Container: state != proto.ComputeContainerPrepared}); err != nil {
		t.Fatal(err)
	}
}

func TestAContainerShowsWhatItsPullSays(t *testing.T) {
	x := newSetSite(t)
	if err := x.create("blue", nil, false, 0); err != nil {
		t.Fatal(err)
	}
	b := x.body(t, 0)
	for _, line := range []string{"Waiting", "Verifying Checksum"} {
		if err := x.svc.HandleStatus(x.nodes[0], proto.ComputeContainerStatus{ID: b.ID, State: proto.ComputeContainerPulling, Generation: b.Generation, Binding: b.Binding, Start: b.Start, Message: line}); err != nil {
			t.Fatal(err)
		}
		if m := x.members(t, x.alice, "blue")[0]; m.State != proto.ComputeContainerPulling || m.Message != line || m.Pull == nil {
			t.Errorf("after %q it shows %s, %q, %+v", line, m.State, m.Message, m.Pull)
		}
		if row, err := x.st.GetComputeContainerAcrossTenants(b.ID); err != nil || row.Message != "" {
			t.Errorf("stored is %q, %v", row.Message, err)
		}
	}
}

func onStorage(id uint, name string) func(*dto.ComputeContainerCreateRequest) {
	return func(r *dto.ComputeContainerCreateRequest) {
		r.Volume = &dto.ComputeContainerVolumeRequest{Name: name, StorageID: id}
	}
}

func code(err error) string {
	var product *messages.ProductError
	if errors.As(err, &product) {
		return product.Code()
	}
	return fmt.Sprint(err)
}

func TestTheMembersOfASetStartTogetherAndKnowEachOther(t *testing.T) {
	x := newSetSite(t)
	if err := x.create("train", onStorage(x.shared, "work"), false, 0, 2); err != nil {
		t.Fatal(err)
	}
	first, second := x.body(t, 0), x.body(t, 2)
	for pos, b := range []proto.ComputeContainer{first, second} {
		h := b.HostNetwork
		if h == nil || !b.Prepare || len(h.Peers) != 2 || h.PeerKey == "" || h.PeerKey != first.HostNetwork.PeerKey || len(b.GPUIndexes) != 2 {
			t.Fatalf("member %d is told %+v", pos, b)
		}
		if want := []string{"10.0.0.0", "10.0.0.2"}[pos]; h.Address != want || h.Peers[pos].Address != want || h.Peers[pos].Name != fmt.Sprint("node-", pos) || !strings.HasPrefix(h.Peers[pos].HostKey, "ssh-ed25519 ") {
			t.Errorf("member %d is at %q among %+v", pos, h.Address, h.Peers)
		}
		if b.Env["NODE_RANK"] != fmt.Sprint(pos) || b.Env["OWN"] != "user" {
			t.Errorf("member %d has the environment %v", pos, b.Env)
		}
		// The one volume is the first member's, and the others mount it too.
		if len(b.Mounts) != 1 || b.Mounts[0].Rel != first.Mounts[0].Rel || b.Mounts[0].Format != proto.ComputeContainerVolumeDirectory {
			t.Errorf("member %d mounts %+v", pos, b.Mounts)
		}
	}
	x.report(t, 0, proto.ComputeContainerPrepared)
	if !x.body(t, 0).Prepare {
		t.Error("the first member starts without the second")
	}
	x.report(t, 2, proto.ComputeContainerPrepared)
	if x.body(t, 0).Prepare || x.body(t, 2).Prepare {
		t.Error("the members still wait though all are ready")
	}
	_, network, err := x.svc.NodeState(x.nodes[1])
	if env := x.members(t, x.alice, "train")[1].Env; !slices.Equal(env, []ccrow.Env{{Name: "NODE_RANK", Value: "1"}, {Name: "OWN", Value: "user"}}) {
		t.Errorf("the module sees the environment %v", env)
	}
	if want := []string{fmt.Sprint("192.0.2.", x.nodes[0]), fmt.Sprint("192.0.2.", x.nodes[2])}; err != nil || !slices.Equal(network.Machines, want) {
		t.Errorf("node 1 keeps its compute containers from %v, want %v (%v)", network.Machines, want, err)
	}
}

func TestASetBelongsToItsModule(t *testing.T) {
	x := newSetSite(t)
	if err := x.create("train", nil, false, 0, 1); err != nil {
		t.Fatal(err)
	}
	if list, total, err := x.svc.List(x.alice, computecontainer.ListQuery{Limit: 10}); err != nil || total != 0 || len(list) != 0 {
		t.Errorf("the site's own list has %d of them, %v", total, err)
	}
	members := x.members(t, x.alice, "train")
	if len(members) != 2 || members[1].Pos != 1 || members[1].NodeID != x.nodes[1] || !members[1].NodeOnline || members[1].Name != "train-1" {
		t.Fatalf("the module sees %+v", members)
	}
	if got := x.members(t, x.bob, "train"); len(got) != 0 {
		t.Errorf("another user sees %d members", len(got))
	}
	if err := x.sets.Stop(x.bob, "train"); code(err) != messages.ErrorComputeContainerNotFound {
		t.Errorf("another user stops it: %v", err)
	}
	id := members[0].ID
	for _, a := range []computecontainer.Action{computecontainer.ActionStop, computecontainer.ActionDelete, computecontainer.ActionRestart} {
		if slices.Contains(members[0].Actions, string(a)) {
			t.Errorf("a member alone can %s", a)
		}
	}
	if _, err := x.svc.Allow(x.alice, id, computecontainer.ActionStop); err == nil {
		t.Error("a member alone can be stopped")
	}
	// A build without the module lists them and can end them.
	without := computecontainer.New(x.config)
	if _, total, err := without.List(x.alice, computecontainer.ListQuery{Limit: 10}); err != nil || total != 2 {
		t.Errorf("without the module %d are listed, %v", total, err)
	}
	if _, err := without.Allow(x.alice, id, computecontainer.ActionStop); err != nil {
		t.Errorf("without the module: %v", err)
	}
}

func TestASetWaitsUntilItsModuleClaims(t *testing.T) {
	x := newSetSite(t)
	ctx := t.Context()
	if err := x.create("first", nil, false, 0, 1); err != nil {
		t.Fatal(err)
	}
	var busy *ccrow.BusyError
	if err := x.create("second", nil, false, 1, 2); !errors.As(err, &busy) {
		t.Fatalf("a set on a taken node: %v", err)
	}
	if err := x.create("second", nil, true, 1, 2); err != nil {
		t.Fatal(err)
	}
	machines, err := x.sets.Machines(ctx, x.alice, dto.ComputeContainerCreateRequest{Image: "example.com/base:1"})
	if err != nil || len(machines) != 3 {
		t.Fatalf("%d machines, %v", len(machines), err)
	}
	for i, want := range []struct {
		free bool
		kept string
	}{{false, ""}, {false, "second"}, {true, "second"}} {
		m := machines[slices.IndexFunc(machines, func(m computecontainer.Machine) bool { return m.ID == x.nodes[i] })]
		if m.Free != want.free || m.KeptFor != want.kept || m.Cards != 2 || m.Model != "H200" || m.Refused != "" || m.MemoryBytes == 0 {
			t.Errorf("machine %d is %+v", i, m)
		}
	}
	if err := x.sets.Claim(ctx, "second", x.orders(1, 2), computecontainer.SetLimits{}); !errors.As(err, &busy) {
		t.Errorf("claimed while the first runs: %v", err)
	}
	if err := x.sets.Stop(x.alice, "first"); err != nil {
		t.Fatal(err)
	}
	x.report(t, 0, proto.ComputeContainerStopped)
	x.report(t, 1, proto.ComputeContainerStopped)
	if err := x.sets.Claim(ctx, "second", x.orders(1, 2), computecontainer.SetLimits{}); err != nil {
		t.Fatal(err)
	}
	for _, m := range x.members(t, x.alice, "second") {
		if m.State != proto.ComputeContainerPending {
			t.Errorf("member %d is %s", m.Pos, m.State)
		}
	}
	if err := x.sets.Start(ctx, x.alice, "first", x.orders(0, 1), computecontainer.SetLimits{}); !errors.As(err, &busy) {
		t.Errorf("the first starts again beside it: %v", err)
	}
	if err := x.sets.Keep(x.alice, "second", 1); err != nil {
		t.Error(err)
	}
	if m := x.members(t, x.alice, "second"); m[1].KeepUntil == nil || time.Until(*m[1].KeepUntil) < 50*time.Minute {
		t.Errorf("kept until %v", m[1].KeepUntil)
	}
}

type cardUse map[string]map[int]float64

func (u cardUse) GPUPercent(context.Context, time.Time) (map[string]map[int]float64, error) {
	return u, nil
}

func TestAModuleReadsItsSets(t *testing.T) {
	x := newSetSite(t)
	if err := x.create("first", nil, false, 0, 1); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"b-waits", "a-waits"} {
		if err := x.create(id, nil, true, 1, 2); err != nil {
			t.Fatal(err)
		}
	}
	if ids, err := x.sets.IDs(); err != nil || !slices.Equal(ids, []string{"a-waits", "b-waits", "first"}) {
		t.Errorf("sets %v, %v", ids, err)
	}
	if ids, err := x.sets.Waiting(); err != nil || !slices.Equal(ids, []string{"b-waits", "a-waits"}) {
		t.Errorf("waiting %v, %v", ids, err)
	}
	for id, want := range map[string]int{"b-waits": 0, "a-waits": 1} {
		for _, m := range x.members(t, x.alice, id) {
			if m.QueueAhead == nil || *m.QueueAhead != want {
				t.Errorf("%s has %v requests ahead, want %d", m.Name, m.QueueAhead, want)
			}
		}
	}
	other := x.svc.SetsOf("other")
	if ids, err := other.IDs(); err != nil || len(ids) != 0 {
		t.Errorf("another module's sets %v, %v", ids, err)
	}
	if ids, err := other.Waiting(); err != nil || len(ids) != 0 {
		t.Errorf("another module's waiting sets %v, %v", ids, err)
	}
	members := x.members(t, x.alice, "first")
	x.config.Metrics = cardUse{members[0].NodeUUID: {0: 90, 1: 70}}
	got, err := computecontainer.New(x.config).SetsOf("acme").GPUPercent(t.Context(), members)
	if err != nil || len(got) != 1 || got[members[0].ID] != 80 {
		t.Errorf("use %v, %v", got, err)
	}
}

func TestAMemberMovesToAnotherNode(t *testing.T) {
	x := newSetSite(t)
	if err := x.create("train", onStorage(x.local, "work"), false, 0, 1); err != nil {
		t.Fatal(err)
	}
	before := x.members(t, x.alice, "train")
	if before[0].Volume == nil || before[1].Volume == nil || before[0].Volume.Name != "work-0" || before[1].Volume.Name != "work-1" {
		t.Fatalf("each member should have a volume of its own: %+v, %+v", before[0].Volume, before[1].Volume)
	}
	order := x.orders(0, 2)[1]
	if err := x.sets.Replace(t.Context(), x.alice, "train", order, nil, 0); err != nil {
		t.Fatal(err)
	}
	after := x.members(t, x.alice, "train")
	if len(after) != 2 || after[0].ID != before[0].ID || after[1].ID == before[1].ID || after[1].NodeID != x.nodes[2] || after[1].Name != "train-1" || after[1].Address != "10.0.0.2" {
		t.Fatalf("after the move: %+v", after)
	}
	if v := after[1].Volume; v == nil || v.ID == before[1].Volume.ID || v.Name != "work-1-2" {
		t.Errorf("the new member's volume is %+v", v)
	}
	if list, err := x.st.InTenant(store.DefaultTenantID).ComputeContainerVolumes(x.alice.UserID); err != nil || len(list) != 3 {
		t.Errorf("%d volumes, %v: the old node's has to stay", len(list), err)
	}
	if err := x.sets.Replace(t.Context(), x.alice, "train", x.orders(0, 0)[1], nil, 0); err == nil {
		t.Error("a member moved to another member's node")
	}
}

func TestASetIsRefused(t *testing.T) {
	x := newSetSite(t)
	x.config.Nodes = connected{lacks: map[string]string{"node-1": proto.CapHostNetworkComputeContainers}}
	x.svc = computecontainer.New(x.config)
	x.sets = x.svc.SetsOf("acme")
	hard := true
	for name, tc := range map[string]struct {
		change func(*dto.ComputeContainerCreateRequest)
		nodes  []int
		want   string
	}{
		"on a node with an old agent": {nil, []int{0, 1}, messages.ErrorComputeContainerNoNode},
		"on one node twice":           {nil, []int{0, 0}, messages.ErrorComputeContainerNotFound},
		"without nodes":               {nil, nil, messages.ErrorComputeContainerRequestInvalid},
		"on one disk for all": {func(r *dto.ComputeContainerCreateRequest) {
			r.Volume = &dto.ComputeContainerVolumeRequest{Name: "work", StorageID: x.shared, HardLimit: &hard}
		}, []int{0, 2}, messages.ErrorComputeContainerRequestInvalid},
		"privileged for a user": {func(r *dto.ComputeContainerCreateRequest) { r.Privileged = true }, []int{0, 2}, messages.ErrorComputeContainerPrivilegedAdminOnly},
	} {
		if err := x.create("train", tc.change, false, tc.nodes...); code(err) != tc.want {
			t.Errorf("%s: %s, want %s", name, code(err), tc.want)
		}
	}
	if got := x.members(t, x.alice, "train"); len(got) != 0 {
		t.Errorf("refused sets left %d members", len(got))
	}
}

func TestASetIsRestartedAndDeletedAsOne(t *testing.T) {
	x := newSetSite(t)
	if err := x.create("train", nil, false, 0, 1); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(computecontainer.Caller, string) error{x.sets.Restart, x.sets.Delete} {
		if err := change(x.bob, "train"); code(err) != messages.ErrorComputeContainerNotFound {
			t.Errorf("another user: %v", err)
		}
	}
	for _, state := range []string{proto.ComputeContainerPrepared, proto.ComputeContainerRunning} {
		x.report(t, 0, state)
		x.report(t, 1, state)
	}
	start := x.body(t, 0).Start
	if err := x.sets.Restart(x.alice, "train"); err != nil {
		t.Fatal(err)
	}
	if a, b := x.body(t, 0).Start, x.body(t, 1).Start; a == start || a != b {
		t.Errorf("the starts are %d and %d, before %d", a, b, start)
	}
	// Its container is on one node: no other can start it.
	if err := x.sets.Stop(x.alice, "train"); err != nil {
		t.Fatal(err)
	}
	x.report(t, 0, proto.ComputeContainerStopped)
	x.report(t, 1, proto.ComputeContainerStopped)
	if err := x.sets.Start(t.Context(), x.alice, "train", x.orders(0, 2), computecontainer.SetLimits{Wait: true}); code(err) != messages.ErrorComputeContainerNoNode {
		t.Errorf("started on another node: %v", err)
	}
	machines, err := x.sets.MachinesFor(t.Context(), "train")
	if err != nil || len(machines) != 3 || !machines[0].Free {
		t.Errorf("the machines for it: %+v, %v", machines, err)
	}
	if _, err := x.svc.SetsOf("other").MachinesFor(t.Context(), "train"); code(err) != messages.ErrorComputeContainerNotFound {
		t.Errorf("another module: %v", err)
	}
	if err := x.sets.Delete(x.alice, "train"); err != nil {
		t.Fatal(err)
	}
	for _, m := range x.members(t, x.alice, "train") {
		if m.State != proto.ComputeContainerDeleting {
			t.Errorf("member %d is %s", m.Pos, m.State)
		}
	}
}

func TestASetStopsAsOneByTheClock(t *testing.T) {
	x := newSetSite(t)
	now := time.Now()
	x.config.Now = func() time.Time { return now }
	use := cardUse{"node-0": {0: 0, 1: 0}, "node-1": {0: 90, 1: 90}}
	x.config.Metrics = use
	x.svc = computecontainer.New(x.config)
	x.sets = x.svc.SetsOf("acme")
	policy := x.st.ComputeContainerPolicy()
	policy.IdleHours, policy.WaitHours = 2, 5
	if err := x.st.AuditedComputeContainers(store.SystemAudit(store.AuditSourceSeed, "tests.prepare")).SetComputeContainerPolicy(policy); err != nil {
		t.Fatal(err)
	}
	if err := x.create("train", nil, false, 0, 1); err != nil {
		t.Fatal(err)
	}
	if err := x.create("waits", nil, true, 1, 2); err != nil {
		t.Fatal(err)
	}
	for _, state := range []string{proto.ComputeContainerPrepared, proto.ComputeContainerRunning} {
		x.report(t, 0, state)
		x.report(t, 1, state)
	}
	idleCPU := 0.0
	for node := range 2 {
		b := x.body(t, node)
		if err := x.svc.HandleStatus(x.nodes[node], proto.ComputeContainerStatus{ID: b.ID, State: proto.ComputeContainerRunning, Generation: b.Generation, Binding: b.Binding, Start: b.Start, Container: true, CPUPercent: &idleCPU}); err != nil {
			t.Fatal(err)
		}
	}
	pass := func(want, id, why string) {
		t.Helper()
		x.svc.SweepIdle(t.Context())
		x.svc.ClaimWaiting(t.Context())
		for _, m := range x.members(t, x.alice, id) {
			if m.State != want || m.Code != why {
				t.Errorf("member %d of %s is %s %s, want %s %s", m.Pos, id, m.State, m.Code, want, why)
			}
		}
	}
	pass(proto.ComputeContainerRunning, "train", "")
	now = now.Add(3 * time.Hour)
	pass(proto.ComputeContainerRunning, "train", "") // one is idle, the other works
	pass(proto.ComputeContainerWaiting, "waits", "")
	use["node-1"][0], use["node-1"][1] = 0, 0
	pass(proto.ComputeContainerRunning, "train", "")
	now = now.Add(3 * time.Hour)
	pass(proto.ComputeContainerStopping, "train", proto.ErrorComputeContainerIdle)
	pass(proto.ComputeContainerStopped, "waits", proto.ErrorComputeContainerWaitTimeout)
}

// Every node that connects is told the machines of sets: their addresses are not
// read for each.
func TestTheMachinesOfSetsAreReadOnceForAllNodes(t *testing.T) {
	x := newSetSite(t)
	reads, look := 0, x.config.NodeAddresses
	now := time.Now()
	x.config.Now = func() time.Time { return now }
	x.config.NodeAddresses = func(ids []uint) (map[uint][]string, error) { reads++; return look(ids) }
	x.svc = computecontainer.New(x.config)
	x.sets = x.svc.SetsOf("acme")
	if err := x.create("train", nil, false, 0, 1); err != nil {
		t.Fatal(err)
	}
	told := func() int {
		t.Helper()
		_, network, err := x.svc.NodeState(x.nodes[2])
		if err != nil {
			t.Fatal(err)
		}
		return len(network.Machines)
	}
	for range 5 {
		if told() != 2 {
			t.Fatal("the machines are not told")
		}
	}
	if reads != 1 {
		t.Errorf("read %d times for five nodes", reads)
	}
	if err := x.create("more", nil, false, 2); err != nil {
		t.Fatal(err)
	}
	if got := told(); got != 3 {
		t.Errorf("with one more: %d", got)
	}
	reads = 0
	now = now.Add(time.Hour)
	if told(); reads == 0 {
		t.Error("addresses are never read again")
	}
}

// One that failed may wait for its node while the others work.
func TestAMemberThatWaitsInVainDoesNotStopTheOthers(t *testing.T) {
	x := newSetSite(t)
	now := time.Now()
	x.config.Now = func() time.Time { return now }
	x.svc = computecontainer.New(x.config)
	x.sets = x.svc.SetsOf("acme")
	if err := x.create("train", nil, false, 0, 1); err != nil {
		t.Fatal(err)
	}
	for _, state := range []string{proto.ComputeContainerPrepared, proto.ComputeContainerRunning} {
		x.report(t, 0, state)
		x.report(t, 1, state)
	}
	past := now.Add(-time.Minute)
	if err := x.st.DB().Model(&store.ComputeContainer{}).Where("set_id = ? AND set_pos = 1", "train").
		Updates(map[string]any{"state": proto.ComputeContainerWaiting, "wait_deadline": past}).Error; err != nil {
		t.Fatal(err)
	}
	x.svc.ClaimWaiting(t.Context())
	got := x.members(t, x.alice, "train")
	if got[0].State != proto.ComputeContainerRunning || got[1].State != proto.ComputeContainerStopped || got[1].Code != proto.ErrorComputeContainerWaitTimeout {
		t.Errorf("the members are %s and %s %s", got[0].State, got[1].State, got[1].Code)
	}
}
