package store

import (
	"errors"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
)

func TestVolumesFromBeforeTheFormatColumnAreDirectories(t *testing.T) {
	f := newWSFixture(t, 1)
	v := f.volume(t, "old")
	db := acrossTenants(f.s.DB()).db
	if err := db.Exec("ALTER TABLE `compute_container_volumes` DROP COLUMN `format`").Error; err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := addComputeContainerVolumeFormat(db); err != nil {
			t.Fatal(err)
		}
	}
	got, err := f.s.GetComputeContainerVolumeAcrossTenants(v.ID)
	if err != nil || got.Format != proto.ComputeContainerVolumeDirectory || got.LimitBytes != v.LimitBytes || got.Name != "old" {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestADiskGrowsAndDoesNotShrink(t *testing.T) {
	f := newWSFixture(t, 1)
	ten := f.tenant(DefaultTenantID)
	const gib = int64(1) << 30
	for format, shrinks := range map[string]error{proto.ComputeContainerVolumeDisk: ccrow.ErrVolumeShrinks, proto.ComputeContainerVolumeDirectory: nil} {
		v, err := ten.CreateComputeContainerVolume(ccrow.Volume{UserID: f.alice, Name: format, StorageID: f.storage, Format: format, LimitBytes: 2 * gib})
		if err != nil || v.Format != format {
			t.Fatalf("%+v %v", v, err)
		}
		if err := ten.ResizeComputeContainerVolume(v.ID, 3*gib); err != nil {
			t.Errorf("%s grows: %v", format, err)
		}
		want := 3 * gib
		for _, smaller := range []int64{2 * gib, 0} { // 0 is no limit
			if err := ten.ResizeComputeContainerVolume(v.ID, smaller); !errors.Is(err, shrinks) {
				t.Errorf("%s to %d: %v, want %v", format, smaller, err, shrinks)
			}
			if shrinks == nil {
				want = smaller
			}
		}
		if got, err := f.s.GetComputeContainerVolumeAcrossTenants(v.ID); err != nil || got.LimitBytes != want {
			t.Errorf("%s is %+v, %v; want %d", format, got, err, want)
		}
	}
}
