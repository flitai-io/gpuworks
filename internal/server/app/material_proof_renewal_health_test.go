//go:build linux && dqlite

package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/cluster"
	"gpuworks.ai/gpuworks/internal/server/cluster/storagetier"
	"gpuworks.ai/gpuworks/internal/server/materialdigest"
)

func TestSlowProofRenewalEmitsWarnLogAndHealthCounter(t *testing.T) {
	savedTier := cluster.ProcessStorageTier()
	cluster.UseStorageTier(storagetier.Standard)
	t.Cleanup(func() { cluster.UseStorageTier(savedTier) })

	var out bytes.Buffer
	log := slog.New(slog.NewTextHandler(&out, &slog.HandlerOptions{Level: slog.LevelInfo}))
	clock := &materialTestClock{now: time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)}
	a := &App{log: log}
	// A business generation borrows the closed member's material pointers and
	// must see the same live slow-renewal summary on /api/v1/healthz.
	gen := &App{memberState: memberState{lentMaterial: a.materialPointers()}}

	var (
		ready   bool
		metrics CandidateProofMetrics
		errVal  error
	)
	eligibility := newJournalledMaterialEligibility(a, log, clock.Now, func(context.Context) (bool, CandidateProofMetrics, error) {
		return ready, metrics, errVal
	})

	// At exactly S (1500ms on standard), the renewal is within budget: no Warn
	// log and no slow-renewal entry in healthz.
	ready = true
	metrics = CandidateProofMetrics{
		Total: CandidateProofStage{Calls: 1, Duration: 1500 * time.Millisecond},
	}
	if ok, err := eligibility.Reprove(t.Context()); !ok || err != nil {
		t.Fatalf("within-budget proof: ready=%t err=%v", ok, err)
	}
	if out.Len() != 0 {
		t.Fatalf("within-budget proof logged at Info/Warn: %s", out.String())
	}
	if got := a.proofRenewalsAnswer(); got != nil {
		t.Fatalf("within-budget proof recorded slow renewal: %+v", got)
	}
	if got := gen.proofRenewalsAnswer(); got != nil {
		t.Fatalf("borrowed generation reported slow renewal before any occurred: %+v", got)
	}

	// Exceeding S (2100ms > 1500ms) emits a Warn log with tier, budget, total,
	// slow_renewals count, and per-stage breakdown, and populates healthz.
	clock.Advance(5 * time.Second)
	metrics = CandidateProofMetrics{
		Total:           CandidateProofStage{Calls: 1, Duration: 2100 * time.Millisecond},
		Enrollment:      CandidateProofStage{Calls: 2, Duration: 30 * time.Millisecond},
		DigestAdmission: CandidateProofStage{Calls: 1, Duration: 40 * time.Millisecond},
		MembershipGrant: CandidateProofStage{Calls: 2, Duration: 200 * time.Millisecond},
		PointerCheck:    CandidateProofStage{Calls: 4, Duration: 50 * time.Millisecond},
		LocalHash:       CandidateProofStage{Calls: 6, Duration: 120 * time.Millisecond},
		InstalledPaths:  CandidateProofStage{Calls: 1, Duration: 650 * time.Millisecond},
		RemoteBatch:     CandidateProofStage{Calls: 1, Duration: 900 * time.Millisecond},
		RemoteProbe:     CandidateProofStage{Calls: 1, Duration: 110 * time.Millisecond},
	}
	if ok, err := eligibility.Reprove(t.Context()); !ok || err != nil {
		t.Fatalf("first slow proof: ready=%t err=%v", ok, err)
	}
	text := out.String()
	for _, want := range []string{
		`level=WARN msg="candidate material proof completed"`,
		"ready=true",
		"tier=standard",
		"slow_renewal_ms=1500",
		"total_ms=2100",
		"slow_renewals=1",
		"enrollment_ms=30",
		"digest_admission_ms=40",
		"membership_grant_ms=200",
		"pointer_check_ms=50",
		"local_hash_ms=120",
		"installed_paths_ms=650",
		"remote_batch_ms=900",
		"remote_probe_ms=110",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("slow proof warn log missing %q:\n%s", want, text)
		}
	}
	wantSnapshot := dto.MemberProofRenewals{
		SlowCount:     1,
		Tier:          "standard",
		SlowRenewalMS: 1500,
		LastTotalMS:   2100,
		LastReady:     true,
		LastStages: dto.MemberProofRenewalStages{
			EnrollmentMS:      30,
			DigestAdmissionMS: 40,
			MembershipGrantMS: 200,
			PointerCheckMS:    50,
			LocalHashMS:       120,
			InstalledPathsMS:  650,
			RemoteBatchMS:     900,
			RemoteProbeMS:     110,
		},
		LastObservedAt: clock.Now().UTC(),
	}
	if got := a.proofRenewalsAnswer(); got == nil || *got != wantSnapshot {
		t.Fatalf("proofRenewalsAnswer = %+v, want %+v", got, wantSnapshot)
	}
	if got := gen.proofRenewalsAnswer(); got == nil || *got != wantSnapshot {
		t.Fatalf("borrowed generation proofRenewalsAnswer = %+v, want %+v", got, wantSnapshot)
	}

	// A second slow renewal (this time failing at installed_paths) increments
	// slow_count to 2 and records the failure stage.
	out.Reset()
	clock.Advance(5 * time.Second)
	ready = false
	errVal = errors.New("storage stall")
	metrics = CandidateProofMetrics{
		FailureStage:   string(proofStageInstalledPaths),
		FailureClass:   "other",
		Total:          CandidateProofStage{Calls: 1, Duration: 3200 * time.Millisecond},
		InstalledPaths: CandidateProofStage{Calls: 1, Duration: 2800 * time.Millisecond},
	}
	if ok, _ := eligibility.Reprove(t.Context()); ok {
		t.Fatal("failed slow proof reported ready")
	}
	text = out.String()
	for _, want := range []string{
		`level=WARN msg="candidate material proof completed"`,
		"ready=false",
		"failure_stage=installed_paths",
		"slow_renewals=2",
		"total_ms=3200",
		"installed_paths_ms=2800",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("second slow proof warn log missing %q:\n%s", want, text)
		}
	}
	got := a.proofRenewalsAnswer()
	if got == nil || got.SlowCount != 2 || got.LastReady || got.LastFailureStage != string(proofStageInstalledPaths) || got.LastTotalMS != 3200 || got.LastStages.InstalledPathsMS != 2800 {
		t.Fatalf("second slow proof snapshot = %+v", got)
	}
	if got := gen.proofRenewalsAnswer(); got == nil || got.SlowCount != 2 {
		t.Fatalf("borrowed generation did not observe updated count: %+v", got)
	}
}

func TestSlowProofRenewalHealthConcurrentAccess(t *testing.T) {
	var h proofRenewalHealth
	const workers = 8
	const perWorker = 50
	var wg sync.WaitGroup
	for g := range workers {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := range perWorker {
				metrics := CandidateProofMetrics{
					Total:          CandidateProofStage{Calls: 1, Duration: time.Duration(1600+id+i) * time.Millisecond},
					InstalledPaths: CandidateProofStage{Calls: 1, Duration: 400 * time.Millisecond},
					RemoteBatch:    CandidateProofStage{Calls: 1, Duration: 900 * time.Millisecond},
				}
				h.recordSlow(time.Unix(1000+int64(i), 0), "standard", 1500*time.Millisecond, true, metrics)
				snap := h.snapshot()
				if snap == nil || snap.SlowCount == 0 || snap.Tier != "standard" {
					t.Errorf("unexpected snapshot during concurrent writes: %+v", snap)
				}
			}
		}(g)
	}
	wg.Wait()
	if got, want := h.slowCountValue(), uint64(workers*perWorker); got != want {
		t.Fatalf("slowCount = %d, want %d", got, want)
	}
	if snap := h.snapshot(); snap == nil || snap.SlowCount != uint64(workers*perWorker) {
		t.Fatalf("final snapshot = %+v", snap)
	}
}

func TestInstalledPathsParentRootCachingAndIdentityCheck(t *testing.T) {
	setup := func(t *testing.T) (string, *materialReceiver, materialManifest) {
		t.Helper()
		dir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(dir, "material-replicas"), 0700); err != nil {
			t.Fatal(err)
		}
		receiver, err := newMaterialReceiver(filepath.Join(dir, "material-replicas"), 2)
		if err != nil {
			t.Fatal(err)
		}
		files := []struct {
			class MaterialClass
			rel   string
			body  []byte
		}{
			{MaterialMasterSecret, "master.key", []byte("shared master secret")},
			{MaterialSSHHostKeys, "ssh-hostkeys.json", []byte(`{"version":1,"hosts":{}}`)},
			{MaterialSSHHostKeys, "compshare-hostkeys.json", []byte(`{"version":1,"hosts":{}}`)},
		}
		for i := range 8 {
			files = append(files, struct {
				class MaterialClass
				rel   string
				body  []byte
			}{MaterialAgentOverride, fmt.Sprintf("dl/agent-%02d", i), fmt.Appendf(nil, "override-root-%d", i)})
			files = append(files, struct {
				class MaterialClass
				rel   string
				body  []byte
			}{MaterialAgentOverride, fmt.Sprintf("dl/nested/sub/agent-%02d", i), fmt.Appendf(nil, "override-nested-%d", i)})
		}
		manifest := materialManifest{Version: materialManifestVersion, SourceMemberID: 1}
		for _, f := range files {
			full := filepath.Join(dir, filepath.FromSlash(f.rel))
			if err := os.MkdirAll(filepath.Dir(full), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(full, f.body, 0600); err != nil {
				t.Fatal(err)
			}
			manifest.Files = append(manifest.Files, manifestFile(f.class, f.rel, f.body))
		}
		return dir, receiver, manifest
	}

	t.Run("shared and nested parents pass uncached and cached", func(t *testing.T) {
		dir, receiver, manifest := setup(t)
		if err := checkInstalledMaterialManifest(t.Context(), receiver, manifest); err != nil {
			t.Fatalf("uncached check failed: %v", err)
		}
		root, err := filepath.EvalSymlinks(dir)
		if err != nil {
			t.Fatal(err)
		}
		cache, err := materialdigest.New(root, materialdigest.Options{
			Window:   15 * time.Second,
			Renewal:  5 * time.Second,
			MaxBytes: maxMaterialReplicaBytes,
			Now:      func() time.Time { return time.Now().Add(time.Minute) },
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(cache.Close)
		admitted := make(map[string]int64, len(manifest.Files))
		for _, f := range manifest.Files {
			admitted[f.Path] = f.Bytes
		}
		cache.Admit(cache.BeginAdmission(), admitted)
		ctx := withMaterialDigests(t.Context(), cache)
		if err := checkInstalledMaterialManifest(ctx, receiver, manifest); err != nil {
			t.Fatalf("first cached check failed: %v", err)
		}
		afterFirst := cache.Stats()
		if afterFirst.Reads != int64(len(manifest.Files)) {
			t.Fatalf("first cached check reads = %d, want %d", afterFirst.Reads, len(manifest.Files))
		}
		if err := checkInstalledMaterialManifest(ctx, receiver, manifest); err != nil {
			t.Fatalf("second cached check failed: %v", err)
		}
		afterSecond := cache.Stats()
		if afterSecond.Reads != afterFirst.Reads || afterSecond.Hits < int64(len(manifest.Files)) {
			t.Fatalf("second cached check re-read files: first=%+v second=%+v", afterFirst, afterSecond)
		}
	})

	t.Run("missing parent reports not installed", func(t *testing.T) {
		dir, receiver, manifest := setup(t)
		if err := os.RemoveAll(filepath.Join(dir, "dl/nested")); err != nil {
			t.Fatal(err)
		}
		err := checkInstalledMaterialManifest(t.Context(), receiver, manifest)
		if !errors.Is(err, errMaterialNotInstalled) {
			t.Fatalf("missing parent err = %v, want errMaterialNotInstalled", err)
		}
	})

	t.Run("symlink parent is rejected", func(t *testing.T) {
		dir, receiver, manifest := setup(t)
		moved := filepath.Join(dir, "dl-real")
		if err := os.Rename(filepath.Join(dir, "dl"), moved); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(moved, filepath.Join(dir, "dl")); err != nil {
			t.Fatal(err)
		}
		err := checkInstalledMaterialManifest(t.Context(), receiver, manifest)
		if err == nil || !strings.Contains(err.Error(), "not a plain directory") {
			t.Fatalf("symlink parent err = %v, want plain directory error", err)
		}
	})

	t.Run("mid-loop parent replacement fails closed", func(t *testing.T) {
		dir, receiver, manifest := setup(t)
		recorder := &candidateProofRecorder{}
		var swapped bool
		ctx := &observedMaterialContext{
			Context: context.WithValue(t.Context(), candidateProofMetricsKey{}, recorder),
			trigger: 1,
			// Trigger after master.key, 2 hostkey files, dl/agent-00, and
			// dl/nested/sub/agent-00 have all been hashed so both "dl" and
			// "dl/nested/sub" are cached in installedParentRoots and subsequent
			// files read through the cached parent fds; only verifyUnchanged at
			// the end catches the swap.
			ready: func() bool { return recorder.snapshot().LocalHash.Calls >= 5 },
			cancel: func() {
				moved := filepath.Join(dir, "dl-moved")
				if err := os.Rename(filepath.Join(dir, "dl"), moved); err != nil {
					t.Error(err)
					return
				}
				if err := os.Mkdir(filepath.Join(dir, "dl"), 0700); err != nil {
					t.Error(err)
					return
				}
				swapped = true
			},
		}
		err := checkInstalledMaterialManifest(ctx, receiver, manifest)
		if !swapped {
			t.Fatal("mid-loop parent swap never triggered")
		}
		if err == nil || !strings.Contains(err.Error(), "installed material parent identity changed") {
			t.Fatalf("mid-loop parent swap err = %v, want parent identity changed", err)
		}
	})
}
