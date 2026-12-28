package computecontainer

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
)

// volumeFleet is volumes on nodes a (1) and b (2, away), a shared storage 9
// that a has, and a local storage 1; a method the test does not expect panics
// on the nil interface.
type volumeFleet struct {
	Store
	TenantStore
	Nodes
	volumes []ccrow.Volume
	answer  string
	callErr error

	mu      sync.Mutex
	calls   []proto.ComputeContainerVolumeFilesParams
	settled []string
	removed []string
}

func (f *volumeFleet) PurgeDueComputeContainerVolumesAcrossTenants(time.Time) error { return nil }
func (f *volumeFleet) UnsettledComputeContainerVolumesAcrossTenants() ([]ccrow.Volume, error) {
	return f.volumes, nil
}
func (f *volumeFleet) StorageNames([]uint) (map[uint]ccrow.StorageName, error) {
	return map[uint]ccrow.StorageName{1: {Name: "disk"}, 9: {Name: "nfs", Shared: true}}, nil
}
func (f *volumeFleet) StorageReadyNodes(uint) (map[uint]bool, error) {
	return map[uint]bool{1: true, 2: true}, nil
}
func (f *volumeFleet) ComputeContainerNodeNames([]uint) (map[uint]ccrow.NodeName, error) {
	return map[uint]ccrow.NodeName{1: {UUID: "a"}, 2: {UUID: "b"}}, nil
}
func (f *volumeFleet) HasCap(node, _ string) bool { return node == "a" }
func (f *volumeFleet) CallNode(_ context.Context, node, method string, params any) (json.RawMessage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if node != "a" || method != proto.RPCComputeContainerVolumeFiles {
		return nil, errors.New("unexpected call")
	}
	f.calls = append(f.calls, params.(proto.ComputeContainerVolumeFilesParams))
	return json.RawMessage(f.answer), f.callErr
}
func (f *volumeFleet) SettleComputeContainerVolume(id string, state ccrow.VolumeState) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.settled = append(f.settled, id+" "+string(state))
	return nil
}
func (f *volumeFleet) RemoveComputeContainerVolume(id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.removed = append(f.removed, id)
	return nil
}

func (f *volumeFleet) pass(t *testing.T) {
	t.Helper()
	f.calls, f.settled, f.removed = nil, nil, nil
	s := New(Config{Store: f, InTenant: func(uint) TenantStore { return f }, Nodes: f})
	if err := s.settleVolumes(t.Context()); err != nil {
		t.Fatal(err)
	}
	slices.Sort(f.settled)
	slices.Sort(f.removed)
}

func TestVolumeFilesFollowTheirState(t *testing.T) {
	f := &volumeFleet{answer: `{"done":true}`, volumes: []ccrow.Volume{
		{ID: "trash", StorageID: 1, NodeID: 1, State: ccrow.VolumeTrashing},
		{ID: "back", StorageID: 9, State: ccrow.VolumeRestoring},
		{ID: "erase", StorageID: 1, NodeID: 1, State: ccrow.VolumeDeleting},
		{ID: "away", StorageID: 1, NodeID: 2, State: ccrow.VolumeDeleting},
		{ID: "unused", StorageID: 1, State: ccrow.VolumeDeleting},
		{ID: "lost", StorageID: 1, NodeID: 7, State: ccrow.VolumeDeleting},
	}}
	f.pass(t)
	if want := []proto.ComputeContainerVolumeFilesParams{
		{StorageID: 1, VolumeID: "trash", Want: proto.ComputeContainerVolumeInTrash},
		{StorageID: 9, VolumeID: "back", Want: proto.ComputeContainerVolumeInPlace},
		{StorageID: 1, VolumeID: "erase", Want: proto.ComputeContainerVolumeErased},
	}; !slices.Equal(f.calls, want) {
		t.Errorf("calls = %+v", f.calls)
	}
	if want := []string{"back restoring", "trash trashing"}; !slices.Equal(f.settled, want) {
		t.Errorf("settled = %v", f.settled)
	}
	// Nothing was ever written for an unused one, a lost one went with its
	// node; one whose node is only away stays.
	if want := []string{"erase", "lost", "unused"}; !slices.Equal(f.removed, want) {
		t.Errorf("removed = %v", f.removed)
	}
}

// A row outlives its files: nothing is noted before the node says done.
func TestAVolumeStaysUntilItsNodeIsDone(t *testing.T) {
	for name, f := range map[string]*volumeFleet{
		"still erasing": {answer: `{"done":false}`},
		"failed":        {callErr: errors.New("the storage does not answer")},
		"no answer":     {answer: `"?"`},
	} {
		f.volumes = []ccrow.Volume{{ID: "a", StorageID: 1, NodeID: 1, State: ccrow.VolumeDeleting}, {ID: "b", StorageID: 1, NodeID: 1, State: ccrow.VolumeTrashing}}
		f.pass(t)
		if len(f.calls) != 2 || len(f.settled)+len(f.removed) != 0 {
			t.Errorf("%s: calls %v, settled %v, removed %v", name, f.calls, f.settled, f.removed)
		}
	}
}
