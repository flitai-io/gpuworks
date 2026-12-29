package store

import (
	"context"
	"errors"
	"testing"

	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
)

// A card a claim refuses is not offered as free, and the one it takes is.
func TestFleetFreeCardsAreTheOnesAClaimTakes(t *testing.T) {
	f := newWSFixture(t, 6)
	node := f.nodes[0]
	card := func(index int, column string, value any) {
		t.Helper()
		if err := f.s.DB().Model(&GPU{}).Where("node_id = ? AND `index` = ?", node.ID, index).Update(column, value).Error; err != nil {
			t.Fatal(err)
		}
	}
	seedRows(t, f.s,
		&Instance{TenantID: DefaultTenantID, UUID: "awake", NodeID: node.ID, State: proto.InstRunning, GPUIndexes: "[0]"},
		&Instance{TenantID: DefaultTenantID, UUID: "asleep", NodeID: node.ID, State: proto.InstFailed, Phase: proto.PhaseSleep, GPUIndexes: "[1]"})
	on := func(index int) ccrow.Claim {
		c := f.claim(1, node)
		c.Want.NodeID, c.Want.Indexes = node.ID, []int{index}
		return c
	}
	f.create(t, f.alice, "holder", on(2))
	card(3, "scheduling_stopped", true)
	card(4, "foreign_processes", `[{"pid":1}]`)

	fleet, err := f.s.ComputeContainerNodes(context.Background())
	if err != nil || len(fleet) != 1 || len(fleet[0].Cards) != 6 {
		t.Fatalf("fleet = %+v, %v", fleet, err)
	}
	got := fleet[0]
	if !got.Online || !got.Schedulable || got.UUID != node.UUID || got.Name != node.DisplayName() ||
		got.CPUMillis != int64(node.CPUCores)*1000 || got.MemoryBytes != node.MemTotalKB*1024 {
		t.Fatalf("node = %+v", got)
	}
	for _, c := range got.Cards {
		if c.Vendor != "nvidia" || c.Model != "H100" || c.MemoryBytes != 80<<30 || c.Free != (c.Index == 5) {
			t.Errorf("card %+v", c)
		}
		_, err := f.tenant(DefaultTenantID).CreateComputeContainer(ccrow.ComputeContainer{UserID: f.bob, Name: "try", Image: "x"}, nil, on(c.Index))
		var busy *ccrow.BusyError
		if taken := err == nil; taken != c.Free || (!taken && !errors.As(err, &busy)) {
			t.Errorf("claim of card %d = %v, free %v", c.Index, err, c.Free)
		}
	}
}

func TestFleetAndNameReads(t *testing.T) {
	f := newWSFixture(t, 1, 1)
	first, second := f.nodes[0], f.nodes[1]

	image, err := f.s.UpsertImage(&Image{ImageRef: "example.com/base:1"})
	if err != nil {
		t.Fatal(err)
	}
	seedRows(t, f.s, &ImageNode{ImageVersionID: image.ID, NodeID: first.ID, State: ImageStatePresent},
		&ImageNode{ImageVersionID: image.ID, NodeID: second.ID, State: "pulling"})
	if got, err := f.s.NodesWithImage("example.com/base:1"); err != nil || len(got) != 1 || !got[first.ID] {
		t.Fatalf("nodes with the image = %v, %v", got, err)
	}
	if got, err := f.s.NodesWithImage("example.com/unknown:1"); err != nil || len(got) != 0 {
		t.Fatalf("nodes with an unknown image = %v, %v", got, err)
	}

	if err := f.s.DB().Model(&Storage{}).Where("id = ?", f.storage).Update("all_nodes", true).Error; err != nil {
		t.Fatal(err)
	}
	model := Model{Name: "m"}
	seedRows(t, f.s, &model)
	seedRows(t, f.s, &StorageNodeState{StorageID: f.storage, NodeID: first.ID, State: proto.StorageStateReady, Path: "/data", Writable: true},
		&ModelFile{ModelID: model.ID, StorageID: f.storage, NodeID: first.ID, State: proto.MFPresent, Path: "/data/org/m"})
	if got, err := f.s.StorageReadyNodes(f.storage); err != nil || len(got) != 1 || !got[first.ID] {
		t.Fatalf("ready nodes = %v, %v", got, err)
	}
	if got, err := f.s.ModelPathsByNode(model.ID); err != nil || len(got) != 1 || got[first.ID] == "" {
		t.Fatalf("model paths = %v, %v", got, err)
	}

	nodes, err := f.s.ComputeContainerNodeNames([]uint{first.ID, 999})
	if err != nil || len(nodes) != 1 || nodes[first.ID] != (ccrow.NodeName{UUID: first.UUID, Name: first.DisplayName()}) {
		t.Fatalf("node names = %v, %v", nodes, err)
	}
	storages, err := f.s.StorageNames([]uint{f.storage, 999})
	if err != nil || len(storages) != 1 || storages[f.storage] != (ccrow.StorageName{Name: "local-disks"}) {
		t.Fatalf("storage names = %v, %v", storages, err)
	}
	models, err := f.s.ModelNames([]uint{model.ID, 999})
	if err != nil || len(models) != 1 || models[model.ID] != "m" {
		t.Fatalf("model names = %v, %v", models, err)
	}
	if none, err := f.s.ModelNames(nil); err != nil || len(none) != 0 {
		t.Fatalf("no ids = %v, %v", none, err)
	}
}

func TestComputeContainerVolumesAcrossTenants(t *testing.T) {
	f := newWSFixture(t)
	if _, err := f.s.GetComputeContainerVolumeAcrossTenants("vol-000000000000"); !errors.Is(err, ccrow.ErrVolumeMissing) {
		t.Fatalf("missing volume = %v", err)
	}
	for _, owner := range []struct {
		tenant TenantID
		user   uint
	}{{DefaultTenantID, f.alice}, {2, f.carol}} {
		v, err := f.tenant(owner.tenant).CreateComputeContainerVolume(ccrow.Volume{UserID: owner.user, Name: "data", StorageID: f.storage, LimitBytes: 1 << 30})
		if err != nil {
			t.Fatal(err)
		}
		if got, err := f.s.GetComputeContainerVolumeAcrossTenants(v.ID); err != nil || got.TenantID != uint(owner.tenant) {
			t.Fatalf("volume = %+v, %v", got, err)
		}
	}
	if all, err := f.s.ListComputeContainerVolumesAcrossTenants(); err != nil || len(all) != 2 {
		t.Fatalf("all volumes = %+v, %v", all, err)
	}
}

// A claim that finds no cards and would not queue is turned down by reads.
func TestHopelessClaimTakesNoWriteTransaction(t *testing.T) {
	f := newWSFixture(t, 1)
	holder := f.create(t, f.alice, "holder", f.claim(1, f.nodes[0]))
	stopped := f.create(t, f.alice, "stopped", f.claim(0, f.nodes[0]))
	if _, err := f.tenant(DefaultTenantID).StopComputeContainer(stopped.ID, "", ""); err != nil {
		t.Fatal(err)
	}
	f.apply(t, reportOf(f.get(t, stopped.ID), proto.ComputeContainerStopped))
	var writes []string
	writer := f.s.db
	f.s.db = writer.Session(&gorm.Session{Logger: &queryRecorder{Interface: logger.Discard, queries: &writes}})
	defer func() { f.s.db = writer }()
	var busy *ccrow.BusyError
	ten := f.tenant(DefaultTenantID)
	_, err := ten.CreateComputeContainer(ccrow.ComputeContainer{UserID: f.bob, Name: "more", Image: "x"}, nil, f.claim(1, f.nodes[0]))
	if !errors.As(err, &busy) {
		t.Fatalf("create = %v", err)
	}
	if _, err := ten.StartComputeContainer(stopped.ID, f.claim(1, f.nodes[0])); !errors.As(err, &busy) {
		t.Fatalf("start = %v", err)
	}
	if len(writes) != 0 {
		t.Fatalf("the writer ran %v", writes)
	}
	// Whatever else refuses a start is still said, not "no free cards".
	_, err = ten.CreateComputeContainer(ccrow.ComputeContainer{UserID: f.alice, Name: holder.Name, Image: "x"}, nil, f.claim(1, f.nodes[0]))
	if !errors.Is(err, ccrow.ErrNameTaken) {
		t.Fatalf("taken name = %v", err)
	}
}
