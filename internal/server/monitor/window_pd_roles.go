package monitor

import (
	"math"
	"time"

	"gpuworks.ai/gpuworks/internal/server/tsdb"
)

// PDRoleWindow holds per-role inference facts over the requested observation
// window (60s or 5m) for a PD disaggregated deployment (ADR 0159). Every
// metric uses an explicit Has* flag so absent signals serialize as null rather
// than 0.
type PDRoleWindow struct {
	Role               string
	Running            float64
	HasRunning         bool
	Waiting            float64
	HasWaiting         bool
	QueueP95Sec        float64
	HasQueueP95        bool
	TTFTP95Sec         float64
	HasTTFTP95         bool
	PrefillP95Sec      float64
	HasPrefillP95      bool
	KVUsage            float64 // 0..1 ratio
	HasKVUsage         bool
	TPOTP95Sec         float64
	HasTPOTP95         bool
	AsOf               time.Time
	ReportingInstances int
}

// ComputePDRoleWindows derives per-role prefill and decode facts purely in
// memory from the already-fetched deployment engine series (zero extra SQL
// queries or cluster fanout RPCs). window is clamped to (0, DiagnosisWindow]
// and slices points to ts >= now - window.
func ComputePDRoleWindows(engineSeries WindowSeries, instances []InstanceRef, now time.Time, window time.Duration) []PDRoleWindow {
	if window <= 0 || window > DiagnosisWindow {
		window = DiagnosisWindow
	}
	cutoffMS := now.Add(-window).UnixMilli()
	var nonHeadless []InstanceRef
	for _, inst := range instances {
		if !inst.Headless {
			nonHeadless = append(nonHeadless, inst)
		}
	}
	out := make([]PDRoleWindow, 0, 2)
	for _, role := range []string{rolePrefill, roleDecode} {
		uuids := roleUUIDs(nonHeadless, role)
		rw := computeOnePDRoleWindow(role, uuids, engineSeries, cutoffMS)
		out = append(out, rw)
	}
	return out
}

func computeOnePDRoleWindow(role string, uuids map[string]bool, engineSeries WindowSeries, cutoffMS int64) PDRoleWindow {
	rw := PDRoleWindow{Role: role}
	if len(uuids) == 0 {
		return rw
	}
	filter := func(ss []tsdb.Series) []tsdb.Series {
		return sliceSeriesAfter(splitByRole(ss, uuids), cutoffMS)
	}
	running := filter(engineSeries.Running)
	waiting := filter(engineSeries.Waiting)
	kv := filter(engineSeries.KVUsage)
	queue := filter(engineSeries.QueueTime)
	ttft := filter(engineSeries.TTFT)
	prefill := filter(engineSeries.PrefillTime)
	tpot := filter(engineSeries.TPOT)

	reporting := map[string]bool{}
	var maxTS int64
	for _, group := range [][]tsdb.Series{running, waiting, kv, queue, ttft, prefill, tpot} {
		for _, s := range group {
			inst := s.Labels["instance"]
			for _, p := range s.Points {
				if math.IsNaN(p.Value) || math.IsInf(p.Value, 0) {
					continue
				}
				if inst != "" {
					reporting[inst] = true
				}
				if p.TimeMS > maxTS {
					maxTS = p.TimeMS
				}
			}
		}
	}
	rw.ReportingInstances = len(reporting)
	if maxTS > 0 {
		rw.AsOf = time.UnixMilli(maxTS).UTC()
	}

	if sum := SumBy(running, ""); len(sum) > 0 && len(sum[0].Points) > 0 {
		rw.HasRunning = true
		rw.Running = Mean(Values(sum[0]))
	}
	if sum := SumBy(waiting, ""); len(sum) > 0 && len(sum[0].Points) > 0 {
		rw.HasWaiting = true
		rw.Waiting = Mean(Values(sum[0]))
	}
	if avg := AvgBy(kv, ""); len(avg) > 0 && len(avg[0].Points) > 0 {
		v := Mean(Values(avg[0]))
		if v < 0 {
			v = 0
		}
		if v > 1 {
			v = 1
		}
		rw.HasKVUsage = true
		rw.KVUsage = v
	}
	if ok, v := reduceP95(queue); ok {
		rw.HasQueueP95 = true
		rw.QueueP95Sec = v
	}
	if ok, v := reduceP95(ttft); ok {
		rw.HasTTFTP95 = true
		rw.TTFTP95Sec = v
	}
	if ok, v := reduceP95(prefill); ok {
		rw.HasPrefillP95 = true
		rw.PrefillP95Sec = v
	}
	if ok, v := reduceP95(tpot); ok {
		rw.HasTPOTP95 = true
		rw.TPOTP95Sec = v
	}
	return rw
}

func sliceSeriesAfter(series []tsdb.Series, cutoffMS int64) []tsdb.Series {
	if len(series) == 0 {
		return nil
	}
	var out []tsdb.Series
	for _, s := range series {
		var pts []tsdb.Point
		for _, p := range s.Points {
			if p.TimeMS >= cutoffMS && !math.IsNaN(p.Value) && !math.IsInf(p.Value, 0) {
				pts = append(pts, p)
			}
		}
		if len(pts) > 0 {
			out = append(out, tsdb.Series{Labels: s.Labels, Points: pts})
		}
	}
	return out
}
