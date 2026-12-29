//go:build linux && dqlite

package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"testing"
	"time"

	dqlitedriver "github.com/canonical/go-dqlite/v3/driver"

	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/rpccontext"
)

type failingConnectDriver struct {
	connectErr error
	queryErr   error
}

type failingConnectConnector struct {
	d *failingConnectDriver
}

func (c failingConnectConnector) Connect(context.Context) (driver.Conn, error) {
	if c.d.connectErr != nil {
		return nil, c.d.connectErr
	}
	return failingQueryConn{queryErr: c.d.queryErr}, nil
}

func (c failingConnectConnector) Driver() driver.Driver { return c.d }

func (d *failingConnectDriver) Open(string) (driver.Conn, error) {
	return nil, errors.New("unexpected Open")
}

type failingQueryConn struct{ queryErr error }

func (c failingQueryConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("unused") }
func (c failingQueryConn) Close() error                        { return nil }
func (c failingQueryConn) Begin() (driver.Tx, error)           { return nil, errors.New("unused") }
func (c failingQueryConn) QueryContext(context.Context, string, []driver.NamedValue) (driver.Rows, error) {
	return nil, c.queryErr
}

// A write QueryContext that fails during AcquirePoolConn (before any statement
// is sent to the database) must classify a lost-leader error as retryable
// CLUSTER_LEADER_CHANGING (503), not non-retryable CLUSTER_WRITE_OUTCOME_UNKNOWN (500).
// Contrast: once a connection is acquired and QueryContext has sent the write,
// a lost-leader error still returns CLUSTER_WRITE_OUTCOME_UNKNOWN.
func TestReplicatedWriterQueryContextConnectFailureIsRetryableLeaderChanging(t *testing.T) {
	ctx := rpccontext.WithAdmissionWait(context.Background(), time.Second)

	t.Run("lost leader during AcquirePoolConn returns retryable CLUSTER_LEADER_CHANGING", func(t *testing.T) {
		db := sql.OpenDB(failingConnectConnector{d: &failingConnectDriver{connectErr: io.EOF}})
		defer db.Close()
		pool := &replicatedWriterPool{DB: db}
		_, err := pool.QueryContext(ctx, "INSERT INTO things(n) VALUES (1) RETURNING id")
		if err == nil {
			t.Fatal("QueryContext succeeded, want error")
		}
		var product *messages.ProductError
		if !errors.As(err, &product) {
			t.Fatalf("err = %T (%v), want *messages.ProductError", err, err)
		}
		if product.Code() != messages.ErrorClusterLeaderChanging {
			t.Fatalf("code = %q, want %q (err=%v)", product.Code(), messages.ErrorClusterLeaderChanging, err)
		}
		var refusal *messages.Refusal
		if !errors.As(err, &refusal) {
			t.Fatalf("err = %v, want retryable *messages.Refusal", err)
		}
	})

	t.Run("WAL busy recovery during AcquirePoolConn returns retryable CLUSTER_DATABASE_BUSY", func(t *testing.T) {
		db := sql.OpenDB(failingConnectConnector{d: &failingConnectDriver{connectErr: dqlitedriver.Error{Code: dqlitedriver.ErrBusyRecovery, Message: "database is locked"}}})
		defer db.Close()
		pool := &replicatedWriterPool{DB: db}
		_, err := pool.QueryContext(ctx, "INSERT INTO things(n) VALUES (1) RETURNING id")
		var product *messages.ProductError
		if !errors.As(err, &product) || product.Code() != messages.ErrorClusterDatabaseBusy {
			t.Fatalf("err = %v, want %q", err, messages.ErrorClusterDatabaseBusy)
		}
	})

	t.Run("lost leader after AcquirePoolConn during write query still returns CLUSTER_WRITE_OUTCOME_UNKNOWN", func(t *testing.T) {
		db := sql.OpenDB(failingConnectConnector{d: &failingConnectDriver{queryErr: io.EOF}})
		defer db.Close()
		pool := &replicatedWriterPool{DB: db}
		_, err := pool.QueryContext(ctx, "INSERT INTO things(n) VALUES (1) RETURNING id")
		var product *messages.ProductError
		if !errors.As(err, &product) || product.Code() != messages.ErrorClusterWriteOutcomeUnknown {
			t.Fatalf("err = %v, want %q", err, messages.ErrorClusterWriteOutcomeUnknown)
		}
	})
}
