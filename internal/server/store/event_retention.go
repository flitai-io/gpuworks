package store

import (
	"context"
	"time"
)

// The event timeline is trimmed on the one connection SQLite lets write, the
// one every control-plane write waits for. So the trim never holds it for
// long: rows go in small batches, each its own statement, and the reads that
// decide what to trim go to the read pool, which WAL lets run beside a write.
// Measured on a 1M-event table (about 600 MB) before this was so: the byte
// estimate alone held every write for 2.1 s, and deleting half the table by
// age in one statement for 47 s; after, the estimate held writes for 7 ms at
// most, and the age delete for 0.8 s at most, over a longer sweep. A longer
// sweep stops between batches once its context ends, so it never holds up a
// shutdown; the next sweep picks up the rest.

// eventRetentionBatch is how many events one delete removes; between deletes a
// waiting write goes first. Measured deleting 200k of a 1M-event table, a
// write during the sweep waited p50 92 ms / p99 371 ms with batches of 500,
// 39 / 121 ms with 200 and 10 / 271 ms with 100, at 4391, 4080 and 3518
// rows/s; the longest wait stayed about half a second at every size. A test
// lowers it.
var eventRetentionBatch = 200

// eventRetentionRest is how many times as long as a batch took the trim
// leaves the write connection to others afterwards. Measured with 1.2M events
// to trim while 200 deployments start on 200 nodes: the deployments took 120 s
// with no rest, 39 s with this one and 36 s with 9; 37 s with nothing to trim.
// The trim itself then removes some hundreds of rows a second.
const eventRetentionRest = 4

// eventRetentionMaxRest bounds one rest, after a batch held up by something
// other than writes.
const eventRetentionMaxRest = 5 * time.Second

// eventSizeExpr is the byte budget's estimate of an event: the length of its
// text columns, in characters. It ignores row overhead, which is irrelevant at
// the granularity the budget is set at (tens of gigabytes). A column an older
// release left NULL (code and data came with a later migration) counts as
// empty rather than making the whole row's size NULL, which SUM would skip.
// The total and what a trim frees are both counted with it, so the two agree.
const eventSizeExpr = "LENGTH(COALESCE(message, '')) + LENGTH(COALESCE(data, '')) + LENGTH(COALESCE(code, ''))"

// DeleteEventsBefore trims the event table. The time, row and byte thresholds
// all apply and whichever trips first wins: a burst of failures can outgrow a
// size long before it is old, and an old backlog can outlive its usefulness
// long before it is large. A zero threshold does not apply. It stops between
// batches once ctx ends, returning what it deleted so far and ctx's error.
func (s *Store) DeleteEventsBefore(ctx context.Context, cutoff time.Time, maxRows, maxBytes int64) (int64, error) {
	var deleted int64
	if !cutoff.IsZero() {
		n, err := s.deleteEventsOlderThan(ctx, cutoff.UTC())
		deleted += n
		if err != nil {
			return deleted, err
		}
	}
	if maxRows > 0 {
		n, err := s.trimEventsToRows(ctx, maxRows)
		deleted += n
		if err != nil {
			return deleted, err
		}
	}
	if maxBytes <= 0 {
		return deleted, nil
	}
	n, err := s.trimEventsToBytes(ctx, maxBytes)
	return deleted + n, err
}

// RepeatEventSweep calls sweep at once and then again interval after it
// returned, or retry after it failed, until ctx ends.
func RepeatEventSweep(ctx context.Context, interval, retry time.Duration, sweep func() error) {
	for ctx.Err() == nil {
		next := interval
		if sweep() != nil {
			next = retry
		}
		select {
		case <-ctx.Done():
		case <-time.After(next):
		}
	}
}

// batchDone reports a deleted batch to the test hook, then rests for
// eventRetentionRest times what the batch took, waiting for the connection
// included, so the trim slows down when other writes are queueing.
func (s *Store) batchDone(ctx context.Context, n int64, began time.Time) {
	rest := eventRetentionRestAfter(time.Since(began))
	if s.eventRetentionBatchHook != nil {
		s.eventRetentionBatchHook(n)
	}
	select {
	case <-ctx.Done():
	case <-time.After(rest):
	}
}

func eventRetentionRestAfter(took time.Duration) time.Duration {
	return min(took*eventRetentionRest, eventRetentionMaxRest)
}

// deleteEventsOlderThan deletes the events created before cutoff, a batch per
// statement: the subquery walks the created_at index for at most a batch of
// ids, so each statement holds the write connection only for its batch.
func (s *Store) deleteEventsOlderThan(ctx context.Context, cutoff time.Time) (int64, error) {
	var deleted int64
	for {
		if err := ctx.Err(); err != nil {
			return deleted, err
		}
		began := time.Now().UTC()
		res := acrossTenants(s.db).db.WithContext(ctx).Exec("DELETE FROM instance_events WHERE id IN (SELECT id FROM instance_events WHERE created_at < ? LIMIT ?)", cutoff, eventRetentionBatch)
		if res.Error != nil {
			return deleted, res.Error
		}
		deleted += res.RowsAffected
		if res.RowsAffected == 0 {
			return deleted, nil
		}
		s.batchDone(ctx, res.RowsAffected, began)
		if res.RowsAffected < int64(eventRetentionBatch) {
			return deleted, nil
		}
	}
}

// trimEventsToRows deletes the oldest events until at most maxRows are left.
// The count walks an index on the read pool; each delete finds its batch at
// the low end of the primary key. Events written meanwhile are newer than the
// ones it deletes, and are left for the next sweep.
func (s *Store) trimEventsToRows(ctx context.Context, maxRows int64) (int64, error) {
	var rows int64
	if err := acrossTenants(s.reader()).db.WithContext(ctx).Model(&InstanceEvent{}).Count(&rows).Error; err != nil {
		return 0, err
	}
	var deleted int64
	for excess := rows - maxRows; excess > deleted; {
		if err := ctx.Err(); err != nil {
			return deleted, err
		}
		began := time.Now().UTC()
		res := acrossTenants(s.db).db.WithContext(ctx).Exec("DELETE FROM instance_events WHERE id IN (SELECT id FROM instance_events ORDER BY id LIMIT ?)", min(excess-deleted, int64(eventRetentionBatch)))
		if res.Error != nil {
			return deleted, res.Error
		}
		if res.RowsAffected == 0 {
			break
		}
		deleted += res.RowsAffected
		s.batchDone(ctx, res.RowsAffected, began)
	}
	return deleted, nil
}

// eventSize is an event's id and its size by eventSizeExpr.
type eventSize struct {
	ID   uint
	Size int64
}

// readEventsSize reads the table's size by eventSizeExpr on the read pool.
func (s *Store) readEventsSize(ctx context.Context) (int64, error) {
	var total int64
	err := acrossTenants(s.reader()).db.WithContext(ctx).Model(&InstanceEvent{}).
		Select("COALESCE(SUM(" + eventSizeExpr + "), 0)").Scan(&total).Error
	return total, err
}

// trimEventsToBytes deletes the oldest events until the table's estimated
// size fits maxBytes. SQLite has no cheap per-table byte counter, so the
// estimate is a scan; it and the choice of the oldest events are read on the
// read pool, and only the deletes take the write connection.
//
// Other writes going on meanwhile leave the running total safe. Events
// written while it runs are newer than every event it counted, and it stops on
// the total of those, so it never reaches them. Events are deleted nowhere
// else today (they outlive their deployment); one that did go between a
// batch's read and its delete would only make the total read high, so the
// trim deletes a little more, never stops over budget.
func (s *Store) trimEventsToBytes(ctx context.Context, maxBytes int64) (int64, error) {
	total, err := s.readEventsSize(ctx)
	if err != nil {
		return 0, err
	}
	var deleted int64
	var after uint
	for total > maxBytes {
		if err := ctx.Err(); err != nil {
			return deleted, err
		}
		var batch []eventSize
		if err := acrossTenants(s.reader()).db.WithContext(ctx).Model(&InstanceEvent{}).
			Select("id, "+eventSizeExpr+" AS size").
			Where("id > ?", after).Order("id ASC").Limit(eventRetentionBatch).
			Scan(&batch).Error; err != nil {
			return deleted, err
		}
		if len(batch) == 0 {
			break
		}
		// Only as many of the oldest as bring the table within the budget.
		ids := make([]uint, 0, len(batch))
		var freed int64
		for _, e := range batch {
			if total-freed <= maxBytes {
				break
			}
			ids = append(ids, e.ID)
			freed += e.Size
		}
		after = batch[len(batch)-1].ID
		began := time.Now().UTC()
		res := acrossTenants(s.db).db.WithContext(ctx).Where("id IN ?", ids).Delete(&InstanceEvent{})
		if res.Error != nil {
			return deleted, res.Error
		}
		deleted += res.RowsAffected
		total -= freed
		s.batchDone(ctx, res.RowsAffected, began)
	}
	return deleted, nil
}
