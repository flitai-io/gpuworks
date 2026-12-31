package monitor

import (
	"math"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/tsdb"
)

func TestComputePDRoleWindowsSlicingAndSignals(t *testing.T) {
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	oldTS := now.Add(-3 * time.Minute).UnixMilli()
	recentTS := now.Add(-20 * time.Second).UnixMilli()

	instances := []InstanceRef{
		{UUID: "p1", Role: rolePrefill},
		{UUID: "p2", Role: rolePrefill},
		{UUID: "p2-follower", Role: rolePrefill, Headless: true},
		{UUID: "d1", Role: roleDecode},
	}

	series := WindowSeries{
		Running: []tsdb.Series{
			{Labels: map[string]string{"instance": "p1"}, Points: []tsdb.Point{{TimeMS: oldTS, Value: 4}, {TimeMS: recentTS, Value: 2}}},
			{Labels: map[string]string{"instance": "p2"}, Points: []tsdb.Point{{TimeMS: oldTS, Value: 6}}}, // stale (>60s old)
			{Labels: map[string]string{"instance": "d1"}, Points: []tsdb.Point{{TimeMS: recentTS, Value: 10}}},
		},
		Waiting: []tsdb.Series{
			{Labels: map[string]string{"instance": "p1"}, Points: []tsdb.Point{{TimeMS: recentTS, Value: 3}}},
			{Labels: map[string]string{"instance": "d1"}, Points: []tsdb.Point{{TimeMS: recentTS, Value: 1}}},
		},
		KVUsage: []tsdb.Series{
			{Labels: map[string]string{"instance": "p1"}, Points: []tsdb.Point{{TimeMS: recentTS, Value: 0.42}}},
			{Labels: map[string]string{"instance": "d1"}, Points: []tsdb.Point{{TimeMS: recentTS, Value: 0.93}}},
		},
		QueueTime: []tsdb.Series{
			{Labels: map[string]string{"instance": "p1", "quantile": "0.95"}, Points: []tsdb.Point{{TimeMS: recentTS, Value: 0.12}}},
			{Labels: map[string]string{"instance": "d1", "quantile": "0.95"}, Points: []tsdb.Point{{TimeMS: recentTS, Value: 0.25}}},
		},
		TTFT: []tsdb.Series{
			{Labels: map[string]string{"instance": "p1", "quantile": "0.95"}, Points: []tsdb.Point{{TimeMS: recentTS, Value: 0.85}}},
			{Labels: map[string]string{"instance": "d1", "quantile": "0.95"}, Points: []tsdb.Point{{TimeMS: recentTS, Value: 0.04}}},
		},
		PrefillTime: []tsdb.Series{
			// vLLM emits prefill_time_seconds; SGLang leaves this empty -> HasPrefillP95=false.
			{Labels: map[string]string{"instance": "p1", "quantile": "0.95"}, Points: []tsdb.Point{{TimeMS: recentTS, Value: 0.70}}},
		},
		TPOT: []tsdb.Series{
			// Sequential prefill has no TPOT samples -> HasTPOTP95=false.
			{Labels: map[string]string{"instance": "d1", "quantile": "0.95"}, Points: []tsdb.Point{{TimeMS: recentTS, Value: 0.035}}},
		},
	}

	// 60s window excludes p2's 3-minute-old sample -> only p1 reports for prefill.
	r60 := ComputePDRoleWindows(series, instances, now, 60*time.Second)
	if len(r60) != 2 || r60[0].Role != rolePrefill || r60[1].Role != roleDecode {
		t.Fatalf("roles = %+v", r60)
	}
	p60, d60 := r60[0], r60[1]
	if p60.ReportingInstances != 1 || p60.AsOf.UnixMilli() != recentTS {
		t.Fatalf("p60 reporting=%d asOf=%v, want 1 at %d", p60.ReportingInstances, p60.AsOf, recentTS)
	}
	if !p60.HasRunning || p60.Running != 2 || !p60.HasWaiting || p60.Waiting != 3 {
		t.Fatalf("p60 running/waiting = %+v", p60)
	}
	if !p60.HasTTFTP95 || p60.TTFTP95Sec != 0.85 || !p60.HasPrefillP95 || p60.PrefillP95Sec != 0.70 || !p60.HasQueueP95 || p60.QueueP95Sec != 0.12 {
		t.Fatalf("p60 latencies = %+v", p60)
	}
	if p60.HasTPOTP95 {
		t.Fatalf("p60 unexpectedly has TPOT: %+v", p60)
	}
	if d60.ReportingInstances != 1 || !d60.HasKVUsage || d60.KVUsage != 0.93 || !d60.HasTPOTP95 || d60.TPOTP95Sec != 0.035 {
		t.Fatalf("d60 = %+v", d60)
	}
	if d60.HasPrefillP95 {
		t.Fatalf("d60 unexpectedly has prefill_p95: %+v", d60)
	}

	// 5m window includes both p1 and p2 -> reporting_instances=2 for prefill.
	r5m := ComputePDRoleWindows(series, instances, now, 5*time.Minute)
	if r5m[0].ReportingInstances != 2 {
		t.Fatalf("p5m reporting_instances = %d, want 2", r5m[0].ReportingInstances)
	}

	// Role with zero instances reports 0 reporting_instances and Has*=false (null on wire).
	empty := ComputePDRoleWindows(series, []InstanceRef{{UUID: "d1", Role: roleDecode}}, now, 60*time.Second)
	if empty[0].ReportingInstances != 0 || !empty[0].AsOf.IsZero() || empty[0].HasRunning || empty[0].HasWaiting || empty[0].HasKVUsage || empty[0].HasTTFTP95 {
		t.Fatalf("empty prefill role = %+v, want all unset", empty[0])
	}

	// NaN and Inf points from Prometheus histogram quantiles must be ignored,
	// never leaking into JSON-incompatible floats or int64 overflows.
	nanSeries := WindowSeries{
		Running: []tsdb.Series{
			{Labels: map[string]string{"instance": "p1"}, Points: []tsdb.Point{{TimeMS: recentTS, Value: math.NaN()}, {TimeMS: recentTS, Value: 3}}},
		},
		KVUsage: []tsdb.Series{
			{Labels: map[string]string{"instance": "p1"}, Points: []tsdb.Point{{TimeMS: recentTS, Value: math.NaN()}}},
		},
		TTFT: []tsdb.Series{
			{Labels: map[string]string{"instance": "p1", "quantile": "0.95"}, Points: []tsdb.Point{{TimeMS: recentTS, Value: math.NaN()}, {TimeMS: recentTS, Value: math.Inf(1)}}},
		},
	}
	rNaN := ComputePDRoleWindows(nanSeries, []InstanceRef{{UUID: "p1", Role: rolePrefill}}, now, 60*time.Second)
	if !rNaN[0].HasRunning || rNaN[0].Running != 3 {
		t.Fatalf("NaN-filtered running = (%v, %v), want (true, 3)", rNaN[0].HasRunning, rNaN[0].Running)
	}
	if rNaN[0].HasKVUsage || rNaN[0].HasTTFTP95 {
		t.Fatalf("all-NaN/Inf series should remain unset, got %+v", rNaN[0])
	}
}
