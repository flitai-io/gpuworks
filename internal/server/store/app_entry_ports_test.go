package store

import (
	"errors"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/apps/approw"
)

// Entry ports are handed out first free first, kept while still in the
// pool, moved when the pool no longer has them, and freed with the
// instance; a full pool leaves the instance without one.
func TestAssignAppEntryPort(t *testing.T) {
	st, a, _ := appsStore(t)
	putApp(t, st, "chat", "name: chat\n")
	one := newInstance(t, st, "app-000000000001", "chat", "chat", a.ID)
	two := newInstance(t, st, "app-000000000002", "chat-2", "chat", a.ID)
	three := newInstance(t, st, "app-000000000003", "chat-3", "chat", a.ID)
	pool := []int{28801, 28802}

	assign := func(id string, pool []int) int {
		t.Helper()
		port, err := st.AssignAppEntryPort(id, pool)
		if err != nil {
			t.Fatal(err)
		}
		return port
	}
	if got := assign(one.ID, pool); got != 28801 {
		t.Fatalf("first = %d", got)
	}
	if got := assign(one.ID, pool); got != 28801 {
		t.Fatalf("again = %d, want the port it holds", got)
	}
	if got := assign(two.ID, pool); got != 28802 {
		t.Fatalf("second = %d", got)
	}
	if got := assign(three.ID, pool); got != 0 {
		t.Fatalf("full pool = %d, want 0", got)
	}
	if row, _ := st.AppInstanceByID(three.ID); row.EntryPort != 0 {
		t.Fatalf("instance without a port holds %d", row.EntryPort)
	}
	if row, err := st.AppInstanceByEntryPort(28802); err != nil || row.ID != two.ID {
		t.Fatalf("by port = %+v, %v", row, err)
	}

	// The pool changed: a port outside it is replaced by a free one inside.
	if got := assign(one.ID, []int{28802, 28803}); got != 28803 {
		t.Fatalf("moved = %d, want 28803", got)
	}
	// Deleting an instance frees its port.
	if _, err := st.DeleteAppInstance(two.ID); err != nil {
		t.Fatal(err)
	}
	if got := assign(three.ID, pool); got != 28801 {
		t.Fatalf("after the move = %d, want the freed 28801", got)
	}
	if _, err := st.AssignAppEntryPort("app-00000000dead", pool); !errors.Is(err, approw.ErrNotFound) {
		t.Fatalf("missing instance: %v", err)
	}
}
