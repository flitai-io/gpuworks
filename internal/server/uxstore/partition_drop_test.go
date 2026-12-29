package uxstore

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/uxrecord"
)

func TestScanDayRejectsMalformedDay(t *testing.T) {
	c := newClock(day0)
	s, _ := openTest(t, testOpts(c))
	for _, bad := range []string{"", "2026101", "202610123", "20261301", "20261012; DROP TABLE req_20261012--", "../20261012"} {
		err := s.ScanDay(context.Background(), bad, 1e15, func(uxrecord.Request) error {
			t.Fatalf("callback invoked for malformed day %q", bad)
			return nil
		})
		if !errors.Is(err, ErrBadQuery) {
			t.Fatalf("ScanDay(%q) = %v, want ErrBadQuery", bad, err)
		}
	}
}

func TestScanDayHandlesPartitionDroppedBetweenPages(t *testing.T) {
	c := newClock(day0)
	opts := testOpts(c)
	opts.RowsPerSecond = 10 * scanPage
	s, _ := openTest(t, opts)
	for i := 0; i < scanPage+5; i++ {
		s.Observe(okReq(fmt.Sprintf("r-%d", i), 1, ms(day0)+int64(i)*1000))
	}
	mustSync(t, s, false)

	dropped := false
	seen := 0
	err := s.ScanDay(context.Background(), "20261012", ms(day0)+1e9, func(uxrecord.Request) error {
		seen++
		if !dropped {
			dropped = true
			if _, _, dropErr := s.DropOldestDay(); dropErr != nil {
				return dropErr
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("ScanDay across dropped partition returned error: %v", err)
	}
	if seen != scanPage {
		t.Fatalf("seen = %d, want first page (%d rows) before drop", seen, scanPage)
	}
}

func TestConcurrentPartitionDropDoesNotFailSync(t *testing.T) {
	baseDay := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	s, err := Open(filepath.Join(t.TempDir(), "ux.db"), Options{Now: func() time.Time { return baseDay.AddDate(0, 0, 60) }})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()

	seedDay := func(offset int) error {
		ts := baseDay.AddDate(0, 0, offset).UnixMilli()
		s.Observe(uxrecord.Request{
			ID: fmt.Sprintf("r-%d", offset), DeploymentID: 1, ReceivedMS: ts,
			Status: 200, EndMS: 50, Usage: true, PromptTokens: 10, CompletionTokens: 10, Weight: 1,
		})
		return s.Sync()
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
			if _, _, err := s.DropOldestDay(); err != nil && ctx.Err() == nil {
				report(err)
				return
			}
		}
		cancel()
	}()

	for _, fn := range []func() error{
		func() error {
			_, err := s.ExportAfterWithOptions(ctx, nil, SyncExportOptions{Limit: 100})
			return err
		},
		func() error {
			_, err := s.SyncCursors(ctx)
			return err
		},
		func() error {
			_, err := s.WatermarkMS()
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
		t.Fatalf("concurrent partition drop failed uxstore sync: %v", err)
	}
}
