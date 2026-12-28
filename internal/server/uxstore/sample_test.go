package uxstore

import (
	"context"
	"fmt"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/uxrecord"
)

func TestSamplerStrideSequence(t *testing.T) {
	sm := sampler{budget: 2}
	normal := okReq("n", 1, 1)
	key := cntKey{bucket: floorBucket(normal.ReceivedMS), dep: normal.DeploymentID}
	var got []int32 // 0 = not kept on this step, else the emitted weight
	for range 14 {
		var w int32
		sm.observe(normal, key, 100, nil, func(r uxrecord.Request) { w = r.Weight })
		got = append(got, w)
	}
	// Budget 2 at weight 1; stride 2 for two rows; then stride 4 for two
	// rows; then stride 8.
	want := []int32{1, 1, 0, 2, 0, 2, 0, 0, 0, 4, 0, 0, 0, 4}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("weights = %v, want %v", got, want)
	}
	// An anomaly past the budget is kept at weight 1 and does not advance
	// the stride.
	bad := normal
	bad.Status = 503
	var badW int32
	if dropped := sm.observe(bad, key, 100, nil, func(r uxrecord.Request) { badW = r.Weight }); dropped != 0 || badW != 1 {
		t.Fatalf("anomaly: dropped=%d w=%d", dropped, badW)
	}
	// Trailing skipped normal records (fewer than stride 8) are held until
	// the second rolls over, then emitted as a single row with weight 3 when
	// no fold target exists.
	var tailDropped uint64
	for range 3 {
		var emitted []int32
		tailDropped += sm.observe(normal, key, 100, nil, func(r uxrecord.Request) { emitted = append(emitted, r.Weight) })
		if len(emitted) != 0 {
			t.Fatalf("tail step unexpectedly emitted %v", emitted)
		}
	}
	if tailDropped != 2 {
		t.Fatalf("tail dropped = %d, want 2 (1 held + 2 discarded)", tailDropped)
	}
	// A new second drains the trailing 3 before starting fresh at weight 1.
	var nextSec []int32
	if dropped := sm.observe(normal, key, 101, nil, func(r uxrecord.Request) { nextSec = append(nextSec, r.Weight) }); dropped != 0 {
		t.Fatalf("new second dropped = %d, want 0", dropped)
	}
	if fmt.Sprint(nextSec) != "[3 1]" {
		t.Fatalf("new second emitted weights = %v, want [3 1]", nextSec)
	}
}

func TestAnomalousRule(t *testing.T) {
	base := okReq("x", 1, 1)
	cases := []struct {
		name string
		mut  func(r *uxrecord.Request)
		want bool
	}{
		{"fast ok", func(*uxrecord.Request) {}, false},
		{"status 429", func(r *uxrecord.Request) { r.Status = 429 }, true},
		{"status 199", func(r *uxrecord.Request) { r.Status = 199 }, true},
		{"status 204", func(r *uxrecord.Request) { r.Status = 204 }, false},
		{"client closed", func(r *uxrecord.Request) { r.Outcome = uxrecord.OutcomeClientClosed }, true},
		{"truncated", func(r *uxrecord.Request) { r.Outcome = uxrecord.OutcomeTruncated }, true},
		{"length", func(r *uxrecord.Request) { r.FinishReason = "length" }, true},
		{"answer at threshold", func(r *uxrecord.Request) { r.FirstAnswerMS = 10000 }, true},
		{"answer below threshold", func(r *uxrecord.Request) { r.FirstAnswerMS = 9999 }, false},
		{"think first is fast", func(r *uxrecord.Request) { r.FirstThinkMS, r.FirstAnswerMS = 100, 20000 }, false},
		{"no token, slow end", func(r *uxrecord.Request) { r.FirstAnswerMS, r.EndMS = uxrecord.Unknown, 12000 }, true},
		{"no token, fast end", func(r *uxrecord.Request) { r.FirstAnswerMS, r.EndMS = uxrecord.Unknown, 900 }, false},
		{"nothing observed", func(r *uxrecord.Request) { r.FirstAnswerMS, r.EndMS = uxrecord.Unknown, uxrecord.Unknown }, false},
	}
	for _, tc := range cases {
		r := base
		tc.mut(&r)
		if got := anomalous(&r, keepSlowMS); got != tc.want {
			t.Errorf("%s: anomalous = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// Under a budget of 10 rows a second, a second with 1010 normal requests and
// five anomalies keeps every anomaly, and the kept normal rows' weights add
// up to the normal traffic within one stride. The grids and coverage still
// count every request.
func TestSamplingBudgetKeepsAnomaliesAndWeights(t *testing.T) {
	c := newClock(day0)
	opts := testOpts(c)
	opts.RowsPerSecond = 10
	s, _ := openTest(t, opts)
	ts := ms(day0) - 60_000
	const normals = 1010
	for i := range 10 {
		s.Observe(okReq(fmt.Sprintf("n%d", i), 1, ts))
	}
	anomalies := map[string]func(r *uxrecord.Request){
		"a-500":    func(r *uxrecord.Request) { r.Status = 500 },
		"a-closed": func(r *uxrecord.Request) { r.Outcome = uxrecord.OutcomeClientClosed },
		"a-length": func(r *uxrecord.Request) { r.FinishReason = "length" },
		"a-slow":   func(r *uxrecord.Request) { r.FirstAnswerMS = 15000 },
		"a-nonstr": func(r *uxrecord.Request) { r.Stream, r.FirstAnswerMS, r.EndMS = false, uxrecord.Unknown, 11000 },
	}
	for id, mut := range anomalies {
		r := okReq(id, 1, ts)
		mut(&r)
		s.Observe(r)
	}
	for i := 10; i < normals; i++ {
		s.Observe(okReq(fmt.Sprintf("n%d", i), 1, ts))
	}
	mustSync(t, s, false)

	rows := allRequests(t, s, RequestQuery{DeploymentID: 1, Limit: MaxRequestLimit})
	var normalWeight, normalRows int64
	var maxWeight int32
	seen := map[string]bool{}
	for _, r := range rows {
		if _, ok := anomalies[r.ID]; ok {
			seen[r.ID] = true
			if r.Weight != 1 {
				t.Errorf("anomaly %s weight %d", r.ID, r.Weight)
			}
			continue
		}
		normalRows++
		normalWeight += int64(r.Weight)
		maxWeight = max(maxWeight, r.Weight)
	}
	if len(seen) != len(anomalies) {
		t.Fatalf("anomalies kept %v, want all %d", seen, len(anomalies))
	}
	if normalWeight != normals {
		t.Fatalf("normal weights sum %d, want exact %d (maxWeight=%d)", normalWeight, normals, maxWeight)
	}
	if normalRows >= 100 {
		t.Fatalf("kept %d normal rows of %d: sampling did not engage", normalRows, normals)
	}
	st := s.Stats()
	if st.SampledAway != uint64(normals-normalRows) || st.RowsWritten != uint64(len(rows)) {
		t.Fatalf("stats %+v, rows %d normal rows %d", st, len(rows), normalRows)
	}
	cov, err := s.Coverage(context.Background(), 1, 0, 0)
	if err != nil || cov.Total != normals+int64(len(anomalies)) {
		t.Fatalf("coverage = %+v, %v", cov, err)
	}
	cells, err := s.Grid(context.Background(), GridQuery{DeploymentID: 1, Kind: uxrecord.GridIO})
	if err != nil {
		t.Fatal(err)
	}
	var gridN int64
	for _, cell := range cells {
		gridN += cell.N
	}
	if gridN != cov.WithUsage || gridN != normals+int64(len(anomalies)) {
		t.Fatalf("io grid counts %d, want every request (%d)", gridN, cov.WithUsage)
	}

	// The next second has a fresh budget.
	c.Set(day0.Add(time.Second))
	for i := range 10 {
		s.Observe(okReq(fmt.Sprintf("m%d", i), 2, ts))
	}
	mustSync(t, s, false)
	for _, r := range allRequests(t, s, RequestQuery{DeploymentID: 2}) {
		if r.Weight != 1 {
			t.Fatalf("new second row %s weight %d", r.ID, r.Weight)
		}
	}
}

// Regression test for GWKS-1277: across multiple seconds with trailing
// skipped normal requests, interleaved deployments, and 5-minute bucket
// boundaries, the sum of row weights for each deployment and bucket equals
// Coverage().Total (range_total) with no tail loss.
func TestSamplingWeightsCloseAcrossSecondsDeploymentsAndBuckets(t *testing.T) {
	c := newClock(day0)
	opts := testOpts(c)
	opts.RowsPerSecond = 5
	s, _ := openTest(t, opts)

	bucket0 := floorBucket(ms(day0) - 10*60_000)
	bucket1 := bucket0 + bucketMS
	counts := map[uint]int64{}

	// 4 seconds of interleaved traffic over two deployments and two buckets,
	// deliberately choosing counts that leave non-zero skipped remainders at
	// the end of every second.
	for sec := range 4 {
		c.Set(day0.Add(time.Duration(sec) * time.Second))
		ts := bucket0 + int64(sec)*1000
		if sec >= 2 {
			ts = bucket1 + int64(sec)*1000
		}
		for i := range 53 {
			dep := uint(1)
			if i%3 == 0 {
				dep = 2
			}
			s.Observe(okReq(fmt.Sprintf("s%d-r%d", sec, i), dep, ts+int64(i)))
			counts[dep]++
		}
		// Ensure second-end rollover happens inside the writer before the next
		// second's records arrive, plus a final flush on the last second.
		if sec == 1 || sec == 3 {
			mustSync(t, s, false)
		}
	}

	var totalRows uint64
	for _, dep := range []uint{1, 2} {
		rows := allRequests(t, s, RequestQuery{DeploymentID: dep, Limit: MaxRequestLimit})
		totalRows += uint64(len(rows))
		var weightSum int64
		for _, r := range rows {
			weightSum += int64(r.Weight)
		}
		cov, err := s.Coverage(context.Background(), dep, 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		if cov.Total != counts[dep] {
			t.Fatalf("dep %d coverage.Total = %d, want %d", dep, cov.Total, counts[dep])
		}
		if weightSum != cov.Total {
			t.Fatalf("dep %d sum(weight) = %d, want range_total %d", dep, weightSum, cov.Total)
		}
		// Check each 5-minute bucket closes individually as well.
		for _, b := range []int64{bucket0, bucket1} {
			bRows := allRequests(t, s, RequestQuery{DeploymentID: dep, FromMS: b, ToMS: b + bucketMS - 1, Limit: MaxRequestLimit})
			var bSum int64
			for _, r := range bRows {
				bSum += int64(r.Weight)
			}
			bCov, err := s.Coverage(context.Background(), dep, b, b+bucketMS-1)
			if err != nil {
				t.Fatal(err)
			}
			if bSum != bCov.Total {
				t.Fatalf("dep %d bucket %d sum(weight) = %d, want %d", dep, b, bSum, bCov.Total)
			}
		}
	}
	st := s.Stats()
	if st.RowsWritten != totalRows || st.RowsWritten+st.SampledAway != st.Observed {
		t.Fatalf("stats closure broken: %+v (totalRows=%d)", st, totalRows)
	}
}

// Verifies that anomaly rows keep Weight==1 (never mutated by foldTail) and
// that a mid-second Sync followed by additional skipped normal records in the
// same second + Close still drains pending tails with exact weight closure.
func TestSamplingAnomaliesUntouchedAndMidSecondSyncCloseClosure(t *testing.T) {
	c := newClock(day0)
	opts := testOpts(c)
	opts.RowsPerSecond = 2
	s, path := openTest(t, opts)
	ts := ms(day0) - 60_000

	// Fill budget (2 rows) with anomalies only so lastNormal has no entry yet,
	// then send 1 skipped normal -> mid-second Sync must emit it as its own
	// normal row rather than folding into an anomaly.
	a1 := okReq("anom-500", 1, ts)
	a1.Status = 500
	a2 := okReq("anom-closed", 1, ts+1)
	a2.Outcome = uxrecord.OutcomeClientClosed
	s.Observe(a1)
	s.Observe(a2)
	s.Observe(okReq("norm-1", 1, ts+2))
	mustSync(t, s, false)

	// Same second (clock unchanged), after Sync cleared w.rows & lastNormal:
	// send 3 more normal records (stride=2 -> 1st held, 2nd emitted weight=2,
	// 3rd held), then Sync again -> 3rd folds into 2nd (weight=3).
	s.Observe(okReq("norm-2", 1, ts+3))
	s.Observe(okReq("norm-3", 1, ts+4))
	s.Observe(okReq("norm-4", 1, ts+5))
	mustSync(t, s, false)

	// Still same second, lastNormal is empty again: send 1 normal record
	// (stride=2 -> held in pending) and Close() directly (no explicit Sync).
	s.Observe(okReq("norm-5", 1, ts+6))
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	st := s.Stats()
	if st.Observed != 7 || st.RowsWritten+st.SampledAway != st.Observed {
		t.Fatalf("stats after Close = %+v, want Observed=7 and RowsWritten+SampledAway==Observed", st)
	}

	// Re-open the database to verify persisted rows and exact closure.
	reopened, err := Open(path, opts)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer reopened.Close()
	rows := allRequests(t, reopened, RequestQuery{DeploymentID: 1, Limit: MaxRequestLimit})
	var weightSum int64
	for _, r := range rows {
		if (r.ID == "anom-500" || r.ID == "anom-closed") && r.Weight != 1 {
			t.Fatalf("anomaly %s weight = %d, want 1", r.ID, r.Weight)
		}
		weightSum += int64(r.Weight)
	}
	cov, err := reopened.Coverage(context.Background(), 1, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if cov.Total != 7 || weightSum != cov.Total {
		t.Fatalf("reopened sum(weight)=%d range_total=%d, want both 7", weightSum, cov.Total)
	}
}
