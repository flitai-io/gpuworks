package diagnostics

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/messages"
)

func TestSessionDownloadSharesNodeStagingAndHoldsSlotThroughStreaming(t *testing.T) {
	m, nodes, _ := newManager(t)
	lowerBound(t, &debugExportBytes, int64(12))
	now := time.Now().UTC().Add(-5 * time.Minute)
	s := captureFixture(t, m, "bounded", now, map[string]string{"server.log": "existing server log", "requests/7-r.jsonl": "private request"})
	s.Nodes = []NodeDebug{{UUID: "offline", State: "collecting"}, {UUID: "n-run", State: "collecting"}, {UUID: "n-pick", State: "collecting"}, {UUID: "n-third", State: "collecting"}}
	nodes.online["n-third"] = true
	m.writeManifest(filepath.Join(m.DebugDir(), s.ID), s)
	name := "debug/" + s.ID + ".log"
	src := &fakeSources{nodeTar: map[string][]byte{"n-run": tarOf(t, map[string]string{name: "12345678"}), "n-pick": tarOf(t, map[string]string{name: "abcdefgh"}), "n-third": tarOf(t, map[string]string{name: "ijklmnop"})}}
	m.SetSources(src)
	a, err := m.OpenSessionArchive(t.Context(), s.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if _, err := m.OpenSessionArchive(t.Context(), s.ID); productCode(err) != messages.ErrorDebugSessionDownloadBusy {
		t.Fatalf("second preparation: %v", err)
	}
	folder := a.dir
	var paths []string
	var staged int64
	if err := filepath.WalkDir(folder, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		staged += info.Size()
		rel, err := filepath.Rel(folder, p)
		paths = append(paths, rel)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if staged != 12 || len(paths) != 2 {
		t.Fatalf("staged %d under %v", staged, paths)
	}
	got := map[string]BundleItem{}
	for _, it := range a.items {
		got[it.Path] = it
	}
	var complete, cut, skipped int
	for _, id := range []string{"n-run", "n-pick", "n-third"} {
		it := got["nodes/"+id+"/"+name]
		switch {
		case it.Bytes == 8 && it.Status == "pass":
			complete++
		case it.Bytes == 4 && it.Code == messages.CheckDiagnosticsItemTruncated:
			cut++
		case it.Bytes == 0 && it.Code == messages.CheckDiagnosticsExportLimit:
			skipped++
		}
	}
	if complete != 1 || cut != 1 || skipped != 1 || got["nodes/offline/"+name].Code != messages.CheckDiagnosticsNodeOffline {
		t.Fatalf("items=%+v calls=%v", got, src.requested)
	}
	if err := a.Write(t.Context(), io.Discard); err != nil {
		t.Fatal(err)
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(folder); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("staging after close: %v", err)
	}
	next, err := m.OpenSessionArchive(t.Context(), s.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
}

type stalledNodeRead struct {
	*fakeSources
	opened chan *io.PipeWriter
}

func (s stalledNodeRead) OpenNodeFiles(context.Context, string, []string) (io.ReadCloser, error) {
	r, w := io.Pipe()
	s.opened <- w
	return r, nil
}

func TestSlowNodeDownloadsRunInParallelAndClientCancellationClosesEveryOpenStream(t *testing.T) {
	m, nodes, _ := newManager(t)
	s := captureFixture(t, m, "blocked", time.Now().UTC().Add(-5*time.Minute), map[string]string{"server.log": "ok"})
	s.Nodes = nil
	for i := range nodeReadConcurrency + 2 {
		uuid := fmt.Sprintf("node-%d", i)
		nodes.online[uuid] = true
		s.Nodes = append(s.Nodes, NodeDebug{UUID: uuid, State: "collecting"})
	}
	m.writeManifest(filepath.Join(m.DebugDir(), s.ID), s)
	src := stalledNodeRead{&fakeSources{}, make(chan *io.PipeWriter, len(s.Nodes))}
	m.SetSources(src)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := m.OpenSessionArchive(ctx, s.ID); done <- err }()
	var pipes []*io.PipeWriter
	for range nodeReadConcurrency {
		select {
		case pipe := <-src.opened:
			pipes = append(pipes, pipe)
		case <-time.After(3 * time.Second):
			t.Fatal("slow node blocked later node reads")
		}
	}
	select {
	case <-src.opened:
		t.Fatal("too many node streams")
	default:
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("canceled client still owns open node streams")
	}
	if extra := len(src.opened); extra != 0 {
		t.Fatalf("%d additional streams opened while the first %d were blocked", extra, len(pipes))
	}
	for _, pipe := range pipes {
		if _, err := pipe.Write([]byte("x")); !errors.Is(err, io.ErrClosedPipe) {
			t.Fatalf("stream left open: %v", err)
		}
		_ = pipe.Close()
	}
	paths, err := filepath.Glob(filepath.Join(m.dir, "session-download-*"))
	if err != nil || len(paths) != 0 {
		t.Fatalf("abandoned downloads %v, %v", paths, err)
	}
	m.SetSources(&fakeSources{})
	next, err := m.OpenSessionArchive(t.Context(), s.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
}

func TestNodePreparationDeadlineReturnsAUsablePartialSessionDownload(t *testing.T) {
	m, _, _ := newManager(t)
	lowerBound(t, &sessionNodeReadTimeout, 100*time.Millisecond)
	s := captureFixture(t, m, "deadline", time.Now().UTC().Add(-5*time.Minute), map[string]string{"server.log": "retained"})
	src := stalledNodeRead{&fakeSources{}, make(chan *io.PipeWriter, 1)}
	m.SetSources(src)
	a, err := m.OpenSessionArchive(t.Context(), s.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	pipe := <-src.opened
	defer pipe.Close()
	if len(a.items) != 2 || a.items[0].Status != "pass" || a.items[1].Path != "nodes/n-run/debug/deadline.log" || a.items[1].Evidence != context.DeadlineExceeded.Error() {
		t.Fatalf("partial items=%+v", a.items)
	}
	if err := a.Write(t.Context(), io.Discard); err != nil {
		t.Fatal(err)
	}
}

func TestRecoveryRemovesOnlyAbandonedDownloadWork(t *testing.T) {
	m, _, _ := newManager(t)
	s := captureFixture(t, m, "keep", time.Now().UTC().Add(-5*time.Minute), map[string]string{"server.log": "retained"})
	left := filepath.Join(m.dir, "session-download-abandoned", "nodes", "node")
	if err := os.MkdirAll(left, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(left, "debug.log"), []byte("abandoned copy"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := m.ReclaimSessionDownloads(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(left); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("orphan: %v", err)
	}
	if _, err := m.readSession(s.ID); err != nil {
		t.Fatalf("source session: %v", err)
	}
}

func TestDebugSessionLimitsUniqueNodesAndCanStillDownloadLargerLegacySessions(t *testing.T) {
	m, nodes, _ := newManager(t)
	ids := make([]string, MaxBundleNodes+1)
	for i := range ids {
		ids[i] = fmt.Sprintf("node-%02d", i)
	}
	_, err := m.StartDebug(t.Context(), DebugRequest{NodeUUIDs: ids})
	if productCode(err) != messages.ErrorDebugSessionInvalid || len(nodes.calls) != 0 {
		t.Fatalf("out of range: %v, %v", err, nodes.calls)
	}
	if _, err := m.StartDebug(t.Context(), DebugRequest{NodeUUIDs: append(slices.Clone(ids[:MaxBundleNodes]), ids[0])}); err != nil {
		t.Fatal(err)
	}
	m.StopDebug()
	s := captureFixture(t, m, "legacy", time.Now().UTC().Add(-5*time.Minute), map[string]string{"server.log": "local"})
	s.Nodes = []NodeDebug{{UUID: "offline", State: "collecting"}}
	src := &fakeSources{nodeTar: map[string][]byte{}}
	for _, id := range ids {
		nodes.online[id] = true
		s.Nodes = append(s.Nodes, NodeDebug{UUID: id, State: "collecting"})
		src.nodeTar[id] = tarOf(t, map[string]string{"debug/legacy.log": "entry"})
	}
	m.writeManifest(filepath.Join(m.DebugDir(), s.ID), s)
	m.SetSources(src)
	a, err := m.OpenSessionArchive(t.Context(), s.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	i := slices.IndexFunc(a.items, func(it BundleItem) bool {
		return it.Path == "nodes/"+ids[MaxBundleNodes]+"/debug/legacy.log" && it.Code == messages.CheckDiagnosticsExportLimit
	})
	if len(src.requested) != MaxBundleNodes || i < 0 {
		t.Fatalf("%d calls, items=%+v", len(src.requested), a.items)
	}
}

type rollingNodeSources struct {
	*fakeSources
	body []byte
}

func (s rollingNodeSources) OpenNodeRolling(context.Context, string, time.Time, time.Time, int64) (io.ReadCloser, error) {
	return io.NopCloser(bytes.NewReader(s.body)), nil
}

func TestGenericDebugBudgetIsSharedAcrossSelectedAgentsAndServer(t *testing.T) {
	m, _, _ := newManager(t)
	at := time.Now().UTC().Add(-5 * time.Minute)
	s := captureFixture(t, m, "s", at, map[string]string{"server.log": "time=" + at.Format(time.RFC3339Nano) + " level=DEBUG msg=local\n", "requests/7-r.jsonl": "captured original"})
	fi, err := os.Stat(filepath.Join(m.DebugDir(), s.ID, "session.json"))
	if err != nil {
		t.Fatal(err)
	}
	log, err := os.ReadFile(filepath.Join(m.DebugDir(), s.ID, "server.log"))
	if err != nil {
		t.Fatal(err)
	}
	total := fi.Size() + int64(len(log)) + int64(len("captured original")) + 24
	lowerBound(t, &debugExportBytes, total)
	src := rollingNodeSources{&fakeSources{nodeTar: map[string][]byte{"n-run": tarOf(t, map[string]string{"agent.log": "time=" + at.Format(time.RFC3339Nano) + " msg=ordinary\n"}), "n-pick": tarOf(t, map[string]string{})}}, bytes.Repeat([]byte("x"), 20)}
	m.SetSources(src)
	b, p, err := m.CollectNow(t.Context(), BundleRequest{From: s.StartedAt, To: *s.EndedAt, DeploymentIDs: []uint{7}, NodeUUIDs: []string{"n-run", "n-pick"}, IncludeRequestBodies: true})
	if err != nil {
		t.Fatal(err)
	}
	files := readArchive(t, p)
	var debug int64
	cuts := 0
	for _, i := range b.Items {
		if strings.HasPrefix(i.Path, "debug/") || strings.Contains(i.Path, "/debug/") {
			debug += int64(len(files[i.Path]))
			if i.Code == messages.CheckDiagnosticsItemTruncated {
				cuts++
			}
			if int64(len(files[i.Path])) != i.Bytes {
				t.Fatalf("%s on disk %d, manifest %d", i.Path, len(files[i.Path]), i.Bytes)
			}
		}
	}
	if debug != total || cuts != 2 || len(files["nodes/n-run/debug/rolling.log"]) != 12 || len(files["nodes/n-pick/debug/rolling.log"]) != 12 || files["debug/s/requests/7-r.jsonl"] != "captured original" || !strings.Contains(files["nodes/n-run/agent.log"], "ordinary") {
		t.Fatalf("DEBUG %d of %d, cuts %d, items %+v", debug, total, cuts, b.Items)
	}
}

func TestSessionDownloadKeepsNewestWholeLogLinesAndDoesNotSplitRawExchanges(t *testing.T) {
	m, _, _ := newManager(t)
	at := time.Now().UTC().Add(-5 * time.Minute)
	s := captureFixture(t, m, "closing", at, map[string]string{"server.log": "old log\nnew line\nend\n", "requests/7-complete.jsonl": "1234567"})
	s.MaxBytes = int64(len("new line\nend\n") + 3)
	m.writeManifest(filepath.Join(m.DebugDir(), s.ID), s)
	a, err := m.OpenSessionArchive(t.Context(), s.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	f, err := os.CreateTemp(t.TempDir(), "archive")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Write(t.Context(), f); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	files := readArchive(t, f.Name())
	if files["debug/closing/server.log"] != "new line\nend\n" {
		t.Fatalf("log=%q", files["debug/closing/server.log"])
	}
	if _, ok := files["debug/closing/requests/7-complete.jsonl"]; ok {
		t.Fatal("partial raw exchange included")
	}
	if a.items[1].Code != messages.CheckDiagnosticsItemTruncated || a.items[0].Code != messages.CheckDiagnosticsExportLimit {
		t.Fatalf("items=%v", a.items)
	}
}

func TestRollingAgentTruncationMarkerOnlyReachesManifest(t *testing.T) {
	for _, tc := range []struct {
		body string
		cut  bool
	}{{"ok\n", false}, {"ok\n\x00", true}, {"ok\nmore", true}, {"\x00", true}} {
		var out bytes.Buffer
		n, cut, err := copyRollingLogs(&out, strings.NewReader(tc.body), 3)
		if err != nil || n != int64(out.Len()) || cut != tc.cut || out.String() != strings.TrimSuffix(tc.body[:min(3, len(tc.body))], "\x00") {
			t.Errorf("stream %q: log %q, bytes %d, truncated %v, error %v", tc.body, out.String(), n, cut, err)
		}
	}
}
