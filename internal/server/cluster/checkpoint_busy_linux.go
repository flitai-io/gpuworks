//go:build linux && dqlite

package cluster

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"strings"
	"time"

	dqlitedriver "github.com/canonical/go-dqlite/v3/driver"

	"gpuworks.ai/gpuworks/internal/server/cluster/storagetier"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// checkpointRefusal is the native gateway's answer while its database's WAL
// checkpoint lock is held: a checkpoint, or SQLite rebuilding the WAL index,
// which takes the same lock. The gateway checks the lock when an Exec or
// Query request arrives and answers this before the statement runs, so a
// refused statement, COMMIT included, did nothing and the transaction it
// belongs to is still open as it was. SQLite's own answer for the same
// rebuild is walRecoveryRefused's. Any other busy answer (the writer held
// past the node's busy timeout, a stale snapshot) is neither of the two and
// is not sent again.
const (
	checkpointRefusalCode    = dqlitedriver.ErrBusy
	checkpointRefusalMessage = "checkpoint in progress"
)

// checkpointRefused reports the gateway's refusal of a statement it never
// ran. It is recognised here, at the native connection, by the driver's
// code and the gateway's fixed text. Callers above see it only once a
// statement was refused past the limit, inside
// CLUSTER_DATABASE_CHECKPOINT_BUSY.
func checkpointRefused(err error) bool {
	var native dqlitedriver.Error
	return errors.As(err, &native) && native.Code == checkpointRefusalCode && native.Message == checkpointRefusalMessage
}

// walRecoveryRefused reports SQLITE_BUSY_RECOVERY: the statement met another
// connection of the leader rebuilding the WAL index, which happens right
// after a leader takes office and after a checkpoint emptied the WAL. The
// gateway had handed the statement to SQLite before the rebuild began, so
// its own check (checkpointRefused) did not see it. SQLite answers this only
// while a statement opens its snapshot, before it reads or writes anything,
// and never once a transaction has its snapshot. It is recognised by the
// extended code alone; the text is SQLite's general "database is locked".
func walRecoveryRefused(err error) bool {
	var native dqlitedriver.Error
	return errors.As(err, &native) && native.Code == dqlitedriver.ErrBusyRecovery
}

// neverRan reports an answer that proves nothing of query was run, so that
// sending it again cannot run anything twice. The gateway's checkpoint
// refusal proves it for any text: it comes before the first statement.
// SQLITE_BUSY_RECOVERY proves it for the one statement that got it: of a text
// with several statements, sent outside a transaction, the ones before it
// have committed. The end of a transaction is not sent again on it either:
// a transaction that did anything has its snapshot, so the answer would not
// mean what it means elsewhere.
func neverRan(query string, err error) bool {
	if checkpointRefused(err) {
		return true
	}
	if !walRecoveryRefused(err) || !oneStatement(query) {
		return false
	}
	switch statementName(query) {
	case "COMMIT", "END", "ROLLBACK", "RELEASE":
		return false
	}
	return true
}

// oneStatement reports a text without anything after a semicolon. It does
// not read quotes or comments: a single statement with a semicolon inside a
// literal is taken for several, which only means it is not sent again.
func oneStatement(query string) bool {
	_, rest, _ := strings.Cut(query, ";")
	return strings.TrimSpace(rest) == ""
}

// RefusedForCheckpoint reports a statement the database leader refused for
// its WAL checkpoint, so that it never ran: CLUSTER_DATABASE_CHECKPOINT_BUSY,
// or the gateway's refusal itself, which a wait that its context ended
// carries beside the context's error. It is the one place above the native
// connection that recognises the refusal, so callers do not read the
// gateway's text. It follows one chain of causes; an error that joins
// several is the caller's to split, so that a second cause is never hidden.
//
// It differs from checkpointRefused on purpose: that one sees errors
// straight from the native connection, where errors.As through any shape is
// right, while this one sees errors callers built, and a wait its context
// ended joins the context's error with the refusal (sendPastCheckpoint); a
// caller must hear the context's error, not "never ran", so the two are not
// to be merged.
func RefusedForCheckpoint(err error) bool {
	for err != nil {
		if _, joined := err.(interface{ Unwrap() []error }); joined {
			return false
		}
		if product, ok := err.(*messages.ProductError); ok && product.Code() == messages.ErrorClusterDatabaseCheckpointBusy {
			return true
		}
		if native, ok := err.(dqlitedriver.Error); ok {
			return native.Code == checkpointRefusalCode && native.Message == checkpointRefusalMessage
		}
		wrapped, ok := err.(interface{ Unwrap() error })
		if !ok {
			return false
		}
		err = wrapped.Unwrap()
	}
	return false
}

// checkpointWaitFloor is the shortest a refused statement is sent again for.
// The lock is held by work on the leader's own threads, in memory: copying
// the WAL into the database, or rebuilding the WAL index after a large
// write (a model sync's material, say), which on a loaded host can take
// longer than the standard tier's election window.
const checkpointWaitFloor = time.Second

// checkpointWaitLimit is how long a statement refused for a checkpoint is
// sent again before the caller is told: the floor, or the longest a follower
// of this process's tier waits before it campaigns, whichever is longer
// (standard 1 s, slow-storage 1.5 s, slow-storage@200ms 6 s). A leader whose
// checkpoint lock stays held longer than that is not checkpointing: it is
// stalled, and the caller hears it instead of waiting on.
var checkpointWaitLimit = func() time.Duration { return checkpointWaitLimitFor(ProcessStorageTier()) }

func checkpointWaitLimitFor(tier storagetier.Tier) time.Duration {
	_, longest := tier.ElectionTimer()
	return max(checkpointWaitFloor, longest)
}

// The pause between two sends of a refused statement: short at first, since
// most holds end within milliseconds, then capped.
const (
	checkpointFirstPause = 5 * time.Millisecond
	checkpointMaxPause   = 100 * time.Millisecond
)

// sendPastCheckpoint sends query on the connection, and sends it again while
// the leader refuses it for a checkpoint or a rebuild of the WAL index, for
// at most checkpointWaitLimit. Only an answer that proves nothing of query
// ran is retried (neverRan), so sending it again cannot make it twice. Past
// the limit the error is CLUSTER_DATABASE_CHECKPOINT_BUSY for the gateway's
// refusal and CLUSTER_DATABASE_BUSY for SQLITE_BUSY_RECOVERY; both wrap the
// last answer. ctx ends the wait at once; a stopping member does not
// end it (StopDeadline bounds only waits for a leader, and this connection
// is on one: once that leader steps down the gateway answers "not leader"
// instead, which is not retried here).
func sendPastCheckpoint(ctx context.Context, query string, send func() error) error {
	err := send()
	if !neverRan(query, err) {
		return err
	}
	statement := statementName(query)
	start := time.Now()
	limit := checkpointWaitLimit()
	pause := checkpointFirstPause
	attempts := 1
	for {
		waited := time.Since(start)
		if waited >= limit {
			if walRecoveryRefused(err) {
				return databaseBusyError(statement, waited, err)
			}
			return checkpointBusyError(statement, waited, attempts, err)
		}
		timer := time.NewTimer(min(pause, limit-waited))
		select {
		case <-ctx.Done():
			timer.Stop()
			reason := "for a checkpoint"
			if walRecoveryRefused(err) {
				reason = "while its WAL index was rebuilt"
			}
			return fmt.Errorf("%w (the database leader was refusing %s %s: %w)", ctx.Err(), statement, reason, err)
		case <-timer.C:
		}
		pause = min(2*pause, checkpointMaxPause)
		attempts++
		if err = send(); !neverRan(query, err) {
			return err
		}
	}
}

func checkpointBusyError(statement string, waited time.Duration, attempts int, refusal error) error {
	waitedMS := waited.Milliseconds()
	return messages.WrapProductError(messages.ErrorClusterDatabaseCheckpointBusy,
		fmt.Sprintf("the database leader refused %s %d times over %d ms while its write-ahead log checkpoint was in progress; the statement did not run, try again", statement, attempts, waitedMS),
		map[string]any{"statement": statement, "attempts": attempts, "waited_ms": waitedMS},
		refusal)
}

// statementName is what a refusal error names: the statement's first word,
// never its arguments.
func statementName(query string) string {
	query = strings.TrimLeft(query, " \t\r\n(")
	if end := strings.IndexAny(query, " \t\r\n("); end >= 0 {
		query = query[:end]
	}
	return strings.ToUpper(query)
}

// checkpointConn is a native connection whose statements are sent past a
// checkpoint. The ordinary and scheduling pools' connection
// (transactionSQLConn) embeds it; the quorum read pools use it as it is.
type checkpointConn struct {
	*dqlitedriver.Conn
}

// ExecContext sends a statement past a checkpoint (sendPastCheckpoint).
func (c checkpointConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	var result driver.Result
	err := sendPastCheckpoint(ctx, query, func() (err error) {
		result, err = c.Conn.ExecContext(ctx, query, args)
		return err
	})
	return result, err
}

// QueryContext sends a query past a checkpoint (sendPastCheckpoint). The
// refusal comes before any row.
func (c checkpointConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	var rows driver.Rows
	err := sendPastCheckpoint(ctx, query, func() (err error) {
		rows, err = c.Conn.QueryContext(ctx, query, args)
		return err
	})
	return rows, err
}

// PrepareContext prepares on the native connection; the gateway does not
// check the lock to prepare, but does to run the prepared statement, so its
// runs are sent past a checkpoint too.
func (c checkpointConn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	stmt, err := c.Conn.PrepareContext(ctx, query)
	if err != nil {
		return nil, err
	}
	native, ok := stmt.(*dqlitedriver.Stmt)
	if !ok {
		return stmt, nil
	}
	return &checkpointStmt{Stmt: native, query: query}, nil
}

// BeginTx sends the SDK's BEGIN, and later its COMMIT or ROLLBACK, past a
// checkpoint. transactionSQLConn has its own.
func (c checkpointConn) BeginTx(ctx context.Context, options driver.TxOptions) (driver.Tx, error) {
	var tx driver.Tx
	err := sendPastCheckpoint(ctx, "BEGIN", func() (err error) {
		tx, err = c.Conn.BeginTx(ctx, options)
		return err
	})
	if err != nil {
		return nil, err
	}
	return checkpointTx{tx}, nil
}

// checkpointTx completes an SDK transaction past a checkpoint. The SDK sends
// its COMMIT and ROLLBACK without the begin's context, so a refused one is
// sent again for the tier's limit whatever the caller's context: bounded,
// and on the quorum read pools only a read transaction's completion.
type checkpointTx struct{ driver.Tx }

func (tx checkpointTx) Commit() error {
	return sendPastCheckpoint(context.Background(), "COMMIT", tx.Tx.Commit)
}

func (tx checkpointTx) Rollback() error {
	return sendPastCheckpoint(context.Background(), "ROLLBACK", tx.Tx.Rollback)
}

// pastCheckpoint wraps a native connection a connector returned; any other
// is returned as it is.
func pastCheckpoint(conn driver.Conn, err error) (driver.Conn, error) {
	if native, ok := conn.(*dqlitedriver.Conn); ok && err == nil {
		return checkpointConn{native}, nil
	}
	return conn, err
}

// checkpointStmt is a prepared statement whose runs are sent past a
// checkpoint.
type checkpointStmt struct {
	*dqlitedriver.Stmt
	query string
}

func (s *checkpointStmt) ExecContext(ctx context.Context, args []driver.NamedValue) (driver.Result, error) {
	var result driver.Result
	err := sendPastCheckpoint(ctx, s.query, func() (err error) {
		result, err = s.Stmt.ExecContext(ctx, args)
		return err
	})
	return result, err
}

func (s *checkpointStmt) QueryContext(ctx context.Context, args []driver.NamedValue) (driver.Rows, error) {
	var rows driver.Rows
	err := sendPastCheckpoint(ctx, s.query, func() (err error) {
		rows, err = s.Stmt.QueryContext(ctx, args)
		return err
	})
	return rows, err
}

var (
	_ driver.StmtExecContext    = (*checkpointStmt)(nil)
	_ driver.StmtQueryContext   = (*checkpointStmt)(nil)
	_ driver.ConnBeginTx        = checkpointConn{}
	_ driver.ConnPrepareContext = checkpointConn{}
	_ driver.ExecerContext      = checkpointConn{}
	_ driver.QueryerContext     = checkpointConn{}
)
