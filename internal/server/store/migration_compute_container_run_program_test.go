package store

import "testing"

// Containers from before the column keep running their image's program; new
// ones say it either way.
func TestOldContainersRunTheirProgram(t *testing.T) {
	f := newWSFixture(t, 2)
	old := f.create(t, f.alice, "old", f.claim(0, f.nodes[0]))
	db := acrossTenants(f.s.DB()).db
	if err := db.Exec("ALTER TABLE `compute_containers` DROP COLUMN `run_program`").Error; err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := addComputeContainerRunProgram(db); err != nil {
			t.Fatal(err)
		}
	}
	created := f.create(t, f.alice, "new", f.claim(0, f.nodes[0]))
	for id, want := range map[string]bool{old.ID: true, created.ID: false} {
		if got, err := f.s.GetComputeContainerAcrossTenants(id); err != nil || got.RunProgram != want {
			t.Errorf("%s runs a program: %v, want %v (%v)", got.Name, got.RunProgram, want, err)
		}
	}
}
