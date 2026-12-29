package controller

import (
	"context"
	"errors"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/testenv/memdb"
)

func TestModelTransfersNameMissingModelOrNode(t *testing.T) {
	st, err := store.Open(memdb.DSN(t, "modelsync_notfound"), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	model, err := st.UpsertModel(&store.Model{Source: "huggingface", SourceID: "org/m", Revision: "main", Name: "m"})
	if err != nil {
		t.Fatal(err)
	}
	node, err := st.RegisterNode("node-1", store.HashToken("tok"), "node-1")
	if err != nil {
		t.Fatal(err)
	}
	ctrl := New(st, &modelSyncHub{online: map[string]bool{node.UUID: true}}, nil)
	transfers := ctrl.Transfers()
	ctx := context.Background()

	assertMissing := func(label string, err error, key string, want any) {
		t.Helper()
		if !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("%s = %v, want store.ErrNotFound", label, err)
		}
		var pe *messages.ProductError
		if !errors.As(err, &pe) || pe.Code() != messages.ErrorNotFound || pe.Params()[key] != want {
			t.Fatalf("%s = %v, want ProductError %s with %s=%v", label, err, messages.ErrorNotFound, key, want)
		}
	}

	// Missing model on Sync, Cancel, Probe.
	_, err = transfers.Sync(ctx, 999999, node.UUID, "", -1)
	assertMissing("Sync missing model", err, "model_id", uint(999999))

	_, err = transfers.Cancel(ctx, 999999, node.UUID)
	assertMissing("Cancel missing model", err, "model_id", uint(999999))

	err = transfers.Probe(ctx, 999999, node.UUID, node.UUID)
	assertMissing("Probe missing model", err, "model_id", uint(999999))

	// Existing model + missing target node on Sync, Cancel, Probe.
	_, err = transfers.Sync(ctx, model.ID, "nope", "", -1)
	assertMissing("Sync missing node", err, "node", "nope")

	_, err = transfers.Cancel(ctx, model.ID, "nope")
	assertMissing("Cancel missing node", err, "node", "nope")

	err = transfers.Probe(ctx, model.ID, "nope", node.UUID)
	assertMissing("Probe missing target node", err, "node", "nope")

	// Existing model + existing target + missing source node on Sync (both
	// online and offline target) returns 404 NOT_FOUND naming the source node
	// without writing a ModelFile row.
	_, err = transfers.Sync(ctx, model.ID, node.UUID, "nope-src", -1)
	assertMissing("Sync missing source node (online target)", err, "node", "nope-src")
	if _, mfErr := st.ModelFileByModelNode(model.ID, node.ID); !errors.Is(mfErr, store.ErrNotFound) {
		t.Fatalf("Sync with missing source_node created a ModelFile row: err=%v", mfErr)
	}

	offlineCtrl := New(st, &modelSyncHub{online: map[string]bool{}}, nil)
	_, err = offlineCtrl.Transfers().Sync(ctx, model.ID, node.UUID, "nope-src", -1)
	assertMissing("Sync missing source node (offline target)", err, "node", "nope-src")

	// Existing model + existing target + missing source node on Probe.
	err = transfers.Probe(ctx, model.ID, node.UUID, "nope-src")
	assertMissing("Probe missing source node", err, "node", "nope-src")

	// Existing model + existing node with no active sync on Cancel -> conflict, not ErrNotFound.
	if _, err := transfers.Cancel(ctx, model.ID, node.UUID); err == nil || errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Cancel with no active sync = %v, want non-NotFound conflict", err)
	}
}
