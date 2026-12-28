package logstore

import (
	"context"
	"testing"
	"time"
)

// TestContextMissingPartitionReturnsEmptyWithNegativeMatchIndex pins GWKS-1236:
// querying Context for a day partition that does not exist (empty store,
// post-retention pruned day, future date, or out-of-range timestamp) must
// return an empty window with matchIndex == -1 and nil error, never a
// "no such table" SQLite error.
func TestContextMissingPartitionReturnsEmptyWithNegativeMatchIndex(t *testing.T) {
	s := newStore(t)

	// 1. Completely empty store (no partitions exist yet).
	rows, idx, err := s.Context("inst-a", "", 1766157083000, 1, 2, 2)
	if err != nil {
		t.Fatalf("empty store Context error: %v", err)
	}
	if len(rows) != 0 || idx != -1 {
		t.Fatalf("empty store Context = (%d rows, idx=%d), want (0, -1)", len(rows), idx)
	}

	// 2. Seed an old day and a current day, then prune the old day via Retain.
	oldDay := time.Date(2026, 1, 10, 12, 0, 0, 0, time.UTC)
	keepDay := time.Date(2026, 1, 20, 12, 0, 0, 0, time.UTC)
	if err := s.Append([]Entry{
		{Instance: "inst-a", Node: "node-1", TimeMS: oldDay.UnixMilli(), Level: LevelInfo, Source: SourceInstance, Line: "pruned line"},
		{Instance: "inst-a", Node: "node-1", TimeMS: keepDay.UnixMilli(), Level: LevelInfo, Source: SourceInstance, Line: "kept line"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.Retain(context.Background(), keepDay.Add(-24*time.Hour).UnixMilli()); err != nil {
		t.Fatal(err)
	}

	// Pruned partition returns empty window + matchIndex -1.
	rows, idx, err = s.Context("inst-a", "", oldDay.UnixMilli(), 1, 2, 2)
	if err != nil {
		t.Fatalf("pruned partition Context error: %v", err)
	}
	if len(rows) != 0 || idx != -1 {
		t.Fatalf("pruned partition Context = (%d rows, idx=%d), want (0, -1)", len(rows), idx)
	}

	// 3. Future date (2100-01-01) and extreme timestamp.
	for _, ts := range []int64{4102444800000, 9999999999999999} {
		rows, idx, err = s.Context("inst-a", "", ts, 1, 2, 2)
		if err != nil {
			t.Fatalf("future ts=%d Context error: %v", ts, err)
		}
		if len(rows) != 0 || idx != -1 {
			t.Fatalf("future ts=%d Context = (%d rows, idx=%d), want (0, -1)", ts, len(rows), idx)
		}
	}

	// 4. Backend errors (closed DB) must still surface as errors, not be masked.
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Context("inst-a", "", keepDay.UnixMilli(), 1, 2, 2); err == nil {
		t.Fatal("expected error from Context on closed store")
	}
}

// TestContextAnchorRespectsInstanceAndNodeScope pins GWKS-1237: the anchor
// lookup in Context must enforce the same instance/node scope as the before
// and after queries so an anchor ID belonging to another instance, another
// node, or source=server is never returned under an unrelated scope.
func TestContextAnchorRespectsInstanceAndNodeScope(t *testing.T) {
	s := newStore(t)
	base := time.Date(2026, 6, 15, 10, 0, 0, 0, time.UTC).UnixMilli()
	if err := s.Append([]Entry{
		{Instance: "", Node: "", TimeMS: base + 1000, Level: LevelWarn, Source: SourceServer, Line: "slow http request"},
		{Instance: "inst-a", Node: "node-1", TimeMS: base + 2000, Level: LevelInfo, Source: SourceInstance, Line: "inst-a line 1"},
		{Instance: "inst-a", Node: "node-1", TimeMS: base + 4000, Level: LevelInfo, Source: SourceInstance, Line: "inst-a line 2"},
		{Instance: "inst-b", Node: "node-2", TimeMS: base + 3000, Level: LevelError, Source: SourceInstance, Line: "inst-b secret error"},
		{Instance: "", Node: "node-1", TimeMS: base + 5000, Level: LevelWarn, Source: SourceAgent, Line: "agent warning on node-1"},
		{Instance: "", Node: "node-2", TimeMS: base + 6000, Level: LevelWarn, Source: SourceAgent, Line: "agent warning on node-2"},
	}); err != nil {
		t.Fatal(err)
	}

	find := func(q string) Entry {
		t.Helper()
		res, err := s.Search(Filter{Query: q, Limit: 1})
		if err != nil || len(res.Entries) != 1 {
			t.Fatalf("find %q: err=%v entries=%+v", q, err, res.Entries)
		}
		return res.Entries[0]
	}
	serverRow := find(`"slow http request"`)
	instARow := find(`"inst-a line 1"`)
	instBRow := find(`"inst-b secret error"`)
	agent1Row := find(`"agent warning on node-1"`)

	// Nonexistent instance with server row's ID must not leak the server row.
	rows, idx, err := s.Context("definitely-no-such-instance", "", serverRow.TimeMS, serverRow.ID, 5, 5)
	if err != nil {
		t.Fatalf("Context nonexistent instance: %v", err)
	}
	if len(rows) != 0 || idx != -1 {
		t.Fatalf("nonexistent instance got (%+v, idx=%d), want empty with idx=-1", rows, idx)
	}

	// Nonexistent node with server row's ID must not leak the server row.
	rows, idx, err = s.Context("", "definitely-no-such-node", serverRow.TimeMS, serverRow.ID, 5, 5)
	if err != nil {
		t.Fatalf("Context nonexistent node: %v", err)
	}
	if len(rows) != 0 || idx != -1 {
		t.Fatalf("nonexistent node got (%+v, idx=%d), want empty with idx=-1", rows, idx)
	}

	// Cross-instance anchor ID: inst-a requesting inst-b's row ID gets only
	// inst-a's neighbouring rows with matchIndex == -1.
	rows, idx, err = s.Context("inst-a", "", instBRow.TimeMS, instBRow.ID, 5, 5)
	if err != nil {
		t.Fatalf("Context cross-instance: %v", err)
	}
	if idx != -1 {
		t.Fatalf("cross-instance matchIndex = %d, want -1 (rows=%+v)", idx, rows)
	}
	if len(rows) != 2 {
		t.Fatalf("cross-instance rows = %+v, want inst-a's 2 neighbouring rows", rows)
	}
	for _, r := range rows {
		if r.Instance != "inst-a" {
			t.Fatalf("cross-instance leaked row: %+v", r)
		}
	}

	// Cross-node anchor ID: node-2 requesting node-1's agent row ID gets only
	// node-2's rows with matchIndex == -1.
	rows, idx, err = s.Context("", "node-2", agent1Row.TimeMS, agent1Row.ID, 5, 5)
	if err != nil {
		t.Fatalf("Context cross-node: %v", err)
	}
	if idx != -1 {
		t.Fatalf("cross-node matchIndex = %d, want -1 (rows=%+v)", idx, rows)
	}
	for _, r := range rows {
		if r.Node != "node-2" {
			t.Fatalf("cross-node leaked row: %+v", r)
		}
	}

	// Positive cases: matching instance and matching node still locate their anchor.
	rows, idx, err = s.Context("inst-a", "node-1", instARow.TimeMS, instARow.ID, 5, 5)
	if err != nil || idx < 0 || idx >= len(rows) || rows[idx].ID != instARow.ID {
		t.Fatalf("valid instance anchor: err=%v idx=%d rows=%+v", err, idx, rows)
	}
	rows, idx, err = s.Context("", "node-1", agent1Row.TimeMS, agent1Row.ID, 5, 5)
	if err != nil || idx < 0 || idx >= len(rows) || rows[idx].ID != agent1Row.ID {
		t.Fatalf("valid node anchor: err=%v idx=%d rows=%+v", err, idx, rows)
	}
}
