package opsstats

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"time"

	"gpuworks.ai/gpuworks/internal/server/metering"
	"gpuworks.ai/gpuworks/internal/server/rollup"
)

type spoolStampGroup struct {
	stamp   int64
	rowSeen bool
	files   []string
}

// RecoverUsageSpool replays any un-flushed token usage segments left on disk
// by an earlier crashed process into the main database via FlushTokenUsage.
// Replay is idempotent across repeated crashes and retries:
//   - flushing-<writer>-<stamp>-* segments are replayed as Pending writes for
//     their original writer so FlushTokenUsage skips any stamp already
//     committed (p.Stamp <= metering_writers.last_flush_ms);
//   - active-* segments were never sent to FlushTokenUsage, so they are first
//     atomically renamed to flushing-<freshRecoveryWriter>-<now>-0-* and then
//     flushed with Final: true, making even a crash after commit before
//     unlink idempotent on the next start.
func (s *Service) RecoverUsageSpool(ctx context.Context) error {
	if s.spool == nil || !s.spool.HasPendingRecovery() {
		return nil
	}
	w := s.tokens
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.finalGivenUp {
		return nil
	}
	memberID := w.member()

	sp := s.spool
	sp.recoverMu.Lock()
	defer sp.recoverMu.Unlock()
	if len(sp.toRecover) == 0 {
		sp.hasPending.Store(false)
		return nil
	}

	flushingByWriter := map[string]map[int64]*spoolStampGroup{}
	var activeFiles []string
	var remaining []string
	for _, p := range sp.toRecover {
		base := filepath.Base(p)
		if writer, stamp, rowSeen, _, ok := parseFlushingSpoolName(base); ok {
			byStamp := flushingByWriter[writer]
			if byStamp == nil {
				byStamp = map[int64]*spoolStampGroup{}
				flushingByWriter[writer] = byStamp
			}
			g := byStamp[stamp]
			if g == nil {
				g = &spoolStampGroup{stamp: stamp, rowSeen: rowSeen}
				byStamp[stamp] = g
			}
			g.rowSeen = g.rowSeen || rowSeen
			g.files = append(g.files, p)
			continue
		}
		if _, _, ok := parseActiveSpoolName(base); ok {
			activeFiles = append(activeFiles, p)
			continue
		}
		remaining = append(remaining, p)
	}

	var firstErr error
	keepErr := func(err error) {
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}

	remFlushing, stopped, err := s.recoverFlushingSegmentsLocked(ctx, w, sp, memberID, flushingByWriter)
	keepErr(err)
	remaining = append(remaining, remFlushing...)
	if stopped {
		remaining = append(remaining, activeFiles...)
		slices.Sort(remaining)
		sp.toRecover = remaining
		sp.hasPending.Store(len(remaining) > 0)
		return firstErr
	}

	remActive, err := s.recoverActiveSegmentsLocked(ctx, w, sp, memberID, activeFiles)
	keepErr(err)
	remaining = append(remaining, remActive...)

	slices.Sort(remaining)
	sp.toRecover = remaining
	sp.hasPending.Store(len(remaining) > 0)
	return firstErr
}

func collectWriterFiles(byStamp map[int64]*spoolStampGroup) []string {
	var out []string
	for _, g := range byStamp {
		out = append(out, g.files...)
	}
	return out
}

func (s *Service) recoverFlushingSegmentsLocked(
	ctx context.Context,
	w *tokenWriter,
	sp *usageSpool,
	memberID int64,
	flushingByWriter map[string]map[int64]*spoolStampGroup,
) (remaining []string, stopped bool, firstErr error) {
	writers := make([]string, 0, len(flushingByWriter))
	for writer := range flushingByWriter {
		writers = append(writers, writer)
	}
	slices.Sort(writers)

	for idx, writer := range writers {
		byStamp := flushingByWriter[writer]
		stamps := make([]int64, 0, len(byStamp))
		for st := range byStamp {
			stamps = append(stamps, st)
		}
		slices.Sort(stamps)

		var pending []PendingUsage
		var allFiles []string
		var maxStamp int64
		var rowSeen bool
		var totalRecords int64
		var readErr error
		for _, st := range stamps {
			g := byStamp[st]
			if st > maxStamp {
				maxStamp = st
			}
			rowSeen = rowSeen || g.rowSeen
			allFiles = append(allFiles, g.files...)
			delta := map[rollup.UsageKey]rollup.Usage{}
			for _, f := range g.files {
				recs, trailing, err := readUsageSpoolFile(f, delta)
				if err != nil {
					if errors.Is(err, errUnsupportedSpoolHeader) {
						s.log.Warn("usage spool recovery: unsupported flushing segment skipped", "file", filepath.Base(f), "err", err)
						continue
					}
					s.log.Warn("usage spool recovery: transient read failure on flushing segment; kept for retry", "file", filepath.Base(f), "err", err)
					readErr = err
					break
				}
				if trailing > 0 {
					s.log.Warn("usage spool recovery: discarded corrupt/torn trailing bytes", "file", filepath.Base(f), "bytes", trailing)
				}
				totalRecords += recs
			}
			if readErr != nil {
				break
			}
			if len(delta) > 0 {
				pending = append(pending, PendingUsage{Stamp: st, Delta: delta})
			}
		}
		if readErr != nil {
			if firstErr == nil {
				firstErr = readErr
			}
			// Keep every file of this writer untouched without advancing its
			// LastFlushMS so a later retry recovers the complete set.
			remaining = append(remaining, collectWriterFiles(byStamp)...)
			continue
		}
		if len(pending) == 0 {
			sp.RemoveFiles(allFiles)
			continue
		}
		now := s.now()
		nowMS := now.UnixMilli()
		flushStamp := metering.NextStamp(nowMS, maxStamp)
		out, err := w.write(ctx, TokenFlush{
			Writer: writer, MemberID: memberID, AtMS: nowMS, Stamp: flushStamp,
			Pending: pending, Final: true, RowSeen: rowSeen,
		})
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			remaining = append(remaining, allFiles...)
			if errors.Is(err, ErrStopWriteNotSent) {
				w.finalGivenUp = true
				for _, restWriter := range writers[idx+1:] {
					remaining = append(remaining, collectWriterFiles(flushingByWriter[restWriter])...)
				}
				return remaining, true, firstErr
			}
			continue
		}
		if out.LateRows > 0 {
			s.mu.Lock()
			s.last.LateRows += int64(out.LateRows)
			s.mu.Unlock()
		}
		if out.Dropped > 0 {
			s.log.Warn("recovered token usage writes of unknown outcome dropped: writer's row was forgotten",
				"writer", writer, "dropped_writes", out.Dropped, "dropped_rows", out.DroppedRows,
				"requests", out.DroppedRequests, "recorded_hour", time.UnixMilli(out.DroppedRecordedHourMS).UTC())
		}
		if out.DroppedRows > 0 {
			s.recordDroppedForgotten(out.DroppedRows, now, memberID)
		}
		s.log.Info("recovered pending token usage from crash spool",
			"writer", writer, "records", totalRecords, "rows", out.Rows, "resolved", out.Resolved, "late_rows", out.LateRows)
		sp.RemoveFiles(allFiles)
	}
	return remaining, false, firstErr
}

func (s *Service) recoverActiveSegmentsLocked(
	ctx context.Context,
	w *tokenWriter,
	sp *usageSpool,
	memberID int64,
	activeFiles []string,
) (remaining []string, firstErr error) {
	if len(activeFiles) == 0 {
		return nil, nil
	}
	delta := map[rollup.UsageKey]rollup.Usage{}
	var nonEmpty []string
	var empty []string
	var totalRecords int64
	for _, f := range activeFiles {
		fileDelta := map[rollup.UsageKey]rollup.Usage{}
		recs, trailing, err := readUsageSpoolFile(f, fileDelta)
		if err != nil {
			if errors.Is(err, errUnsupportedSpoolHeader) {
				s.log.Warn("usage spool recovery: unsupported active segment skipped", "file", filepath.Base(f), "err", err)
				empty = append(empty, f)
				continue
			}
			s.log.Warn("usage spool recovery: transient read failure on active segment; kept for retry", "file", filepath.Base(f), "err", err)
			if firstErr == nil {
				firstErr = err
			}
			remaining = append(remaining, f)
			continue
		}
		if trailing > 0 {
			s.log.Warn("usage spool recovery: discarded corrupt/torn trailing bytes", "file", filepath.Base(f), "bytes", trailing)
		}
		if recs == 0 {
			empty = append(empty, f)
			continue
		}
		totalRecords += recs
		nonEmpty = append(nonEmpty, f)
		for k, u := range fileDelta {
			sum := delta[k]
			sum.Add(u)
			delta[k] = sum
		}
	}
	sp.RemoveFiles(empty)
	if len(nonEmpty) == 0 {
		return remaining, firstErr
	}

	now := s.now()
	nowMS := now.UnixMilli()
	pendingStamp := nowMS
	if pendingStamp <= 0 {
		pendingStamp = 1
	}
	recWriter := newWriterID()
	sealed := make([]sealedSpoolFile, 0, len(nonEmpty))
	var renameFailed bool
	for i, orig := range nonEmpty {
		dst := filepath.Join(sp.dir, formatFlushingSpoolName(recWriter, pendingStamp, false, uint64(i+1)))
		if err := sp.rename(orig, dst); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if firstErr == nil {
				firstErr = err
			}
			remaining = append(remaining, orig)
			renameFailed = true
			continue
		}
		sealed = append(sealed, sealedSpoolFile{flushing: dst, active: orig, renamed: true})
	}
	if renameFailed {
		// Re-read only the files that were actually renamed so we do not
		// double-count any file that failed to rename and stayed in remaining.
		delta = map[rollup.UsageKey]rollup.Usage{}
		totalRecords = 0
		for _, sf := range sealed {
			if recs, _, err := readUsageSpoolFile(sf.flushing, delta); err == nil {
				totalRecords += recs
			}
		}
	}
	sealedPaths := make([]string, len(sealed))
	for i, sf := range sealed {
		sealedPaths[i] = sf.flushing
	}
	if len(sealed) == 0 || len(delta) == 0 {
		sp.RemoveFiles(sealedPaths)
		return remaining, firstErr
	}
	out, err := w.write(ctx, TokenFlush{
		Writer: recWriter, MemberID: memberID, AtMS: nowMS, Stamp: pendingStamp + 1,
		Pending: []PendingUsage{{Stamp: pendingStamp, Delta: delta}},
		Final:   true, RowSeen: false,
	})
	if err != nil {
		if firstErr == nil {
			firstErr = err
		}
		if errors.Is(err, ErrStopWriteNotSent) {
			w.finalGivenUp = true
		}
		if errors.Is(err, ErrTokenWriteRolledBack) {
			// The write certainly did not commit: rename back to active-* so
			// prolonged outages (>23h) never hit MayBeForgotten on a flushing
			// stamp that never landed.
			for _, sf := range sealed {
				if rerr := sp.rename(sf.flushing, sf.active); rerr == nil {
					remaining = append(remaining, sf.active)
				} else {
					remaining = append(remaining, sf.flushing)
				}
			}
			return remaining, firstErr
		}
		remaining = append(remaining, sealedPaths...)
		return remaining, firstErr
	}
	if out.LateRows > 0 {
		s.mu.Lock()
		s.last.LateRows += int64(out.LateRows)
		s.mu.Unlock()
	}
	s.log.Info("recovered unflushed token usage from crash spool",
		"writer", recWriter, "records", totalRecords, "rows", out.Rows, "late_rows", out.LateRows)
	sp.RemoveFiles(sealedPaths)
	return remaining, firstErr
}
