package store

import (
	"testing"

	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
)

func TestPortsFromBeforeThePasswordColumnHaveNone(t *testing.T) {
	f := newWSFixture(t, 1)
	ten := f.tenant(DefaultTenantID)
	w := f.create(t, f.alice, "web", f.claim(1, f.nodes[0]))
	port := ccrow.Port{Port: 7860, Name: "ui", Protocol: ccrow.PortHTTP, Visibility: ccrow.VisibilityPrivate}
	if _, err := ten.AddComputeContainerPort(w.ID, port); err != nil {
		t.Fatal(err)
	}
	db := acrossTenants(f.s.DB()).db
	if err := db.Exec("ALTER TABLE `compute_container_ports` DROP COLUMN `password_hash`").Error; err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := addComputeContainerPortPassword(db); err != nil {
			t.Fatal(err)
		}
	}
	got, err := f.s.GetComputeContainerAcrossTenants(w.ID)
	if err != nil || len(got.Ports) != 1 || got.Ports[0] != port {
		t.Fatalf("%+v %v", got.Ports, err)
	}

	// A password comes and goes with the visibility that asks for it.
	for _, want := range []ccrow.Port{
		{Port: 7860, Name: "ui", Protocol: ccrow.PortHTTP, Visibility: ccrow.VisibilityPassword, PasswordHash: "hash"},
		{Port: 7860, Name: "ui", Protocol: ccrow.PortHTTP, Visibility: ccrow.VisibilityPublic},
	} {
		if got, err := ten.SetComputeContainerPortVisibility(w.ID, 7860, want.Visibility, want.PasswordHash); err != nil || got.Ports[0] != want {
			t.Fatalf("%+v %v, want %+v", got.Ports, err, want)
		}
	}
}
