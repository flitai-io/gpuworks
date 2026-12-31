package store

import (
	"encoding/json"
	"reflect"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
)

func TestStorageRoomIsWhatIsLeftAboveTheReserve(t *testing.T) {
	f := newWSFixture(t, 1, 1, 1)
	const gib = int64(1) << 30
	report := func(node Node, paths any) {
		t.Helper()
		raw, err := json.Marshal(paths)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.s.DB().Model(&Node{}).Where("id = ?", node.ID).Update("path_usage", string(raw)).Error; err != nil {
			t.Fatal(err)
		}
	}
	storage := func(id uint, total, available int64) proto.PathUsage {
		return proto.PathUsage{Kind: proto.PathKindStorage, StorageID: id, TotalBytes: total, AvailableBytes: available}
	}
	a, b := *f.nodes[0], *f.nodes[1]
	cache := storage(f.storage, 100*gib, 1)
	cache.Kind = proto.PathKindStorageCache
	report(a, []proto.PathUsage{cache, storage(f.storage, 100*gib, 12*gib), storage(f.storage+1, 100*gib, 0)})
	report(b, []proto.PathUsage{storage(f.storage, 2000*gib, 40*gib)}) // the default is at most 50 GiB

	check := func(what string, want map[uint]int64) {
		t.Helper()
		if got, err := f.s.StorageRoomByNode(f.storage); err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: %v, %v, want %v", what, got, err, want)
		}
	}
	check("the default reserve", map[uint]int64{a.ID: 2 * gib, b.ID: -10 * gib})
	if err := f.s.SetStoragePolicy(StoragePolicy{ReserveFreeBytes: 20 * gib}); err != nil {
		t.Fatal(err)
	}
	check("the site's reserve", map[uint]int64{a.ID: -8 * gib, b.ID: 20 * gib})
	report(b, "not a list")
	check("a report that does not decode", map[uint]int64{a.ID: -8 * gib})
}
