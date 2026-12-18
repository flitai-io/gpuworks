//go:build linux && dqlite

package app

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/memberdata"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

func TestClusterBaselineAndReplacementDTOWireJSON(t *testing.T) {
	req := dto.ClusterReplacementRequest{OwnID: "18446744073709551615"}
	raw, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("marshal replacement req: %v", err)
	}
	if string(raw) != `{"own_id":"18446744073709551615"}` {
		t.Fatalf("replacement req wire JSON=%s", raw)
	}

	resp := dto.ClusterReplacementResponse{
		Stage:                  "completed",
		ReplacesKeyFingerprint: strings.Repeat("a", 64),
		TargetMemberID:         "9223372036854775809",
		Completed:              true,
	}
	raw, err = json.Marshal(resp)
	if err != nil {
		t.Fatalf("marshal replacement resp: %v", err)
	}
	wantResp := `{"stage":"completed","replaces_key_fingerprint":"` + strings.Repeat("a", 64) + `","target_member_id":"9223372036854775809","completed":true}`
	if string(raw) != wantResp {
		t.Fatalf("replacement resp wire JSON=%s, want %s", raw, wantResp)
	}

	bResp := dto.ClusterBaselineResponse{
		ReadPoint: "abc123",
		Items: []dto.ClusterBaselineItem{
			{Class: baselineManifestClass, Key: strings.Repeat("1", 64), ConsumerPath: "material-replicas/11/" + strings.Repeat("1", 64), Size: 256},
		},
		NextCursor:             "material-replicas/11/" + strings.Repeat("1", 64),
		TotalBytes:             256,
		WindowRemainingSeconds: 600,
	}
	raw, err = json.Marshal(bResp)
	if err != nil {
		t.Fatalf("marshal baseline resp: %v", err)
	}
	if !strings.Contains(string(raw), `"read_point":"abc123"`) || !strings.Contains(string(raw), `"window_remaining_seconds":600`) {
		t.Fatalf("baseline resp wire JSON=%s", raw)
	}
}

func TestBaselineSessionStorePaginationLimitsEvictionAndExpiry(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)

	// Pre-populate stale file to verify startup cleans baseline-exports/.
	staleDir := filepath.Join(dir, baselineExportDirName)
	if err := os.MkdirAll(staleDir, 0o700); err != nil {
		t.Fatal(err)
	}
	staleFile := filepath.Join(staleDir, "stale.jsonl")
	if err := os.WriteFile(staleFile, []byte("stale\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	s := newBaselineSessionStore(dir)
	if _, err := os.Stat(staleFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected startup to remove stale baseline export file, stat err=%v", err)
	}
	s.now = func() time.Time { return now }
	s.pageSize = 2

	items := []dto.ClusterBaselineItem{
		{Class: baselineManifestClass, Key: strings.Repeat("1", 64), ConsumerPath: "a/1", Size: 10},
		{Class: string(memberdata.ClassSSHHostKeys), Key: strings.Repeat("2", 64), ConsumerPath: "b/2", Size: 20},
		{Class: string(memberdata.ClassBatchFile), Key: strings.Repeat("3", 64), ConsumerPath: "c/3", Size: 30},
	}

	keyA := strings.Repeat("a", 64)
	sess, err := s.create(keyA, items)
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	if sess.totalBytes != 60 || sess.itemCount != 3 {
		t.Fatalf("unexpected session totals: %+v", sess)
	}

	// Page 1 returns first 2 items with nextCursor="b/2".
	page1, next1, err := s.readPage(sess, "")
	if err != nil || len(page1) != 2 || next1 != "b/2" {
		t.Fatalf("page1 len=%d next=%q err=%v", len(page1), next1, err)
	}
	// Page 2 resumes after "b/2" and returns remaining 1 item with empty nextCursor.
	page2, next2, err := s.readPage(sess, next1)
	if err != nil || len(page2) != 1 || page2[0].ConsumerPath != "c/3" || next2 != "" {
		t.Fatalf("page2=%+v next=%q err=%v", page2, next2, err)
	}

	// Same key re-requesting page 1 gets the same read_point while alive.
	if got := s.get(keyA); got == nil || got.readPoint != sess.readPoint {
		t.Fatalf("expected same session read_point %q, got %+v", sess.readPoint, got)
	}

	// Concurrency limits: max 1 per key, max 2 per member.
	relA, ok := s.acquire(keyA)
	if !ok {
		t.Fatal("acquire keyA 1st should succeed")
	}
	if _, ok := s.acquire(keyA); ok {
		t.Fatal("acquire keyA 2nd must be rejected (max 1 per key)")
	}
	keyB := strings.Repeat("b", 64)
	keyC := strings.Repeat("c", 64)
	relB, ok := s.acquire(keyB)
	if !ok {
		t.Fatal("acquire keyB should succeed (total=2)")
	}
	if _, ok := s.acquire(keyC); ok {
		t.Fatal("acquire keyC must be rejected (max 2 per member)")
	}
	relA()
	relB()

	// 512 MiB cap (simulated with small cap) returns baselineTooLargeError.
	s.maxFileBytes = 50
	if _, err := s.create(keyB, items); err == nil {
		t.Fatal("expected baselineTooLargeError")
	} else {
		var tooLarge *baselineTooLargeError
		if !errors.As(err, &tooLarge) || tooLarge.capBytes != 50 {
			t.Fatalf("expected baselineTooLargeError(cap=50), got %v", err)
		}
	}

	// Total size cap triggers LRU eviction of oldest session.
	s.maxFileBytes = 4096
	s.maxTotalBytes = sess.fileBytes + 10 // Room for only 1 session.
	now = now.Add(time.Minute)
	sessB, err := s.create(keyB, items)
	if err != nil {
		t.Fatalf("create keyB session: %v", err)
	}
	if s.get(keyA) != nil {
		t.Fatal("expected oldest session keyA to be LRU-evicted")
	}
	if _, err := os.Stat(sess.filePath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected evicted session file to be removed, stat err=%v", err)
	}
	if s.get(keyB) == nil || s.get(keyB).readPoint != sessB.readPoint {
		t.Fatal("expected keyB session to remain active")
	}

	// Idle TTL expiry after 10 minutes removes session and its file.
	now = now.Add(11 * time.Minute)
	if s.get(keyB) != nil {
		t.Fatal("expected keyB session to expire after 10 minutes idle")
	}
	if _, err := os.Stat(sessB.filePath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected expired session file to be removed, stat err=%v", err)
	}
}

func TestHandleClusterBaselineClosureAndMissingTLS(t *testing.T) {
	// Closure refusal (e.g. CLUSTER_DATA_SUPERSEDED) rejects before TLS/DB.
	req := httptest.NewRequest(http.MethodPost, "/_cluster/baseline", nil)
	rec := httptest.NewRecorder()
	handleClusterBaseline(rec, req, nil, nil, nil, nil, func() *messages.Refusal {
		return messages.Persistent(messages.ErrorClusterDataSuperseded, nil, "member data superseded")
	})
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("closure status=%d, want 503 (body=%s)", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), messages.ErrorClusterDataSuperseded) {
		t.Fatalf("closure body=%s, want %s", rec.Body.String(), messages.ErrorClusterDataSuperseded)
	}

	// Missing TLS peer certificate returns 403 MATERIAL_READ_FORBIDDEN.
	req2 := httptest.NewRequest(http.MethodPost, "/_cluster/baseline", nil)
	rec2 := httptest.NewRecorder()
	handleClusterBaseline(rec2, req2, nil, nil, nil, nil, nil)
	if rec2.Code != http.StatusForbidden {
		t.Fatalf("no-TLS status=%d, want 403 (body=%s)", rec2.Code, rec2.Body.String())
	}
	if !strings.Contains(rec2.Body.String(), messages.ErrorMaterialReadForbidden) {
		t.Fatalf("no-TLS body=%s, want %s", rec2.Body.String(), messages.ErrorMaterialReadForbidden)
	}
}
