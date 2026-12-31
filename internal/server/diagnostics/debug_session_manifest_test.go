package diagnostics

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/debuglog"
	"gpuworks.ai/gpuworks/internal/proto"
)

// Regression test for GWKS-1283: after a server restart, DebugStatus falls
// back to the database record and must hydrate max_bytes, deployment_ids,
// nodes, and byte/request counters from the on-disk session.json instead of
// returning zeroed/empty fields.
func TestDebugStatusHydratesFromDiskManifestAfterRestart(t *testing.T) {
	dir := t.TempDir()
	recs := newFakeRecords()
	m1, _, _ := newManagerInDir(t, dir)
	m1.SetRecords(recs)

	s, err := m1.StartDebug(context.Background(), DebugRequest{
		Duration:      5 * time.Minute,
		MaxBytes:      2097152,
		DeploymentIDs: []uint{7},
		NodeUUIDs:     []string{"n-pick"},
		StartedBy:     "admin",
	})
	if err != nil {
		t.Fatal(err)
	}
	w := m1.Begin(7, "req-1")
	if w == nil {
		t.Fatal("expected request recorder for deployment 7")
	}
	payload := `{"t":"request","body":"hello"}` + "\n"
	if _, err := w.Write([]byte(payload)); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	requestInfo, err := os.Stat(filepath.Join(m1.DebugDir(), s.ID, "requests", "7-req-1.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	before, ok := m1.StopDebug()
	if !ok || before.Open || before.Ended != EndedStopped {
		t.Fatalf("before restart = %+v, ok=%v", before, ok)
	}
	if before.MaxBytes != 2097152 || !slices.Equal(before.DeploymentIDs, []uint{7}) || before.Requests != 1 || before.RequestBytes != requestInfo.Size() {
		t.Fatalf("unexpected pre-restart session = %+v", before)
	}

	// Simulate server restart: fresh Manager pointing at the same data dir and DB.
	m2, _, _ := newManagerInDir(t, dir)
	m2.SetRecords(recs)

	after, ok := m2.DebugStatus()
	if !ok {
		t.Fatal("expected DebugStatus to return the last session after restart")
	}
	if after.ID != s.ID || after.Open || after.Ended != EndedStopped || after.EndedAt == nil {
		t.Fatalf("lifecycle fields mismatch after restart: %+v", after)
	}
	if after.MaxBytes != before.MaxBytes {
		t.Errorf("MaxBytes = %d, want %d", after.MaxBytes, before.MaxBytes)
	}
	if !slices.Equal(after.DeploymentIDs, before.DeploymentIDs) {
		t.Errorf("DeploymentIDs = %v, want %v", after.DeploymentIDs, before.DeploymentIDs)
	}
	if len(after.Nodes) != len(before.Nodes) || len(after.Nodes) == 0 {
		t.Errorf("Nodes = %+v, want %+v", after.Nodes, before.Nodes)
	}
	if after.ServerLogBytes != before.ServerLogBytes {
		t.Errorf("ServerLogBytes = %d, want %d", after.ServerLogBytes, before.ServerLogBytes)
	}
	if after.RequestBytes != before.RequestBytes || after.Requests != before.Requests {
		t.Errorf("requests/bytes = %d/%d, want %d/%d", after.Requests, after.RequestBytes, before.Requests, before.RequestBytes)
	}
}

// Regression test for GWKS-1283 (SIGKILL crash path): when the server crashes
// while a debug session is open, session.json on disk still says open=true
// with stale counters. After restart, RunTerm ends the open DB record, repairs
// session.json on disk, and DebugStatus returns open=false, ended=server_stopped
// along with the original scope/max_bytes/nodes and actual on-disk counters.
func TestDebugStatusAndRunTermRecoverAfterUncleanCrash(t *testing.T) {
	dir := t.TempDir()
	recs := newFakeRecords()
	m1, _, _ := newManagerInDir(t, dir)
	m1.SetRecords(recs)

	s, err := m1.StartDebug(context.Background(), DebugRequest{
		Duration:      10 * time.Minute,
		MaxBytes:      10 << 20,
		NodeUUIDs:     []string{"n-pick"},
		DeploymentIDs: []uint{7},
		StartedBy:     "admin",
	})
	if err != nil {
		t.Fatal(err)
	}
	w := m1.Begin(7, "crash-req")
	if w == nil {
		t.Fatal("expected request recorder")
	}
	payload := `{"t":"request","prompt":"before sigkill"}` + "\n"
	_, _ = w.Write([]byte(payload))
	_ = w.Close()
	requestInfo, err := os.Stat(filepath.Join(m1.DebugDir(), s.ID, "requests", "7-crash-req.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	// Also write extra bytes directly to server.log to simulate logs flushed
	// before SIGKILL after StartDebug wrote the initial session.json.
	serverLogPath := filepath.Join(m1.DebugDir(), s.ID, "server.log")
	f, err := os.OpenFile(serverLogPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString("time=2026-12-27T13:42:35Z level=DEBUG msg=\"before crash\"\n")
	_ = f.Close()
	logInfo, err := os.Stat(serverLogPath)
	if err != nil {
		t.Fatal(err)
	}

	// Simulate SIGKILL: stop timer without calling StopDebug/end so both DB
	// record and disk session.json remain open=true with pre-crash counts.
	m1.mu.Lock()
	if m1.current != nil && m1.current.timer != nil {
		m1.current.timer.Stop()
	}
	m1.mu.Unlock()
	m1.tee.Stop(s.ID)

	// New server process starts on the same dir and DB.
	m2, _, _ := newManagerInDir(t, dir)
	m2.SetRecords(recs)
	end := runTerm(m2, time.Second)
	defer end()

	deadline := time.Now().Add(5 * time.Second)
	for {
		if rec, _ := recs.get(s.ID); rec.Ended == EndedServerStopped {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("RunTerm did not end the crashed open debug session")
		}
		time.Sleep(10 * time.Millisecond)
	}

	got, ok := m2.DebugStatus()
	if !ok {
		t.Fatal("expected DebugStatus after crash recovery")
	}
	if got.ID != s.ID || got.Open || got.Ended != EndedServerStopped || got.EndedAt == nil {
		t.Fatalf("status after crash = %+v", got)
	}
	if got.MaxBytes != 10<<20 {
		t.Errorf("MaxBytes = %d, want %d", got.MaxBytes, 10<<20)
	}
	if !slices.Equal(got.DeploymentIDs, []uint{7}) {
		t.Errorf("DeploymentIDs = %v, want [7]", got.DeploymentIDs)
	}
	if len(got.Nodes) == 0 {
		t.Errorf("Nodes should be preserved from session.json, got empty")
	}
	if got.Requests != 1 || got.RequestBytes != requestInfo.Size() {
		t.Errorf("requests/bytes = %d/%d, want 1/%d", got.Requests, got.RequestBytes, requestInfo.Size())
	}
	if got.ServerLogBytes < logInfo.Size() {
		t.Errorf("ServerLogBytes = %d, want >= %d", got.ServerLogBytes, logInfo.Size())
	}

	// Verify session.json on disk was also repaired to closed with measured counts.
	raw, err := os.ReadFile(filepath.Join(m2.DebugDir(), s.ID, "session.json"))
	if err != nil {
		t.Fatal(err)
	}
	var disk DebugSession
	if err := json.Unmarshal(raw, &disk); err != nil {
		t.Fatal(err)
	}
	if disk.Open || disk.Ended != EndedServerStopped || disk.EndedAt == nil {
		t.Fatalf("repaired disk session.json still open or missing end: %+v", disk)
	}
	if disk.Requests != 1 || disk.RequestBytes != requestInfo.Size() || disk.ServerLogBytes < logInfo.Size() {
		t.Fatalf("repaired disk session.json counters = %+v", disk)
	}
}

// session.json is closed before the record is: a process that stops between
// the two leaves the record open, which the next term ends. The other order
// would leave a file no later term knows to repair.
func TestRunTermClosesManifestBeforeItsRecord(t *testing.T) {
	recs := newFakeRecords()
	m, _, _ := newManagerInDir(t, t.TempDir())
	m.SetRecords(recs)
	id := leaveSessionOpen(t, m, recs)

	seen := make(chan DebugSession, 1)
	recs.beforeEndOpen = func() {
		disk, err := m.readSession(id)
		if err != nil {
			t.Error(err)
		}
		seen <- disk
	}
	end := runTerm(m, time.Second)
	defer end()

	select {
	case disk := <-seen:
		if disk.Open || disk.Ended != EndedServerStopped || disk.EndedAt == nil {
			t.Fatalf("session.json as its record is ended = %+v", disk)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("RunTerm did not end the open records")
	}
}

// A record can be closed while the local session.json still says open: the
// term of another member ended it, or a process stopped after the record's
// write. The next term here closes the file, which makes it downloadable.
func TestRunTermRepairsManifestWhoseRecordIsAlreadyClosed(t *testing.T) {
	recs := newFakeRecords()
	m, _, _ := newManagerInDir(t, t.TempDir())
	m.SetRecords(recs)
	id := leaveSessionOpen(t, m, recs)
	if err := recs.EndDebugSession(context.Background(), id, EndedLeaderChange, time.Now()); err != nil {
		t.Fatal(err)
	}

	runTerm(m, time.Second)()

	disk, err := m.readSession(id)
	if err != nil {
		t.Fatal(err)
	}
	if disk.Open || disk.EndedAt == nil {
		t.Fatalf("session.json still open: %+v", disk)
	}
	if got, ok := m.DebugStatus(); !ok || !got.DownloadAvailable {
		t.Fatalf("status = %+v, %v", got, ok)
	}
}

// leaveSessionOpen leaves what a stopped process does: a session recorded
// open and its session.json saying open.
func leaveSessionOpen(t *testing.T, m *Manager, recs *fakeRecords) string {
	t.Helper()
	now := time.Now()
	s := DebugSession{ID: "20261231-000000-crashed0", StartedAt: now, Until: now.Add(time.Minute), Open: true}
	dir := filepath.Join(m.DebugDir(), s.ID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	m.writeManifest(dir, s)
	if err := recs.OpenDebugSession(context.Background(), SessionRecord{ID: s.ID, StartedAt: s.StartedAt, Until: s.Until}); err != nil {
		t.Fatal(err)
	}
	return s.ID
}

func newManagerInDir(t *testing.T, dir string) (*Manager, *fakeNodes, *os.File) {
	t.Helper()
	tee := debuglog.New(slog.NewTextHandler(io.Discard, nil))
	nodes := &fakeNodes{
		online:  map[string]bool{"n-run": true, "n-old": true, "n-pick": true},
		started: map[string]proto.DebugStartParams{},
	}
	return NewManager(dir, tee, nodes, fakeScope{}, slog.New(slog.DiscardHandler)), nodes, nil
}

// Covers DebugStatus() directly when the DB record is already closed while the
// local on-disk session.json still says open=true (before repairSessionManifest
// runs): DebugStatus must use the DB's closed lifecycle state AND measure the
// actual on-disk server.log and requests/*.jsonl usage.
func TestDebugStatusOverlayClosedDBRecordOverOpenDiskManifest(t *testing.T) {
	dir := t.TempDir()
	recs := newFakeRecords()
	m, _, _ := newManagerInDir(t, dir)
	m.SetRecords(recs)

	started := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	until := started.Add(10 * time.Minute)
	endedAt := started.Add(3 * time.Minute)
	id := "20261227-120000-deadbeef"

	if err := recs.OpenDebugSession(context.Background(), SessionRecord{
		ID: id, StartedBy: "admin", StartedAt: started, Until: until,
	}); err != nil {
		t.Fatal(err)
	}
	if err := recs.EndDebugSession(context.Background(), id, EndedServerStopped, endedAt); err != nil {
		t.Fatal(err)
	}

	sessDir := filepath.Join(m.DebugDir(), id)
	if err := os.MkdirAll(filepath.Join(sessDir, "requests"), 0o700); err != nil {
		t.Fatal(err)
	}
	diskManifest := DebugSession{
		ID:            id,
		StartedBy:     "admin",
		StartedAt:     started,
		Until:         until,
		MaxBytes:      4 << 20,
		DeploymentIDs: []uint{7},
		NodeUUIDs:     []string{"n-run"},
		Nodes:         []NodeDebug{{UUID: "n-run", State: "collecting"}},
		Open:          true, // stale pre-crash manifest
	}
	raw, _ := json.Marshal(diskManifest)
	if err := os.WriteFile(filepath.Join(sessDir, "session.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	logBody := "debug log line written before crash\n"
	reqBody := `{"t":"request","prompt":"p"}` + "\n"
	if err := os.WriteFile(filepath.Join(sessDir, "server.log"), []byte(logBody), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sessDir, "requests", "7-r1.jsonl"), []byte(reqBody), 0o600); err != nil {
		t.Fatal(err)
	}

	got, ok := m.DebugStatus()
	if !ok {
		t.Fatal("expected DebugStatus to succeed")
	}
	if got.ID != id || got.Open || got.Ended != EndedServerStopped || got.EndedAt == nil || !got.EndedAt.Equal(endedAt) {
		t.Fatalf("lifecycle fields = %+v, want closed ended=%s at=%s", got, EndedServerStopped, endedAt)
	}
	if got.MaxBytes != 4<<20 || !slices.Equal(got.DeploymentIDs, []uint{7}) || len(got.Nodes) != 1 || got.Nodes[0].UUID != "n-run" {
		t.Fatalf("hydrated config/nodes = %+v", got)
	}
	if got.ServerLogBytes != int64(len(logBody)) || got.RequestBytes != int64(len(reqBody)) || got.Requests != 1 {
		t.Fatalf("measured usage = log:%d reqBytes:%d reqs:%d, want %d/%d/1",
			got.ServerLogBytes, got.RequestBytes, got.Requests, len(logBody), len(reqBody))
	}
}

// Covers DebugStatus() fallback paths when session.json is missing, corrupt,
// or declares a mismatched session ID.
func TestDebugStatusManifestFallbacks(t *testing.T) {
	started := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	until := started.Add(10 * time.Minute)
	endedAt := started.Add(2 * time.Minute)

	cases := []struct {
		name  string
		setup func(t *testing.T, debugDir, id string)
	}{
		{
			name:  "missing session.json",
			setup: func(t *testing.T, debugDir, id string) {},
		},
		{
			name: "corrupt session.json",
			setup: func(t *testing.T, debugDir, id string) {
				d := filepath.Join(debugDir, id)
				if err := os.MkdirAll(d, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(d, "session.json"), []byte("{not-json"), 0o600); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "mismatched ID in session.json",
			setup: func(t *testing.T, debugDir, id string) {
				d := filepath.Join(debugDir, id)
				if err := os.MkdirAll(d, 0o700); err != nil {
					t.Fatal(err)
				}
				raw, _ := json.Marshal(DebugSession{
					ID:            "other-session",
					MaxBytes:      9999999,
					DeploymentIDs: []uint{7},
					Nodes:         []NodeDebug{{UUID: "n-run", State: "collecting"}},
				})
				if err := os.WriteFile(filepath.Join(d, "session.json"), raw, 0o600); err != nil {
					t.Fatal(err)
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			recs := newFakeRecords()
			m, _, _ := newManagerInDir(t, dir)
			m.SetRecords(recs)

			id := "20261227-120000-fallback"
			if err := recs.OpenDebugSession(context.Background(), SessionRecord{
				ID: id, StartedBy: "admin", StartedAt: started, Until: until,
			}); err != nil {
				t.Fatal(err)
			}
			if err := recs.EndDebugSession(context.Background(), id, EndedStopped, endedAt); err != nil {
				t.Fatal(err)
			}
			tc.setup(t, m.DebugDir(), id)

			got, ok := m.DebugStatus()
			if !ok {
				t.Fatal("expected DB record fallback")
			}
			if got.ID != id || got.StartedBy != "admin" || got.Open || got.Ended != EndedStopped || got.EndedAt == nil || !got.EndedAt.Equal(endedAt) {
				t.Fatalf("fallback status = %+v", got)
			}
			if got.Nodes == nil || len(got.Nodes) != 0 {
				t.Fatalf("fallback Nodes = %#v, want non-nil empty slice", got.Nodes)
			}
			if got.MaxBytes != 0 || len(got.DeploymentIDs) != 0 || got.Requests != 0 {
				t.Fatalf("unexpected hydrated fields from invalid manifest: %+v", got)
			}
		})
	}
}

// Covers repairSessionManifest on missing and already-closed manifests.
func TestRepairSessionManifestNoOpsOnMissingOrAlreadyClosed(t *testing.T) {
	dir := t.TempDir()
	m, _, _ := newManagerInDir(t, dir)
	endedAt := time.Date(2026, 12, 27, 13, 0, 0, 0, time.FixedZone("UTC+8", 8*3600))

	// Missing manifest: must not create any directory or file.
	m.repairSessionManifest("missing-id", EndedServerStopped, endedAt)
	if _, err := os.Stat(filepath.Join(m.DebugDir(), "missing-id")); !os.IsNotExist(err) {
		t.Fatalf("repairSessionManifest created files for missing session: %v", err)
	}

	// Already-closed manifest: must remain unchanged.
	id := "closed-id"
	sessDir := filepath.Join(m.DebugDir(), id)
	if err := os.MkdirAll(sessDir, 0o700); err != nil {
		t.Fatal(err)
	}
	origEnded := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	orig := DebugSession{
		ID: id, StartedBy: "admin", StartedAt: origEnded.Add(-time.Minute), MaxBytes: 1 << 20, Open: false,
		Ended: EndedStopped, EndedAt: &origEnded, Requests: 5, RequestBytes: 500,
	}
	m.writeManifest(sessDir, orig)

	m.repairSessionManifest(id, EndedServerStopped, endedAt)
	got, err := m.readSession(id)
	if err != nil {
		t.Fatal("failed to read closed manifest")
	}
	if got.Ended != EndedStopped || got.EndedAt == nil || !got.EndedAt.Equal(origEnded) || got.Requests != 5 {
		t.Fatalf("already-closed manifest was modified: %+v", got)
	}
}
