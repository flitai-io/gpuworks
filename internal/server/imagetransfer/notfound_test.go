package imagetransfer

import (
	"context"
	"errors"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/imagecatalog/archive"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

func assertNamedNotFound(t *testing.T, label string, err error, paramKey string, paramVal any) {
	t.Helper()
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("%s: err = %v, want ErrNotFound", label, err)
	}
	var pe *messages.ProductError
	if !errors.As(err, &pe) || pe.Code() != messages.ErrorNotFound || pe.Params()[paramKey] != paramVal {
		t.Fatalf("%s: err = %v, want ProductError %s with %s=%v", label, err, messages.ErrorNotFound, paramKey, paramVal)
	}
}

func TestImageTransferOperationsNameMissingObjects(t *testing.T) {
	st := &fakeStore{
		images: map[uint]Image{1: {ID: 1, ImageRef: "repo/img:v1"}},
		nodes:  map[string]Node{"node-a": {ID: 10, UUID: "node-a", DisplayName: "node-a"}},
		rows:   map[[2]uint]*ImageNode{},
	}
	tr := &fakeTransport{online: map[string]bool{"node-a": true}}
	svc := New(st, tr, nil)
	ctx := context.Background()

	// Missing image across every operation.
	_, err := svc.PullImage(ctx, 999, "node-a", archive.FetchRequest{})
	assertNamedNotFound(t, "PullImage missing image", err, "image_id", uint(999))

	_, err = svc.SyncImageFromRate(ctx, 999, "node-a", "node-b", 0)
	assertNamedNotFound(t, "SyncImage missing image", err, "image_id", uint(999))

	_, err = svc.CancelImageTransfer(ctx, 999, "node-a")
	assertNamedNotFound(t, "Cancel missing image", err, "image_id", uint(999))

	_, err = svc.RemoveImageFromNode(ctx, 999, "node-a")
	assertNamedNotFound(t, "Remove missing image", err, "image_id", uint(999))

	_, err = svc.InspectImage(ctx, 999, "node-a")
	assertNamedNotFound(t, "Inspect missing image", err, "image_id", uint(999))

	_, err = svc.ProbeImagePathResult(ctx, 999, "node-a", "node-a")
	assertNamedNotFound(t, "Probe missing image", err, "image_id", uint(999))

	_, err = svc.RetryImageSync(ctx, 999, "node-a")
	assertNamedNotFound(t, "Retry missing image", err, "image_id", uint(999))

	// Existing image + missing target node across every operation (including InspectImage!).
	_, err = svc.PullImage(ctx, 1, "nope", archive.FetchRequest{})
	assertNamedNotFound(t, "PullImage missing node", err, "node", "nope")

	_, err = svc.SyncImageFromRate(ctx, 1, "nope", "node-a", 0)
	assertNamedNotFound(t, "SyncImage missing node", err, "node", "nope")

	_, err = svc.CancelImageTransfer(ctx, 1, "nope")
	assertNamedNotFound(t, "Cancel missing node", err, "node", "nope")

	_, err = svc.RemoveImageFromNode(ctx, 1, "nope")
	assertNamedNotFound(t, "Remove missing node", err, "node", "nope")

	_, err = svc.InspectImage(ctx, 1, "nope")
	assertNamedNotFound(t, "Inspect missing node", err, "node", "nope")

	_, err = svc.ProbeImagePathResult(ctx, 1, "nope", "node-a")
	assertNamedNotFound(t, "Probe missing target node", err, "node", "nope")

	_, err = svc.ProbeImagePathResult(ctx, 1, "node-a", "nope-src")
	assertNamedNotFound(t, "Probe missing source node", err, "node", "nope-src")

	_, err = svc.RetryImageSync(ctx, 1, "nope")
	assertNamedNotFound(t, "Retry missing node", err, "node", "nope")

	// Existing image + existing node + missing source_node returns 404 NOT_FOUND
	// naming the source node before checking target online or writing to the store.
	tr.online["node-a"] = false
	_, err = svc.SyncImageFromRate(ctx, 1, "node-a", "nope-src", 0)
	assertNamedNotFound(t, "SyncImage missing source node", err, "node", "nope-src")
	if len(st.rows) != 0 {
		t.Fatalf("SyncImage with missing source_node mutated rows: %+v", st.rows)
	}
	tr.online["node-a"] = true

	// Existing image + existing node, but no transfer row: conflict, NOT ErrNotFound.
	if _, err := svc.CancelImageTransfer(ctx, 1, "node-a"); err == nil || errors.Is(err, ErrNotFound) {
		t.Fatalf("Cancel without active row = %v, want non-NotFound conflict", err)
	}
	if _, err := svc.RetryImageSync(ctx, 1, "node-a"); err == nil || errors.Is(err, ErrNotFound) {
		t.Fatalf("Retry without row = %v, want non-NotFound conflict", err)
	}
	if _, err := svc.ProbeImagePathResult(ctx, 1, "node-a", "node-a"); err == nil || errors.Is(err, ErrNotFound) {
		t.Fatalf("Probe when source lacks image = %v, want non-NotFound conflict", err)
	}
	// RemoveImageFromNode when ledger row is absent (after runtime RPC): conflict, NOT ErrNotFound.
	if _, err := svc.RemoveImageFromNode(ctx, 1, "node-a"); err == nil || errors.Is(err, ErrNotFound) {
		t.Fatalf("RemoveImageFromNode with missing ledger row = %v, want non-NotFound conflict", err)
	}
	// RetryImageSync when recorded SourceNodeID no longer exists: conflict, NOT ErrNotFound.
	st.rows[[2]uint{1, 10}] = &ImageNode{ImageID: 1, NodeID: 10, State: ImageStateFailed, Source: "peer", SourceNodeID: 999}
	if _, err := svc.RetryImageSync(ctx, 1, "node-a"); err == nil || errors.Is(err, ErrNotFound) {
		t.Fatalf("RetryImageSync with deleted source node id = %v, want non-NotFound conflict", err)
	}
	delete(st.rows, [2]uint{1, 10})
}

type disappearingLedgerStore struct {
	*fakeStore
	markAbsentErr  error
	dropRowOnReads int
	reads          int
}

func (s *disappearingLedgerStore) MarkImageNodeAbsent(imageID, nodeID uint, msg string) error {
	if s.markAbsentErr != nil {
		return s.markAbsentErr
	}
	return s.fakeStore.MarkImageNodeAbsent(imageID, nodeID, msg)
}

func (s *disappearingLedgerStore) ImageNode(imageID, nodeID uint) (*ImageNode, error) {
	s.reads++
	if s.dropRowOnReads > 0 && s.reads >= s.dropRowOnReads {
		return nil, ErrNotFound
	}
	return s.fakeStore.ImageNode(imageID, nodeID)
}

func TestInternalLedgerNotFoundNeverLeaksAs404(t *testing.T) {
	ctx := context.Background()

	// RemoveImageFromNode when MarkImageNodeAbsent itself returns ErrNotFound.
	st1 := &disappearingLedgerStore{
		fakeStore: &fakeStore{
			images: map[uint]Image{1: {ID: 1, ImageRef: "repo/img:v1"}},
			nodes:  map[string]Node{"node-a": {ID: 10, UUID: "node-a"}},
			rows:   map[[2]uint]*ImageNode{},
		},
		markAbsentErr: ErrNotFound,
	}
	tr := &fakeTransport{online: map[string]bool{"node-a": true}}
	if _, err := New(st1, tr, nil).RemoveImageFromNode(ctx, 1, "node-a"); err == nil || errors.Is(err, ErrNotFound) {
		t.Fatalf("RemoveImageFromNode(MarkImageNodeAbsent=ErrNotFound) = %v, want non-NotFound conflict", err)
	}

	// cancelImageTransferRow when the row disappears before lock re-read or on final read.
	for _, tc := range []struct {
		name string
		drop int
	}{
		{"disappears before locked re-read", 2},
		{"disappears before final read", 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := &disappearingLedgerStore{
				fakeStore: &fakeStore{
					images: map[uint]Image{1: {ID: 1, ImageRef: "repo/img:v1"}},
					nodes:  map[string]Node{"node-a": {ID: 10, UUID: "node-a"}},
					rows: map[[2]uint]*ImageNode{
						{1, 10}: {ImageID: 1, NodeID: 10, State: ImageStatePulling, TransferID: "tx-1"},
					},
				},
				dropRowOnReads: tc.drop,
			}
			if _, err := New(st, tr, nil).CancelImageTransfer(ctx, 1, "node-a"); err == nil || errors.Is(err, ErrNotFound) {
				t.Fatalf("CancelImageTransfer(%s) = %v, want non-NotFound conflict", tc.name, err)
			}
		})
	}
}
