package logstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"slices"

	"gpuworks.ai/gpuworks/internal/sqliteutil"
	"gpuworks.ai/gpuworks/internal/stallwatch"
)

// DefaultSyncBatchLimit bounds one incremental log sync export.
const DefaultSyncBatchLimit = 5_000

// SyncDayBatch carries entries from one UTC-day partition with their exact
// origin row IDs preserved for ContextLogs anchors and pagination cursors.
type SyncDayBatch struct {
	Day     string  `json:"day"`
	Entries []Entry `json:"entries"`
}

// SyncBatch is one incremental cursor batch of log entries across partitions.
type SyncBatch struct {
	Days       []SyncDayBatch `json:"days,omitempty"`
	ActiveDays []string       `json:"active_days,omitempty"`
	HasMore    bool           `json:"has_more,omitempty"`
}

// OpenSQLiteReplica opens a shadow replica logs.db with
// PRAGMA auto_vacuum = INCREMENTAL enabled on newly created files so headroom
// eviction can reclaim pages without a full blocking VACUUM (ADR 0155).
func OpenSQLiteReplica(path string) (result Store, err error) {
	defer func() { err = sqliteutil.WrapOpenError(path, err) }()
	isNew := false
	if path != "" && path != ":memory:" {
		if info, statErr := os.Stat(path); errors.Is(statErr, os.ErrNotExist) || (statErr == nil && info.Size() == 0) {
			isNew = true
		}
	}
	var writer *sql.DB
	if isNew {
		// auto_vacuum must be set before journal_mode=WAL initializes page 1.
		writer, err = sql.Open("sqlite", path)
		if err != nil {
			return nil, fmt.Errorf("open sqlite replica: %w", err)
		}
		writer.SetMaxOpenConns(1)
		for _, pragma := range []string{
			"PRAGMA auto_vacuum=INCREMENTAL;",
			"PRAGMA journal_mode=WAL;",
			"PRAGMA busy_timeout=5000;",
			"PRAGMA synchronous=NORMAL;",
		} {
			if _, pErr := writer.Exec(pragma); pErr != nil {
				_ = writer.Close()
				return nil, fmt.Errorf("pragma %q: %w", pragma, pErr)
			}
		}
	} else {
		writer, err = openPooled(path, 1)
		if err != nil {
			return nil, err
		}
	}
	reader, err := openPooled(path, 4)
	if err != nil {
		_ = writer.Close()
		return nil, err
	}
	s := &sqliteStore{writer: writer, reader: reader}
	if err := s.migrateLegacy(); err != nil {
		_ = s.Close()
		return nil, fmt.Errorf("migrate legacy logstore replica: %w", err)
	}
	return s, nil
}

// ExportAfter reads up to limit log entries across UTC-day partitions (oldest
// day first) with id > cursors[day], using the read pool.
func ExportAfter(ctx context.Context, st Store, cursors map[string]int64, limit int) (SyncBatch, error) {
	s, ok := st.(*sqliteStore)
	if !ok {
		return SyncBatch{}, errors.New("logstore: incremental sync requires SQLite store")
	}
	if limit <= 0 {
		limit = DefaultSyncBatchLimit
	}
	days, err := listPartitions(s.reader)
	if err != nil {
		return SyncBatch{}, err
	}
	// listPartitions returns newest-first; replicate oldest-first.
	slices.Reverse(days)
	batch := SyncBatch{ActiveDays: days}
	remaining := limit

	for _, day := range days {
		if remaining <= 0 {
			break
		}
		if err := ctx.Err(); err != nil {
			return SyncBatch{}, err
		}
		afterID := cursors[day]
		table := partitionPrefix + day
		rows, err := s.reader.QueryContext(ctx, fmt.Sprintf(
			`SELECT id, ts, instance, node, level, source, line FROM %s WHERE id > ? ORDER BY id ASC LIMIT ?`, table),
			afterID, remaining+1)
		if err != nil {
			return SyncBatch{}, err
		}
		var dayEntries []Entry
		for rows.Next() {
			if len(dayEntries) >= remaining {
				batch.HasMore = true
				break
			}
			var e Entry
			if err := rows.Scan(&e.ID, &e.TimeMS, &e.Instance, &e.Node, &e.Level, &e.Source, &e.Line); err != nil {
				_ = rows.Close()
				return SyncBatch{}, err
			}
			dayEntries = append(dayEntries, e)
		}
		rowErr := rows.Err()
		_ = rows.Close()
		if rowErr != nil {
			return SyncBatch{}, rowErr
		}
		if len(dayEntries) > 0 {
			batch.Days = append(batch.Days, SyncDayBatch{Day: day, Entries: dayEntries})
			remaining -= len(dayEntries)
		}
		if batch.HasMore {
			break
		}
	}
	return batch, nil
}

// ApplySyncBatch writes a SyncBatch into a shadow SQLite log store in one
// transaction, preserving exact origin row IDs via INSERT OR IGNORE so retries
// are idempotent and do not duplicate FTS5 entries.
func ApplySyncBatch(ctx context.Context, st Store, batch SyncBatch) error {
	s, ok := st.(*sqliteStore)
	if !ok {
		return errors.New("logstore: apply sync batch requires SQLite store")
	}
	if len(batch.Days) == 0 {
		return nil
	}
	defer stallwatch.Begin("log replica apply")()
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	for _, dayBatch := range batch.Days {
		if len(dayBatch.Entries) == 0 {
			continue
		}
		dayStart, err := partitionStartMS(dayBatch.Day)
		if err != nil {
			return err
		}
		if err := s.ensurePartition(tx, dayStart); err != nil {
			return fmt.Errorf("ensure replica partition %s: %w", dayBatch.Day, err)
		}
		name := partitionPrefix + dayBatch.Day
		stmt, err := tx.PrepareContext(ctx, fmt.Sprintf(
			`INSERT OR IGNORE INTO %s(id, ts, instance, node, level, source, line) VALUES (?,?,?,?,?,?,?)`, name))
		if err != nil {
			return err
		}
		for _, e := range dayBatch.Entries {
			if _, err := stmt.ExecContext(ctx, e.ID, e.TimeMS, e.Instance, e.Node, e.Level, e.Source, e.Line); err != nil {
				_ = stmt.Close()
				return err
			}
		}
		if err := stmt.Close(); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// SyncCursors returns the highest row ID stored per UTC-day partition.
func SyncCursors(st Store) (map[string]int64, error) {
	s, ok := st.(*sqliteStore)
	if !ok {
		return nil, errors.New("logstore: sync cursors require SQLite store")
	}
	days, err := listPartitions(s.reader)
	if err != nil {
		return nil, err
	}
	out := make(map[string]int64, len(days))
	for _, day := range days {
		var maxID int64
		if err := s.reader.QueryRow(fmt.Sprintf(`SELECT COALESCE(MAX(id), 0) FROM %s%s`, partitionPrefix, day)).Scan(&maxID); err != nil {
			return nil, err
		}
		out[day] = maxID
	}
	return out, nil
}

// WatermarkMS returns the newest log entry timestamp across partitions (0 when empty).
func WatermarkMS(st Store) (int64, error) {
	s, ok := st.(*sqliteStore)
	if !ok {
		return 0, nil
	}
	days, err := listPartitions(s.reader)
	if err != nil || len(days) == 0 {
		return 0, err
	}
	// listPartitions is newest-first; scan until the first non-empty day.
	for _, day := range days {
		var maxTS sql.NullInt64
		if err := s.reader.QueryRow(fmt.Sprintf(`SELECT MAX(ts) FROM %s%s`, partitionPrefix, day)).Scan(&maxTS); err != nil {
			return 0, err
		}
		if maxTS.Valid {
			return maxTS.Int64, nil
		}
	}
	return 0, nil
}

// DropOldestDay drops the oldest UTC-day partition (including its FTS5 table)
// and reports whether a partition was dropped and whether no partitions remain.
func DropOldestDay(ctx context.Context, st Store) (dropped bool, empty bool, err error) {
	s, ok := st.(*sqliteStore)
	if !ok {
		return false, false, nil
	}
	days, err := listPartitions(s.writer)
	if err != nil {
		return false, false, err
	}
	if len(days) == 0 {
		return false, true, nil
	}
	oldest := days[len(days)-1]
	name := partitionPrefix + oldest
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return false, false, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, fmt.Sprintf(`DROP TABLE IF EXISTS %s_fts`, name)); err != nil {
		return false, false, err
	}
	if _, err := tx.ExecContext(ctx, fmt.Sprintf(`DROP TABLE IF EXISTS %s`, name)); err != nil {
		return false, false, err
	}
	if err := tx.Commit(); err != nil {
		return false, false, err
	}
	s.partitionsReady.Delete(oldest)
	return true, len(days) == 1, nil
}

// IncrementalVacuum reclaims up to pages freelist pages (0 = all) and runs a
// WAL checkpoint so dropped replica partitions return disk space.
func IncrementalVacuum(ctx context.Context, st Store, pages int) error {
	s, ok := st.(*sqliteStore)
	if !ok {
		return nil
	}
	if pages > 0 {
		if _, err := s.writer.ExecContext(ctx, fmt.Sprintf(`PRAGMA incremental_vacuum(%d)`, pages)); err != nil {
			return err
		}
	} else {
		if _, err := s.writer.ExecContext(ctx, `PRAGMA incremental_vacuum`); err != nil {
			return err
		}
	}
	_, err := s.writer.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`)
	return err
}
