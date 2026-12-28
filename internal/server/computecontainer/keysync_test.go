package computecontainer

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
	"gpuworks.ai/gpuworks/internal/server/sshkeys"
)

// keyFleet is two tenants' containers on three nodes; a method the test does
// not expect panics on the nil interface.
type keyFleet struct {
	Store
	TenantStore
	Nodes
	rows   []ccrow.ComputeContainer
	admins map[uint][]sshkeys.Key
	away   string
	denied []string
	told   map[string]*proto.ComputeContainerNetwork
	pushes map[string][]proto.ComputeContainer
	count  int
}

func (f *keyFleet) AdministratorSSHKeysAcrossTenants() (map[uint][]sshkeys.Key, error) {
	return f.admins, nil
}
func (f *keyFleet) RunningComputeContainersAcrossTenants() ([]ccrow.ComputeContainer, error) {
	return slices.Clone(f.rows), nil
}
func (f *keyFleet) ComputeContainerPolicy() ccrow.Policy                   { return ccrow.Policy{DenyNetworks: f.denied} }
func (f *keyFleet) ComputeContainerSharedDirs() ([]ccrow.SharedDir, error) { return nil, nil }
func (f *keyFleet) HasCap(node, _ string) bool                             { return node != f.away }
func (f *keyFleet) CallNode(context.Context, string, string, any) (json.RawMessage, error) {
	panic("not expected")
}
func (f *keyFleet) ComputeContainerNodeNames(ids []uint) (map[uint]ccrow.NodeName, error) {
	out := map[uint]ccrow.NodeName{}
	for _, id := range ids {
		out[id] = ccrow.NodeName{UUID: string(rune('a' + id)), Name: "node"}
	}
	return out, nil
}
func (f *keyFleet) NodeComputeContainersAcrossTenants(node uint) (ccrow.NodeSet, error) {
	set := ccrow.NodeSet{}
	for _, cc := range f.rows {
		if cc.NodeID == node {
			set.ComputeContainers = append(set.ComputeContainers, cc)
		}
	}
	return set, nil
}
func (f *keyFleet) ComputeContainers(q ccrow.Filter) ([]ccrow.ComputeContainer, int64, error) {
	var out []ccrow.ComputeContainer
	for _, cc := range f.rows {
		if cc.UserID == q.UserID {
			out = append(out, cc)
		}
	}
	return out, int64(len(out)), nil
}
func (f *keyFleet) PushToNode(node string, u proto.StateUpdate) error {
	if u.ComputeContainerNetwork != nil {
		f.told[node] = u.ComputeContainerNetwork
		return nil
	}
	f.pushes[node] = u.ComputeContainers
	f.count++
	return nil
}

func (f *keyFleet) ComputeContainerNodes(context.Context) ([]ccrow.Node, error) {
	return []ccrow.Node{{ID: 1, UUID: "b"}, {ID: 2, UUID: "c"}, {ID: 3, UUID: "d"}}, nil
}

func (f *keyFleet) sent() []string {
	out := make([]string, 0, len(f.pushes))
	for node := range f.pushes {
		out = append(out, node)
	}
	slices.Sort(out)
	if f.count != len(out) {
		out = append(out, "a node was sent to twice")
	}
	f.pushes, f.count = map[string][]proto.ComputeContainer{}, 0
	return out
}

func newKeyFleet() (*keyFleet, *Service) {
	row := func(id string, tenant, user, node uint) ccrow.ComputeContainer {
		return ccrow.ComputeContainer{ID: id, TenantID: tenant, UserID: user, NodeID: node, Created: true,
			State: proto.ComputeContainerRunning, Desired: proto.ComputeContainerDesiredRunning}
	}
	f := &keyFleet{told: map[string]*proto.ComputeContainerNetwork{}, pushes: map[string][]proto.ComputeContainer{}, admins: map[uint][]sshkeys.Key{siteWide: {{PublicKey: "root"}}}, rows: []ccrow.ComputeContainer{
		row("cc-000000000001", 1, 10, 1), row("cc-000000000002", 1, 10, 1), row("cc-000000000003", 1, 11, 2), row("cc-000000000004", 2, 20, 3),
	}}
	return f, New(Config{Store: f, InTenant: func(uint) TenantStore { return f }, Nodes: f, ServerPorts: func() []int { return nil }})
}

func TestAnAccountsNewKeysReachTheNodesOfItsContainersOnce(t *testing.T) {
	f, s := newKeyFleet()
	s.userChanged(t.Context(), 1, 10)
	if len(f.pushes["b"]) != 2 {
		t.Errorf("node b got %d containers, want both of the account", len(f.pushes["b"]))
	}
	if got := f.sent(); !slices.Equal(got, []string{"b"}) {
		t.Errorf("sent to %v, want b alone", got)
	}
}

func TestChangedAdministratorKeysReachTheContainersTheyOpen(t *testing.T) {
	f, s := newKeyFleet()
	var k keySync
	look := func() []string { s.administratorsChanged(t.Context(), &k); return f.sent() }
	if got := look(); len(got) != 0 {
		t.Errorf("the first look sent to %v", got)
	}
	if got := look(); len(got) != 0 {
		t.Errorf("nothing changed, sent to %v", got)
	}
	f.admins = map[uint][]sshkeys.Key{siteWide: {{PublicKey: "root"}}, 2: {{PublicKey: "tenant"}}}
	if got := look(); !slices.Equal(got, []string{"d"}) {
		t.Errorf("a tenant administrator's key went to %v, want the tenant's node d", got)
	}
	f.admins = map[uint][]sshkeys.Key{2: {{PublicKey: "tenant"}}}
	f.away = "c"
	s.administratorsChanged(t.Context(), &k)
	if keys := f.pushes["d"][0].Access.AuthorizedKeys; !slices.Equal(keys, []string{"tenant"}) {
		t.Errorf("a removed site administrator's key is still sent: %v", keys)
	}
	if got := f.sent(); !slices.Equal(got, []string{"b", "d"}) {
		t.Errorf("a site administrator's removal went to %v, want every connected node", got)
	}
}

func TestChangedDeniedNetworksReachEveryConnectedNode(t *testing.T) {
	f, s := newKeyFleet()
	f.away = "c"
	var told []string
	s.networksChanged(t.Context(), &told)
	s.networksChanged(t.Context(), &told)
	if len(f.told) != 0 {
		t.Fatalf("nothing changed, %d nodes were told", len(f.told))
	}
	for _, denied := range [][]string{{"10.0.0.0/8"}, {}} {
		clear(f.told)
		f.denied = denied
		s.networksChanged(t.Context(), &told)
		if len(f.told) != 2 || f.told["b"] == nil || f.told["d"] == nil {
			t.Fatalf("denying %v was told to %d nodes, want b and d", denied, len(f.told))
		}
		if got := f.told["b"].Deny; !slices.Equal(got, denied) {
			t.Errorf("node b is told to deny %v, want %v", got, denied)
		}
	}
}
