package diagnostics

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

func TestSharedSessionRecordNeverGrantsAccessToAnotherMembersFiles(t *testing.T) {
	owner, _, _ := newManager(t)
	other, _, _ := newManager(t)
	records := newFakeRecords()
	owner.SetRecords(records)
	other.SetRecords(records)
	owner.SetCluster(&fakeCluster{})
	end := termForCollections(t, owner, time.Second)
	started, err := owner.StartDebug(t.Context(), DebugRequest{DeploymentIDs: []uint{7}})
	if err != nil {
		t.Fatal(err)
	}
	if started.RecordOnly || started.DownloadAvailable {
		t.Fatalf("active local session %+v", started)
	}
	raw := owner.Begin(7, "inference")
	if raw == nil {
		t.Fatal("missing selected recorder")
	}
	if _, err := io.WriteString(raw, "sensitive manual exchange\n"); err != nil {
		t.Fatal(err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
	remote, ok := other.DebugStatus()
	if !ok || remote.ID != started.ID || !remote.Open || !remote.RecordOnly || remote.DownloadAvailable {
		t.Fatalf("active remote summary %+v", remote)
	}
	for _, m := range []*Manager{owner, other} {
		if _, err := m.OpenSessionArchive(t.Context(), started.ID); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("open recording: %v", err)
		}
	}
	end()
	local, ok := owner.DebugStatus()
	if !ok || local.Open || local.Ended != EndedLeaderChange || local.RecordOnly || !local.DownloadAvailable || local.Requests != 1 {
		t.Fatalf("ended local %+v", local)
	}
	remote, ok = other.DebugStatus()
	if !ok || remote.Open || remote.Ended != EndedLeaderChange || !remote.RecordOnly || remote.DownloadAvailable {
		t.Fatalf("former leader summary %+v", remote)
	}
	if _, err := other.OpenSessionArchive(t.Context(), started.ID); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("remote archive: %v", err)
	}
	if got, err := other.RequestDeployments(t.Context(), started.StartedAt, *local.EndedAt); err != nil || len(got) != 0 {
		t.Fatalf("disclosed another member's scope %v %v", got, err)
	}
	a, err := owner.OpenSessionArchive(t.Context(), started.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	f, err := os.CreateTemp(t.TempDir(), "kept")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Write(t.Context(), f); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	files := readArchive(t, f.Name())
	if !strings.Contains(files["debug/"+started.ID+"/requests/7-inference.jsonl"], "sensitive manual exchange") {
		t.Fatal("owner's session lost its exchange")
	}
	restarted, _, _ := newManager(t)
	restarted.dir = owner.dir
	restarted.SetRecords(records)
	after, ok := restarted.DebugStatus()
	if !ok || after.RecordOnly || !after.DownloadAvailable || after.Requests != 1 {
		t.Fatalf("after owner restart %+v", after)
	}
	restarted.now = func() time.Time { return local.EndedAt.Add(SessionKeep) }
	expired, _ := restarted.DebugStatus()
	if expired.DownloadAvailable || expired.RecordOnly || expired.Requests != 1 {
		t.Fatalf("expired retained metadata %+v", expired)
	}
	if _, err := restarted.OpenSessionArchive(t.Context(), started.ID); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expired download: %v", err)
	}
}

// The member stream has already opened successfully. A leadership change must
// interrupt the blocked read as well as prevent an archive from being packed.
type hangingRollingSource struct {
	*fakeSources
	opened chan *io.PipeWriter
}

func (s hangingRollingSource) OpenNodeRolling(context.Context, string, time.Time, time.Time, int64) (io.ReadCloser, error) {
	r, w := io.Pipe()
	s.opened <- w
	return r, nil
}

func TestTermEndInterruptsAnAlreadyOpenedRollingStreamAndDoesNotKeepAnArchive(t *testing.T) {
	m, _, _ := newManager(t)
	src := hangingRollingSource{&fakeSources{nodeTar: map[string][]byte{"n-run": tarOf(t, map[string]string{})}}, make(chan *io.PipeWriter, 1)}
	m.SetSources(src)
	end := termForCollections(t, m, time.Second)
	b, err := m.StartBundle(t.Context(), BundleRequest{NodeUUIDs: []string{"n-run"}})
	if err != nil {
		t.Fatal(err)
	}
	var pipe *io.PipeWriter
	select {
	case pipe = <-src.opened:
	case <-time.After(3 * time.Second):
		t.Fatal("node was not read")
	}
	defer pipe.Close()
	end()
	done, ok := m.Bundle(b.ID)
	if !ok || done.Code != messages.ErrorDiagnosticsCollectionTermEnded || done.State != "failed" {
		t.Fatalf("lost term: %+v", done)
	}
	if _, err := pipe.Write([]byte("late")); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("stream open: %v", err)
	}
	for _, p := range []string{m.bundleArchive(b.ID), m.bundleArchive(b.ID) + ".tmp", filepath.Join(m.BundleDir(), b.ID+".work")} {
		if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("left %s: %v", p, err)
		}
	}
}

type cancelFirstArchiveWrite struct {
	bytes.Buffer
	cancel context.CancelFunc
}

func (w *cancelFirstArchiveWrite) Write(p []byte) (int, error) { w.cancel(); return w.Buffer.Write(p) }
func TestCanceledArchiveDoesNotPublishEvenWithoutPayloadEntries(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	w := &cancelFirstArchiveWrite{cancel: cancel}
	err := writeArchive(ctx, w, "bundle/", struct{}{}, nil, time.Now())
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("archive continued after cancellation: %v", err)
	}
}

type termBoundNodeStart struct {
	*fakeNodes
	entered chan struct{}
}

func (n termBoundNodeStart) CallNode(ctx context.Context, uuid, method string, params any) (json.RawMessage, error) {
	if method == proto.RPCDebugStart {
		close(n.entered)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return n.fakeNodes.CallNode(ctx, uuid, method, params)
}

func TestTermLossDuringSessionStartupStopsCaptureAndClosesItsRecord(t *testing.T) {
	m, nodes, _ := newManager(t)
	m.SetCluster(&fakeCluster{})
	records := newFakeRecords()
	m.SetRecords(records)
	blocked := termBoundNodeStart{nodes, make(chan struct{})}
	m.nodes = blocked
	end := termForCollections(t, m, time.Second)
	result := make(chan error, 1)
	go func() {
		_, err := m.StartDebug(t.Context(), DebugRequest{DeploymentIDs: []uint{7}, NodeUUIDs: []string{"n-run"}})
		result <- err
	}()
	<-blocked.entered
	raw := m.Begin(7, "in-flight")
	if raw == nil {
		t.Fatal("missing active capture")
	}
	defer raw.Close()
	end()
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("node startup outlived the term")
	}
	if m.Begin(7, "later") != nil {
		t.Fatal("new request on former term")
	}
	if _, err := io.WriteString(raw, "late request content"); !errors.Is(err, errSessionOver) {
		t.Fatalf("open writer after term end: %v", err)
	}
	s, ok := m.DebugStatus()
	if !ok || s.Open || !s.DownloadAvailable || s.Ended != EndedLeaderChange || len(s.Nodes) != 1 || s.Nodes[0].State != "failed" {
		t.Fatalf("status %+v", s)
	}
	if rec, ok := records.get(s.ID); !ok || rec.Ended != EndedLeaderChange {
		t.Fatalf("record %+v", rec)
	}
}

func TestAuditedStopPublishesDownloadOnlyAfterSuccessfulRecord(t *testing.T) {
	m, _, _ := newManager(t)
	records := newFakeRecords()
	m.SetRecords(records)
	started, err := m.StartDebug(t.Context(), DebugRequest{DeploymentIDs: []uint{7}})
	if err != nil {
		t.Fatal(err)
	}
	fail := errors.New("audit write failed")
	failed := newFakeRecords()
	failed.failEnd = fail
	if _, ok, err := m.StopDebugWith(t.Context(), func(Records) Records { return failed }); ok || !errors.Is(err, fail) {
		t.Fatalf("failed audit did not abort stop: ok=%v, err=%v", ok, err)
	}
	if status, ok := m.DebugStatus(); !ok || !status.Open || status.DownloadAvailable {
		t.Fatalf("session after failed audit: %+v", status)
	}
	w := m.Begin(7, "after-failed-stop")
	if w == nil {
		t.Fatal("failed stop interrupted recording")
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	stopped, ok, err := m.StopDebugWith(t.Context(), func(r Records) Records {
		if extra := m.Begin(7, "during-audit"); extra != nil {
			_ = extra.Close()
			t.Error("accepted a new request after the recorded stop time")
		}
		return r
	})
	if err != nil || !ok || stopped.ID != started.ID || stopped.Open || !stopped.DownloadAvailable || stopped.Requests != 1 {
		t.Fatalf("retry did not publish the finished session: %+v, err=%v", stopped, err)
	}
	archive, err := m.OpenSessionArchive(t.Context(), stopped.ID)
	if err != nil {
		t.Fatal(err)
	}
	archive.Close()
}

func TestFailedAuditedStopCannotKeepASessionOpenPastItsTerm(t *testing.T) {
	m, _, _ := newManager(t)
	m.SetCluster(&fakeCluster{})
	records := newFakeRecords()
	m.SetRecords(records)
	end := termForCollections(t, m, 50*time.Millisecond)
	started, err := m.StartDebug(t.Context(), DebugRequest{DeploymentIDs: []uint{7}})
	if err != nil {
		t.Fatal(err)
	}
	failed := newFakeRecords()
	failed.failEnd = errors.New("audit write failed")
	_, ok, err := m.StopDebugWith(t.Context(), func(Records) Records {
		end() // The audit holds the stop claim beyond the term's final write.
		return failed
	})
	if ok || !errors.Is(err, failed.failEnd) {
		t.Fatalf("audit failure: ok=%v, err=%v", ok, err)
	}
	if s, ok := m.DebugStatus(); !ok || s.ID != started.ID || s.Open || s.Ended != EndedLeaderChange || !s.DownloadAvailable {
		t.Fatalf("session after term loss: %+v", s)
	}
	if rec, ok := records.get(started.ID); !ok || rec.Ended != EndedLeaderChange {
		t.Fatalf("record after term loss: %+v", rec)
	}
}
