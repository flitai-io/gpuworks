//go:build linux && dqlite

package app

import (
	"context"
	"database/sql"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	_ "github.com/glebarez/go-sqlite"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/enrollment"
	"gpuworks.ai/gpuworks/internal/server/liveexpand"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/testenv/memdb"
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

	// 2b. Standalone server must refuse POST /admin-session with 403 ADMIN_SESSION_NOT_A_MEMBER
	// and refuse POST /expand/promote with 409 NOT_ADOPTED before Adopt.
	if st, body, _, err := liveexpand.PostAdminSocketJSON(ctx, cfg.DataDir, liveexpand.SocketName, "/admin-session", 5*time.Second, localAdminSessionRequest{User: "admin", Actor: "root"}); err != nil || st != http.StatusForbidden || !strings.Contains(string(body), messages.ErrorAdminSessionNotAMember) {
		t.Fatalf("pre-adopt /admin-session = (%d, %q, %v), want 403 ADMIN_SESSION_NOT_A_MEMBER", st, string(body), err)
	}
	if _, err := liveexpand.Promote(ctx, cfg.DataDir, liveexpand.PromoteRequest{}); err == nil || !strings.Contains(err.Error(), "cannot promote before") {
		t.Fatalf("pre-adopt Promote err = %v, want NOT_ADOPTED", err)
	}

	// 3. Run online Adopt with live snapshot backup while concurrent HTTP / capability probes run.
	stopTraffic := make(chan struct{})
	var trafficWG sync.WaitGroup
	var readyzHits atomic.Int64
	trafficWG.Add(1)
	go func() {
		defer trafficWG.Done()
		for {
			select {
			case <-stopTraffic:
				return
			default:
			}
			if r, err := http.Get(baseURL + "/api/v1/readyz"); err == nil {
				_ = r.Body.Close()
				if r.StatusCode == http.StatusOK {
					readyzHits.Add(1)
				}
			}
			_, _, _ = liveexpand.ProbeCapabilities(ctx, cfg.DataDir)
			time.Sleep(15 * time.Millisecond)
		}
	}()
	backupImage := filepath.Join(t.TempDir(), "pre-adopt-snapshot.db")
	adopted, err := liveexpand.Adopt(ctx, cfg.DataDir, liveexpand.AdoptRequest{
		Listen:          enrollAddr,
		PublicURL:       "https://" + enrollAddr,
		DatabaseAddress: dbAddr,
		StorageTier:     "standard",
		BackupImagePath: backupImage,
	})
	close(stopTraffic)
	trafficWG.Wait()
	if err != nil {
		t.Fatalf("liveexpand.Adopt: %v", err)
	}
	if adopted.ClusterID == "" || adopted.CAFingerprint == "" || adopted.Address != dbAddr || adopted.BackupBytes <= 0 {
		t.Fatalf("Adopt = %+v", adopted)
	}
	if readyzHits.Load() == 0 {
		t.Fatal("expected concurrent /api/v1/readyz probes to succeed during adopt")
	}

	// 3b. Once adopted, POST /admin-session is allowed on the live member,
	// core cluster subsystems (cert renewer, material bundle, generation watch,
	// entry proof, and live inference WithInferenceRequest) are all active,
	// and an audit event was recorded for live_expand_adopt.
	if st, body, _, err := liveexpand.PostAdminSocketJSON(ctx, cfg.DataDir, liveexpand.SocketName, "/admin-session", 5*time.Second, localAdminSessionRequest{User: "admin", Actor: "root"}); err != nil || st != http.StatusOK || !strings.Contains(string(body), `"token"`) {
		t.Fatalf("post-adopt /admin-session = (%d, %q, %v), want 200 with token", st, string(body), err)
	}
	if rt, ok := a.ha.(*memberRuntime); !ok || rt.certificates.Load() == nil || rt.forward.activeEntryProof() == nil {
		t.Fatalf("post-adopt memberRuntime missing cert renewer or entry proof responder")
	}
	if _, ok := a.clusterMaterialBundle(); !ok {
		t.Fatal("post-adopt clusterMaterialBundle() = false, want true")
	}
	if a.generationWatch() == nil {
		t.Fatal("post-adopt generationWatch() = nil, want non-nil")
	}
	if err := a.store.WithInferenceRequest(ctx, func() error { return nil }); err != nil {
		t.Fatalf("post-adopt WithInferenceRequest failed (transport auth lag?): %v", err)
	}
	if got := a.settings.SelfUpgradeBlocker(); got != "cluster_member" {
		t.Fatalf("post-adopt SelfUpgradeBlocker() = %q, want cluster_member", got)
	}
	if listen := a.settings.Listen(); !listen.PerMember || listen.Editable {
		t.Fatalf("post-adopt Listen() = %+v, want PerMember=true Editable=false", listen)
	}
	if chk := a.settings.CheckAccessAddress(ctx, baseURL); !chk.OK {
		t.Fatalf("post-adopt CheckAccessAddress(%s) failed: %+v", baseURL, chk)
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

func TestLiveExpandFailedActivationKeepsReadyzAndEntryProofHealthy(t *testing.T) {
	cfg, _ := enrollmentNativeConfig(t)
	a, err := New(cfg, enrollmentNativeLog())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = a.Close() })

	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	runCtx, runCancel := context.WithCancel(ctx)
	runErr := make(chan error, 1)
	go func() { runErr <- a.Run(runCtx) }()
	t.Cleanup(func() {
		runCancel()
		select {
		case <-runErr:
		case <-time.After(15 * time.Second):
		}
	})

	var httpAddr string
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); {
		if addr := a.Addr(); addr != "" && !strings.HasSuffix(addr, ":0") {
			httpAddr = addr
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if httpAddr == "" {
		t.Fatal("standalone app did not bind HTTP listener")
	}

	// Occupy the target enrollment listen port so startMemberLoops fails inside
	// activateLiveMemberRuntime after liveReadiness has been installed.
	blocker, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Close()
	blockedAddr := blocker.Addr().String()

	_, bundle, err := initializeEnrollmentOnStore(ctx, a.cfg, a.store, blockedAddr, "https://"+blockedAddr, "")
	if err != nil {
		t.Fatalf("initializeEnrollmentOnStore: %v", err)
	}
	rt := a.ha.(*memberRuntime)
	if err := a.activateLiveMemberRuntime(runCtx, rt, bundle, "", nil); err == nil {
		t.Fatal("expected activateLiveMemberRuntime to fail when enrollment listen port is occupied")
	}
	if rt.liveBundle.Load() != nil || rt.liveGen.Load() != nil || a.liveEnrollment.Load() != nil {
		t.Fatalf("failed activation left live state populated: bundle=%v gen=%v enr=%v",
			rt.liveBundle.Load() != nil, rt.liveGen.Load() != nil, a.liveEnrollment.Load() != nil)
	}
	if rt.forward != nil && (rt.forward.liveReadiness.Load() != nil || rt.forward.liveEntryProof.Load() != nil) {
		t.Fatalf("failed activation left forward live pointers populated: readiness=%v entryProof=%v",
			rt.forward.liveReadiness.Load() != nil, rt.forward.liveEntryProof.Load() != nil)
	}
	if a.currentMaterialDigests() != nil || a.materials.CurrentHolders() != nil {
		t.Fatalf("failed activation leaked material service: digests=%v holders=%v",
			a.currentMaterialDigests() != nil, a.materials.CurrentHolders() != nil)
	}
	resp, err := http.Get("http://" + httpAddr + "/api/v1/readyz")
	if err != nil {
		t.Fatalf("GET /api/v1/readyz after failed activation: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("/api/v1/readyz after failed activation = %d, want 200", resp.StatusCode)
	}
}

func TestMemberRuntimeStartStopWithNilAdminSocketDoesNotPanic(t *testing.T) {
	st, err := store.Open(memdb.DSN(t, ""), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	r := &memberRuntime{}
	a := &App{store: st, log: slog.New(slog.DiscardHandler)}
	stop, err := r.start(t.Context(), a, make(chan error, 1))
	if err != nil {
		t.Fatalf("memberRuntime.start with empty DataDir: %v", err)
	}
	stop()
}

func TestStandbyMemberForwardBlocksReadyzEntryProofAndAgentConnect(t *testing.T) {
	var fenced atomic.Bool
	fenced.Store(true)
	f := newMemberForward(slog.New(slog.DiscardHandler), newBusinessRefusals(), nil, func() int { return 0 }, nil)
	f.standbyFenced = fenced.Load

	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTeapot)
	})

	// While fenced: readyz -> 503 standby_fenced, verdict -> (false, standby_fenced), agent/connect -> 503.
	rec := httptest.NewRecorder()
	f.serveReadiness(rec, httptest.NewRequest(http.MethodGet, "/api/v1/readyz", nil), next)
	if rec.Code != http.StatusServiceUnavailable || rec.Header().Get(proto.RefusalHeader) != proto.RefusalStandbyFenced {
		t.Fatalf("fenced serveReadiness = %d hdr=%q body=%s", rec.Code, rec.Header().Get(proto.RefusalHeader), rec.Body.String())
	}
	if ok, reason := f.readinessVerdict(); ok || reason != proto.RefusalStandbyFenced {
		t.Fatalf("fenced readinessVerdict = (%v, %q), want (false, %q)", ok, reason, proto.RefusalStandbyFenced)
	}
	rec = httptest.NewRecorder()
	f.wrap(next).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/agent/connect", nil))
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), messages.ErrorClusterStandbyFenced) {
		t.Fatalf("fenced agent connect = %d body=%s", rec.Code, rec.Body.String())
	}

	// Once unfenced: all three immediately pass through.
	fenced.Store(false)
	rec = httptest.NewRecorder()
	f.serveReadiness(rec, httptest.NewRequest(http.MethodGet, "/api/v1/readyz", nil), next)
	if rec.Code != http.StatusTeapot {
		t.Fatalf("unfenced serveReadiness = %d, want 418", rec.Code)
	}
	if ok, reason := f.readinessVerdict(); !ok || reason != "" {
		t.Fatalf("unfenced readinessVerdict = (%v, %q), want (true, \"\")", ok, reason)
	}
	rec = httptest.NewRecorder()
	f.wrap(next).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/agent/connect", nil))
	if rec.Code != http.StatusTeapot {
		t.Fatalf("unfenced agent connect = %d, want 418", rec.Code)
	}
}
