package uxstore

import "gpuworks.ai/gpuworks/internal/server/uxrecord"

// keepSlowMS: over the row budget, a request whose first output took at
// least this long is always kept.
const keepSlowMS int32 = 10000

// waitMS is how long the user waited for the first output: the first token
// of any kind, or, when the record has none (a non-streamed reply, or a
// stream that produced no token), the end of the reply. Unknown when neither
// was observed.
func waitMS(r *uxrecord.Request) int32 {
	if ft := r.FirstTokenMS(); ft >= 0 {
		return ft
	}
	return r.EndMS
}

// anomalous is the sampler's rule for a record kept over the row budget: a
// non-2xx status, an outcome other than OK, a reply cut at the length limit,
// or a wait for the first output of at least slowMS.
func anomalous(r *uxrecord.Request, slowMS int32) bool {
	if r.Status < 200 || r.Status >= 300 || r.Outcome != uxrecord.OutcomeOK || r.FinishReason == "length" {
		return true
	}
	w := waitMS(r)
	return w >= 0 && w >= slowMS
}

// pendingSample holds one skipped normal record and the count of consecutive
// skipped normal records it stands for within its (5-minute bucket, deployment)
// until either a full stride completes or drain emits the tail.
type pendingSample struct {
	req   uxrecord.Request
	count int32
}

// sampler decides which records get a request-log row. The rule, per
// wall-clock second of the writer's clock (all state resets each second):
//
//  1. The first budget records of the second are kept, Weight 1.
//  2. Past the budget, an anomalous record (see anomalous, keepSlowMS) is
//     always kept, Weight 1.
//  3. Past the budget, normal records are kept one in stride per (5-minute
//     bucket, deployment), Weight stride. The stride starts at 2 and doubles
//     every time another budget rows have been kept at the current stride.
//  4. Any trailing skipped normal records left when the second rolls over or
//     when the writer flushes are drained as one representative row per
//     (bucket, deployment) carrying the exact skipped count as Weight.
//
// Thus the kept rows' weights add up to the exact count of records seen per
// deployment and 5-minute bucket (matching cnt_), while the rows a second
// costs still grow with the logarithm of traffic:
// budget * (1 + log2(normal/budget)) plus anomalies and at most one tail row
// per active deployment.
type sampler struct {
	budget int

	started   bool
	second    int64 // the second the state below belongs to
	kept      int   // records kept in the budget phase (rule 1)
	stride    int32 // current stride of rule 3
	strideRow int   // rows kept at the current stride
	pending   map[cntKey]pendingSample
}

// observe processes one record, emitting zero or more kept rows via emit (and
// folding or emitting drained tail rows on a second rollover), and returns
// how many records were discarded (sampled away) by this step. fold, when
// non-nil, adds a drained tail's count to the batch's last normal row for
// that (bucket, deployment) and reports whether such a row existed.
func (s *sampler) observe(r uxrecord.Request, key cntKey, unixSecond int64, fold func(cntKey, int32) bool, emit func(uxrecord.Request)) uint64 {
	var dropped uint64
	if !s.started || unixSecond != s.second {
		dropped += s.drain(fold, emit)
		s.started = true
		s.second = unixSecond
		s.kept = 0
		s.stride = 2
		s.strideRow = 0
	}
	if s.kept < s.budget {
		s.kept++
		r.Weight = 1
		emit(r)
		return dropped
	}
	if anomalous(&r, keepSlowMS) {
		r.Weight = 1
		emit(r)
		return dropped
	}
	if s.pending == nil {
		s.pending = map[cntKey]pendingSample{}
	}
	p := s.pending[key]
	p.count++
	if p.count < s.stride {
		if p.count == 1 {
			p.req = r
			s.pending[key] = p
			return dropped
		}
		s.pending[key] = p
		return dropped + 1
	}
	if p.count > 1 {
		dropped++
	}
	delete(s.pending, key)
	r.Weight = p.count
	emit(r)
	s.strideRow++
	if s.strideRow >= s.budget && s.stride < 1<<30 {
		s.stride *= 2
		s.strideRow = 0
	}
	return dropped
}

// drain flushes every pending tail sample without resetting the current
// second's budget or stride. When fold succeeds for a key, the skipped count
// is added to an already-kept normal row in the current batch (contributing 1
// more sampled-away record for the held representative); otherwise the held
// representative is emitted as a row carrying its exact skipped count.
func (s *sampler) drain(fold func(cntKey, int32) bool, emit func(uxrecord.Request)) uint64 {
	if len(s.pending) == 0 {
		return 0
	}
	var dropped uint64
	for k, p := range s.pending {
		delete(s.pending, k)
		if fold != nil && fold(k, p.count) {
			dropped++
			continue
		}
		p.req.Weight = p.count
		emit(p.req)
	}
	return dropped
}
