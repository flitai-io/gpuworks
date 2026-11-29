package main

import (
	"context"
	"path/filepath"
	"testing"

	"gpuworks.ai/cloud-agent/internal/store"
)

func TestAddingDefaultHermesDoesNotReinterpretExistingLease(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.DB.Close()
	ctx := context.Background()
	if err = db.CreateWorkspace(ctx, store.Workspace{ID: "old", UserID: "owner", AgentKind: "openclaw"}); err != nil {
		t.Fatal(err)
	}
	old := config{DefaultAgent: "openclaw", NodeID: "node", BrokerBaseURL: "http://broker"}
	old.Cube.TemplateID = "original-openclaw"
	next := old
	next.DefaultAgent = "hermes"
	next.HermesTemplateID = "verified-hermes"
	leases := []store.Lease{{WorkspaceID: "old", State: "stopped"}}
	allowed, err := templateConfigurationChange(ctx, db, old, next, leases)
	if err != nil || !allowed {
		t.Fatal("adding separate Agent template was refused", err)
	}
	next.Cube.TemplateID = "replacement-openclaw"
	allowed, err = templateConfigurationChange(ctx, db, old, next, leases)
	if err != nil || allowed {
		t.Fatal("existing native template changed", err)
	}
	next = old
	next.NodeID = "another-node"
	allowed, err = templateConfigurationChange(ctx, db, old, next, leases)
	if err != nil || allowed {
		t.Fatal("node migration hidden as template addition", err)
	}
	m := &manager{}
	if err = m.activate(ctx, config{DefaultAgent: "hermes"}, false); err == nil {
		t.Fatal("unverified Hermes template became default")
	}
	if err = m.activate(ctx, config{DefaultAgent: "hermes", HermesTemplateID: "unregistered"}, false); err == nil || err.Error() != "Hermes requires its registered CubeSandbox template and compatibility manifest SHA-256" {
		t.Fatal("Hermes without its foreground compatibility policy was not rejected", err)
	}
}
