package app

import (
	"context"
	"errors"
	"testing"

	"gpuworks.ai/cloud-agent/internal/cubesandbox"
	"gpuworks.ai/cloud-agent/internal/store"
)

func TestRejectedCreateReleasesCapacityAndRetainsOperation(t *testing.T) {
	l, w, f := setup(t)
	f.createErr = &cubesandbox.NotCreatedError{Err: errors.New("template validation rejected")}
	_, err := l.Wake(context.Background(), w)
	if err == nil {
		t.Fatal("rejection hidden")
	}
	lease, err := l.Store.Lease(context.Background(), w.ID)
	if err != nil || lease.State != "stopped" || lease.SandboxID != "" || lease.OperationID == "" || lease.BrokerGeneration != "" || lease.BrokerExpiresAt != 0 {
		t.Fatal("definite rejection retained capacity or credentials")
	}
	operation := lease.OperationID
	f.createErr = nil
	result, err := l.Wake(context.Background(), w)
	if err != nil || result.State != "running" || result.OperationID != operation || f.creates.Load() != 2 {
		t.Fatal("safe retry lost original operation identity")
	}
}

func TestPersistedStartingIntentNeverReplaysCreate(t *testing.T) {
	l, w, f := setup(t)
	saved := store.Lease{WorkspaceID: w.ID, OperationID: "pending-before-crash", State: "starting", BrokerGeneration: "retained"}
	if err := l.Store.SaveLease(context.Background(), saved); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Wake(context.Background(), w); err == nil {
		t.Fatal("absence became permission to create")
	}
	lease, err := l.Store.Lease(context.Background(), w.ID)
	if err != nil || lease.State != "unknown" || lease.OperationID != saved.OperationID || f.creates.Load() != 0 {
		t.Fatal("restart replayed uncertain creation")
	}
}

func TestUntypedCreateFailureIsNotAbsenceProof(t *testing.T) {
	l, w, f := setup(t)
	f.createErr = errors.New("connection ended without allocation proof")
	if _, err := l.Wake(context.Background(), w); err == nil {
		t.Fatal("failure hidden")
	}
	lease, err := l.Store.Lease(context.Background(), w.ID)
	if err != nil || lease.State != "unknown" {
		t.Fatal("untyped failure freed possibly allocated resource")
	}
	if _, err = l.Wake(context.Background(), w); err == nil || f.creates.Load() != 1 {
		t.Fatal("ambiguous create was replayed")
	}
}
