package apps

import (
	"fmt"
	"io"
	"log/slog"
	"slices"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// withEntryPorts rebuilds the rig's service with an entry port pool.
func (r *rig) withEntryPorts(pool ...int) {
	r.svc = New(Options{Store: r.st, Nodes: r.nodes, Bus: r.bus, EntryPorts: pool,
		Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
}

// An instance in entry mode port is given a port of the pool when it is
// created, while the pool has one; the rest get one when they are opened,
// once a port is free. The DTO shows a port only while it is in the pool.
func TestEntryPortsComeFromThePool(t *testing.T) {
	r := newRig(t)
	r.withEntryPorts(28801)
	r.connect(t, r.a, proto.CapApps)
	r.installWeb(t)
	first := r.create(t, dto.AppInstanceCreateRequest{App: "web"})
	second := r.create(t, dto.AppInstanceCreateRequest{App: "web"})
	if first.EntryMode != EntryPort || first.EntryPort != 28801 || first.EntryPath != "" {
		t.Fatalf("first = mode %s port %d path %q", first.EntryMode, first.EntryPort, first.EntryPath)
	}
	if second.EntryPort != 0 {
		t.Fatalf("second = %d, want none while the pool is full", second.EntryPort)
	}
	if _, _, err := r.svc.EntryPortFor(second.ID); productCode(err) != messages.ErrorAppEntryPortsExhausted {
		t.Fatalf("full pool: %v", err)
	}
	target, port, err := r.svc.EntryPortFor(first.ID)
	if err != nil || port != 28801 || target.ID != first.ID || target.WebPort != first.WebPort || target.NodeUUID != r.a.UUID {
		t.Fatalf("first opened = %+v %d %v", target, port, err)
	}
	if got, ok := r.svc.EntryByPort(28801); !ok || got.ID != first.ID {
		t.Fatalf("by port = %+v %v", got, ok)
	}
	// Deleting the first frees its port for the second.
	if err := r.svc.Delete(t.Context(), first.ID); err != nil {
		t.Fatal(err)
	}
	if _, port, err := r.svc.EntryPortFor(second.ID); err != nil || port != 28801 {
		t.Fatalf("second opened = %d %v", port, err)
	}
	if got, ok := r.svc.EntryByPort(28801); !ok || got.ID != second.ID {
		t.Fatalf("by port after the move = %+v %v", got, ok)
	}

	// The pool turned off: the stored port opens nothing.
	r.withEntryPorts()
	got, err := r.svc.Get(t.Context(), second.ID)
	if err != nil || got.EntryPort != 0 {
		t.Fatalf("without a pool = %d %v", got.EntryPort, err)
	}
	if _, _, err := r.svc.EntryPortFor(second.ID); productCode(err) != messages.ErrorAppEntryNotConfigured {
		t.Fatalf("no pool: %v", err)
	}
	if _, _, err := r.svc.EntryPortFor("app-00000000dead"); productCode(err) != messages.ErrorAppInstanceNotFound {
		t.Fatalf("missing instance: %v", err)
	}
}

// An instance in entry mode path is opened at /app/<name>/ and never
// takes an entry port.
func TestPathInstancesTakeNoEntryPort(t *testing.T) {
	r := newRig(t)
	r.withEntryPorts(28801)
	r.connect(t, r.a, proto.CapApps, proto.CapAppsSandbox)
	r.install(t, "notes", true)
	storage := r.sharedStorage(t, "team", r.a, true)
	notes := r.create(t, dto.AppInstanceCreateRequest{App: "notes", StorageID: storage})
	if notes.EntryMode != EntryPath || notes.EntryPath != "/app/notes/" || notes.EntryPort != 0 {
		t.Fatalf("notes = mode %s path %q port %d", notes.EntryMode, notes.EntryPath, notes.EntryPort)
	}
	if _, _, err := r.svc.EntryPortFor(notes.ID); productCode(err) != messages.ErrorAppEntryNotPort {
		t.Fatalf("path instance on a port: %v", err)
	}
	if got, ok := r.svc.EntryByName("notes"); !ok || got.Mode != EntryPath || got.ID != notes.ID {
		t.Fatalf("by name = %+v %v", got, ok)
	}
}

// An instance moved to port entry by a change of grants holds no entry
// port yet: with a pool it may be opened (opening assigns the port), and
// without one it may not.
func TestAnInstanceMovedToPortEntryCanBeOpened(t *testing.T) {
	for _, pool := range []bool{true, false} {
		t.Run(fmt.Sprintf("pool %v", pool), func(t *testing.T) { portEntryAfterRegrant(t, pool) })
	}
}

func portEntryAfterRegrant(t *testing.T, pool bool) {
	{
		r := newRig(t)
		if pool {
			r.withEntryPorts(28801)
		}
		r.connect(t, r.a, proto.CapApps)
		storage := r.sharedStorage(t, "team", r.a, true)
		r.install(t, "notes", true)
		inst := r.create(t, dto.AppInstanceCreateRequest{App: "notes", StorageID: storage, NodeUUID: r.a.UUID})
		if _, _, err := r.svc.SetGrants(t.Context(), "notes", grantsFor(t, fixture(t, "notes"), false), nil); err != nil {
			t.Fatal(err)
		}
		got, err := r.svc.Get(t.Context(), inst.ID)
		if err != nil || got.EntryMode != EntryPort || got.EntryPort != 0 || slices.Contains(got.Actions, ActionOpen) != pool {
			t.Fatalf("pool %v: %+v %v", pool, got.AppInstance, err)
		}
		if pool {
			if _, port, err := r.svc.EntryPortFor(inst.ID); err != nil || port != 28801 {
				t.Fatalf("opening: %d %v", port, err)
			}
		}
	}
}
