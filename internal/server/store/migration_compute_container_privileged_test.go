package store

import "testing"

func TestNoOldContainerBecomesPrivileged(t *testing.T) {
	f := newWSFixture(t, 2)
	old := f.create(t, f.alice, "old", f.claim(0, f.nodes[0]))
	db := acrossTenants(f.s.DB()).db
	if err := db.Exec("ALTER TABLE `compute_containers` DROP COLUMN `privileged`").Error; err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := addComputeContainerPrivileged(db); err != nil {
			t.Fatal(err)
		}
	}
	var privileged bool
	if err := db.Raw("SELECT `privileged` FROM `compute_containers` WHERE `id` = ?", old.ID).Scan(&privileged).Error; err != nil || privileged {
		t.Errorf("privileged: %v (%v)", privileged, err)
	}
}
