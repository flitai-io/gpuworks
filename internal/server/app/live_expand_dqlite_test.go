//go:build linux && dqlite

package app

import (
	"context"
	"database/sql"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	_ "github.com/glebarez/go-sqlite"

	"gpuworks.ai/gpuworks/internal/server/enrollment"
	"gpuworks.ai/gpuworks/internal/server/liveexpand"
	"gpuworks.ai/gpuworks/internal/testenv/testport"
)

func TestLiveExpandOnlineAdoptAndConsoleListenerWithoutRestart(t *testing.T) {
	cfg, enrollAddr := enrollmentNativeConfig(t)
	dbAddr := testport.Address(t)
	extraConsoleAddr := testport.Address(t)

	// Allow our non-root test process UID on admin-session.sock.
	euid := uint32(os.Geteuid())
	prevAllowed := adminSessionPeerAllowed
	adminSessionPeerAllowed = func(uid uint32) bool { return uid == euid }
	t.Cleanup(func() { adminSessionPeerAllowed = prevAllowed })

	a, err := New(cfg, enrollmentNativeLog())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = a.Close() })
	runCtx, runCancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- a.Run(runCtx) }()
	var stopOnce sync.Once
	stop := func() {
		stopOnce.Do(func() {
			runCancel()
			select {
			case err := <-done:
				if err != nil {
					t.Errorf("App.Run: %v", err)
				}
			case <-time.After(15 * time.Second):
				t.Error("App.Run failed to stop")
			}
		})
	}
	t.Cleanup(stop)
	defer stop()

	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		addr := a.Addr()
		if addr != "" && !strings.HasSuffix(addr, ":0") {
			if _, statErr := os.Lstat(filepath.Join(cfg.DataDir, liveexpand.SocketName)); statErr == nil {
				break
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	if a.Addr() == "" || strings.HasSuffix(a.Addr(), ":0") {
		t.Fatalf("App did not bind HTTP listener in time")
	}

	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()

	// 1. Server is live and answers /api/v1/readyz before adoption.
	baseURL := "http://" + a.Addr()
	resp, err := http.Get(baseURL + "/api/v1/readyz")
	if err != nil {
		t.Fatalf("GET /api/v1/readyz before adopt: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("pre-adopt readyz status = %d, want 200", resp.StatusCode)
	}

	// 2. Probe capabilities over admin-session.sock.
	caps, supported, err := liveexpand.ProbeCapabilities(ctx, cfg.DataDir)
	if err != nil {
		t.Fatalf("ProbeCapabilities: %v", err)
	}
	if !supported || !caps.OnlineExpand || caps.HasClusterIdentity {
		t.Fatalf("capabilities before adopt = (%+v, supported=%v), want online_expand=true has_cluster_identity=false", caps, supported)
	}

	// 3. Run online Adopt with live snapshot backup (zero restarts!).
	backupImage := filepath.Join(t.TempDir(), "pre-adopt-snapshot.db")
	adopted, err := liveexpand.Adopt(ctx, cfg.DataDir, liveexpand.AdoptRequest{
		Listen:          enrollAddr,
		PublicURL:       "https://" + enrollAddr,
		DatabaseAddress: dbAddr,
		StorageTier:     "standard",
		BackupImagePath: backupImage,
	})
	if err != nil {
		t.Fatalf("liveexpand.Adopt: %v", err)
	}
	if adopted.ClusterID == "" || adopted.CAFingerprint == "" || adopted.Address != dbAddr || adopted.BackupBytes <= 0 {
		t.Fatalf("Adopt = %+v", adopted)
	}

	// Verify the online SQLite snapshot backup is a valid standalone SQLite database.
	snapDB, err := sql.Open("sqlite", backupImage)
	if err != nil {
		t.Fatalf("open snapshot sqlite: %v", err)
	}
	var integrity string
	if err := snapDB.QueryRowContext(ctx, `PRAGMA integrity_check`).Scan(&integrity); err != nil || integrity != "ok" {
		_ = snapDB.Close()
		t.Fatalf("snapshot PRAGMA integrity_check = (%q, %v)", integrity, err)
	}
	_ = snapDB.Close()

	// 4. Verify the SAME running App process is STILL serving HTTP AND now serves
	// the live HTTPS enrollment endpoint with quorum facts!
	resp, err = http.Get(baseURL + "/api/v1/readyz")
	if err != nil {
		t.Fatalf("GET /api/v1/readyz after adopt: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("post-adopt readyz status = %d, want 200", resp.StatusCode)
	}

	capsAfter, supportedAfter, err := liveexpand.ProbeCapabilities(ctx, cfg.DataDir)
	if err != nil || !supportedAfter || !capsAfter.HasClusterIdentity || capsAfter.DatabaseAddress != dbAddr {
		t.Fatalf("capabilities after adopt = (%+v, supported=%v, err=%v)", capsAfter, supportedAfter, err)
	}

	files := enrollmentNativeFiles(t, cfg)
	client, err := enrollment.NewClient("https://"+a.EnrollmentAddr()+enrollmentCertificatePath, adopted.ClusterID, adopted.CAFingerprint, 1)
	if err != nil {
		t.Fatalf("enrollment.NewClient: %v", err)
	}
	facts, err := client.FetchObservedQuorumFacts(ctx, []byte(files["server.pem"]), []byte(files["server.key"]))
	if err != nil {
		t.Fatalf("FetchObservedQuorumFacts after online adopt: %v", err)
	}
	if facts.ClusterID != adopted.ClusterID || len(facts.Members) != 1 || facts.Members[0].Address != dbAddr {
		t.Fatalf("quorum facts = %+v", facts)
	}

	// 5. Verify binding an additional live console listener (VIP simulation) works without restart.
	added, err := a.bindLiveConsoleListener(ctx, extraConsoleAddr, nil)
	if err != nil || added == "" {
		t.Fatalf("bindLiveConsoleListener(%s) = (%q, %v)", extraConsoleAddr, added, err)
	}
	resp, err = http.Get("http://" + extraConsoleAddr + "/healthz")
	if err != nil {
		t.Fatalf("GET /healthz on live-bound listener %s: %v", extraConsoleAddr, err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("live-bound listener /healthz status = %d, want 200", resp.StatusCode)
	}
}
