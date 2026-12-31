package computecontainer

import (
	"errors"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// A node whose storage is down to the reserve is refused last: whatever else
// is wrong with a node is said first.
func TestANodeWithAFullStorageTakesNoDataVolume(t *testing.T) {
	want := ccrow.Want{Vendor: "nvidia", Model: "H200", Count: 1}
	files := Files{Room: func(id uint) bool { return id == 2 }}
	got, refused, free := Candidates(open(), []Node{node(1, 1, 1), node(2, 1, 1), node(3, 0, 0)}, want, files, nil)
	if len(got) != 1 || got[0].NodeID != 2 || !free || refused[1] != NodeStorageFull || refused[3] != NodeCards {
		t.Fatalf("candidates %+v, refused %v, free %v", got, refused, free)
	}
}

// roomFleet is storage 9, ready on nodes 1 and 2.
type roomFleet struct {
	Store
	rooms map[uint]int64
	ready map[uint]bool
	err   error
}

func (f roomFleet) StorageRoomByNode(uint) (map[uint]int64, error) { return f.rooms, f.err }
func (f roomFleet) StorageReadyNodes(uint) (map[uint]bool, error)  { return f.ready, nil }
func (f roomFleet) StorageNames([]uint) (map[uint]ccrow.StorageName, error) {
	return map[uint]ccrow.StorageName{9: {Name: "nfs"}}, nil
}

func TestAVolumeGrowsWhereItsStorageHasRoom(t *testing.T) {
	both := map[uint]bool{1: true, 2: true}
	for name, c := range map[string]struct {
		node    uint
		rooms   map[uint]int64
		ready   map[uint]bool
		refused bool
	}{
		"room":                           {1, map[uint]int64{1: 0}, both, false},
		"below the reserve":              {1, map[uint]int64{1: -1, 2: 5}, both, true},
		"not measured":                   {1, map[uint]int64{2: -1}, both, false},
		"on no node, and one has room":   {0, map[uint]int64{1: -1, 2: 5}, both, false},
		"on no node, and none has room":  {0, map[uint]int64{1: -1, 2: -1}, both, true},
		"on no node, and ready on none":  {0, map[uint]int64{1: -1}, nil, false},
		"on no node, and the other away": {0, map[uint]int64{1: -1, 2: 5}, map[uint]bool{1: true}, true},
	} {
		s := New(Config{Store: roomFleet{rooms: c.rooms, ready: c.ready}})
		err := s.mayGrow(ccrow.Volume{StorageID: 9, NodeID: c.node})
		var refusal *messages.ProductError
		if errors.As(err, &refusal) != c.refused || (err != nil) != c.refused {
			t.Errorf("%s: %v", name, err)
		}
		if refusal != nil && (refusal.Code() != messages.ErrorComputeContainerStorageFull || refusal.Params()["storage"] != "nfs") {
			t.Errorf("%s: %+v", name, refusal)
		}
	}
	broken := errors.New("the database is away")
	if err := New(Config{Store: roomFleet{err: broken}}).mayGrow(ccrow.Volume{StorageID: 9}); !errors.Is(err, broken) {
		t.Errorf("a failed read = %v", err)
	}
}

// A move needs room for the copy too, and a start only what is left.
func TestRoomForACopy(t *testing.T) {
	s := New(Config{Store: roomFleet{rooms: map[uint]int64{1: 10, 2: 5}}})
	for bytes, want := range map[int64][2]bool{0: {true, true}, 6: {true, false}, 11: {false, false}} {
		room, err := s.roomFor(9, bytes)
		if err != nil || room(1) != want[0] || room(2) != want[1] || !room(3) {
			t.Errorf("%d bytes: %v %v %v, %v", bytes, room(1), room(2), room(3), err)
		}
	}
}
