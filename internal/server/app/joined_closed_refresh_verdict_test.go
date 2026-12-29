//go:build linux && dqlite

package app

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	dqlitedriver "github.com/canonical/go-dqlite/v3/driver"

	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// A commit stall makes several refresh cycles in a row fail while each cycle
// is still live. The member keeps serving, the refresh loop repeats on its
// own cadence, and the cycle that gets through changes nothing either.
func TestClosedTransportRefreshLoopKeepsBusinessOpenThroughUndecidedFailures(t *testing.T) {
	eligibility := newMaterialEligibility(time.Now, func(context.Context) (bool, error) { return true, nil }, time.Hour)
	var closures atomic.Int64
	eligibility.SetOnInvalidated(func(admissionCloseCause) { closures.Add(1) })
	a := &App{ha: &memberRuntime{}, memberState: memberState{joinedClosed: true, materialEligibility: eligibility}}
	if ready, err := eligibility.Reprove(t.Context()); err != nil || !ready {
		t.Fatalf("initial proof: ready=%v err=%v", ready, err)
	}
	failures := []error{
		dqlitedriver.Error{Code: 3, Message: "key"},
		dqlitedriver.Error{Code: dqlitedriver.ErrBusy, Message: "database is locked"},
		dqlitedriver.ErrNoAvailableLeader,
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var attempts atomic.Int64
	recovered := make(chan struct{})
	refresh := a.closedTransportAuthorizationRefresh(func(context.Context) error {
		n := attempts.Add(1)
		if !eligibility.Eligible() {
			t.Errorf("attempt %d started on a closed member", n)
		}
		if int(n) <= len(failures) {
			return failures[n-1]
		}
		if int(n) == len(failures)+1 {
			close(recovered)
		}
		return nil
	})
	done := make(chan struct{})
	go func() {
		defer close(done)
		runTransportAuthorization(ctx, refresh, slog.New(slog.NewTextHandler(io.Discard, nil)), time.Millisecond, time.Minute)
	}()
	select {
	case <-recovered:
	case <-time.After(10 * time.Second):
		t.Fatalf("refresh loop made %d attempts and never got past the failures", attempts.Load())
	}
	cancel()
	<-done
	if !eligibility.Eligible() || closures.Load() != 0 {
		t.Fatalf("undecided refresh failures closed the member: eligible=%v closures=%d", eligibility.Eligible(), closures.Load())
	}
}

// A refusal closes on the first cycle that returns it, with the cycle live.
func TestClosedTransportRefreshRefusalClosesAtOnce(t *testing.T) {
	eligibility := newMaterialEligibility(time.Now, func(context.Context) (bool, error) { return true, nil }, time.Hour)
	var closures atomic.Int64
	eligibility.SetOnInvalidated(func(admissionCloseCause) { closures.Add(1) })
	a := &App{ha: &memberRuntime{}, memberState: memberState{joinedClosed: true, materialEligibility: eligibility}}
	if ready, err := eligibility.Reprove(t.Context()); err != nil || !ready {
		t.Fatalf("initial proof: ready=%v err=%v", ready, err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	refresh := a.closedTransportAuthorizationRefresh(func(context.Context) error { return store.ErrClusterAdmissionRejected })
	if err := refresh(ctx); err == nil || eligibility.Eligible() || closures.Load() == 0 {
		t.Fatalf("refusal kept the member open: err=%v eligible=%v closures=%d", err, eligibility.Eligible(), closures.Load())
	}
}

// Keeping the proof through undecided failures does not extend it: when no
// proof succeeds either, the member closes at the end of the proof's window.
func TestClosedTransportRefreshUndecidedFailuresDoNotOutliveTheProofWindow(t *testing.T) {
	var clock atomic.Int64
	base := time.Unix(1_700_000_000, 0)
	now := func() time.Time { return base.Add(time.Duration(clock.Load())) }
	eligibility := newMaterialEligibility(now, func(context.Context) (bool, error) { return true, nil }, time.Hour)
	var closures atomic.Int64
	eligibility.SetOnInvalidated(func(admissionCloseCause) { closures.Add(1) })
	a := &App{ha: &memberRuntime{}, memberState: memberState{joinedClosed: true, materialEligibility: eligibility}}
	if ready, err := eligibility.Reprove(t.Context()); err != nil || !ready {
		t.Fatalf("initial proof: ready=%v err=%v", ready, err)
	}
	refresh := a.closedTransportAuthorizationRefresh(func(context.Context) error {
		return dqlitedriver.Error{Code: dqlitedriver.ErrBusy, Message: "database is locked"}
	})
	for elapsed := time.Second; elapsed < materialEligibilityWindow; elapsed += time.Second {
		clock.Store(int64(elapsed))
		if err := refresh(t.Context()); err == nil {
			t.Fatal("refresh failure was not returned")
		}
		if !eligibility.Eligible() {
			t.Fatalf("member closed %v into a %v proof window", elapsed, materialEligibilityWindow)
		}
	}
	clock.Store(int64(materialEligibilityWindow))
	if err := refresh(t.Context()); err == nil {
		t.Fatal("refresh failure was not returned")
	}
	if eligibility.Eligible() || closures.Load() != 1 {
		t.Fatalf("member stayed open past the proof window: eligible=%v closures=%d", eligibility.Eligible(), closures.Load())
	}
}

// blockingCommitConnector wraps a SQLite driver so Commit blocks once armed
// until the transaction's BeginTx context ends, returning ctx.Err() just as the
// patched go-dqlite client does when a caller cancels an in-flight COMMIT.
type blockingCommitConnector struct {
	dsn       string
	drv       driver.Driver
	armed     atomic.Bool
	inCommit  chan struct{}
	enterOnce sync.Once
}

func (c *blockingCommitConnector) Connect(context.Context) (driver.Conn, error) {
	raw, err := c.drv.Open(c.dsn)
	if err != nil {
		return nil, err
	}
	return &blockingCommitConn{Conn: raw, owner: c}, nil
}

func (c *blockingCommitConnector) Driver() driver.Driver { return c.drv }

type blockingCommitConn struct {
	driver.Conn
	owner *blockingCommitConnector
}

func (c *blockingCommitConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	tx, err := c.Conn.(driver.ConnBeginTx).BeginTx(ctx, opts)
	if err != nil {
		return nil, err
	}
	return &blockingCommitTx{Tx: tx, ctx: ctx, owner: c.owner}, nil
}

func (c *blockingCommitConn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	return c.Conn.(driver.ConnPrepareContext).PrepareContext(ctx, query)
}

type blockingCommitTx struct {
	driver.Tx
	ctx   context.Context
	owner *blockingCommitConnector
}

func (t *blockingCommitTx) Commit() error {
	if !t.owner.armed.Load() {
		return t.Tx.Commit()
	}
	t.owner.enterOnce.Do(func() { close(t.owner.inCommit) })
	<-t.ctx.Done()
	_ = t.Tx.Rollback()
	return t.ctx.Err()
}

// Reproduces the exact GWKS-1248 stop race: runJoinedMaterialLifecycle calls
// stop.begin() (Store.BoundForStop) and immediately cancel() while
// runTransportAuthorization's GrantClusterTransportAdmissions write transaction
// is in-flight inside COMMIT on a healthy member. Canceling that in-flight
// COMMIT must not be misclassified as a lost-leader writes_outcome_unknown or
// emit "gave up database calls" on Store.Close.
func TestStoppingMemberCancelingInFlightTransportRefreshDoesNotRecordUnknownWriteOutcome(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "member.db")
	id := store.ClusterIdentity{
		ClusterID:     strings.Repeat("a", 32),
		CAFingerprint: strings.Repeat("b", 64),
		Protocol:      store.ClusterProtocolVersion,
	}
	key := strings.Repeat("c", 64)
	initStore, err := store.Open(dbPath, bus.New())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := initStore.InitializeClusterIdentity(t.Context(), id); err != nil {
		_ = initStore.Close()
		t.Fatal(err)
	}
	if _, err := initStore.InitializeClusterSeedAdmission(t.Context(), id.ClusterID, key, "127.0.0.1:9010"); err != nil {
		_ = initStore.Close()
		t.Fatal(err)
	}
	if err := initStore.Close(); err != nil {
		t.Fatal(err)
	}

	dsn := "file:" + dbPath + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)"
	sched, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sched.Close() })
	conn := &blockingCommitConnector{dsn: dsn, drv: sched.Driver(), inCommit: make(chan struct{})}
	normal := sql.OpenDB(conn)
	t.Cleanup(func() { _ = normal.Close() })
	st, err := store.OpenReplicated(t.Context(), normal, sched, bus.New(), store.RuntimeBackend{})
	if err != nil {
		t.Fatal(err)
	}
	var logBuf syncLogBuffer
	logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	st.SetLogger(logger)

	eligibility := newMaterialEligibility(time.Now, func(context.Context) (bool, error) { return true, nil }, time.Hour)
	if ready, err := eligibility.Reprove(t.Context()); err != nil || !ready {
		t.Fatalf("initial proof: ready=%v err=%v", ready, err)
	}
	a := &App{
		log:         logger,
		ha:          &memberRuntime{},
		memberState: memberState{joinedClosed: true, materialEligibility: eligibility},
	}

	conn.armed.Store(true)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan struct{})
	refresh := a.closedTransportAuthorizationRefresh(func(attempt context.Context) error {
		_, _, err := st.GrantClusterTransportAdmissions(attempt, id, key)
		return err
	})
	go func() {
		defer close(done)
		runTransportAuthorization(ctx, refresh, logger, time.Millisecond, 5*time.Second)
	}()

	select {
	case <-conn.inCommit:
	case <-time.After(5 * time.Second):
		t.Fatal("GrantClusterTransportAdmissions did not enter COMMIT")
	}

	// Mirror joined_material_lifecycle.go's AfterFunc: BoundForStop then cancel().
	st.BoundForStop(time.Now().Add(memberStopWriteBudget), time.Now().Add(memberStopLeaderWaitEnd))
	cancel()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("runTransportAuthorization did not return after cancel")
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	logged := logBuf.String()
	if strings.Contains(logged, "of the stopping member") || strings.Contains(logged, "gave up database calls") || strings.Contains(logged, "writes_outcome_unknown") {
		t.Fatalf("stopping member canceling in-flight transport refresh logged unknown write outcome:\n%s", logged)
	}
}
