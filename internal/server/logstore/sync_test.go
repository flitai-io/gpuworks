package logstore

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestIncrementalSyncPreservesIDsFTSAndIdempotency(t *testing.T) {
	ctx := context.Background()
	srcPath := filepath.Join(t.TempDir(), "src-logs.db")
	dstPath := filepath.Join(t.TempDir(), "dst-logs.db")

	src, err := OpenSQLite(srcPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = src.Close() }()

	dst, err := OpenSQLiteReplica(dstPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dst.Close() }()

	var autoVacuum int
	if err := dst.(*sqliteStore).writer.QueryRow(`PRAGMA auto_vacuum`).Scan(&autoVacuum); err != nil {
		t.Fatal(err)
	}
	if autoVacuum != 2 {
		t.Fatalf("replica auto_vacuum = %d, want 2 (INCREMENTAL)", autoVacuum)
	}

	day1 := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC).UnixMilli()
	day2 := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC).UnixMilli()
	if err := src.Append([]Entry{
		{Instance: "inst-a", Node: "n1", Level: LevelInfo, Source: SourceInstance, TimeMS: day1, Line: "day1 before"},
		{Instance: "inst-a", Node: "n1", Level: LevelError, Source: SourceInstance, TimeMS: day1 + 1000, Line: "day1 needle error"},
		{Instance: "inst-a", Node: "n1", Level: LevelInfo, Source: SourceInstance, TimeMS: day1 + 2000, Line: "day1 after"},
		{Instance: "inst-a", Node: "n1", Level: LevelWarn, Source: SourceInstance, TimeMS: day2, Line: "day2 needle warn"},
	}); err != nil {
		t.Fatal(err)
	}

	// Sync in small batches (limit=2).
	cur, err := SyncCursors(dst)
	if err != nil {
		t.Fatal(err)
	}
	b1, err := ExportAfter(ctx, src, cur, 2)
	if err != nil {
		t.Fatal(err)
	}
	if !b1.HasMore {
		t.Fatalf("expected HasMore=true on first batch")
	}
	if err := ApplySyncBatch(ctx, dst, b1); err != nil {
		t.Fatal(err)
	}
	// Replay b1 idempotently (must not duplicate rows or FTS5 entries).
	if err := ApplySyncBatch(ctx, dst, b1); err != nil {
		t.Fatal(err)
	}

	cur, err = SyncCursors(dst)
	if err != nil {
		t.Fatal(err)
	}
	b2, err := ExportAfter(ctx, src, cur, 10)
	if err != nil {
		t.Fatal(err)
	}
	if b2.HasMore {
		t.Fatalf("expected HasMore=false on final batch")
	}
	if err := ApplySyncBatch(ctx, dst, b2); err != nil {
		t.Fatal(err)
	}

	// FTS5 search finds exact 2 matches (zero duplicates from replay).
	res, err := dst.Search(Filter{Query: "needle", WithTotal: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Entries) != 2 || res.Total != 2 {
		t.Fatalf("FTS search = %d entries total=%d, want 2", len(res.Entries), res.Total)
	}

	// Context window using original src IDs resolves identically on replica.
	srcErr, err := src.Search(Filter{Query: "day1 needle", Limit: 1})
	if err != nil || len(srcErr.Entries) != 1 {
		t.Fatalf("src search = %+v, %v", srcErr, err)
	}
	anchor := srcErr.Entries[0]
	rows, matchIdx, err := dst.Context(anchor.Instance, anchor.Node, anchor.TimeMS, anchor.ID, 1, 1)
	if err != nil || matchIdx != 1 || len(rows) != 3 {
		t.Fatalf("dst Context = len=%d matchIdx=%d err=%v, want 3, 1, nil", len(rows), matchIdx, err)
	}

	wm, err := WatermarkMS(dst)
	if err != nil || wm != day2 {
		t.Fatalf("WatermarkMS = %d, %v; want %d", wm, err, day2)
	}

	// DropOldestDay drops day1 and keeps day2 cleanly.
	dropped, empty, err := DropOldestDay(ctx, dst)
	if err != nil || !dropped || empty {
		t.Fatalf("DropOldestDay = dropped=%v empty=%v err=%v", dropped, empty, err)
	}
	if err := IncrementalVacuum(ctx, dst, 0); err != nil {
		t.Fatal(err)
	}
	afterDrop, err := dst.Search(Filter{Limit: 10})
	if err != nil || len(afterDrop.Entries) != 1 || afterDrop.Entries[0].TimeMS != day2 {
		t.Fatalf("entries after DropOldestDay = %+v, %v", afterDrop.Entries, err)
	}
}
