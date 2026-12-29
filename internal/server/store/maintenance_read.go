package store

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/sqliteutil"
)

// OpenMaintenanceRead opens an existing installation database read-only for
// offline audit chain verification (ADR 0104 decision 10, revision 4):
//   - SQLite: opened with mode=ro and query_only=ON (works stopped or running
//     beside a WAL server, never touches restore markers or migrates).
//   - Replicated (linux && dqlite): opens an existing single-member database
//     without running migrations or business writes, under the runtime lease.
//
// Before returning, it checks the audit marker:
//   - marker version newer than this build supports -> PLUGIN_STATE_TOO_NEW
//   - marker >= 1 with !o.Audit -> AUDIT_REQUIRED
//   - no audit marker (version 0) -> AUDIT_NOT_ENABLED
//
// o.Release runs once the Store closes or when opening fails.
func OpenMaintenanceRead(ctx context.Context, path string, o OpenOptions) (st *Store, err error) {
	defer func() {
		if err != nil && o.Release != nil {
			o.Release()
		}
	}()
	if o.Backend.Replicated() {
		st, err = openReplicatedMaintenanceRead(ctx, path, o)
	} else {
		st, err = openSQLiteMaintenanceRead(ctx, path, o)
	}
	if err != nil {
		return nil, err
	}
	releaseOnClose(st, o.Release)
	return st, nil
}

// OpenAuditDatabaseImage opens a cluster backup database image read-only for
// offline audit chain verification (ADR 0104 revision 4). It checks the audit
// marker with the same rules as OpenMaintenanceRead and attaches release to
// run on Close or error (so the caller's temporary directory is always
// removed).
func OpenAuditDatabaseImage(ctx context.Context, imagePath string, audit bool, release func()) (st *Store, err error) {
	defer func() {
		if err != nil && release != nil {
			release()
		}
	}()
	st, err = OpenDatabaseImage(ctx, imagePath)
	if err != nil {
		return nil, err
	}
	if err := enableReadOnlyAudit(st, audit); err != nil {
		return nil, errors.Join(err, st.Close())
	}
	releaseOnClose(st, release)
	return st, nil
}

func openSQLiteMaintenanceRead(ctx context.Context, path string, o OpenOptions) (_ *Store, err error) {
	defer func() { err = sqliteutil.WrapOpenError(path, err) }()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := refuseBesideReplica(path); err != nil {
		return nil, err
	}
	if !isInMemoryDSN(path) {
		if _, statErr := os.Lstat(path); errors.Is(statErr, os.ErrNotExist) {
			return nil, &NoDatabaseError{Path: path}
		} else if statErr != nil {
			return nil, statErr
		}
	}
	gdb, err := gorm.Open(sqlite.Open(readOnlyDSN(path)), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		return nil, fmt.Errorf("open sqlite read-only: %w", err)
	}
	watchDatabase(gdb)
	st := &Store{db: gdb, readDB: gdb, storeState: &storeState{audit: newAuditState(o)}}
	if err := enableReadOnlyAudit(st, o.Audit); err != nil {
		return nil, errors.Join(err, st.Close())
	}
	return st, nil
}

// enableReadOnlyAudit checks the audit marker on st (refusing too-new with
// PLUGIN_STATE_TOO_NEW, audit>=1 without build support with AUDIT_REQUIRED,
// and missing marker with AUDIT_NOT_ENABLED) and activates read-only audit
// verification on st.
func enableReadOnlyAudit(st *Store, audit bool) error {
	if err := checkAuditMarker(st.db, audit); err != nil {
		return err
	}
	has, err := hasAuditMarker(st.db)
	if err != nil {
		return err
	}
	if !has {
		return messages.AuditNotEnabled()
	}
	if st.audit == nil {
		st.audit = newAuditState(OpenOptions{Audit: true})
	}
	return nil
}
