package proxy

import (
	"context"
	"net/http"
)

// Request cost (least_request): the balancer weighs each lease by what the
// request asks of a replica rather than counting every request as one. A
// request costs one unit, plus one more for each costBytesPerUnit of its
// body, up to costMaxUnits in all. The body stands in for the prompt: it is
// known before a replica is chosen without reading the body, and a long
// prompt is what makes one request heavier than another to admit (prefill
// and the KV cache it takes). How long the answer runs needs no estimate: a
// request is counted for as long as it is in flight. The cap keeps a body
// that is large for another reason, such as base64 images, from counting as
// many requests.
//
// A replica's load is then the cost of its leases over its run slots
// (replicaCapacity), so a replica launched for twice the sequences takes
// about twice the requests before it looks as loaded.

// requestCostKey carries a request's cost on its context.
type requestCostKey struct{}

// requestCost is the cost of a request whose body is r.ContentLength bytes;
// one unit when the length is unknown.
func requestCost(r *http.Request) float64 {
	return costOfBody(r.ContentLength)
}

// costOfBody is the cost of a request with a body of n bytes.
func costOfBody(n int64) float64 {
	if n <= 0 {
		return 1
	}
	cost := 1 + float64(n)/costBytesPerUnit
	if cost > costMaxUnits {
		return costMaxUnits
	}
	return cost
}

// withRequestCost records r's cost on its context, for the admission its
// replica is chosen with (admissionFrom). Call it once the body is in hand,
// after anything that spools it has set its length.
func withRequestCost(r *http.Request) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), requestCostKey{}, requestCost(r)))
}

// requestCostFrom is the cost recorded on ctx; 0 when none was, which an
// admission counts as one unit (admission.weight).
func requestCostFrom(ctx context.Context) float64 {
	cost, _ := ctx.Value(requestCostKey{}).(float64)
	return cost
}

// kvPenalty is the load, in request units, a replica's KV cache usage adds:
// nothing below kvPenaltyFrom, rising linearly to kvPenaltyMax when the
// cache is full, so a replica near full is passed over gradually rather
// than all at once at a threshold.
func kvPenalty(kv float64) float64 {
	if kv <= kvPenaltyFrom {
		return 0
	}
	if kv >= 1 {
		return kvPenaltyMax
	}
	return kvPenaltyMax * (kv - kvPenaltyFrom) / (1 - kvPenaltyFrom)
}

// capacities is what each candidate's load is divided by (replicaCapacity).
type capacities struct {
	// fallback is the capacity of a candidate whose launch states no slots.
	fallback float64
	// known: some candidate states its run slots (fallback is their median).
	known bool
}

// replicaCapacity is what each candidate's load is divided by: its run
// slots when its launch states them, else the median of the slots the
// others state, else 1 for all (the load is then the plain cost, as when
// every replica is alike). A replica whose launch states no slots is
// assumed to be like its siblings rather than unbounded or tiny. It runs on
// every pick, so a deployment of up to 16 replicas costs no allocation.
func replicaCapacity(candidates []candidate) capacities {
	var buf [16]int
	known := buf[:0]
	for _, c := range candidates {
		if c.slots > 0 {
			known = append(known, c.slots)
		}
	}
	if len(known) == 0 {
		return capacities{fallback: 1}
	}
	return capacities{fallback: float64(medianInt(known)), known: true}
}

// of is c's capacity.
func (k capacities) of(c candidate) float64 {
	if c.slots > 0 {
		return float64(c.slots)
	}
	return k.fallback
}

// medianInt is the median of xs (the lower middle one of an even count);
// xs is reordered.
func medianInt(xs []int) int {
	for i := 1; i < len(xs); i++ {
		for j := i; j > 0 && xs[j] < xs[j-1]; j-- {
			xs[j], xs[j-1] = xs[j-1], xs[j]
		}
	}
	return xs[(len(xs)-1)/2]
}
