package uxstore

import (
	"context"
	"database/sql"
	"fmt"

	"gpuworks.ai/gpuworks/internal/server/uxrecord"
)

// ExportAfter reads up to limit request rows (seq > cursor.ReqSeq) and any
// updated 5-minute aggregate buckets per UTC day (newest day first so live
// traffic is never starved behind historical backfill).
func (s *Store) ExportAfter(ctx context.Context, cursors map[string]SyncDayCursor, limit int) (SyncBatch, error) {
	return s.ExportAfterWithOptions(ctx, cursors, SyncExportOptions{Limit: limit})
}

// ExportAfterWithOptions exports incremental UX rows and aggregate buckets
// newest-day-first while skipping any day <= opts.SkipThroughDay. Each day is
// read inside a read transaction so req_/cnt_/lat_/grid_ observe one WAL
// snapshot and a partition dropped concurrently is skipped cleanly.
func (s *Store) ExportAfterWithOptions(ctx context.Context, cursors map[string]SyncDayCursor, opts SyncExportOptions) (SyncBatch, error) {
	limit := opts.Limit
	if limit <= 0 {
		limit = DefaultSyncBatchLimit
	}
	// listDays returns newest-first: replicate newest days first so live data
	// is never starved behind historical backfill.
	days, err := listDays(s.reader)
	if err != nil {
		return SyncBatch{}, err
	}
	tenancy, err := s.Tenancy()
	if err != nil {
		return SyncBatch{}, err
	}
	batch := SyncBatch{Tenancy: tenancy, ActiveDays: days}
	remaining := limit

	for _, day := range days {
		if opts.SkipThroughDay != "" && day <= opts.SkipThroughDay {
			continue
		}
		if err := ctx.Err(); err != nil {
			return SyncBatch{}, err
		}
		dayBatch, more, ok, err := s.exportDay(ctx, day, cursors[day], remaining)
		if err != nil {
			return SyncBatch{}, err
		}
		if !ok {
			continue
		}
		remaining -= len(dayBatch.Reqs)
		if more {
			batch.HasMore = true
		}
		if len(dayBatch.Reqs) > 0 || len(dayBatch.Cnt) > 0 || len(dayBatch.Lat) > 0 || len(dayBatch.Grid) > 0 {
			batch.Days = append(batch.Days, dayBatch)
		}
		if batch.HasMore {
			break
		}
	}
	return batch, nil
}

// exportDay reads one day's incremental request rows and aggregate buckets
// inside one read transaction. ok is false when the day's partition was
// concurrently dropped after listDays.
func (s *Store) exportDay(ctx context.Context, day string, cur SyncDayCursor, remaining int) (SyncDayBatch, bool, bool, error) {
	tx, err := s.beginReadTx(ctx)
	if err != nil {
		return SyncDayBatch{}, false, false, err
	}
	defer func() { _ = tx.Rollback() }()

	dayBatch := SyncDayBatch{Day: day}
	more := false
	if remaining > 0 {
		reqs, hasMore, err := exportDayReqs(ctx, tx, day, cur.ReqSeq, remaining)
		if isNoSuchTable(err) {
			return SyncDayBatch{}, false, false, nil
		}
		if err != nil {
			return SyncDayBatch{}, false, false, err
		}
		dayBatch.Reqs = reqs
		more = hasMore
	}

	maxBucket, sumTotal, err := dayBucketSummary(ctx, tx, day)
	if isNoSuchTable(err) {
		return SyncDayBatch{}, false, false, nil
	}
	if err != nil {
		return SyncDayBatch{}, false, false, err
	}
	dayBatch.MaxBucketMS = maxBucket
	dayBatch.BucketTotal = sumTotal

	cutoff := int64(0)
	if cur.BucketMS > bucketMS {
		cutoff = cur.BucketMS - bucketMS
	}
	prevTotal, err := dayBucketSumBefore(ctx, tx, day, cutoff)
	if isNoSuchTable(err) {
		return SyncDayBatch{}, false, false, nil
	}
	if err != nil {
		return SyncDayBatch{}, false, false, err
	}
	olderChanged := cutoff > 0 && prevTotal != cur.PrevTotal
	if sumTotal > 0 && (maxBucket != cur.BucketMS || sumTotal != cur.BucketTotal || olderChanged) {
		startBucket := cutoff
		if olderChanged {
			// A late-finishing request updated a bucket older than
			// (cur.BucketMS - bucketMS): resync the day's buckets once.
			startBucket = 0
		}
		dayBatch.Cnt, err = exportDayCnt(ctx, tx, day, startBucket)
		if isNoSuchTable(err) {
			return SyncDayBatch{}, false, false, nil
		}
		if err != nil {
			return SyncDayBatch{}, false, false, err
		}
		dayBatch.Lat, err = exportDayLat(ctx, tx, day, startBucket)
		if isNoSuchTable(err) {
			return SyncDayBatch{}, false, false, nil
		}
		if err != nil {
			return SyncDayBatch{}, false, false, err
		}
		dayBatch.Grid, err = exportDayGrid(ctx, tx, day, startBucket)
		if isNoSuchTable(err) {
			return SyncDayBatch{}, false, false, nil
		}
		if err != nil {
			return SyncDayBatch{}, false, false, err
		}
	}
	return dayBatch, more, true, nil
}

func exportDayReqs(ctx context.Context, tx *sql.Tx, day string, afterSeq int64, limit int) ([]SyncReqRow, bool, error) {
	rows, err := tx.QueryContext(ctx, fmt.Sprintf(
		`SELECT %s FROM %s%s r WHERE r.seq > ? ORDER BY r.seq ASC LIMIT ?`, reqColumns, reqPrefix, day),
		afterSeq, limit+1)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = rows.Close() }()
	var out []SyncReqRow
	more := false
	for rows.Next() {
		if len(out) >= limit {
			more = true
			break
		}
		var seq int64
		req, err := scanRequest(rows, &seq)
		if err != nil {
			return nil, false, err
		}
		out = append(out, SyncReqRow{Seq: seq, Req: req})
	}
	return out, more, rows.Err()
}

func dayBucketSummary(ctx context.Context, tx *sql.Tx, day string) (maxBucket, sumTotal int64, err error) {
	err = tx.QueryRowContext(ctx, fmt.Sprintf(
		`SELECT COALESCE(MAX(bucket_ms), 0), COALESCE(SUM(total), 0) FROM %s%s`, cntPrefix, day)).Scan(&maxBucket, &sumTotal)
	return maxBucket, sumTotal, err
}

func dayBucketSumBefore(ctx context.Context, tx *sql.Tx, day string, beforeBucket int64) (int64, error) {
	if beforeBucket <= 0 {
		return 0, nil
	}
	var sum int64
	err := tx.QueryRowContext(ctx, fmt.Sprintf(
		`SELECT COALESCE(SUM(total), 0) FROM %s%s WHERE bucket_ms < ?`, cntPrefix, day), beforeBucket).Scan(&sum)
	return sum, err
}

func exportDayCnt(ctx context.Context, tx *sql.Tx, day string, startBucket int64) ([]SyncCntRow, error) {
	rows, err := tx.QueryContext(ctx, fmt.Sprintf(
		`SELECT bucket_ms, deployment_id, total, with_usage, with_cache FROM %s%s WHERE bucket_ms >= ? ORDER BY bucket_ms ASC, deployment_id ASC`,
		cntPrefix, day), startBucket)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []SyncCntRow
	for rows.Next() {
		var r SyncCntRow
		if err := rows.Scan(&r.BucketMS, &r.DeploymentID, &r.Total, &r.WithUsage, &r.WithCache); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func exportDayGrid(ctx context.Context, tx *sql.Tx, day string, startBucket int64) ([]SyncGridRow, error) {
	rows, err := tx.QueryContext(ctx, fmt.Sprintf(
		`SELECT bucket_ms, deployment_id, kind, x, y, n FROM %s%s WHERE bucket_ms >= ? ORDER BY bucket_ms ASC, deployment_id ASC, kind ASC, x ASC, y ASC`,
		gridPrefix, day), startBucket)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []SyncGridRow
	for rows.Next() {
		var r SyncGridRow
		if err := rows.Scan(&r.BucketMS, &r.DeploymentID, &r.Kind, &r.X, &r.Y, &r.N); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func exportDayLat(ctx context.Context, tx *sql.Tx, day string, startBucket int64) ([]SyncLatRow, error) {
	rows, err := tx.QueryContext(ctx, fmt.Sprintf(
		`SELECT bucket_ms, deployment_id, requests, e2e_ms, gateway_ms, preprocess_ms, queue_ms, prefill_ms,
		waiting_ms, thinking_ms, answering_ms, tail_ms, prefill_speed_tokens, prefill_speed_ms,
		thinking_speed_tokens, thinking_speed_ms, answering_speed_tokens, answering_speed_ms,
		decode_speed_tokens, decode_speed_ms, pd_prefill_ms
		FROM %s%s WHERE bucket_ms >= ? ORDER BY bucket_ms ASC, deployment_id ASC`,
		latPrefix, day), startBucket)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []SyncLatRow
	for rows.Next() {
		var r SyncLatRow
		l := &r.Sums
		var gw, prep, q, pref, wait, think, ans, tail, pdPref float64
		if err := rows.Scan(&r.BucketMS, &r.DeploymentID, &l.Requests, &l.EndToEndMS,
			&gw, &prep, &q, &pref, &wait, &think, &ans, &tail,
			&l.PrefillTokens, &l.PrefillMS, &l.ThinkingTokens, &l.ThinkingMS,
			&l.AnsweringTokens, &l.AnsweringMS, &l.DecodeTokens, &l.DecodeMS, &pdPref); err != nil {
			return nil, err
		}
		l.SegmentMS = map[uxrecord.SegmentKind]float64{
			uxrecord.SegmentGateway:    gw,
			uxrecord.SegmentPreprocess: prep,
			uxrecord.SegmentQueue:      q,
			uxrecord.SegmentPrefill:    pref,
			uxrecord.SegmentWaiting:    wait,
			uxrecord.SegmentThinking:   think,
			uxrecord.SegmentAnswering:  ans,
			uxrecord.SegmentTail:       tail,
			uxrecord.SegmentPDPrefill:  pdPref,
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// SyncCursors returns the per-day replication cursor derived directly from the
// shadow store's committed rows.
func (s *Store) SyncCursors(ctx context.Context) (map[string]SyncDayCursor, error) {
	days, err := listDays(s.reader)
	if err != nil {
		return nil, err
	}
	out := make(map[string]SyncDayCursor, len(days))
	for _, day := range days {
		cur, ok, err := s.daySyncCursor(ctx, day)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		out[day] = cur
	}
	return out, nil
}

func (s *Store) daySyncCursor(ctx context.Context, day string) (SyncDayCursor, bool, error) {
	tx, err := s.beginReadTx(ctx)
	if err != nil {
		return SyncDayCursor{}, false, err
	}
	defer func() { _ = tx.Rollback() }()

	var reqSeq int64
	err = tx.QueryRowContext(ctx, fmt.Sprintf(
		`SELECT COALESCE(MAX(seq), 0) FROM %s%s`, reqPrefix, day)).Scan(&reqSeq)
	if isNoSuchTable(err) {
		return SyncDayCursor{}, false, nil
	}
	if err != nil {
		return SyncDayCursor{}, false, err
	}
	maxBucket, sumTotal, err := dayBucketSummary(ctx, tx, day)
	if isNoSuchTable(err) {
		return SyncDayCursor{}, false, nil
	}
	if err != nil {
		return SyncDayCursor{}, false, err
	}
	cutoff := int64(0)
	if maxBucket > bucketMS {
		cutoff = maxBucket - bucketMS
	}
	prevTotal, err := dayBucketSumBefore(ctx, tx, day, cutoff)
	if isNoSuchTable(err) {
		return SyncDayCursor{}, false, nil
	}
	if err != nil {
		return SyncDayCursor{}, false, err
	}
	return SyncDayCursor{
		ReqSeq:      reqSeq,
		BucketMS:    maxBucket,
		BucketTotal: sumTotal,
		PrevTotal:   prevTotal,
	}, true, nil
}

// WatermarkMS returns the newest timestamp stored across partitions (0 when empty).
func (s *Store) WatermarkMS() (int64, error) {
	days, err := listDays(s.reader)
	if err != nil || len(days) == 0 {
		return 0, err
	}
	for _, day := range days {
		best, ok, err := s.dayWatermarkMS(day)
		if err != nil {
			return 0, err
		}
		if !ok {
			continue
		}
		if best > 0 {
			return best, nil
		}
	}
	return 0, nil
}

func (s *Store) dayWatermarkMS(day string) (int64, bool, error) {
	tx, err := s.beginReadTx(context.Background())
	if err != nil {
		return 0, false, err
	}
	defer func() { _ = tx.Rollback() }()

	var maxTS sql.NullInt64
	err = tx.QueryRow(fmt.Sprintf(`SELECT MAX(ts) FROM %s%s`, reqPrefix, day)).Scan(&maxTS)
	if isNoSuchTable(err) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	var maxBucket sql.NullInt64
	err = tx.QueryRow(fmt.Sprintf(`SELECT MAX(bucket_ms) FROM %s%s`, cntPrefix, day)).Scan(&maxBucket)
	if isNoSuchTable(err) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	best := int64(0)
	if maxTS.Valid && maxTS.Int64 > best {
		best = maxTS.Int64
	}
	if maxBucket.Valid && maxBucket.Int64 > best {
		best = maxBucket.Int64
	}
	return best, true, nil
}
