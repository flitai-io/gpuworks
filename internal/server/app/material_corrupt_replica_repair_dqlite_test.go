//go:build linux && dqlite

package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/api"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/materialdigest"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func newCapturedJSONLogger(buf *bytes.Buffer) *slog.Logger {
	return slog.New(slog.NewJSONHandler(buf, &slog.HandlerOptions{Level: slog.LevelWarn}))
}

func healthzMaterialReplicas(t *testing.T, a *App, st *store.Store) dto.MemberHealth {
	t.Helper()
	signer, err := auth.NewTokenSigner("test-master-secret-32-bytes-long!!", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	var user store.User
	if err := st.DB().Where("role = ?", "admin").First(&user).Error; err != nil {
		t.Fatal(err)
	}
	_, session, err := st.CreateManagementSession(&user, time.Hour, 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	token, err := signer.Sign(auth.Claims{UserID: user.ID, Username: user.Username, Role: user.Role, SessionID: session.TokenHash})
	if err != nil {
		t.Fatal(err)
	}
	router := api.Router(api.Deps{
		Store:      st,
		AuthSigner: signer,
		Health:     api.HealthHooks{MemberAnswers: a.memberHealthAnswers()},
	})
	req := httptest.NewRequest(http.MethodGet, "/api/v1/healthz", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("/api/v1/healthz = %d %q", rec.Code, rec.Body.String())
	}
	var health dto.MemberHealth
	if err := json.Unmarshal(rec.Body.Bytes(), &health); err != nil {
		t.Fatalf("decode /api/v1/healthz: %v (body=%q)", err, rec.Body.String())
	}
	return health
}

// TestCorruptCanonicalReplicaAtomicReplaceAndSymlinkSafety verifies Gap 1 at
// the receiver level:
//   - Same-length and wrong-length corrupted canonical replicas are atomically
//     replaced with verified incoming bytes (new inode), recording coded health
//     state and emitting a coded structured warning.
//   - Symlinks (both existing target and dangling) at the canonical target path
//     are replaced without following symlinks outside material-replicas/.
//   - Valid existing canonical copies keep their inode and do not increment
//     repair counts; corrupt incoming bytes never replace a valid copy.
func TestCorruptCanonicalReplicaAtomicReplaceAndSymlinkSafety(t *testing.T) {
	root := t.TempDir()
	receiver, err := newMaterialReceiver(root, 7)
	if err != nil {
		t.Fatal(err)
	}
	var logBuf bytes.Buffer
	health := &materialReplicaHealth{}
	receiver.log = newCapturedJSONLogger(&logBuf)
	receiver.repairs = health

	body := []byte("verified canonical material replica bytes for atomic repair")
	digest := materialTestDigest(body)
	final := filepath.Join(root, digest[:2], digest)

	// Initial valid delivery.
	if _, err := receiver.receive(t.Context(), digest, bytes.NewReader(body)); err != nil {
		t.Fatal(err)
	}
	initialInfo, err := os.Lstat(final)
	if err != nil {
		t.Fatal(err)
	}
	if snap := health.snapshot(); snap != nil {
		t.Fatalf("healthy delivery recorded repair: %+v", snap)
	}

	// Idempotent delivery preserves the existing inode and records no repair.
	if _, err := receiver.receive(t.Context(), digest, bytes.NewReader(body)); err != nil {
		t.Fatal(err)
	}
	sameInfo, err := os.Lstat(final)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(initialInfo, sameInfo) {
		t.Fatal("idempotent delivery replaced a valid canonical inode")
	}
	if snap := health.snapshot(); snap != nil {
		t.Fatalf("idempotent delivery recorded repair: %+v", snap)
	}

	// Corrupt incoming bytes must never overwrite a valid canonical replica.
	if _, err := receiver.receive(t.Context(), digest, strings.NewReader("bad incoming bytes")); err == nil {
		t.Fatal("corrupt incoming bytes were accepted")
	}
	if got, err := os.ReadFile(final); err != nil || !bytes.Equal(got, body) {
		t.Fatalf("valid canonical copy altered by corrupt transfer: %q %v", got, err)
	}

	// 1. Same-length in-place corruption -> atomic replace with new inode.
	corruptSameLen := bytes.Clone(body)
	corruptSameLen[0] ^= 0xff
	if err := os.WriteFile(final, corruptSameLen, 0o600); err != nil {
		t.Fatal(err)
	}
	corruptInfo, err := os.Lstat(final)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := receiver.receive(t.Context(), digest, bytes.NewReader(body)); err != nil {
		t.Fatalf("same-length corrupt canonical copy was not repaired: %v", err)
	}
	repairedInfo, err := os.Lstat(final)
	if err != nil {
		t.Fatal(err)
	}
	if os.SameFile(corruptInfo, repairedInfo) {
		t.Fatal("corrupt canonical copy was modified in-place instead of atomically replaced")
	}
	if got, err := os.ReadFile(final); err != nil || !bytes.Equal(got, body) {
		t.Fatalf("repaired bytes differ: %q %v", got, err)
	}
	snap := health.snapshot()
	if snap == nil || snap.LastRepaired == nil ||
		snap.LastRepaired.Code != messages.ErrorClusterMaterialReplicaRepaired ||
		snap.LastRepaired.Digest != digest ||
		snap.LastRepaired.Reason != materialReplicaReasonDigestMismatch ||
		snap.LastRepaired.ExpectedBytes != int64(len(body)) ||
		snap.LastRepaired.ObservedBytes != int64(len(body)) ||
		snap.LastRepaired.Count != 1 {
		t.Fatalf("unexpected repair snapshot after digest mismatch: %+v", snap)
	}
	if !strings.Contains(logBuf.String(), messages.ErrorClusterMaterialReplicaRepaired) || !strings.Contains(logBuf.String(), materialReplicaReasonDigestMismatch) {
		t.Fatalf("expected coded repair warning in logs, got: %s", logBuf.String())
	}

	// 2. Wrong-length corruption -> atomic replace.
	if err := os.WriteFile(final, body[:10], 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := receiver.receive(t.Context(), digest, bytes.NewReader(body)); err != nil {
		t.Fatalf("size-mismatch corrupt canonical copy was not repaired: %v", err)
	}
	snap = health.snapshot()
	if snap == nil || snap.LastRepaired == nil ||
		snap.LastRepaired.Reason != materialReplicaReasonSizeMismatch ||
		snap.LastRepaired.ObservedBytes != 10 ||
		snap.LastRepaired.Count != 2 {
		t.Fatalf("unexpected repair snapshot after size mismatch: %+v", snap)
	}

	// 3. Symlink at canonical target path pointing OUTSIDE material-replicas/.
	outsideDir := t.TempDir()
	outsideFile := filepath.Join(outsideDir, "outside-secret")
	outsideContent := []byte("do not touch outside file")
	if err := os.WriteFile(outsideFile, outsideContent, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(final); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideFile, final); err != nil {
		t.Fatal(err)
	}
	if _, err := receiver.receive(t.Context(), digest, bytes.NewReader(body)); err != nil {
		t.Fatalf("symlink at canonical path was not safely replaced: %v", err)
	}
	afterLink, err := os.Lstat(final)
	if err != nil || !afterLink.Mode().IsRegular() {
		t.Fatalf("canonical path after symlink repair is not a regular file: info=%v err=%v", afterLink, err)
	}
	if got, err := os.ReadFile(final); err != nil || !bytes.Equal(got, body) {
		t.Fatalf("repaired canonical file after symlink differs: %q %v", got, err)
	}
	if got, err := os.ReadFile(outsideFile); err != nil || !bytes.Equal(got, outsideContent) {
		t.Fatalf("outside symlink target was modified: %q %v", got, err)
	}
	snap = health.snapshot()
	if snap == nil || snap.LastRepaired == nil ||
		snap.LastRepaired.Reason != materialReplicaReasonNotRegular ||
		snap.LastRepaired.ObservedBytes != 0 ||
		snap.LastRepaired.Count != 3 {
		t.Fatalf("unexpected repair snapshot after symlink replace: %+v", snap)
	}

	// 4. Dangling symlink pointing outside material-replicas/.
	danglingTarget := filepath.Join(outsideDir, "never-created")
	if err := os.Remove(final); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(danglingTarget, final); err != nil {
		t.Fatal(err)
	}
	if _, err := receiver.receive(t.Context(), digest, bytes.NewReader(body)); err != nil {
		t.Fatalf("dangling symlink at canonical path was not safely replaced: %v", err)
	}
	if _, err := os.Lstat(danglingTarget); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("dangling symlink target was created: %v", err)
	}
	if snap := health.snapshot(); snap == nil || snap.LastRepaired == nil || snap.LastRepaired.Count != 4 {
		t.Fatalf("unexpected repair count after dangling symlink: %+v", snap)
	}
}

// TestNonSourceCorruptCanonicalReplicaHealedBySingleFileAndBatchReplication
// verifies Gap 1 + Gap 3 end-to-end on a 3-member dqlite cluster:
//   - Non-source member's canonical replica corrupted in-place (same length,
//     different bytes) fails its candidate proof.
//   - Single-file replication (> maxMaterialBatchBytes, even after transit
//     expired) atomically replaces the corrupt copy, records coded repair in
//     logs and /api/v1/healthz, and member recovers readiness with its live
//     materialdigest.Cache.
//   - Batch replication (small file <= maxMaterialBatchBytes with receipt hint)
//     hits batch mismatch -> recheck fallback -> atomic replace, updates repair
//     count in /api/v1/healthz, and member recovers readiness.
func TestNonSourceCorruptCanonicalReplicaHealedBySingleFileAndBatchReplication(t *testing.T) {
	f := newCandidateGrantFixture(t)
	ctx := t.Context()

	// Publish source member 0's manifest containing both a large file (> 8 MiB,
	// single-file transport) and a small file (<= 8 MiB, batch transport).
	master := []byte("shared tiny master")
	largeBody := bytes.Repeat([]byte("A"), int(maxMaterialBatchBytes)+128)
	smallBody := []byte("small-override-for-batch-recheck-repair")
	largeDigest := materialTestDigest(largeBody)
	smallDigest := materialTestDigest(smallBody)
	expected := f.expected()

	manifest := materialManifest{
		Version:        materialManifestVersion,
		ClusterID:      expected.ClusterID,
		SourceMemberID: f.databases[0].ID,
		SourceKey:      f.keys[0],
		Classes:        slices.Clone(requiredMaterialClasses),
		Files: []materialManifestFile{
			{Class: MaterialAgentOverride, Path: "dl/large-override", SHA256: largeDigest, Bytes: int64(len(largeBody))},
			{Class: MaterialAgentOverride, Path: "dl/small-override", SHA256: smallDigest, Bytes: int64(len(smallBody))},
			{Class: MaterialMasterSecret, Path: "master.key", SHA256: materialTestDigest(master), Bytes: int64(len(master))},
		},
	}
	slices.SortFunc(manifest.Files, func(a, b materialManifestFile) int {
		if a.Class != b.Class {
			return strings.Compare(string(a.Class), string(b.Class))
		}
		return strings.Compare(a.Path, b.Path)
	})
	rawManifest, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := parseMaterialManifest(rawManifest, expected, manifest.SourceMemberID, manifest.SourceKey); err != nil {
		t.Fatal(err)
	}
	for i := range f.receivers {
		f.put(t, ctx, i, largeBody)
		f.put(t, ctx, i, smallBody)
		f.put(t, ctx, i, rawManifest)
		dataDir := filepath.Dir(f.receivers[i].root)
		for name, body := range map[string][]byte{"dl/large-override": largeBody, "dl/small-override": smallBody} {
			p := filepath.Join(dataDir, filepath.FromSlash(name))
			if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, body, 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	pointer := store.MaterialManifestRecord{
		SourceMemberID: int64(manifest.SourceMemberID),
		ClusterID:      expected.ClusterID,
		SourceKey:      f.keys[0],
		Digest:         materialTestDigest(rawManifest),
		Bytes:          int64(len(rawManifest)),
		RecordedAt:     time.Now().UTC(),
	}
	if err := f.stores[0].DB().WithContext(ctx).Create(&pointer).Error; err != nil {
		t.Fatal(err)
	}
	f.openHolders(t)

	// Wire member 1 (non-source) with a real digest cache, repair health, and App.
	var member1Log bytes.Buffer
	member1DataDir := filepath.Dir(f.receivers[1].root)
	member1App := &App{
		cfg:   Config{DataDir: member1DataDir},
		store: f.stores[1],
		log:   newCapturedJSONLogger(&member1Log),
	}
	member1App.ha = &memberRuntime{business: member1App, refusals: newBusinessRefusals(), forward: &memberForward{}, gate: newBusinessHandlerGate()}
	f.receivers[1].log = member1App.log
	f.receivers[1].repairs = &member1App.materialReplicas
	cache1, err := materialdigest.New(member1DataDir, materialdigest.Options{
		Window: 15 * time.Second, Renewal: 5 * time.Second, MaxBytes: maxMaterialReplicaBytes,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cache1.Close)
	if err := admitMaterialDigests(ctx, f.stores[1], f.receivers[1].holders, cache1, expected.ClusterID); err != nil {
		t.Fatal(err)
	}
	f.receivers[1].digests = cache1

	// Record remote receipts for member 1 so replication takes the warm probe /
	// batch-hint paths.
	for _, item := range []struct {
		digest string
		size   int64
	}{
		{largeDigest, int64(len(largeBody))},
		{smallDigest, int64(len(smallBody))},
	} {
		if err := f.stores[0].RecordMaterialRemoteReceipt(ctx, item.digest, f.databases[1].ID, item.size); err != nil {
			t.Fatal(err)
		}
	}

	proveMember1 := func() (bool, candidateProofFailureStage, error) {
		recorder := &candidateProofRecorder{}
		proofCtx := withMaterialDigests(context.WithValue(ctx, candidateProofMetricsKey{}, recorder), cache1)
		ready, err := checkJoinedStoreMaterialReadiness(proofCtx, f.stores[1], f.bundles[1], f.databases[1].ID, Config{DataDir: member1DataDir}, member1App.log)
		stage, _ := recorder.failure()
		return ready, stage, err
	}

	// Initially ready.
	if ready, stage, err := proveMember1(); err != nil || !ready {
		t.Fatalf("initial member 1 proof: ready=%t stage=%s err=%v", ready, stage, err)
	}

	// Ensure no transit stands on member 1 (simulating steady state after
	// transit expiry so admitsPublishedEntry is exercised for repair pushes).
	f.receivers[1].holders.cleanedUp([]store.MaterialManifestRecord{pointer}, time.Now().Add(time.Hour))

	// Build replication client & member descriptor from source 0 -> member 1.
	member1 := store.ClusterTransportMember{
		ID:               f.databases[1].ID,
		Address:          f.databases[1].Address,
		KeyFingerprint:   f.keys[1],
		EnrollmentOrigin: f.bundles[1].info.PublicURL,
	}
	client, err := memberMaterialClient(f.bundles[0], member1.EnrollmentOrigin, member1.KeyFingerprint)
	if err != nil {
		t.Fatal(err)
	}
	defer client.CloseIdleConnections()

	sourceLocal := map[string]string{
		largeDigest: filepath.Join(f.receivers[0].root, largeDigest[:2], largeDigest),
		smallDigest: filepath.Join(f.receivers[0].root, smallDigest[:2], smallDigest),
	}
	invFiles := []MaterialFile{
		{Class: MaterialAgentOverride, Path: filepath.Join(filepath.Dir(f.receivers[0].root), "dl/large-override"), SHA256: largeDigest, Bytes: int64(len(largeBody))},
		{Class: MaterialAgentOverride, Path: filepath.Join(filepath.Dir(f.receivers[0].root), "dl/small-override"), SHA256: smallDigest, Bytes: int64(len(smallBody))},
	}

	// --- Part A: Single-file transport repair (> maxMaterialBatchBytes) ---
	member1LargePath := filepath.Join(f.receivers[1].root, largeDigest[:2], largeDigest)
	corruptLarge := bytes.Clone(largeBody)
	corruptLarge[4096] ^= 0x55
	awaitLaterFileTick(t, member1LargePath)
	if err := os.WriteFile(member1LargePath, corruptLarge, 0o600); err != nil {
		t.Fatal(err)
	}
	if ready, stage, err := proveMember1(); err != nil || ready || stage != proofStageReceivedManifest {
		t.Fatalf("corrupted large replica proof: ready=%t stage=%s err=%v, want ready=false stage=%s", ready, stage, err, proofStageReceivedManifest)
	}

	transferred, err := replicateMaterialInventoryToPeer(ctx, f.stores[0], client, member1, expected, f.keys[0], invFiles, sourceLocal, nil)
	if err != nil || !transferred {
		t.Fatalf("single-file replication repair failed: transferred=%t err=%v", transferred, err)
	}
	if got, err := os.ReadFile(member1LargePath); err != nil || !bytes.Equal(got, largeBody) {
		t.Fatalf("repaired large canonical replica bytes mismatch: err=%v len=%d", err, len(got))
	}
	if ready, stage, err := proveMember1(); err != nil || !ready {
		t.Fatalf("member 1 did not recover readiness after large replica repair: ready=%t stage=%s err=%v", ready, stage, err)
	}
	healthAfterLarge := healthzMaterialReplicas(t, member1App, f.stores[1])
	if healthAfterLarge.MaterialReplicas == nil || healthAfterLarge.MaterialReplicas.LastRepaired == nil ||
		healthAfterLarge.MaterialReplicas.LastRepaired.Code != messages.ErrorClusterMaterialReplicaRepaired ||
		healthAfterLarge.MaterialReplicas.LastRepaired.Digest != largeDigest ||
		healthAfterLarge.MaterialReplicas.LastRepaired.Reason != materialReplicaReasonDigestMismatch ||
		healthAfterLarge.MaterialReplicas.LastRepaired.Count != 1 {
		t.Fatalf("/api/v1/healthz after large replica repair: %+v", healthAfterLarge.MaterialReplicas)
	}
	if !strings.Contains(member1Log.String(), messages.ErrorClusterMaterialReplicaRepaired) {
		t.Fatalf("member 1 logs missing %s: %s", messages.ErrorClusterMaterialReplicaRepaired, member1Log.String())
	}

	// --- Part B: Batch transport recheck repair (<= maxMaterialBatchBytes) ---
	member1SmallPath := filepath.Join(f.receivers[1].root, smallDigest[:2], smallDigest)
	corruptSmall := bytes.Clone(smallBody)
	corruptSmall[0] ^= 0xff
	awaitLaterFileTick(t, member1SmallPath)
	if err := os.WriteFile(member1SmallPath, corruptSmall, 0o600); err != nil {
		t.Fatal(err)
	}
	if ready, stage, err := proveMember1(); err != nil || ready || stage != proofStageReceivedManifest {
		t.Fatalf("corrupted small replica proof: ready=%t stage=%s err=%v, want ready=false stage=%s", ready, stage, err, proofStageReceivedManifest)
	}

	transferred, err = replicateMaterialInventoryToPeer(ctx, f.stores[0], client, member1, expected, f.keys[0], invFiles, sourceLocal, nil)
	if err != nil || !transferred {
		t.Fatalf("batch recheck replication repair failed: transferred=%t err=%v", transferred, err)
	}
	if got, err := os.ReadFile(member1SmallPath); err != nil || !bytes.Equal(got, smallBody) {
		t.Fatalf("repaired small canonical replica bytes mismatch: err=%v got=%q", err, got)
	}
	if ready, stage, err := proveMember1(); err != nil || !ready {
		t.Fatalf("member 1 did not recover readiness after small replica repair: ready=%t stage=%s err=%v", ready, stage, err)
	}
	healthAfterSmall := healthzMaterialReplicas(t, member1App, f.stores[1])
	if healthAfterSmall.MaterialReplicas == nil || healthAfterSmall.MaterialReplicas.LastRepaired == nil ||
		healthAfterSmall.MaterialReplicas.LastRepaired.Code != messages.ErrorClusterMaterialReplicaRepaired ||
		healthAfterSmall.MaterialReplicas.LastRepaired.Digest != smallDigest ||
		healthAfterSmall.MaterialReplicas.LastRepaired.Count != 2 {
		t.Fatalf("/api/v1/healthz after small replica repair: %+v", healthAfterSmall.MaterialReplicas)
	}
}

// TestSourceMemberRuntimeCheckCatchesCorruptOwnCanonicalReplica verifies
// Gap 2 + Gap 3 end-to-end on a 3-member dqlite cluster:
//   - Source member 0's own canonical replica (only listed in source 0's own
//     published manifest) is verified at runtime using materialdigest.Cache
//     with zero extra disk reads when unchanged.
//   - Corrupting source 0's own canonical replica in-place while leaving its
//     consumer path intact causes runtime verification (without restart) to
//     return a negative verdict, close eligibility, log a coded warning, and
//     surface CLUSTER_MATERIAL_OWN_REPLICA_CORRUPT with typed params in
//     /api/v1/healthz.
//   - checkOwnPublishedMaterial also catches the corrupted own canonical
//     replica while the consumer path is intact.
//   - Once restored, runtime verification succeeds and clears own_corrupt.
func TestSourceMemberRuntimeCheckCatchesCorruptOwnCanonicalReplica(t *testing.T) {
	f := newCandidateGrantFixture(t)
	ctx := t.Context()

	master := []byte("shared tiny master")
	sourceOnly := []byte("source-member-only-override-bytes-for-runtime-check")
	sourceOnlyDigest := materialTestDigest(sourceOnly)
	expected := f.expected()

	manifest := materialManifest{
		Version:        materialManifestVersion,
		ClusterID:      expected.ClusterID,
		SourceMemberID: f.databases[0].ID,
		SourceKey:      f.keys[0],
		Classes:        slices.Clone(requiredMaterialClasses),
		Files: []materialManifestFile{
			{Class: MaterialAgentOverride, Path: "dl/source-only-override", SHA256: sourceOnlyDigest, Bytes: int64(len(sourceOnly))},
			{Class: MaterialMasterSecret, Path: "master.key", SHA256: materialTestDigest(master), Bytes: int64(len(master))},
		},
	}
	slices.SortFunc(manifest.Files, func(a, b materialManifestFile) int {
		if a.Class != b.Class {
			return strings.Compare(string(a.Class), string(b.Class))
		}
		return strings.Compare(a.Path, b.Path)
	})
	rawManifest, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := parseMaterialManifest(rawManifest, expected, manifest.SourceMemberID, manifest.SourceKey); err != nil {
		t.Fatal(err)
	}
	for i := range f.receivers {
		f.put(t, ctx, i, sourceOnly)
		f.put(t, ctx, i, rawManifest)
		dataDir := filepath.Dir(f.receivers[i].root)
		p := filepath.Join(dataDir, "dl", "source-only-override")
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, sourceOnly, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	pointer := store.MaterialManifestRecord{
		SourceMemberID: int64(manifest.SourceMemberID),
		ClusterID:      expected.ClusterID,
		SourceKey:      f.keys[0],
		Digest:         materialTestDigest(rawManifest),
		Bytes:          int64(len(rawManifest)),
		RecordedAt:     time.Now().UTC(),
	}
	if err := f.stores[0].DB().WithContext(ctx).Create(&pointer).Error; err != nil {
		t.Fatal(err)
	}
	f.openHolders(t)

	sourceDataDir := filepath.Dir(f.receivers[0].root)
	var sourceLog bytes.Buffer
	clock := &materialTestClock{now: time.Now().Add(time.Minute)}
	cache0, err := materialdigest.New(sourceDataDir, materialdigest.Options{
		Window: 15 * time.Second, Renewal: 5 * time.Second, Now: clock.Now, MaxBytes: maxMaterialReplicaBytes,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cache0.Close)
	if err := admitMaterialDigests(ctx, f.stores[0], f.receivers[0].holders, cache0, expected.ClusterID); err != nil {
		t.Fatal(err)
	}

	sourceApp := &App{
		cfg:   Config{DataDir: sourceDataDir},
		store: f.stores[0],
		log:   newCapturedJSONLogger(&sourceLog),
	}
	var lastStage candidateProofFailureStage
	proveSource := func(proofCtx context.Context) (bool, error) {
		recorder := &candidateProofRecorder{}
		pCtx := withOwnCanonicalReplicaObserver(
			withMaterialDigests(context.WithValue(proofCtx, candidateProofMetricsKey{}, recorder), cache0),
			sourceApp.observeOwnCanonicalReplica,
		)
		ready, err := checkJoinedStoreMaterialReadiness(pCtx, f.stores[0], f.bundles[0], f.databases[0].ID, Config{DataDir: sourceDataDir}, sourceApp.log)
		lastStage, _ = recorder.failure()
		return ready, err
	}
	eligibility := newMaterialEligibility(clock.Now, proveSource, time.Second)
	sourceApp.materialEligibility = eligibility
	gate := newBusinessHandlerGate()
	gate.requireMaterialEligibility()
	gate.setMaterialEligibility(eligibility)
	sourceApp.ha = &memberRuntime{
		business: sourceApp,
		refusals: newBusinessRefusals(),
		forward:  &memberForward{},
		gate:     gate,
	}

	// First runtime proof passes and caches digests.
	if ready, err := eligibility.Reprove(ctx); err != nil || !ready || !eligibility.Eligible() {
		t.Fatalf("first source proof: ready=%t stage=%s err=%v", ready, lastStage, err)
	}
	readsAfterFirst := cache0.Stats().Reads
	if readsAfterFirst == 0 {
		t.Fatal("expected initial proof to read trust-root files through digest cache")
	}

	// Second runtime proof with unchanged files performs zero extra disk reads.
	clock.Advance(time.Second)
	if ready, err := eligibility.Reprove(ctx); err != nil || !ready || !eligibility.Eligible() {
		t.Fatalf("second source proof: ready=%t stage=%s err=%v", ready, lastStage, err)
	}
	if got := cache0.Stats().Reads; got != readsAfterFirst {
		t.Fatalf("unchanged second proof read disk again: reads %d -> %d", readsAfterFirst, got)
	}
	if health := healthzMaterialReplicas(t, sourceApp, f.stores[0]); health.MaterialReplicas != nil || !health.BusinessReady {
		t.Fatalf("healthy source /api/v1/healthz: ready=%t replicas=%+v", health.BusinessReady, health.MaterialReplicas)
	}

	// Corrupt source member 0's own canonical replica in-place (same length,
	// different bytes) while leaving its consumer path intact. No restart.
	ownCanonicalPath := filepath.Join(f.receivers[0].root, sourceOnlyDigest[:2], sourceOnlyDigest)
	corruptOwn := bytes.Clone(sourceOnly)
	corruptOwn[0] ^= 0xff
	awaitLaterFileTick(t, ownCanonicalPath)
	if err := os.WriteFile(ownCanonicalPath, corruptOwn, 0o600); err != nil {
		t.Fatal(err)
	}
	clock.Advance(time.Minute) // past current proof window and racy granularity

	// Runtime proof catches corrupted own canonical replica as a negative verdict
	// and closes eligibility.
	if ready, err := eligibility.Reprove(ctx); err != nil || ready || eligibility.Eligible() || lastStage != proofStageOwnCanonical {
		t.Fatalf("corrupt own canonical replica proof: ready=%t eligible=%t stage=%s err=%v", ready, eligibility.Eligible(), lastStage, err)
	}
	health := healthzMaterialReplicas(t, sourceApp, f.stores[0])
	if health.BusinessReady {
		t.Fatal("source member stayed business_ready after own canonical replica corruption")
	}
	if health.MaterialReplicas == nil || health.MaterialReplicas.OwnCorrupt == nil ||
		health.MaterialReplicas.OwnCorrupt.Code != messages.ErrorClusterMaterialOwnReplicaCorrupt ||
		health.MaterialReplicas.OwnCorrupt.Digest != sourceOnlyDigest ||
		health.MaterialReplicas.OwnCorrupt.Class != string(MaterialAgentOverride) ||
		health.MaterialReplicas.OwnCorrupt.Path != "dl/source-only-override" ||
		health.MaterialReplicas.OwnCorrupt.Reason != materialReplicaReasonDigestMismatch ||
		health.MaterialReplicas.OwnCorrupt.ExpectedBytes != int64(len(sourceOnly)) ||
		health.MaterialReplicas.OwnCorrupt.Since.IsZero() {
		t.Fatalf("/api/v1/healthz missing expected own_corrupt finding: %+v", health.MaterialReplicas)
	}
	if !strings.Contains(sourceLog.String(), messages.ErrorClusterMaterialOwnReplicaCorrupt) || !strings.Contains(sourceLog.String(), sourceOnlyDigest) {
		t.Fatalf("source logs missing coded own-replica warning: %s", sourceLog.String())
	}

	// checkOwnPublishedMaterial also catches the corrupted own canonical replica
	// even though the consumer path dl/source-only-override is untouched.
	inv := MaterialInventory{
		Classes: slices.Clone(requiredMaterialClasses),
		Files: []MaterialFile{
			{Class: MaterialAgentOverride, Path: filepath.Join(sourceDataDir, "dl", "source-only-override"), SHA256: sourceOnlyDigest, Bytes: int64(len(sourceOnly))},
			{Class: MaterialMasterSecret, Path: filepath.Join(sourceDataDir, "master.key"), SHA256: materialTestDigest(master), Bytes: int64(len(master))},
		},
	}
	slices.SortFunc(inv.Files, func(a, b MaterialFile) int {
		if a.Class != b.Class {
			return strings.Compare(string(a.Class), string(b.Class))
		}
		return strings.Compare(a.Path, b.Path)
	})
	checkCtx := withOwnCanonicalReplicaObserver(withMaterialDigests(ctx, cache0), sourceApp.observeOwnCanonicalReplica)
	if err := checkOwnPublishedMaterial(checkCtx, sourceDataDir, f.stores[0], f.databases[0].ID, f.keys[0], expected, inv, nil); err == nil {
		t.Fatal("checkOwnPublishedMaterial accepted corrupted own canonical replica")
	}

	// Restore own canonical replica via atomic receive -> next runtime proof
	// recovers readiness and clears own_corrupt.
	if _, err := f.receivers[0].receive(ctx, sourceOnlyDigest, bytes.NewReader(sourceOnly)); err != nil {
		t.Fatalf("restore own canonical replica: %v", err)
	}
	clock.Advance(time.Minute)
	if ready, err := eligibility.Reprove(ctx); err != nil || !ready || !eligibility.Eligible() {
		t.Fatalf("source proof after restore: ready=%t stage=%s err=%v", ready, lastStage, err)
	}
	recoveredHealth := healthzMaterialReplicas(t, sourceApp, f.stores[0])
	if !recoveredHealth.BusinessReady {
		t.Fatal("source member did not recover business_ready after restore")
	}
	if recoveredHealth.MaterialReplicas != nil && recoveredHealth.MaterialReplicas.OwnCorrupt != nil {
		t.Fatalf("own_corrupt did not clear after restore: %+v", recoveredHealth.MaterialReplicas.OwnCorrupt)
	}
}
