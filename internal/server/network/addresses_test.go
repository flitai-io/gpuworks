package network

import (
	"slices"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func TestAddressesAreAllANodeReported(t *testing.T) {
	st := newStore(t)
	node := &store.Node{UUID: "a", Name: "a"}
	if err := st.DB().Create(node).Error; err != nil {
		t.Fatal(err)
	}
	reportInventory(t, st, "a", proto.NetInventory{Interfaces: []proto.NetInterface{
		{Name: "eth0", Addrs: []string{"10.0.0.7/24", "fe80::1/64"}}, {Name: "ib0", Addrs: []string{"10.20.0.7/16", "fd00::7/64"}}}})
	got, err := New(st, StoreCatalog{Store: st}).Addresses([]uint{node.ID, 99})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"10.0.0.7", "10.20.0.7", "fd00::7"}; !slices.Equal(got[node.ID], want) || len(got) != 1 {
		t.Errorf("addresses %v, want %v", got, want)
	}
}
