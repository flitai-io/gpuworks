//go:build linux && dqlite

package cluster

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	dqlitedriver "github.com/canonical/go-dqlite/v3/driver"

	"gpuworks.ai/gpuworks/internal/server/messages"
)

const walRecoveryMessage = "database is locked"

// SQLite answers SQLITE_BUSY_RECOVERY to a statement that opens its snapshot
// while another connection rebuilds the WAL index. The statement ran
// nothing, so a BEGIN, a read and a single statement are sent again, inside
// a transaction and outside one, and each is made once.
//
// GPUWORKS_DQLITE_BIN=<helper> GPUWORKS_TEST_STRICT=1 GPUWORKS_DQLITE_CLIENT=upstream CGO_ENABLED=0 go test -tags dqlite,nosqlite3 -run 'WALRecovery' ./internal/server/cluster/
func TestNativeStatementsWaitOutAWALRecovery(t *testing.T) {
	requireDatabaseHelper(t)
	db := contentionDatabase(t)
	refusals := newCheckpointRefusals()
	admitted := checkpointRefusingPool(t, db, "contention.db", refusals, true)
	plain := checkpointRefusingPool(t, db, "contention.db", refusals, false)
	const insert = "INSERT INTO contention (id) VALUES (?)"
	inTransaction := func(pool *sql.DB, id int) error {
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		tx, err := BeginWriterTransaction(ctx, pool, nil)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, insert, id); err != nil {
			_ = tx.Rollback()
			return err
		}
		return tx.Commit()
	}
	for i, tc := range []struct {
		name  string
		match func(byte, string) bool
		write func(id int) error
	}{
		{"BEGIN IMMEDIATE of an admitted transaction", sqlPrefix("BEGIN IMMEDIATE"),
			func(id int) error { return inTransaction(admitted, id) }},
		{"BEGIN of a transaction without admission", sqlPrefix("BEGIN"),
			func(id int) error { return inTransaction(plain, id) }},
		{"the first statement of a deferred transaction", sqlPrefix(insert),
			func(id int) error { return inTransaction(plain, id) }},
		{"a statement outside a transaction", sqlPrefix(insert),
			func(id int) error { _, err := admitted.ExecContext(t.Context(), insert, id); return err }},
		{"a statement with a closing semicolon", sqlPrefix(insert),
			func(id int) error { _, err := admitted.ExecContext(t.Context(), insert+"; ", id); return err }},
		{"a prepared statement's run", func(kind byte, _ string) bool { return kind == wireRequestExec },
			func(id int) error {
				stmt, err := admitted.PrepareContext(t.Context(), insert)
				if err != nil {
					return err
				}
				defer stmt.Close()
				_, err = stmt.ExecContext(t.Context(), id)
				return err
			}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id := 100 + i
			refusals.armWith(tc.match, 3, dqlitedriver.ErrBusyRecovery, walRecoveryMessage)
			defer refusals.disarm()
			if err := tc.write(id); err != nil {
				t.Fatalf("a write that met the WAL recovery three times failed: %v", err)
			}
			if got := refusals.refusedCount(); got != 3 {
				t.Fatalf("refused %d times, want 3", got)
			}
			var count int
			if err := db.SQL.QueryRowContext(t.Context(), "SELECT count(*) FROM contention WHERE id = ?", id).Scan(&count); err != nil || count != 1 {
				t.Fatalf("row %d: count=%d err=%v, want written once", id, count, err)
			}
		})
	}
	t.Run("a read", func(t *testing.T) {
		refusals.armWith(sqlPrefix("SELECT count(*)"), 3, dqlitedriver.ErrBusyRecovery, walRecoveryMessage)
		defer refusals.disarm()
		var count int
		if err := plain.QueryRowContext(t.Context(), "SELECT count(*) FROM contention").Scan(&count); err != nil {
			t.Fatalf("a read that met the WAL recovery three times failed: %v", err)
		}
		if refusals.refusedCount() != 3 || count != 6 {
			t.Fatalf("refused=%d count=%d", refusals.refusedCount(), count)
		}
	})
}

// A text with several statements is not sent again on SQLITE_BUSY_RECOVERY:
// the answer may be a later statement's, after an earlier one committed. The
// end of a transaction is not either.
func TestAWALRecoveryIsNotSentAgainWhereItProvesNothing(t *testing.T) {
	requireDatabaseHelper(t)
	db := contentionDatabase(t)
	refusals := newCheckpointRefusals()
	pool := checkpointRefusingPool(t, db, "contention.db", refusals, true)
	assertRaw := func(t *testing.T, err error) {
		t.Helper()
		var native dqlitedriver.Error
		if !errors.As(err, &native) || native.Code != dqlitedriver.ErrBusyRecovery {
			t.Fatalf("err = %v, want SQLITE_BUSY_RECOVERY as it is", err)
		}
		var product *messages.ProductError
		if errors.As(err, &product) {
			t.Fatalf("reported as %s, which says nothing ran", product.Code())
		}
		if got := refusals.refusedCount(); got != 1 {
			t.Fatalf("sent %d times, want once", got)
		}
	}
	t.Run("several statements", func(t *testing.T) {
		refusals.armWith(sqlPrefix("INSERT"), -1, dqlitedriver.ErrBusyRecovery, walRecoveryMessage)
		defer refusals.disarm()
		_, err := pool.ExecContext(t.Context(), "INSERT INTO contention (id) VALUES (1); INSERT INTO contention (id) VALUES (2)")
		assertRaw(t, err)
	})
	t.Run("COMMIT", func(t *testing.T) {
		tx, err := BeginWriterTransaction(t.Context(), pool, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.ExecContext(t.Context(), "INSERT INTO contention (id) VALUES (3)"); err != nil {
			t.Fatal(err)
		}
		refusals.armWith(sqlPrefix("COMMIT"), -1, dqlitedriver.ErrBusyRecovery, walRecoveryMessage)
		defer refusals.disarm()
		assertRaw(t, tx.Commit())
	})
	assertContentionRows(t, db.SQL, 0)
}

// Past the limit the caller hears CLUSTER_DATABASE_BUSY with how long it
// waited, and the answer behind it.
func TestAWALRecoveryPastTheLimitIsCoded(t *testing.T) {
	requireDatabaseHelper(t)
	shortenCheckpointWait(t, 200*time.Millisecond)
	db := contentionDatabase(t)
	refusals := newCheckpointRefusals()
	pool := checkpointRefusingPool(t, db, "contention.db", refusals, true)
	for statement, run := range map[string]func() error{
		"BEGIN": func() error { _, err := BeginWriterTransaction(t.Context(), pool, nil); return err },
		"INSERT": func() error {
			_, err := pool.ExecContext(t.Context(), "INSERT INTO contention (id) VALUES (1)")
			return err
		},
		"SELECT": func() error {
			rows, err := pool.QueryContext(t.Context(), "SELECT id FROM contention")
			if err == nil {
				err = errors.Join(rows.Err(), rows.Close())
			}
			return err
		},
	} {
		t.Run(statement, func(t *testing.T) {
			refusals.armWith(sqlPrefix(statement), -1, dqlitedriver.ErrBusyRecovery, walRecoveryMessage)
			defer refusals.disarm()
			err := run()
			var product *messages.ProductError
			if !errors.As(err, &product) || product.Code() != messages.ErrorClusterDatabaseBusy {
				t.Fatalf("err = %v, want %s", err, messages.ErrorClusterDatabaseBusy)
			}
			if waited, _ := product.Params()["waited_ms"].(int64); waited < 200 {
				t.Fatalf("waited_ms = %v, want at least the limit", product.Params()["waited_ms"])
			}
			var native dqlitedriver.Error
			if !errors.As(err, &native) || native.Code != dqlitedriver.ErrBusyRecovery {
				t.Fatalf("the coded error does not carry SQLite's answer: %v", err)
			}
			if refusals.refusedCount() < 2 {
				t.Fatal("the statement was not sent again")
			}
		})
	}
	assertContentionRows(t, db.SQL, 0)
}

// A caller whose context ends during the wait hears its own deadline, and the
// text names the WAL recovery, not a checkpoint.
func TestAWALRecoveryWaitEndsWithTheContext(t *testing.T) {
	shortenCheckpointWait(t, time.Minute)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	err := sendPastCheckpoint(ctx, "SELECT 1", func() error {
		return dqlitedriver.Error{Code: dqlitedriver.ErrBusyRecovery, Message: walRecoveryMessage}
	})
	if !errors.Is(err, context.DeadlineExceeded) || strings.Contains(err.Error(), "checkpoint") || !strings.Contains(err.Error(), "WAL index") {
		t.Fatalf("err = %v, want the context's deadline and the WAL index named", err)
	}
}

func TestOneStatement(t *testing.T) {
	for query, want := range map[string]bool{
		"INSERT INTO t VALUES (1)":        true,
		"INSERT INTO t VALUES (1); \n":    true,
		"INSERT INTO t VALUES (1); -- x":  false,
		"INSERT INTO t VALUES (';')":      false,
		"INSERT INTO t VALUES (1);COMMIT": false,
		";":                               true,
		"":                                true,
	} {
		if got := oneStatement(query); got != want {
			t.Errorf("oneStatement(%q) = %v, want %v", query, got, want)
		}
	}
}
