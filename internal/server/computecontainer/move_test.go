package computecontainer

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// moveFleet is cc-new on node b, which takes the files of cc-old on node a; a
// method the test does not expect panics on the nil interface.
type moveFleet struct {
	room map[uint]int64
	Store
	TenantStore
	Nodes
	Metrics

	old, moved ccrow.ComputeContainer
	savedAt    time.Time // when the source has the image; zero for never
	imageOn    []uint
	closed     bool // the site took the target out since the move was asked for
	away       string
	imageErr   error
	volumeErr  error
	givenUp    bool // the owner deletes it while the image is copied
	cutAt      string

	steps []string
}

func (f *moveFleet) did(step string) { f.steps = append(f.steps, step) }

func (f *moveFleet) MovingComputeContainersAcrossTenants() ([]ccrow.ComputeContainer, error) {
	if f.moved.State != proto.ComputeContainerMoving {
		return nil, nil
	}
	return []ccrow.ComputeContainer{f.moved}, nil
}
func (f *moveFleet) ComputeContainer(id string) (ccrow.ComputeContainer, error) {
	switch {
	case id == f.old.ID:
		return f.old, nil
	case id == f.moved.ID && !(f.givenUp && slices.Contains(f.steps, "copy image a b")):
		return f.moved, nil
	}
	return ccrow.ComputeContainer{}, ccrow.ErrNotFound
}
func (f *moveFleet) SavedImageInRegistry(string) (string, error) { return "", nil }

func (f *moveFleet) SavedImages(uint) ([]ccrow.SavedImage, error) {
	if f.savedAt.IsZero() || time.Now().Before(f.savedAt) {
		return nil, nil
	}
	f.old.Snapshot.State = proto.ComputeContainerSnapshotSucceeded
	return []ccrow.SavedImage{{ID: 7, Ref: "other"}, {ID: 8, Ref: f.moved.Image, SizeBytes: 50, NodeIDs: f.imageOn}}, nil
}
func (f *moveFleet) ComputeContainerVolume(id string) (ccrow.Volume, error) {
	return ccrow.Volume{ID: id, StorageID: 1, Format: proto.ComputeContainerVolumeDisk, LimitBytes: 1 << 30, NodeID: map[string]uint{"vol-old": 1, "vol-new": 2}[id]}, nil
}
func (f *moveFleet) ComputeContainerNodeNames([]uint) (map[uint]ccrow.NodeName, error) {
	return map[uint]ccrow.NodeName{1: {UUID: "a"}, 2: {UUID: "b"}}, nil
}
func (f *moveFleet) HasCap(node, _ string) bool { return node != f.away }
func (f *moveFleet) CallNode(_ context.Context, node, method string, params any) (json.RawMessage, error) {
	p := params.(proto.ComputeContainerVolumeFilesParams)
	f.did("erase " + node + " " + p.VolumeID)
	if method != proto.RPCComputeContainerVolumeFiles || p.Want != proto.ComputeContainerVolumeErased {
		return nil, errors.New("unexpected call")
	}
	erased := slices.Contains(f.steps[:len(f.steps)-1], f.steps[len(f.steps)-1]) // the second time
	return json.Marshal(proto.ComputeContainerVolumeFilesResult{Done: erased})
}
func (f *moveFleet) CopyImage(_ context.Context, id uint, source, target string, progress func(int64)) error {
	f.did("copy image " + source + " " + target)
	progress(20)
	if id != 8 {
		return errors.New("not that image")
	}
	if f.cutAt == "image" {
		f.away = "a"
	}
	return f.imageErr
}
func (f *moveFleet) CopyVolume(_ context.Context, source, target string, from, to proto.ComputeContainerMount, progress func(int64)) error {
	f.did("copy volume " + source + " " + target)
	if from.Rel != proto.ComputeContainerVolumeRel("vol-old") || to.Rel != proto.ComputeContainerVolumeRel("vol-new") || !to.Volume || to.LimitBytes != 1<<30 {
		return errors.New("not that volume")
	}
	progress(30)
	return f.volumeErr
}
func (f *moveFleet) ArriveComputeContainer(_ string, claim *ccrow.Claim) error {
	if claim == nil {
		f.did("arrive stopped")
	} else {
		f.did("arrive and start")
	}
	return nil
}
func (f *moveFleet) FailComputeContainerMove(_, message string) error {
	f.did("fail: " + message)
	return nil
}
func (f *moveFleet) ComputeContainerPolicy() ccrow.Policy { return open() }
func (f *moveFleet) ComputeContainerQuota(uint) (ccrow.Quota, bool, error) {
	return ccrow.Quota{}, false, nil
}
func (f *moveFleet) NodesWithImage(string) (map[uint]bool, error) {
	return map[uint]bool{1: true, 2: true}, nil
}

func (f *moveFleet) ComputeContainerNodes(context.Context) ([]ccrow.Node, error) {
	if f.closed {
		return nil, nil
	}
	return []ccrow.Node{node(1, 0, 0).Node, node(2, 0, 0).Node}, nil
}
func (f *moveFleet) ComputeContainerSharedDirs() ([]ccrow.SharedDir, error) { return nil, nil }
func (f *moveFleet) StorageReadyNodes(uint) (map[uint]bool, error) {
	return map[uint]bool{1: true, 2: true, 3: true}, nil
}

func (f *moveFleet) StorageRoomByNode(uint) (map[uint]int64, error) { return f.room, nil }

func newMoveFleet() *moveFleet {
	image := proto.ComputeContainerSnapshotRef("cc-old", 1)
	f := &moveFleet{savedAt: time.Now().Add(5 * time.Second), imageOn: []uint{1},
		old:   ccrow.ComputeContainer{ID: "cc-old", NodeID: 1, State: proto.ComputeContainerStopped, Created: true, VolumeID: "vol-old"},
		moved: ccrow.ComputeContainer{ID: "cc-new", NodeID: 2, State: proto.ComputeContainerMoving, MovesFrom: "cc-old", VolumeID: "vol-new", Image: image, Want: ccrow.Want{NodeID: 2}}}
	f.old.Snapshot.State = proto.ComputeContainerSnapshotRunning
	return f
}

// pass has the platform look at the moves once and wait for what it began.
func (f *moveFleet) pass(t *testing.T) {
	t.Helper()
	s := New(Config{Store: f, InTenant: func(uint) TenantStore { return f }, Nodes: f, Transfers: f, Log: slog.New(slog.DiscardHandler)})
	moving, err := s.Store.MovingComputeContainersAcrossTenants()
	if err != nil {
		t.Fatal(err)
	}
	for _, cc := range moving {
		if !s.moves.begin(cc.ID) || s.moves.begin(cc.ID) {
			t.Fatal("a move is to be worked on once")
		}
		_ = s.move(t.Context(), cc) // an error is logged; what it did to the row is in steps
		s.moves.end(cc.ID)
	}
}

func TestTheFilesArriveBeforeAMovedContainerDoes(t *testing.T) {
	const image, volume, arrive = "copy image a b", "copy volume a b", "arrive and start"
	erase := []string{"erase b vol-new", "erase b vol-new"}
	all := func(before []string, after ...string) []string { return append(append(before, erase...), after...) }
	for name, c := range map[string]struct {
		change func(*moveFleet)
		steps  []string
	}{
		"system disk and volume":         {func(*moveFleet) {}, all([]string{image}, volume, arrive)},
		"the target was closed since":    {func(f *moveFleet) { f.closed = true }, all([]string{image}, volume, "arrive stopped")},
		"the image is there already":     {func(f *moveFleet) { f.imageOn = []uint{1, 2} }, all(nil, volume, arrive)},
		"without a volume of its own":    {func(f *moveFleet) { f.moved.VolumeID = "" }, []string{image, arrive}},
		"the source is away":             {func(f *moveFleet) { f.away = "a" }, nil},
		"the target is away":             {func(f *moveFleet) { f.away = "b" }, nil},
		"the source goes away meanwhile": {func(f *moveFleet) { f.cutAt, f.imageErr = "image", errors.New("connection lost") }, []string{image}},
		"the server relays enough":       {func(f *moveFleet) { f.volumeErr = messages.PeerRelayBusy() }, all([]string{image}, volume, erase[0])},
		"given up meanwhile":             {func(f *moveFleet) { f.givenUp = true }, []string{image}},
		"the image cannot be copied":     {func(f *moveFleet) { f.imageErr = errors.New("disk full") }, []string{image, "fail: copy the system disk: disk full"}},
		"the volume cannot be copied":    {func(f *moveFleet) { f.volumeErr = errors.New("disk full") }, all([]string{image}, volume, erase[0], "fail: copy the data volume: disk full")},
		"the system disk cannot be saved": {func(f *moveFleet) {
			f.savedAt, f.old.Snapshot = time.Time{}, ccrow.Snapshot{State: proto.ComputeContainerSnapshotFailed, Message: "disk full"}
		}, []string{"fail: save the system disk: disk full"}},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newMoveFleet()
				c.change(f)
				f.pass(t)
				if !slices.Equal(f.steps, c.steps) {
					t.Errorf("did\n%s\nwant\n%s", strings.Join(f.steps, "\n"), strings.Join(c.steps, "\n"))
				}
			})
		})
	}
}

// moveAsk is moveFleet when a caller asks for the move of cc-old, whose files
// are on node 1 of three.
type moveAsk struct {
	*moveFleet
	asked ccrow.Move
}

func (f *moveAsk) GetComputeContainerAcrossTenants(string) (ccrow.ComputeContainer, error) {
	return f.old, nil
}
func (f *moveAsk) ComputeContainerNodes(context.Context) ([]ccrow.Node, error) {
	return []ccrow.Node{node(1, 8, 0).Node, node(2, 4, 4).Node, node(3, 0, 8).Node}, nil
}

// askedWrites are the writes of moveAsk's caller.
type askedWrites struct {
	TenantWrites
	f *moveAsk
}

func (w askedWrites) MoveComputeContainer(_ string, m ccrow.Move) (ccrow.ComputeContainer, error) {
	w.f.asked = m
	return w.f.moved, nil
}

func TestAMoveGoesToAnotherNode(t *testing.T) {
	ask := func(req dto.ComputeContainerMoveRequest) (*moveAsk, error) {
		f := &moveAsk{moveFleet: newMoveFleet()}
		f.old.Snapshot.State = ""
		f.old.Want = ccrow.Want{Vendor: "nvidia", Model: "H200", Count: 2, NodeID: 1, Indexes: []int{0, 1}, Size: ccrow.Size{CPUMillis: 3000}}
		s := New(Config{Store: f, InTenant: func(uint) TenantStore { return f }, Nodes: f, Log: slog.New(slog.DiscardHandler)})
		_, err := s.Move(t.Context(), Caller{Writes: func(uint) TenantWrites { return askedWrites{f: f} }}, "cc-old", req)
		return f, err
	}
	f, err := ask(dto.ComputeContainerMoveRequest{Name: "there"})
	if want := (ccrow.Want{Vendor: "nvidia", Model: "H200", Count: 2, NodeID: 2, Size: ccrow.Size{CPUMillis: 3000}}); err != nil || f.asked.Name != "there" || !reflect.DeepEqual(f.asked.Want, want) {
		t.Errorf("%v, asked for %+v", err, f.asked)
	}
	on := func(node string) dto.ComputeContainerMoveRequest {
		return dto.ComputeContainerMoveRequest{GPU: &dto.ComputeContainerGPURequest{Vendor: "nvidia", Model: "H200", Count: 2, NodeUUID: node}}
	}
	if f, err := ask(on("d")); err != nil || f.asked.Want.NodeID != 3 {
		t.Errorf("to a node whose cards are taken, where it will queue: %v, %+v", err, f.asked)
	}
	if _, err := ask(on("b")); err == nil {
		t.Error("it is moved to where it is")
	}
	if _, err := ask(dto.ComputeContainerMoveRequest{Name: "No Such"}); err == nil {
		t.Error("a malformed name is taken")
	}
}

func TestAPassedTotalIsNoLongerTold(t *testing.T) {
	m, total := newMoves(), int64(50)
	m.begin("cc")
	told := m.told("cc", dto.ComputeContainerMoveProgress{Step: dto.ComputeContainerMoveVolume, BytesTotal: &total})
	for _, bytes := range []int64{50, 51} {
		known := bytes <= total
		if told(bytes); m.progress("cc").BytesDone != bytes || (m.progress("cc").BytesTotal != nil) != known {
			t.Errorf("%d of %d bytes are told as %+v", bytes, total, m.progress("cc"))
		}
	}
}
