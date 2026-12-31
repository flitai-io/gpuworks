package store

import (
	"testing"
)

func TestTheSizeAndDeletionColumnsAreAddedOnce(t *testing.T) {
	f := newWSFixture(t, 2)
	cc := f.create(t, f.alice, "old", f.claim(0, f.nodes[0]))
	db := acrossTenants(f.s.DB()).db
	for _, column := range []string{"want_cpu_millis", "want_memory_bytes"} {
		if err := db.Exec("ALTER TABLE `compute_containers` DROP COLUMN `" + column + "`").Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, statement := range []string{"DROP INDEX `idx_compute_container_images_deleting`", "ALTER TABLE `compute_container_images` DROP COLUMN `deleting`"} {
		if err := db.Exec(statement).Error; err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if err := addComputeContainerSizeAndImageDeletion(db); err != nil {
			t.Fatal(err)
		}
	}
	// By name: the columns moved behind those of later migrations, and the
	// store's connections still hold statements made for the order before.
	var got struct {
		Name            string
		WantCPUMillis   int64
		WantMemoryBytes int64
	}
	err := db.Model(&ComputeContainer{}).Select("name", "want_cpu_millis", "want_memory_bytes").Where("id = ?", cc.ID).Take(&got).Error
	if err != nil || got.Name != "old" || got.WantCPUMillis != 0 || got.WantMemoryBytes != 0 {
		t.Fatalf("%+v %v", got, err)
	}
	if err := db.Create(&ComputeContainerImage{ImageID: 1, TenantID: 1, UserID: f.alice, ComputeContainerID: cc.ID, Deleting: true}).Error; err != nil {
		t.Fatal(err)
	}
}
