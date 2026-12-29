package uxstore

import (
	"context"
	"errors"
	"fmt"

	"gpuworks.ai/gpuworks/internal/server/uxrecord"
	"gpuworks.ai/gpuworks/internal/sqliteutil"
	"gpuworks.ai/gpuworks/internal/stallwatch"
)

// DefaultSyncBatchLimit bounds the request-log rows exported per incremental
// UX sync batch.
const DefaultSyncBatchLimit = 2_000

// ErrInvalidSyncBatch is returned when a sync batch carries malformed metadata
// such as a non-YYYYMMDD partition day.
var ErrInvalidSyncBatch = errors.New("uxstore: invalid sync batch")

// SyncDayCursor tracks the origin's replication cursor for one UTC day.
// PrevTotal is the sum of cnt_YYYYMMDD.total strictly before
// (BucketMS - bucketMS) so late-finishing requests that update an older
// 5-minute bucket trigger a full-day bucket resync once.
type SyncDayCursor struct {
	ReqSeq      int64 `json:"req_seq,omitempty"`
	BucketMS    int64 `json:"bucket_ms,omitempty"`
	BucketTotal int64 `json:"bucket_total,omitempty"`
	PrevTotal   int64 `json:"prev_total,omitempty"`
}

// SyncReqRow pairs an origin req_YYYYMMDD seq with its typed Request payload.
type SyncReqRow struct {
	Seq int64            `json:"seq"`
	Req uxrecord.Request `json:"req"`
}

// SyncGridRow mirrors one row of grid_YYYYMMDD.
type SyncGridRow struct {
	BucketMS     int64  `json:"b"`
	DeploymentID uint   `json:"d"`
	Kind         string `json:"k"`
	X            int    `json:"x"`
	Y            int    `json:"y"`
	N            int64  `json:"n"`
}

// SyncCntRow mirrors one row of cnt_YYYYMMDD.
type SyncCntRow struct {
	BucketMS     int64 `json:"b"`
	DeploymentID uint  `json:"d"`
	Total        int64 `json:"t"`
	WithUsage    int64 `json:"u"`
	WithCache    int64 `json:"c"`
}

// SyncLatRow mirrors one row of lat_YYYYMMDD.
type SyncLatRow struct {
	BucketMS     int64                `json:"b"`
	DeploymentID uint                 `json:"d"`
	Sums         uxrecord.LatencySums `json:"s"`
}

// SyncDayBatch carries incremental request rows and authoritative 5-minute
// aggregate bucket snapshots for one UTC day.
type SyncDayBatch struct {
	Day         string        `json:"day"`
	Reqs        []SyncReqRow  `json:"reqs,omitempty"`
	Grid        []SyncGridRow `json:"grid,omitempty"`
	Cnt         []SyncCntRow  `json:"cnt,omitempty"`
	Lat         []SyncLatRow  `json:"lat,omitempty"`
	MaxBucketMS int64         `json:"max_bucket_ms,omitempty"`
	BucketTotal int64         `json:"bucket_total,omitempty"`
}

// SyncBatch is one incremental UX replication batch across UTC days.
type SyncBatch struct {
	Tenancy    int            `json:"tenancy,omitempty"`
	Days       []SyncDayBatch `json:"days,omitempty"`
	ActiveDays []string       `json:"active_days,omitempty"`
	HasMore    bool           `json:"has_more,omitempty"`
}

// SyncExportOptions configures ExportAfterWithOptions.
type SyncExportOptions struct {
	Limit          int
	SkipThroughDay string
}

// validSyncDay validates a strict 8-digit calendar YYYYMMDD day name so peer
// input can never inject SQL into dynamic partition table names.
func validSyncDay(day string) error {
	if len(day) != 8 {
		return fmt.Errorf("%w: invalid partition day %q", ErrInvalidSyncBatch, day)
	}
	for i := range 8 {
		if day[i] < '0' || day[i] > '9' {
			return fmt.Errorf("%w: invalid partition day %q", ErrInvalidSyncBatch, day)
		}
	}
	if _, err := dayStartMS(day); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidSyncBatch, err)
	}
	return nil
}

const insertReplicaReqSQL = `INSERT OR IGNORE INTO %s (seq, id, ts, deployment_id, instance_uuid, api_key_id, user_id, source, path, stream,
	body_bytes, images, dispatch_ms, first_byte_ms, first_think_ms, first_answer_ms, last_chunk_ms, end_ms,
	events, think_events, max_gap_ms, status, outcome, finish_reason, usage, prompt_tokens, completion_tokens,
	cached_tokens, reasoning_tokens, engine_queue_ms, engine_prefill_ms, engine_decode_ms, weight, trace_id,
	pd_prefill_ms, pd_prefill_queue_ms, pd_prefill_compute_ms, pd_prefill_instance, pd_fallback, priority_class)
	VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`

const replaceGridSQL = `INSERT OR REPLACE INTO %s (bucket_ms, deployment_id, kind, x, y, n) VALUES (?,?,?,?,?,?)`
const replaceCntSQL = `INSERT OR REPLACE INTO %s (bucket_ms, deployment_id, total, with_usage, with_cache) VALUES (?,?,?,?,?)`
const replaceLatSQL = `INSERT OR REPLACE INTO %s (bucket_ms, deployment_id, requests, e2e_ms, gateway_ms, preprocess_ms, queue_ms, prefill_ms,
	waiting_ms, thinking_ms, answering_ms, tail_ms, prefill_speed_tokens, prefill_speed_ms, thinking_speed_tokens,
	thinking_speed_ms, answering_speed_tokens, answering_speed_ms, decode_speed_tokens, decode_speed_ms, pd_prefill_ms)
	VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`

// runWriter executes fn synchronously on the writer goroutine.
func (s *Store) runWriter(fn func() error) error {
	req := ctlReq{fn: fn, done: make(chan error, 1)}
	select {
	case s.ctl <- req:
		return <-req.done
	case <-s.done:
		return errClosed
	}
}

// ApplySyncBatch applies an incremental UX replication batch to a shadow store
// on its single writer goroutine: every partition day is strictly validated as
// YYYYMMDD before opening the transaction, tenancy is raised BEFORE committing
// rows so a crash never leaves multi-tenant rows under an un-raised
// user_version, req_ rows preserve exact origin seq via INSERT OR IGNORE, and
// 5-minute aggregate buckets use authoritative INSERT OR REPLACE.
func (s *Store) ApplySyncBatch(ctx context.Context, batch SyncBatch) error {
	if len(batch.Days) == 0 && batch.Tenancy <= 0 {
		return nil
	}
	for _, d := range batch.Days {
		if err := validSyncDay(d.Day); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.runWriter(func() error {
		defer stallwatch.Begin("request replica apply")()
		if batch.Tenancy > 0 {
			if err := sqliteutil.RaiseTenancy(s.writer, batch.Tenancy, tenantsSchemaVersion); err != nil {
				return err
			}
		}
		if len(batch.Days) == 0 {
			return nil
		}
		tx, err := s.writer.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()

		var created []string
		for _, d := range batch.Days {
			made, err := s.ensurePartition(tx, d.Day)
			if err != nil {
				return err
			}
			if made {
				created = append(created, d.Day)
			}
		}
		stmts := newStmtCache(tx)
		defer stmts.close()

		for _, d := range batch.Days {
			if err := applyDayBatch(stmts, d); err != nil {
				return err
			}
		}
		if err := stmts.close(); err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		for _, day := range created {
			s.w.ready[day] = struct{}{}
		}
		s.partitions.Add(int64(len(created)))
		return nil
	})
}

func applyDayBatch(stmts *stmtCache, d SyncDayBatch) error {
	if len(d.Reqs) > 0 {
		st, err := stmts.get(insertReplicaReqSQL, reqPrefix+d.Day)
		if err != nil {
			return err
		}
		for i := range d.Reqs {
			row := &d.Reqs[i]
			r := &row.Req
			pd := pdColumns(r.PD)
			if _, err := st.Exec(row.Seq, r.ID, r.ReceivedMS, r.DeploymentID, r.InstanceUUID, r.APIKeyID, r.UserID,
				int(r.Source), r.Path, r.Stream, r.BodyBytes, r.Images, r.DispatchMS, r.FirstByteMS,
				r.FirstThinkMS, r.FirstAnswerMS, r.LastChunkMS, r.EndMS, r.Events, r.ThinkEvents, r.MaxGapMS,
				r.Status, int(r.Outcome), r.FinishReason, r.Usage, r.PromptTokens, r.CompletionTokens,
				r.CachedTokens, r.ReasoningTokens, r.EngineQueueMS, r.EnginePrefillMS, r.EngineDecodeMS,
				r.Weight, traceBlob(r.Trace.Trace), pd.PrefillMS, pd.PrefillQueueMS, pd.PrefillComputeMS,
				pd.PrefillInstance, pd.Fallback, r.PriorityClass); err != nil {
				return fmt.Errorf("insert replica request: %w", err)
			}
		}
	}
	if len(d.Grid) > 0 {
		st, err := stmts.get(replaceGridSQL, gridPrefix+d.Day)
		if err != nil {
			return err
		}
		for _, g := range d.Grid {
			if _, err := st.Exec(g.BucketMS, g.DeploymentID, g.Kind, g.X, g.Y, g.N); err != nil {
				return fmt.Errorf("replace replica grid: %w", err)
			}
		}
	}
	if len(d.Cnt) > 0 {
		st, err := stmts.get(replaceCntSQL, cntPrefix+d.Day)
		if err != nil {
			return err
		}
		for _, c := range d.Cnt {
			if _, err := st.Exec(c.BucketMS, c.DeploymentID, c.Total, c.WithUsage, c.WithCache); err != nil {
				return fmt.Errorf("replace replica coverage: %w", err)
			}
		}
	}
	if len(d.Lat) > 0 {
		st, err := stmts.get(replaceLatSQL, latPrefix+d.Day)
		if err != nil {
			return err
		}
		for i := range d.Lat {
			l := &d.Lat[i]
			seg := l.Sums.SegmentMS
			if _, err := st.Exec(l.BucketMS, l.DeploymentID, l.Sums.Requests, l.Sums.EndToEndMS,
				seg[uxrecord.SegmentGateway], seg[uxrecord.SegmentPreprocess], seg[uxrecord.SegmentQueue], seg[uxrecord.SegmentPrefill],
				seg[uxrecord.SegmentWaiting], seg[uxrecord.SegmentThinking], seg[uxrecord.SegmentAnswering],
				seg[uxrecord.SegmentTail], l.Sums.PrefillTokens, l.Sums.PrefillMS, l.Sums.ThinkingTokens, l.Sums.ThinkingMS,
				l.Sums.AnsweringTokens, l.Sums.AnsweringMS, l.Sums.DecodeTokens, l.Sums.DecodeMS, seg[uxrecord.SegmentPDPrefill]); err != nil {
				return fmt.Errorf("replace replica latency: %w", err)
			}
		}
	}
	return nil
}

// DropOldestDay drops the oldest UTC-day partition (including today when only
// one day remains, since this is used for subordinate replica headroom
// eviction) and returns the dropped day name ("YYYYMMDD"), whether none
// remain, and any error.
func (s *Store) DropOldestDay() (droppedDay string, empty bool, err error) {
	err = s.runWriter(func() error {
		days, listErr := listDays(s.writer)
		if listErr != nil {
			return listErr
		}
		if len(days) == 0 {
			empty = true
			return nil
		}
		oldest := days[len(days)-1]
		if dropErr := s.drop(oldest); dropErr != nil {
			return dropErr
		}
		droppedDay = oldest
		empty = len(days) == 1
		return nil
	})
	return droppedDay, empty, err
}

// IncrementalVacuum reclaims up to pages freelist pages (0 = all) and runs a
// WAL checkpoint so dropped replica days return disk space.
func (s *Store) IncrementalVacuum(pages int) error {
	return s.runWriter(func() error {
		if pages > 0 {
			if _, err := s.writer.Exec(fmt.Sprintf(`PRAGMA incremental_vacuum(%d)`, pages)); err != nil {
				return err
			}
		} else {
			if _, err := s.writer.Exec(`PRAGMA incremental_vacuum`); err != nil {
				return err
			}
		}
		_, err := s.writer.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
		return err
	})
}
