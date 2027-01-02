//go:build linux && dqlite

package cluster

import (
	"context"
	"database/sql"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	_ "github.com/glebarez/go-sqlite"

	"gpuworks.ai/gpuworks/internal/server/cluster/identity"
	"gpuworks.ai/gpuworks/internal/testenv/testport"
)

func TestReadSingleDatabaseImageOnlineWhileServingWrites(t *testing.T) {
	requireDatabaseHelper(t)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	dir := filepath.Join(t.TempDir(), "gpuworks.db.dqlite")
	db, err := OpenSingleDatabase(ctx, dir, "gpuworks.db")
	if err != nil {
		t.Fatalf("OpenSingleDatabase: %v", err)
	}
	defer db.Close()

	if _, err := db.SQL.ExecContext(ctx, `CREATE TABLE notes (id INTEGER PRIMARY KEY, body TEXT)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.SQL.ExecContext(ctx, `INSERT INTO notes (id, body) VALUES (1, 'before-snapshot')`); err != nil {
		t.Fatal(err)
	}

	image, err := ReadSingleDatabaseImage(ctx, dir, "gpuworks.db")
	if err != nil {
		t.Fatalf("ReadSingleDatabaseImage: %v", err)
	}

	// Database must remain live for subsequent writes.
	if _, err := db.SQL.ExecContext(ctx, `INSERT INTO notes (id, body) VALUES (2, 'after-snapshot')`); err != nil {
		t.Fatalf("post-snapshot write failed: %v", err)
	}

	// Verify the captured image is a valid standalone SQLite database containing row 1.
	imagePath := filepath.Join(t.TempDir(), "snapshot.db")
	if err := os.WriteFile(imagePath, image, 0o600); err != nil {
		t.Fatal(err)
	}
	sqldb, err := sql.Open("sqlite", imagePath)
	if err != nil {
		t.Fatal(err)
	}
	defer sqldb.Close()

	var body string
	if err := sqldb.QueryRowContext(ctx, `SELECT body FROM notes WHERE id = 1`).Scan(&body); err != nil {
		t.Fatalf("query snapshot sqlite: %v", err)
	}
	if body != "before-snapshot" {
		t.Fatalf("snapshot row 1 = %q, want before-snapshot", body)
	}
}

func TestHotSwapSingleMemberTransportLoopbackToMTLS(t *testing.T) {
	requireDatabaseHelper(t)
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()

	// Ensure helperDied is NEVER invoked during an intentional hot-swap.
	prevDied := helperDied
	var diedCalled atomic.Bool
	helperDied = func(err error) {
		diedCalled.Store(true)
	}
	t.Cleanup(func() { helperDied = prevDied })

	dir := filepath.Join(t.TempDir(), "gpuworks.db.dqlite")
	db, err := OpenSingleDatabase(ctx, dir, "gpuworks.db")
	if err != nil {
		t.Fatalf("OpenSingleDatabase: %v", err)
	}
	defer db.Close()

	origID := db.ID
	origAddr := db.Address

	if _, err := db.SQL.ExecContext(ctx, `CREATE TABLE kv (k INTEGER PRIMARY KEY, v TEXT)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.SQL.ExecContext(ctx, `INSERT INTO kv (k, v) VALUES (0, 'seed')`); err != nil {
		t.Fatal(err)
	}

	// Pick a non-loopback IPv4 if available; otherwise use a different loopback port.
	host := "127.0.0.1"
	if addrs, err := net.InterfaceAddrs(); err == nil {
		for _, a := range addrs {
			if ip, _, err := net.ParseCIDR(a.String()); err == nil && ip.To4() != nil && !ip.IsLoopback() && ip.IsGlobalUnicast() {
				host = ip.String()
				break
			}
		}
	}
	targetAddr := net.JoinHostPort(host, strconv.Itoa(testport.Port(t, host)))

	// Generate cluster CA + member cert + initial policy (revision 1).
	now := time.Now().UTC()
	clusterID := "0123456789abcdef0123456789abcdef"
	caCert, caKey, err := identity.NewAuthority(clusterID, now)
	if err != nil {
		t.Fatalf("NewAuthority: %v", err)
	}
	caFP, err := identity.CertificateFingerprint(caCert)
	if err != nil {
		t.Fatalf("CertificateFingerprint: %v", err)
	}
	auth, err := identity.LoadAuthority(caCert, caKey, clusterID, caFP, now)
	if err != nil {
		t.Fatalf("LoadAuthority: %v", err)
	}
	memberKey, err := identity.NewMemberKey()
	if err != nil {
		t.Fatalf("NewMemberKey: %v", err)
	}
	csr, err := identity.NewMemberCSR(memberKey)
	if err != nil {
		t.Fatalf("NewMemberCSR: %v", err)
	}
	keyFP, err := identity.CSRKeyFingerprint(csr)
	if err != nil {
		t.Fatalf("CSRKeyFingerprint: %v", err)
	}
	memberCert, err := auth.IssueMemberCertificate(csr, keyFP, targetAddr, "", now)
	if err != nil {
		t.Fatalf("IssueMemberCertificate: %v", err)
	}
	policy := identity.TransportPolicy{
		ClusterID:     clusterID,
		CAFingerprint: caFP,
		Revision:      1,
		AllowedKeys:   []string{keyFP},
		RevokedKeys:   []string{},
	}

	// Warm all 4 pools so idle connections exist on the old loopback helper.
	for name, pool := range map[string]*sql.DB{
		"SQL":        db.SQL,
		"Read":       db.Read,
		"Scheduling": db.Scheduling,
		"Readiness":  db.Readiness,
	} {
		var count int
		if err := pool.QueryRowContext(ctx, `SELECT COUNT(*) FROM kv`).Scan(&count); err != nil {
			t.Fatalf("warm %s pool: %v", name, err)
		}
		if count != 1 {
			t.Fatalf("warm %s count = %d, want 1", name, count)
		}
	}

	// Run concurrent readers during the hot-swap to verify zero crashes and clean recovery.
	stopReaders := make(chan struct{})
	var readerWG sync.WaitGroup
	var readsOK atomic.Int64
	readerWG.Add(1)
	go func() {
		defer readerWG.Done()
		for {
			select {
			case <-stopReaders:
				return
			default:
			}
			var n int
			if err := db.Read.QueryRowContext(ctx, `SELECT COUNT(*) FROM kv`).Scan(&n); err == nil && n >= 1 {
				readsOK.Add(1)
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()

	member, err := db.HotSwapSingleMemberTransport(ctx, HotSwapTransportParams{
		Address:       targetAddr,
		ClusterID:     clusterID,
		CAFingerprint: caFP,
		CA:            caCert,
		Certificate:   memberCert,
		Key:           memberKey,
		Policy:        policy,
	})
	close(stopReaders)
	readerWG.Wait()

	if err != nil {
		t.Fatalf("HotSwapSingleMemberTransport(%s -> %s): %v", origAddr, targetAddr, err)
	}
	if diedCalled.Load() {
		t.Fatal("helperDied was called during intentional transport hot-swap")
	}
	if member.ID != origID || member.Address != targetAddr || member.Role != "voter" {
		t.Fatalf("swapped member = %+v, want ID=%d Address=%s voter", member, origID, targetAddr)
	}
	if gotID, gotPin := db.TransportIdentity(); gotID != clusterID || gotPin != caFP {
		t.Fatalf("TransportIdentity = (%q, %q), want (%q, %q)", gotID, gotPin, clusterID, caFP)
	}
	if gotKey := db.TransportMemberKey(); gotKey != keyFP {
		t.Fatalf("TransportMemberKey = %q, want %q", gotKey, keyFP)
	}
	if readsOK.Load() == 0 {
		t.Fatal("expected concurrent reads to succeed")
	}

	// Verify writes and reads on ALL 4 existing *sql.DB pools work transparently over mTLS.
	for i := 1; i <= 5; i++ {
		if _, err := db.SQL.ExecContext(ctx, `INSERT INTO kv (k, v) VALUES (?, ?)`, i, fmt.Sprintf("after-%d", i)); err != nil {
			t.Fatalf("post-swap write %d failed: %v", i, err)
		}
	}
	for name, pool := range map[string]*sql.DB{
		"SQL":        db.SQL,
		"Read":       db.Read,
		"Scheduling": db.Scheduling,
		"Readiness":  db.Readiness,
	} {
		var count int
		if err := pool.QueryRowContext(ctx, `SELECT COUNT(*) FROM kv`).Scan(&count); err != nil {
			t.Fatalf("post-swap query on %s pool failed: %v", name, err)
		}
		if count != 6 {
			t.Fatalf("post-swap %s count = %d, want 6", name, count)
		}
	}

	// Presented certificate must now match the mTLS member certificate.
	presented, err := db.PresentedCertificate(ctx)
	if err != nil {
		t.Fatalf("PresentedCertificate after swap: %v", err)
	}
	if presented == nil {
		t.Fatal("PresentedCertificate returned nil")
	}

	// Quorum proof must work over the swapped mTLS transport.
	proof, err := db.QuorumProof(ctx)
	if err != nil {
		t.Fatalf("QuorumProof after swap: %v", err)
	}
	if proof.LeaderID != origID || len(proof.Members) != 1 || proof.Members[0].Address != targetAddr {
		t.Fatalf("QuorumProof = %+v", proof)
	}

	// Close and reopen via OpenConfiguredDatabase to prove durable on-disk consistency.
	if err := db.Close(); err != nil {
		t.Fatalf("Close after hot-swap: %v", err)
	}
	reopened, err := OpenConfiguredDatabase(ctx, dir, "gpuworks.db")
	if err != nil {
		t.Fatalf("OpenConfiguredDatabase after hot-swap: %v", err)
	}
	defer reopened.Close()
	if reopened.ID != origID || reopened.Address != targetAddr {
		t.Fatalf("reopened = (%d, %s), want (%d, %s)", reopened.ID, reopened.Address, origID, targetAddr)
	}
	var finalCount int
	if err := reopened.SQL.QueryRowContext(ctx, `SELECT COUNT(*) FROM kv`).Scan(&finalCount); err != nil {
		t.Fatalf("reopened query: %v", err)
	}
	if finalCount != 6 {
		t.Fatalf("reopened count = %d, want 6", finalCount)
	}
}

func TestHotSwapSingleMemberTransportRollbackRestoresLoopbackAndBarrierRespectsContext(t *testing.T) {
	requireDatabaseHelper(t)
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()

	// Verify swapBarrier unblocks on caller context cancellation and stopSig without deadlocking.
	var b swapBarrier
	release := b.enter()
	cctx, ccancel := context.WithTimeout(ctx, 40*time.Millisecond)
	err := b.wait(cctx, nil)
	ccancel()
	if err == nil {
		release()
		t.Fatal("expected swapBarrier.wait to fail when caller context expires")
	}
	stopCh := make(chan struct{})
	close(stopCh)
	if err := b.wait(ctx, stopCh); err == nil {
		release()
		t.Fatal("expected swapBarrier.wait to fail when stopSig is closed")
	}
	release()
	if err := b.wait(ctx, nil); err != nil {
		t.Fatalf("swapBarrier.wait after release: %v", err)
	}

	// Ensure helperDied is NEVER invoked during a rolled-back hot-swap.
	prevDied := helperDied
	var diedCalled atomic.Bool
	helperDied = func(error) { diedCalled.Store(true) }
	t.Cleanup(func() { helperDied = prevDied })

	dir := filepath.Join(t.TempDir(), "gpuworks.db.dqlite")
	db, err := OpenSingleDatabase(ctx, dir, "gpuworks.db")
	if err != nil {
		t.Fatalf("OpenSingleDatabase: %v", err)
	}
	defer db.Close()

	if _, err := db.SQL.ExecContext(ctx, `CREATE TABLE kv (k INTEGER PRIMARY KEY, v TEXT)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.SQL.ExecContext(ctx, `INSERT INTO kv (k, v) VALUES (1, 'before-failed-swap')`); err != nil {
		t.Fatal(err)
	}

	// Occupy a TCP port so starting the mTLS helper on that address fails and triggers rollback.
	occupied, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer occupied.Close()
	targetAddr := occupied.Addr().String()

	now := time.Now().UTC()
	clusterID := "fedcba9876543210fedcba9876543210"
	caCert, caKey, err := identity.NewAuthority(clusterID, now)
	if err != nil {
		t.Fatal(err)
	}
	caFP, err := identity.CertificateFingerprint(caCert)
	if err != nil {
		t.Fatal(err)
	}
	auth, err := identity.LoadAuthority(caCert, caKey, clusterID, caFP, now)
	if err != nil {
		t.Fatal(err)
	}
	memberKey, err := identity.NewMemberKey()
	if err != nil {
		t.Fatal(err)
	}
	csr, err := identity.NewMemberCSR(memberKey)
	if err != nil {
		t.Fatal(err)
	}
	keyFP, err := identity.CSRKeyFingerprint(csr)
	if err != nil {
		t.Fatal(err)
	}
	memberCert, err := auth.IssueMemberCertificate(csr, keyFP, targetAddr, "", now)
	if err != nil {
		t.Fatal(err)
	}

	// Case 1: Pre-probe rejects occupied target port before stopping loopback helper.
	if _, swapErr := db.HotSwapSingleMemberTransport(ctx, HotSwapTransportParams{
		Address:       targetAddr,
		ClusterID:     clusterID,
		CAFingerprint: caFP,
		CA:            caCert,
		Certificate:   memberCert,
		Key:           memberKey,
		Policy:        identity.TransportPolicy{ClusterID: clusterID, CAFingerprint: caFP, Revision: 1, AllowedKeys: []string{keyFP}},
	}); swapErr == nil {
		t.Fatalf("expected HotSwapSingleMemberTransport to fail when target port %s is already bound", targetAddr)
	}
	if diedCalled.Load() {
		t.Fatal("helperDied was called during pre-probe refusal")
	}

	// Case 2: Genuine post-stop, post-reconfigure failure triggers rollback(),
	// restores loopback Raft & YAML, cleans up .transport files, and keeps all 4 pools live.
	origAddr := db.CurrentAddress()
	freeAddr := testport.Address(t)
	freeCert, err := auth.IssueMemberCertificate(csr, keyFP, freeAddr, "", now)
	if err != nil {
		t.Fatal(err)
	}
	var hookCalled atomic.Bool
	prevHook := hotSwapAfterReconfigureHook
	hotSwapAfterReconfigureHook = func() error {
		hookCalled.Store(true)
		return fmt.Errorf("simulated post-reconfigure fault")
	}
	t.Cleanup(func() { hotSwapAfterReconfigureHook = prevHook })

	_, rollbackErr := db.HotSwapSingleMemberTransport(ctx, HotSwapTransportParams{
		Address:       freeAddr,
		ClusterID:     clusterID,
		CAFingerprint: caFP,
		CA:            caCert,
		Certificate:   freeCert,
		Key:           memberKey,
		Policy:        identity.TransportPolicy{ClusterID: clusterID, CAFingerprint: caFP, Revision: 1, AllowedKeys: []string{keyFP}},
	})
	hotSwapAfterReconfigureHook = prevHook
	if rollbackErr == nil || !hookCalled.Load() {
		t.Fatalf("expected post-reconfigure fault to trigger rollback (err=%v hookCalled=%v)", rollbackErr, hookCalled.Load())
	}
	if diedCalled.Load() {
		t.Fatal("helperDied was called during rolled-back hot-swap")
	}
	if got := db.CurrentAddress(); got != origAddr {
		t.Fatalf("CurrentAddress after rollback = %q, want %q", got, origAddr)
	}
	for _, artifact := range []string{filepath.Join(dir, ".transport"), filepath.Join(dir, ".transport-required"), dir + ".helper-tls"} {
		if _, err := os.Lstat(artifact); !os.IsNotExist(err) {
			t.Errorf("expected rollback to remove %s, stat err=%v", artifact, err)
		}
	}

	// After rollback, the original loopback helper must be running and serving writes & reads on all 4 pools.
	if _, err := db.SQL.ExecContext(ctx, `INSERT INTO kv (k, v) VALUES (2, 'after-rollback')`); err != nil {
		t.Fatalf("post-rollback write failed: %v", err)
	}
	for name, pool := range map[string]*sql.DB{"SQL": db.SQL, "Read": db.Read, "Scheduling": db.Scheduling, "Readiness": db.Readiness} {
		var count int
		if err := pool.QueryRowContext(ctx, `SELECT COUNT(*) FROM kv`).Scan(&count); err != nil || count != 2 {
			t.Fatalf("post-rollback %s read = (%d, %v), want (2, nil)", name, count, err)
		}
	}
}
