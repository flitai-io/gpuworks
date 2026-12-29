package logstore

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// TestConcurrentPartitionDropDoesNotFailReadsOrSync reproduces the race where
// retention or replica eviction drops an older day partition after
// listPartitions listed it, while Search, Histogram, ExportAfterWithOptions,
// SyncCursors, and WatermarkMS are scanning partitions.
func TestConcurrentPartitionDropDoesNotFailReadsOrSync(t *testing.T) {
	st, err := OpenSQLite(filepath.Join(t.TempDir(), "logs.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	baseDay := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	seedDay := func(offset int) error {
		ts := baseDay.AddDate(0, 0, offset).UnixMilli()
		return st.Append([]Entry{
			{Instance: "inst-a", Node: "n1", Level: LevelInfo, Source: SourceInstance, TimeMS: ts, Line: "hello needle"},
			{Instance: "inst-a", Node: "n1", Level: LevelError, Source: SourceInstance, TimeMS: ts + 1000, Line: "error needle"},
		})
	}
	for i := range 6 {
		if err := seedDay(i); err != nil {
			t.Fatal(err)
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var wg sync.WaitGroup
	errCh := make(chan error, 16)
	report := func(err error) {
		select {
		case errCh <- err:
			cancel()
		default:
		}
	}

	// Writer repeatedly creates new days and drops the oldest day.
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 6; i < 46; i++ {
			if ctx.Err() != nil {
				return
			}
			if err := seedDay(i); err != nil {
				report(err)
				return
			}
			if _, _, err := DropOldestDay(ctx, st); err != nil && ctx.Err() == nil {
				report(err)
				return
			}
		}
		cancel()
	}()

	// Readers hammer Search (plain + FTS + WithTotal), Histogram (plain + FTS),
	// ExportAfterWithOptions (both data query and remaining<=0 dayHasRowsAfter),
	// SyncCursors, and WatermarkMS concurrently with DropOldestDay.
	for _, fn := range []func() error{
		func() error {
			_, err := st.Search(Filter{Limit: 10, WithTotal: true})
			return err
		},
		func() error {
			_, err := st.Search(Filter{Query: "needle", Limit: 10, WithTotal: true})
			return err
		},
		func() error {
			_, err := st.Histogram(Filter{}, 60_000)
			return err
		},
		func() error {
			_, err := st.Histogram(Filter{Query: "needle"}, 60_000)
			return err
		},
		func() error {
			_, err := ExportAfterWithOptions(ctx, st, nil, SyncExportOptions{Limit: 1})
			return err
		},
		func() error {
			_, err := SyncCursors(st)
			return err
		},
		func() error {
			_, err := WatermarkMS(st)
			return err
		},
	} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for ctx.Err() == nil {
				if err := fn(); err != nil && ctx.Err() == nil {
					report(err)
					return
				}
			}
		}()
	}

	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent partition drop failed reader/sync: %v", err)
	}
}
