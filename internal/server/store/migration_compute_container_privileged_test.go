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
	if got, err := f.s.GetComputeContainerAcrossTenants(old.ID); err != nil || got.Privileged {
		t.Errorf("privileged: %v (%v)", got.Privileged, err)
	}
}
