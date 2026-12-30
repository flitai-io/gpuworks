package diagnostics

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/debuglog"
	"gpuworks.ai/gpuworks/internal/proto"
)

type captureTestSources struct {
	*fakeSources
	legacy map[string]time.Time
}

func (s captureTestSources) LegacyRequestIDs(_ context.Context, deployment uint, from, to time.Time, candidates map[string]bool) (map[string]bool, error) {
	out := map[string]bool{}
	for id := range candidates {
		at, ok := s.legacy[id]
		if ok && deployment == 7 && !at.Before(from) && !at.After(to) {
			out[id] = true
		}
	}
	return out, nil
}

func captureFixture(t *testing.T, m *Manager, id string, at time.Time, files map[string]string) DebugSession {
	t.Helper()
	start, end := at.Add(-time.Minute), at.Add(time.Minute)
	s := DebugSession{ID: id, StartedAt: start, Until: end, EndedAt: &end, Ended: "stopped", DeploymentIDs: []uint{7, 8}, Nodes: []NodeDebug{{UUID: "n-run", State: "collecting"}, {UUID: "n-old", State: "skipped", Reason: "unsupported"}}}
	dir := filepath.Join(m.DebugDir(), id)
	if err := os.MkdirAll(filepath.Join(dir, "requests"), 0o700); err != nil {
		t.Fatal(err)
	}
	m.writeManifest(dir, s)
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

func TestRawExportsRequireSelectedDeploymentAndActualRequestInWindow(t *testing.T) {
	m, _, _ := newManager(t)
	at := time.Now().UTC().Add(-5 * time.Minute)
	start, end := at.Add(-time.Second), at.Add(time.Second)
	src := captureTestSources{&fakeSources{}, map[string]time.Time{"legacy-in": at, "legacy-out": at.Add(30 * time.Second)}}
	m.SetSources(src)
	raw := func(stamp time.Time) string {
		return fmt.Sprintf("{\"t\":\"capture_start\",\"at\":%q}\n{\"t\":\"request\",\"body\":\"sensitive\"}\n", stamp.Format(time.RFC3339Nano))
	}
	captureFixture(t, m, "s1", at, map[string]string{"server.log": "time=" + at.Format(time.RFC3339Nano) + " level=DEBUG msg=ok\n", "requests/7-start.jsonl": raw(start), "requests/7-end.jsonl": raw(end), "requests/8-out.jsonl": raw(end.Add(time.Nanosecond)), "requests/7-out.jsonl": raw(start.Add(-time.Nanosecond)), "requests/7-legacy-in.jsonl": "legacy-in", "requests/7-legacy-out.jsonl": "legacy-out", "requests/7-unverifiable.jsonl": "unknown", "requests/never.jsonl": "secret"})
	ctx := context.Background()
	ids, err := m.RequestDeployments(ctx, start, end)
	if err != nil || !slices.Equal(ids, []uint{7}) {
		t.Fatalf("scope %v, %v", ids, err)
	}
	for _, tc := range []struct {
		name    string
		ids     []uint
		enabled bool
		want    int
	}{
		{"nothing selected", nil, true, 0}, {"default export", []uint{7}, false, 0}, {"wrong deployment", []uint{8}, true, 0}, {"narrow window", []uint{7}, true, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b, p, err := m.CollectNow(ctx, BundleRequest{From: start, To: end, DeploymentIDs: tc.ids, NodeUUIDs: []string{}, IncludeRequestBodies: tc.enabled})
			if err != nil {
				t.Fatal(err)
			}
			if len(b.Nodes) != 0 {
				t.Fatalf("deployment added nodes: %v", b.Nodes)
			}
			files := readArchive(t, p)
			got := 0
			for name := range files {
				if strings.Contains(name, "/requests/") {
					got++
					if !slices.Contains([]string{"debug/s1/requests/7-start.jsonl", "debug/s1/requests/7-end.jsonl", "debug/s1/requests/7-legacy-in.jsonl"}, name) {
						t.Fatalf("outside scope: %s", name)
					}
				}
			}
			if got != tc.want || (files["debug/s1/server.log"] != "") != (len(tc.ids) > 0) {
				t.Fatalf("files %v", keys(files))
			}
		})
	}
	if len(src.requested) != 0 {
		t.Fatalf("node contacted for a deployment: %v", src.requested)
	}
}

func TestFinishedSessionDownloadNeverMixesDebugSources(t *testing.T) {
	m, nodes, _ := newManager(t)
	now := time.Now().UTC()
	s := captureFixture(t, m, "one", now.Add(-time.Hour), map[string]string{"server.log": "session one", "requests/7-r.jsonl": "only this session's input"})
	captureFixture(t, m, "other", now.Add(-time.Hour), map[string]string{"server.log": "other server", "requests/8-o.jsonl": "other input"})
	source := &fakeSources{nodeTar: map[string][]byte{"n-run": tarOf(t, map[string]string{
		"accelerator-links.txt": "ordinary hardware facts",
		"agent.log":             "ordinary",
		"debug/one.log":         "this node",
		"debug/other.log":       "other node",
		"debug/rolling.log":     "background",
	})}}
	m.SetSources(source)
	ctx := context.Background()
	a, err := m.OpenSessionArchive(ctx, s.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	f, err := os.CreateTemp(t.TempDir(), "download")
	if err != nil {
		t.Fatal(err)
	}
	if err = a.Write(ctx, f); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	files := readArchive(t, f.Name())
	if len(files) != 4 || files["debug/one/server.log"] != "session one" || files["debug/one/requests/7-r.jsonl"] != "only this session's input" || files["nodes/n-run/debug/one.log"] != "this node" {
		t.Fatalf("download: %v", keys(files))
	}
	var manifest struct {
		DebugSession
		Items []BundleItem
	}
	if json.Unmarshal([]byte(files["manifest.json"]), &manifest) != nil || manifest.ID != s.ID || len(manifest.Items) != 3 {
		t.Fatalf("manifest: %s", files["manifest.json"])
	}
	if len(source.requested) != 1 || !slices.Equal(source.requested[0], []string{"n-run", "one"}) {
		t.Fatalf("calls: %v", source.requested)
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	nodes.online["n-run"] = false
	a2, err := m.OpenSessionArchive(ctx, s.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer a2.Close()
	if a2.items[len(a2.items)-1].Path != "nodes/n-run/debug/one.log" || a2.items[len(a2.items)-1].Status != "skip" {
		t.Fatalf("offline: %+v", a2.items)
	}
	for _, id := range []string{"../one", "missing"} {
		if _, err = m.OpenSessionArchive(ctx, id); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s: %v", id, err)
		}
	}
	s.Open = true
	m.writeManifest(filepath.Join(m.DebugDir(), s.ID), s)
	if _, err = m.OpenSessionArchive(ctx, s.ID); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("open session: %v", err)
	}
	s.Open = false
	old := now.Add(-SessionKeep)
	s.EndedAt = &old
	m.writeManifest(filepath.Join(m.DebugDir(), s.ID), s)
	if _, err = m.OpenSessionArchive(ctx, s.ID); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expired session: %v", err)
	}
	started, err := m.StartDebug(ctx, DebugRequest{DeploymentIDs: []uint{7}})
	if err != nil {
		t.Fatal(err)
	}
	defer m.StopDebug()
	if len(started.Nodes) != 0 || len(nodes.started) != 0 {
		t.Fatalf("manual deployment started nodes: %v", nodes.started)
	}
}

func TestRollingLogRemainsExportableAfterDisablingWithoutCapturingRequestBodies(t *testing.T) {
	m, _, _ := newManager(t)
	m.SetSources(&fakeSources{})
	r, err := debuglog.NewRolling(t.TempDir(), true, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	m.rolling = r
	m.tee.SetRolling(r)
	at := time.Now().UTC()
	log := slog.New(m.tee)
	log.Debug("before disabling")
	if err := r.WriteLogs(t.Context(), at.Add(-time.Second), at.Add(time.Minute), io.Discard); err != nil {
		t.Fatal(err)
	}
	if err := r.Configure(false, time.Hour, 1<<20); err != nil {
		t.Fatal(err)
	}
	log.Debug("after disabling")
	if m.Begin(7, "raw") != nil {
		t.Fatal("background logging started a request recording")
	}
	from, to := at.Add(-time.Second), at.Add(time.Minute)
	ids, err := m.RequestDeployments(t.Context(), from, to)
	if err != nil || len(ids) != 0 {
		t.Fatalf("raw scope = %v, %v", ids, err)
	}
	_, path, err := m.CollectNow(t.Context(), BundleRequest{From: from, To: to, DeploymentIDs: []uint{7}, IncludeRequestBodies: true})
	if err != nil {
		t.Fatal(err)
	}
	files := readArchive(t, path)
	logs := files["debug/rolling/server.log"]
	if !strings.Contains(logs, "before disabling") || strings.Contains(logs, "after disabling") {
		t.Fatalf("rolling log = %q", logs)
	}
	for name := range files {
		if strings.Contains(name, "/requests/") || strings.HasPrefix(name, "nodes/") {
			t.Fatalf("unexpected %s", name)
		}
	}
}

type startingNode struct {
	*fakeNodes
	arrived chan struct{}
	resume  chan struct{}
}

func (n startingNode) CallNode(ctx context.Context, uuid, method string, params any) (json.RawMessage, error) {
	if method == proto.RPCDebugStart {
		close(n.arrived)
		<-n.resume
	}
	return n.fakeNodes.CallNode(ctx, uuid, method, params)
}

func TestStoppingDuringNodeStartupPublishesOnlyTheFinishedArchive(t *testing.T) {
	m, nodes, _ := newManager(t)
	blocked := startingNode{nodes, make(chan struct{}), make(chan struct{})}
	m.nodes = blocked
	ctx := t.Context()
	started := make(chan error, 1)
	go func() { _, err := m.StartDebug(ctx, DebugRequest{NodeUUIDs: []string{"n-run"}}); started <- err }()
	<-blocked.arrived
	status, ok := m.DebugStatus()
	if !ok || !status.Open {
		t.Fatal("missing session during startup")
	}
	stopped := make(chan DebugSession, 2)
	for range 2 {
		go func() { s, _ := m.StopDebug(); stopped <- s }()
	}
	close(blocked.resume)
	if err := <-started; err != nil {
		t.Fatal(err)
	}
	for range 2 {
		s := <-stopped
		// A concurrent stop can observe the finished session after publication.
		if s.ID != "" && (s.ID != status.ID || s.Open || s.EndedAt == nil || len(s.Nodes) != 1) {
			t.Fatalf("intermediate stop result: %+v", s)
		}
	}
	disk, err := m.readSession(status.ID)
	if err != nil || disk.Open || disk.EndedAt == nil || len(disk.Nodes) != 1 || disk.Nodes[0].State != "collecting" {
		t.Fatalf("final manifest %+v, %v", disk, err)
	}
}

func TestMemberRollingExportKeepsNewestRetainedLinesAndHonorsTheMemberBudget(t *testing.T) {
	r, err := debuglog.NewRolling(t.TempDir(), true, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	tee := debuglog.New(slog.NewTextHandler(io.Discard, nil))
	tee.SetRolling(r)
	now := time.Now().UTC()
	teeLog := slog.New(tee)
	for i := range 20 {
		teeLog.Debug(fmt.Sprintf("connection failed #%02d", i), "err", "temporarily unavailable")
	}
	end := now.Add(time.Minute)
	src := memberFixture(t, 2, "member", now)
	lowerBound(t, &memberBounds.small, int64(1000))
	ctx := t.Context()
	var wire bytes.Buffer
	if err := WriteMemberPartWithDebug(ctx, &wire, src, now.Add(-time.Minute), end, r, true); err != nil {
		t.Fatal(err)
	}
	_, files := partFiles(t, wire.Bytes())
	var fact MemberFacts
	if err := json.Unmarshal([]byte(files[MemberFactsFile]), &fact); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(files[MemberDebugFile], "connection failed #19") || strings.Contains(files[MemberDebugFile], "connection failed #00") || len(files[MemberDebugFile]) > 1000 || !slices.Contains(fact.Truncated, MemberDebugFile) {
		t.Fatalf("remote debug bytes=%d cuts=%v", len(files[MemberDebugFile]), fact.Truncated)
	}
	var shared atomic.Int64
	shared.Store(memberBounds.all)
	for _, include := range []bool{false, true} {
		dir := t.TempDir()
		_, err := readMemberPart(bytes.NewReader(wire.Bytes()), dir, &partBudget{member: memberBounds.part, bundle: &shared, includeDebug: include})
		if err != nil {
			t.Fatal(err)
		}
		_, err = os.Stat(filepath.Join(dir, MemberDebugFile))
		if include != (err == nil) {
			t.Fatalf("member asked=%t, stat %v", include, err)
		}
	}
	if err := r.Configure(false, time.Hour, 1<<20); err != nil {
		t.Fatal(err)
	}
	wire.Reset()
	if err := WriteMemberPartWithDebug(ctx, &wire, src, now.Add(-time.Minute), end, r, true); err != nil {
		t.Fatal(err)
	}
	_, files = partFiles(t, wire.Bytes())
	if !strings.Contains(files[MemberDebugFile], "connection failed #19") {
		t.Fatal("member lost retained DEBUG after disabling new writes")
	}
}

func TestTimedSessionAndNodeLogsSurviveBusyServerRollingLog(t *testing.T) {
	m, _, _ := newManager(t)
	r, err := debuglog.NewRolling(t.TempDir(), true, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	m.rolling = r
	m.tee.SetRolling(r)
	at := time.Now().UTC()
	s := captureFixture(t, m, "s", at, map[string]string{"requests/7-r.jsonl": "requested exchange"})
	log := slog.New(m.tee)
	for range 100 {
		log.Debug("busy server")
	}
	log.Debug("latest event")
	lowerBound(t, &debugExportBytes, int64(2048))
	m.SetSources(rollingNodeSources{&fakeSources{nodeTar: map[string][]byte{"n-run": tarOf(t, map[string]string{})}}, []byte("node detail\n")})
	_, p, err := m.CollectNow(t.Context(), BundleRequest{From: s.StartedAt, To: *s.EndedAt, DeploymentIDs: []uint{7}, NodeUUIDs: []string{"n-run"}, IncludeRequestBodies: true})
	if err != nil {
		t.Fatal(err)
	}
	files := readArchive(t, p)
	if files["debug/s/session.json"] == "" || files["debug/s/requests/7-r.jsonl"] != "requested exchange" || files["nodes/n-run/debug/rolling.log"] != "node detail\n" ||
		!strings.Contains(files["debug/rolling/server.log"], "latest event") {
		t.Fatal("rolling server log crowded out the requested session, node, or most recent event")
	}
}
