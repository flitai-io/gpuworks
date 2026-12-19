package obsfan

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/logstore"
	"gpuworks.ai/gpuworks/internal/server/memberdata"
	"gpuworks.ai/gpuworks/internal/server/obsreplica"
	"gpuworks.ai/gpuworks/internal/server/tenantscope"
	"gpuworks.ai/gpuworks/internal/server/tracecontext"
	"gpuworks.ai/gpuworks/internal/server/tsdb"
	"gpuworks.ai/gpuworks/internal/server/uxrecord"
	"gpuworks.ai/gpuworks/internal/server/uxstore"
)

func seedReplicaOrigin(t *testing.T, dataDir string, originID uint64, restored bool, baseTime time.Time, tag string, depID uint) {
	t.Helper()
	dir := obsreplica.OriginDir(dataDir, originID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if restored {
		if err := obsreplica.MarkRestored(dir, 100, originID); err != nil {
			t.Fatal(err)
		}
	}
	ms := baseTime.UnixMilli()

	m, err := tsdb.OpenSQLite(filepath.Join(dir, "metrics.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := m.WriteBatch([]tsdb.Sample{{
		Metric: "gpuworks_gpu_utilization",
		Labels: map[string]string{"node": "node-" + tag, "gpu": "0"},
		Value:  float64(originID * 10),
		TimeMS: ms,
	}}); err != nil {
		t.Fatal(err)
	}
	_ = m.Close()

	l, err := logstore.OpenSQLite(filepath.Join(dir, "logs.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := l.Append([]logstore.Entry{
		{Instance: "inst-" + tag, Node: "node-" + tag, Level: logstore.LevelInfo, Source: logstore.SourceInstance, TimeMS: ms - 1000, Line: "before " + tag},
		{Instance: "inst-" + tag, Node: "node-" + tag, Level: logstore.LevelError, Source: logstore.SourceInstance, TimeMS: ms, Line: "match " + tag},
		{Instance: "inst-" + tag, Node: "node-" + tag, Level: logstore.LevelInfo, Source: logstore.SourceInstance, TimeMS: ms + 1000, Line: "after " + tag},
	}); err != nil {
		t.Fatal(err)
	}
	_ = l.Close()

	u, err := uxstore.Open(filepath.Join(dir, "ux.db"), uxstore.Options{Now: func() time.Time { return baseTime }})
	if err != nil {
		t.Fatal(err)
	}
	var trace tracecontext.TraceID
	trace[0] = byte(originID)
	u.Observe(uxrecord.Request{
		ID:               "req-" + tag,
		Trace:            tracecontext.Span{Trace: trace},
		DeploymentID:     depID,
		ReceivedMS:       ms,
		Status:           200,
		DispatchMS:       1,
		FirstByteMS:      20,
		FirstThinkMS:     uxrecord.Unknown,
		FirstAnswerMS:    30,
		LastChunkMS:      200,
		EndMS:            250,
		Usage:            true,
		PromptTokens:     100,
		CompletionTokens: 50,
		ReasoningTokens:  uxrecord.Unknown,
		EngineQueueMS:    uxrecord.Unknown,
		EnginePrefillMS:  uxrecord.Unknown,
		EngineDecodeMS:   uxrecord.Unknown,
		Weight:           1,
	})
	if err := u.Sync(); err != nil {
		t.Fatal(err)
	}
	_ = u.Close()
}

func TestReaderQueriesLocalReplicasWithZeroDoubleCounting(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	base := time.Now().UTC().Truncate(time.Minute)
	ms := base.UnixMilli()

	// Primary store for member 1 (self).
	selfMetrics, err := tsdb.OpenSQLite(filepath.Join(dataDir, "metrics.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = selfMetrics.Close() }()
	if err := selfMetrics.WriteBatch([]tsdb.Sample{{
		Metric: "gpuworks_gpu_utilization",
		Labels: map[string]string{"node": "node-m1", "gpu": "0"},
		Value:  10,
		TimeMS: ms,
	}}); err != nil {
		t.Fatal(err)
	}

	selfLogs, err := logstore.OpenSQLite(filepath.Join(dataDir, "logs.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = selfLogs.Close() }()
	if err := selfLogs.Append([]logstore.Entry{{
		Instance: "inst-m1", Node: "node-m1", Level: logstore.LevelInfo, Source: logstore.SourceInstance, TimeMS: ms + 5000, Line: "from m1",
	}}); err != nil {
		t.Fatal(err)
	}

	selfUX, err := uxstore.Open(filepath.Join(dataDir, "ux.db"), uxstore.Options{Now: func() time.Time { return base }})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = selfUX.Close() }()
	selfUX.Observe(uxrecord.Request{
		ID: "req-m1", Trace: tracecontext.Span{Trace: tracecontext.TraceID{1}}, DeploymentID: 1, ReceivedMS: ms + 5000,
		Status: 200, DispatchMS: 1, FirstByteMS: 10, FirstThinkMS: uxrecord.Unknown, FirstAnswerMS: 15, LastChunkMS: 90, EndMS: 100,
		Usage: true, PromptTokens: 50, CompletionTokens: 20, ReasoningTokens: uxrecord.Unknown,
		EngineQueueMS: uxrecord.Unknown, EnginePrefillMS: uxrecord.Unknown, EngineDecodeMS: uxrecord.Unknown, Weight: 1,
	})
	if err := selfUX.Sync(); err != nil {
		t.Fatal(err)
	}

	// Member 2 is a live peer with a local non-restored replica of its exact same data.
	peer2Dir := t.TempDir()
	seedReplicaOrigin(t, peer2Dir, 2, false, base.Add(-time.Minute), "m2", 1)
	peer2Pool := obsreplica.NewPool(peer2Dir)
	defer func() { _ = peer2Pool.Close() }()
	var peer2Metrics tsdb.Store
	var peer2Logs logstore.Store
	var peer2UX *uxstore.Store
	_, _ = peer2Pool.WithMetrics(2, func(s tsdb.Store) error { peer2Metrics = s; return nil })
	_, _ = peer2Pool.WithLogs(2, func(s logstore.Store) error { peer2Logs = s; return nil })
	_, _ = peer2Pool.WithRequests(2, func(s *uxstore.Store) error { peer2UX = s; return nil })

	// Local obs-replicas holds:
	// - origin 2 (live peer replica, non-restored) -> MUST NOT double-count while member 2 answers!
	// - origin 3 (departed/restored origin, not in live Members) -> MUST be read transparently!
	seedReplicaOrigin(t, dataDir, 2, false, base.Add(-time.Minute), "m2", 1)
	seedReplicaOrigin(t, dataDir, 3, true, base.Add(-2*time.Minute), "m3", 1)

	pool := obsreplica.NewPool(dataDir)
	defer func() { _ = pool.Close() }()

	scope := func(uint) (tenantscope.Deployments, tenantscope.Keys, error) {
		return tenantscope.NewDeployments([]uint{1}), tenantscope.NewKeys(nil, true), nil
	}
	peer2Reader := &Reader{Logs: peer2Logs, Metrics: peer2Metrics, Requests: peer2UX, Scope: scope}

	peer2Online := true
	r := &Reader{
		Logs:     selfLogs,
		Metrics:  selfMetrics,
		Requests: selfUX,
		Scope:    scope,
		Replicas: pool,
		Members: func(context.Context) ([]memberdata.Member, error) {
			return []memberdata.Member{
				{ID: 1, Name: "127.0.0.1:9001", Self: true},
				{ID: 2, Name: "127.0.0.1:9002"},
			}, nil
		},
		Ask: func(ctx context.Context, m memberdata.Member, module string, question []byte) ([]byte, error) {
			if m.ID == 2 && peer2Online {
				return peer2Reader.Answer(ctx, module, question, memberdata.AnswerLimit)
			}
			return nil, errors.New("peer offline")
		},
	}

	// 1. Live member 2 ONLINE: total requests = 1 (m1) + 1 (m2 live) + 1 (m3 replica) = 3 (NO double count of m2!).
	cov, err := r.RequestCoverage(ctx, 1, ms-10*60*1000, ms+10*60*1000)
	if err != nil {
		t.Fatal(err)
	}
	if cov.Partial || cov.Stats.Total != 3 {
		t.Fatalf("live RequestCoverage = total=%d partial=%v, want total=3 partial=false", cov.Stats.Total, cov.Partial)
	}

	// Logs total: 1 (m1) + 3 (m2 live) + 3 (m3 replica) = 7 (NO double count!).
	logsRes, err := r.SearchLogs(ctx, logstore.Filter{WithTotal: true, Limit: 20}, "")
	if err != nil {
		t.Fatal(err)
	}
	if logsRes.Partial || len(logsRes.Entries) != 7 || logsRes.Total != 7 {
		t.Fatalf("live SearchLogs = len=%d total=%d partial=%v, want 7/7/false", len(logsRes.Entries), logsRes.Total, logsRes.Partial)
	}

	// ContextLogs works on a restored origin's log entry ("member-3").
	var m3Anchor Entry
	for _, e := range logsRes.Entries {
		if e.Line == "match m3" {
			m3Anchor = e
		}
	}
	if m3Anchor.Member != "member-3" {
		t.Fatalf("m3 entry member = %q, want member-3", m3Anchor.Member)
	}
	win, err := r.ContextLogs(ctx, m3Anchor.Member, LogAnchor{Instance: m3Anchor.Instance, Node: m3Anchor.Node, TS: m3Anchor.TimeMS, ID: m3Anchor.ID, Before: 1, After: 1})
	if err != nil || win.Partial || len(win.Entries) != 3 || win.MatchIndex != 1 {
		t.Fatalf("ContextLogs(member-3) = len=%d match=%d partial=%v err=%v", len(win.Entries), win.MatchIndex, win.Partial, err)
	}

	// Metrics range & latest include all 3 nodes without duplicates.
	mRes, err := r.QueryRange(ctx, "gpuworks_gpu_utilization", nil, ms-5*60*1000, ms+5*60*1000, 60_000)
	if err != nil || mRes.Partial || len(mRes.Series) != 3 {
		t.Fatalf("QueryRange = series=%d partial=%v err=%v", len(mRes.Series), mRes.Partial, err)
	}
	lRes, err := r.LatestMetrics(ctx, "gpuworks_gpu_utilization", nil, ms-5*60*1000)
	if err != nil || lRes.Partial || len(lRes.Points) != 3 {
		t.Fatalf("LatestMetrics = points=%d partial=%v err=%v", len(lRes.Points), lRes.Partial, err)
	}

	// Lookup & RequestsByDeployment include m3 replica too.
	lookup, err := r.LookupRequests(ctx, 1, uxstore.LookupQuery{TraceID: tracecontext.TraceID{3}, FromMS: ms - 10*60*1000, ToMS: ms + 10*60*1000})
	if err != nil || len(lookup.Requests) != 1 || lookup.Requests[0].ID != "req-m3" {
		t.Fatalf("LookupRequests(trace-m3) = %+v, %v", lookup, err)
	}
	byDep, _, err := r.RequestsByDeployment(ctx, ms-10*60*1000, ms+10*60*1000)
	if err != nil || byDep[1] != 3 {
		t.Fatalf("RequestsByDeployment = %+v, %v; want dep 1 = 3", byDep, err)
	}

	// 2. Live member 2 goes OFFLINE: reader seamlessly falls back to local obs-replicas/2/!
	peer2Online = false
	covOff, err := r.RequestCoverage(ctx, 1, ms-10*60*1000, ms+10*60*1000)
	if err != nil || covOff.Stats.Total != 3 {
		t.Fatalf("offline fallback RequestCoverage = total=%d err=%v, want 3", covOff.Stats.Total, err)
	}
	logsOff, err := r.SearchLogs(ctx, logstore.Filter{WithTotal: true, Limit: 20}, "")
	if err != nil || len(logsOff.Entries) != 7 || logsOff.Total != 7 {
		t.Fatalf("offline fallback SearchLogs = len=%d total=%d err=%v, want 7", len(logsOff.Entries), logsOff.Total, err)
	}
	// ContextLogs for offline live member 2 falls back to local replica 2!
	var m2Anchor Entry
	for _, e := range logsOff.Entries {
		if e.Line == "match m2" {
			m2Anchor = e
		}
	}
	win2, err := r.ContextLogs(ctx, m2Anchor.Member, LogAnchor{Instance: m2Anchor.Instance, Node: m2Anchor.Node, TS: m2Anchor.TimeMS, ID: m2Anchor.ID, Before: 1, After: 1})
	if err != nil || len(win2.Entries) != 3 || win2.MatchIndex != 1 {
		t.Fatalf("offline fallback ContextLogs(m2) = len=%d match=%d err=%v", len(win2.Entries), win2.MatchIndex, err)
	}
}

func TestReaderReadsCollidingRestoredOriginWithoutDoubleCounting(t *testing.T) {
	// Simulates backup taken on member 2 (oldID=2), restored as new seed (ID=1),
	// so old member 1's archive sits at obs-replicas/1/ with .restored marker.
	ctx := context.Background()
	dataDir := t.TempDir()
	base := time.Now().UTC().Truncate(time.Minute)
	ms := base.UnixMilli()

	selfLogs, err := logstore.OpenSQLite(filepath.Join(dataDir, "logs.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = selfLogs.Close() }()
	if err := selfLogs.Append([]logstore.Entry{{
		Instance: "inst-self", Node: "node-self", Level: logstore.LevelInfo, Source: logstore.SourceInstance, TimeMS: ms, Line: "own line",
	}}); err != nil {
		t.Fatal(err)
	}

	seedReplicaOrigin(t, dataDir, 1, true, base.Add(-time.Minute), "old-m1", 1)
	pool := obsreplica.NewPool(dataDir)
	defer func() { _ = pool.Close() }()

	r := &Reader{
		Logs:     selfLogs,
		Replicas: pool,
		Members: func(context.Context) ([]memberdata.Member, error) {
			return []memberdata.Member{{ID: 1, Name: "127.0.0.1:9002", Self: true}}, nil
		},
	}

	res, err := r.SearchLogs(ctx, logstore.Filter{WithTotal: true, Limit: 2}, "")
	if err != nil || len(res.Entries) != 2 || res.Total != 4 || !res.More {
		t.Fatalf("page 1 = len=%d total=%d more=%v err=%v", len(res.Entries), res.Total, res.More, err)
	}
	res2, err := r.SearchLogs(ctx, logstore.Filter{WithTotal: true, Limit: 5}, res.Cursor)
	if err != nil || len(res2.Entries) != 2 {
		t.Fatalf("page 2 = len=%d err=%v", len(res2.Entries), err)
	}
	var anchor Entry
	for _, e := range append(res.Entries, res2.Entries...) {
		if e.Line == "match old-m1" {
			anchor = e
		}
	}
	if anchor.Member != "restored-member-1" {
		t.Fatalf("colliding restored origin member = %q, want restored-member-1", anchor.Member)
	}
	win, err := r.ContextLogs(ctx, anchor.Member, LogAnchor{Instance: anchor.Instance, Node: anchor.Node, TS: anchor.TimeMS, ID: anchor.ID, Before: 1, After: 1})
	if err != nil || len(win.Entries) != 3 {
		t.Fatalf("ContextLogs(restored-member-1) = len=%d err=%v", len(win.Entries), err)
	}
}
