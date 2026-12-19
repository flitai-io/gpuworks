package obsreplica

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"gpuworks.ai/gpuworks/internal/server/logstore"
	"gpuworks.ai/gpuworks/internal/server/tsdb"
	"gpuworks.ai/gpuworks/internal/server/uxstore"
)

// ErrPoolClosed is returned when a live sync write targets a closed pool.
var ErrPoolClosed = errors.New("observability replica pool is closed")

// ErrRestoredOriginImmutable is returned when live sync attempts to write into
// a prior-generation .restored origin directory.
var ErrRestoredOriginImmutable = errors.New("restored observability origin directory is immutable")

// OriginInventory describes one shadow replica store held by this member,
// together with its newest data watermark (unix ms) so obsfan can pick the
// single surviving peer with the freshest copy (ADR 0155 decision 2).
type OriginInventory struct {
	OriginID    uint64 `json:"origin_id"`
	Store       string `json:"store"`
	Restored    bool   `json:"restored,omitempty"`
	WatermarkMS int64  `json:"watermark_ms"`
}

func (p *Pool) ensureLiveOriginDir(originID uint64) error {
	if p == nil || p.dataDir == "" {
		return ErrPoolClosed
	}
	if IsRestoredOrigin(p.dataDir, originID) {
		return ErrRestoredOriginImmutable
	}
	return os.MkdirAll(OriginDir(p.dataDir, originID), 0o700)
}

// ApplyMetricsBatch creates or opens originID's live shadow metrics.db (without
// writing any .restored marker) and applies batch under entry.mu.
func (p *Pool) ApplyMetricsBatch(ctx context.Context, originID uint64, batch tsdb.SyncBatch) error {
	if err := p.ensureLiveOriginDir(originID); err != nil {
		return err
	}
	path, err := StorePath(p.dataDir, originID, StoreMetrics)
	if err != nil {
		return err
	}
	entry, ok := p.getEntry(originID)
	if !ok {
		return ErrPoolClosed
	}
	entry.mu.Lock()
	if entry.closed {
		entry.mu.Unlock()
		return ErrPoolClosed
	}
	if entry.metrics == nil {
		st, openErr := tsdb.OpenSQLiteReplica(path)
		if openErr != nil {
			entry.mu.Unlock()
			return openErr
		}
		entry.metrics = st
	}
	st := entry.metrics
	entry.mu.Unlock()

	entry.mu.RLock()
	defer entry.mu.RUnlock()
	if entry.closed || entry.metrics != st {
		return ErrPoolClosed
	}
	return tsdb.ApplySyncBatch(ctx, st, batch)
}

// ApplyLogsBatch creates or opens originID's live shadow logs.db (without
// writing any .restored marker) and applies batch under entry.mu.
func (p *Pool) ApplyLogsBatch(ctx context.Context, originID uint64, batch logstore.SyncBatch) error {
	if err := p.ensureLiveOriginDir(originID); err != nil {
		return err
	}
	path, err := StorePath(p.dataDir, originID, StoreLogs)
	if err != nil {
		return err
	}
	entry, ok := p.getEntry(originID)
	if !ok {
		return ErrPoolClosed
	}
	entry.mu.Lock()
	if entry.closed {
		entry.mu.Unlock()
		return ErrPoolClosed
	}
	if entry.logs == nil {
		st, openErr := logstore.OpenSQLiteReplica(path)
		if openErr != nil {
			entry.mu.Unlock()
			return openErr
		}
		entry.logs = st
	}
	st := entry.logs
	entry.mu.Unlock()

	entry.mu.RLock()
	defer entry.mu.RUnlock()
	if entry.closed || entry.logs != st {
		return ErrPoolClosed
	}
	return logstore.ApplySyncBatch(ctx, st, batch)
}

// ApplyUXBatch creates or opens originID's live shadow ux.db (without writing
// any .restored marker) and applies batch under entry.mu.
func (p *Pool) ApplyUXBatch(ctx context.Context, originID uint64, batch uxstore.SyncBatch) error {
	if err := p.ensureLiveOriginDir(originID); err != nil {
		return err
	}
	path, err := StorePath(p.dataDir, originID, StoreUX)
	if err != nil {
		return err
	}
	entry, ok := p.getEntry(originID)
	if !ok {
		return ErrPoolClosed
	}
	entry.mu.Lock()
	if entry.closed {
		entry.mu.Unlock()
		return ErrPoolClosed
	}
	if entry.ux == nil {
		st, openErr := openReplicaUX(path)
		if openErr != nil {
			entry.mu.Unlock()
			return openErr
		}
		entry.ux = st
	}
	st := entry.ux
	entry.mu.Unlock()

	entry.mu.RLock()
	defer entry.mu.RUnlock()
	if entry.closed || entry.ux != st {
		return ErrPoolClosed
	}
	return st.ApplySyncBatch(ctx, batch)
}

// MetricsCursor returns the highest sample rowid stored in originID's shadow
// metrics.db (0 when absent).
func (p *Pool) MetricsCursor(originID uint64) (int64, error) {
	var cursor int64
	found, err := p.WithMetrics(originID, func(st tsdb.Store) error {
		var qErr error
		cursor, qErr = tsdb.SyncCursor(st)
		return qErr
	})
	if err != nil || !found {
		return 0, err
	}
	return cursor, nil
}

// LogsCursors returns the per-day highest row ID stored in originID's shadow
// logs.db (nil when absent).
func (p *Pool) LogsCursors(originID uint64) (map[string]int64, error) {
	var cursors map[string]int64
	found, err := p.WithLogs(originID, func(st logstore.Store) error {
		var qErr error
		cursors, qErr = logstore.SyncCursors(st)
		return qErr
	})
	if err != nil || !found {
		return nil, err
	}
	return cursors, nil
}

// UXCursors returns the per-day request/bucket cursor stored in originID's
// shadow ux.db (nil when absent).
func (p *Pool) UXCursors(ctx context.Context, originID uint64) (map[string]uxstore.SyncDayCursor, error) {
	var cursors map[string]uxstore.SyncDayCursor
	found, err := p.WithRequests(originID, func(st *uxstore.Store) error {
		var qErr error
		cursors, qErr = st.SyncCursors(ctx)
		return qErr
	})
	if err != nil || !found {
		return nil, err
	}
	return cursors, nil
}

// Inventory lists every shadow replica store currently present under
// <dataDir>/obs-replicas/ along with its restored flag and newest watermark.
func (p *Pool) Inventory() []OriginInventory {
	if p == nil || p.dataDir == "" {
		return nil
	}
	ids, err := ListOrigins(p.dataDir)
	if err != nil || len(ids) == 0 {
		return nil
	}
	out := make([]OriginInventory, 0, len(ids)*len(ReplicaStores))
	for _, id := range ids {
		restored := IsRestoredOrigin(p.dataDir, id)
		dir := OriginDir(p.dataDir, id)
		for _, storeName := range ReplicaStores {
			fn, _ := ValidReplicaStore(storeName)
			if !fileExistsRegular(filepath.Join(dir, fn)) {
				continue
			}
			var wm int64
			switch storeName {
			case StoreMetrics:
				_, _ = p.WithMetrics(id, func(st tsdb.Store) error {
					wm, _ = tsdb.WatermarkMS(st)
					return nil
				})
			case StoreLogs:
				_, _ = p.WithLogs(id, func(st logstore.Store) error {
					wm, _ = logstore.WatermarkMS(st)
					return nil
				})
			case StoreUX:
				_, _ = p.WithRequests(id, func(st *uxstore.Store) error {
					wm, _ = st.WatermarkMS()
					return nil
				})
			}
			out = append(out, OriginInventory{
				OriginID:    id,
				Store:       storeName,
				Restored:    restored,
				WatermarkMS: wm,
			})
		}
	}
	return out
}
