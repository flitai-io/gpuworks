package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/server/auditlog"
	"gpuworks.ai/gpuworks/internal/server/bus"
)

// AuditRestoreMarkerFile is written in the data directory by single-node
// restoreBackup before any database file is replaced, and cleared once the
// restored database has recorded its audit.restore event (ADR 0104 decision 9).
const AuditRestoreMarkerFile = ".audit-restore-pending"

type auditRestoreMarker struct {
	Version      int    `json:"version"`
	HeadRecorded bool   `json:"head_recorded,omitempty"`
	HeadID       uint64 `json:"head_id,omitempty"`
	HeadHash     string `json:"head_hash,omitempty"`
}

type pendingAuditRestore struct {
	path   string
	marker auditRestoreMarker
}

// WriteAuditRestoreMarker writes and fsyncs AuditRestoreMarkerFile in dataDir,
// replacing any previous marker.
func WriteAuditRestoreMarker(dataDir string) error {
	return writeAuditRestoreMarkerFile(filepath.Join(dataDir, AuditRestoreMarkerFile), auditRestoreMarker{Version: 1})
}

func writeAuditRestoreMarkerFile(path string, m auditRestoreMarker) error {
	raw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, AuditRestoreMarkerFile+".part*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() { _ = os.Remove(tmpName) }
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		cleanup()
		return err
	}
	if _, err := tmp.Write(raw); err != nil {
		tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		cleanup()
		return err
	}
	return syncAuditMarkerDir(dir)
}

func removeAuditRestoreMarker(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return syncAuditMarkerDir(filepath.Dir(path))
}

func syncAuditMarkerDir(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}

// prepareAuditRestoreMarker inspects AuditRestoreMarkerFile BEFORE migrations
// run (after checkAuditMarker succeeded). When the restored database does not
// carry the audit marker, the marker file is deleted without appending
// audit.restore so rolling back to a pre-audit backup and later upgrading
// never records a spurious restore event (ADR 0104 decision 9).
func prepareAuditRestoreMarker(db *gorm.DB, dataDir string, audit bool) (*pendingAuditRestore, error) {
	if !audit || dataDir == "" {
		return nil, nil
	}
	path := filepath.Join(dataDir, AuditRestoreMarkerFile)
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read audit restore marker: %w", err)
	}
	hasMarker, err := hasAuditMarker(db)
	if err != nil {
		return nil, err
	}
	if !hasMarker {
		if err := removeAuditRestoreMarker(path); err != nil {
			return nil, fmt.Errorf("remove audit restore marker for pre-audit database: %w", err)
		}
		return nil, nil
	}
	var m auditRestoreMarker
	if len(bytes.TrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, &m); err != nil {
			// Treat an unparseable marker as a fresh pending restore (head not yet recorded).
			m = auditRestoreMarker{Version: 1}
		}
	}
	if m.Version == 0 {
		m.Version = 1
	}
	return &pendingAuditRestore{path: path, marker: m}, nil
}

// completeAuditRestoreMarker appends the audit.restore event idempotently
// after migrations complete and before any other audit writes, then removes
// the marker file. It persists the restored head id and hash into the marker
// file before committing so a crash between commit and unlink never writes a
// duplicate row (ADR 0104 decision 9).
func completeAuditRestoreMarker(ctx context.Context, s *Store, pending *pendingAuditRestore) error {
	if pending == nil {
		return nil
	}
	storage, err := s.auditStorage()
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	if !storage.Capabilities().Chain {
		// External storage without a chain (decision 11): append audit.restore
		// with no object, then remove the marker.
		e := auditlog.Event{
			At: now.UnixMilli(), TenantID: uint(DefaultTenantID),
			ActorKind: auditlog.ActorSystem, ActorName: AuditSourceRestore,
			Action: auditlog.ActionRestore, Result: auditlog.ResultOK,
		}
		if err := storage.Append(ctx, []auditlog.Event{e}); err != nil {
			return fmt.Errorf("append audit.restore event: %w", err)
		}
		return removeAuditRestoreMarker(pending.path)
	}

	if pending.marker.HeadRecorded {
		already, err := s.hasCommittedRestoreAfter(ctx, pending.marker.HeadID, pending.marker.HeadHash)
		if err != nil {
			return err
		}
		if already {
			return removeAuditRestoreMarker(pending.path)
		}
	} else {
		head, err := readAuditHead(s.db.WithContext(ctx))
		if err != nil {
			return fmt.Errorf("read audit head before restore event: %w", err)
		}
		pending.marker.HeadRecorded = true
		pending.marker.HeadID = head.ID
		pending.marker.HeadHash = hex.EncodeToString(head.Hash)
		if err := writeAuditRestoreMarkerFile(pending.path, pending.marker); err != nil {
			return fmt.Errorf("persist restored audit head in marker: %w", err)
		}
	}

	if err := s.auditWriteTx(ctx, func(tx *gorm.DB) error {
		return s.appendAuditRestoreRow(tx, now)
	}); err != nil {
		return fmt.Errorf("record audit.restore event: %w", err)
	}
	return removeAuditRestoreMarker(pending.path)
}

// hasCommittedRestoreAfter reports whether row HeadID+1 is already an
// audit.restore row whose prev_hash equals headHashHex.
func (s *Store) hasCommittedRestoreAfter(ctx context.Context, headID uint64, headHashHex string) (bool, error) {
	wantPrev, err := hex.DecodeString(headHashHex)
	if err != nil || len(wantPrev) != sha256.Size {
		return false, nil
	}
	rows, err := readAuditRows(
		acrossTenants(s.db.WithContext(ctx)).auditEvents().Where("id = ?", headID+1).Limit(1),
	)
	if err != nil {
		return false, fmt.Errorf("check committed audit.restore row: %w", err)
	}
	if len(rows) == 0 {
		return false, nil
	}
	r := &rows[0]
	return r.Sound && r.Action == auditlog.ActionRestore && r.ActorKind == auditlog.ActorSystem &&
		r.ActorName == AuditSourceRestore && bytes.Equal(r.PrevHash, wantPrev), nil
}

// appendAuditRestoreRow appends the audit.restore event inside tx (used by
// both single-node marker completion and cluster store.TakeRestoredImage).
func (s *Store) appendAuditRestoreRow(tx *gorm.DB, now time.Time) error {
	head, err := readAuditHead(tx)
	if err != nil {
		return fmt.Errorf("read audit head for restore event: %w", err)
	}
	e := auditlog.Event{
		At: now.UnixMilli(), TenantID: uint(DefaultTenantID),
		ActorKind: auditlog.ActorSystem, ActorName: AuditSourceRestore,
		Action: auditlog.ActionRestore, Result: auditlog.ResultOK,
	}
	if head.ID > 0 {
		e.ObjectKind = auditObjectEvent
		e.ObjectID = strconv.FormatUint(head.ID, 10)
	}
	if err := e.Normalize(); err != nil {
		return err
	}
	return s.chainAuditRows(tx, []*AuditEvent{auditRowOf(e)})
}

// processAuditRestoreMarkerSQLite processes any pending AuditRestoreMarkerFile
// on a stopped SQLite database before converting/importing it (even when no
// migrations are missing).
func processAuditRestoreMarkerSQLite(ctx context.Context, dbPath string, audit bool) error {
	if !audit || dbPath == "" || isInMemoryDSN(dbPath) {
		return nil
	}
	if _, err := os.Lstat(filepath.Join(filepath.Dir(dbPath), AuditRestoreMarkerFile)); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	st, err := OpenWith(dbPath, bus.New(), OpenOptions{Audit: true})
	if err != nil {
		return err
	}
	return st.Close()
}
