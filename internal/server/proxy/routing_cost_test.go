package proxy

import (
	"bytes"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
)

func TestCostOfBodyGrowsWithTheBodyUpToTheCap(t *testing.T) {
	for _, tc := range []struct {
		bytes int64
		want  float64
	}{
		{-1, 1}, {0, 1}, {4 << 10, 1.5}, {8 << 10, 2}, {32 << 10, 5},
		{64 << 10, 9}, {10 << 20, 9},
	} {
		if got := costOfBody(tc.bytes); got != tc.want {
			t.Errorf("costOfBody(%d) = %v, want %v", tc.bytes, got, tc.want)
		}
	}
}

func TestRequestCostRidesOnTheContextIntoTheAdmission(t *testing.T) {
	plain := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	if adm := admissionFrom(plain.Context()); adm.cost != 0 || adm.weight() != 1 {
		t.Fatalf("no cost recorded: admission %+v weight %v, want 0 and one unit", adm, adm.weight())
	}
	long := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(make([]byte, 24<<10)))
	if adm := admissionFrom(withRequestCost(long).Context()); adm.cost != 4 || adm.weight() != 4 {
		t.Fatalf("24 KiB body: admission %+v, want cost 4", adm)
	}
}

func TestKVPenaltyRisesLinearlyFromEightyPercent(t *testing.T) {
	for _, tc := range []struct{ kv, want float64 }{
		{0, 0}, {0.5, 0}, {0.8, 0}, {0.9, 4}, {0.95, 6}, {1, 8}, {1.3, 8},
	} {
		if got := kvPenalty(tc.kv); math.Abs(got-tc.want) > 1e-9 {
			t.Errorf("kvPenalty(%v) = %v, want %v", tc.kv, got, tc.want)
		}
	}
}

func TestReplicaCapacityFallsBackToTheSiblingsMedian(t *testing.T) {
	unknown := []candidate{{instanceUUID: "a"}, {instanceUUID: "b"}}
	if got := replicaCapacity(unknown).of(unknown[0]); got != 1 {
		t.Fatalf("no slots stated anywhere: capacity %v, want 1", got)
	}
	mixed := []candidate{{instanceUUID: "a", slots: 16}, {instanceUUID: "b", slots: 64}, {instanceUUID: "c", slots: 32}, {instanceUUID: "d"}}
	capacity := replicaCapacity(mixed)
	for _, tc := range []struct {
		c    candidate
		want float64
	}{{mixed[0], 16}, {mixed[1], 64}, {mixed[3], 32}} {
		if got := capacity.of(tc.c); got != tc.want {
			t.Errorf("capacity(%s) = %v, want %v", tc.c.instanceUUID, got, tc.want)
		}
	}
	if mixed[0].slots != 16 || mixed[1].slots != 64 {
		t.Fatal("replicaCapacity reordered the candidates")
	}
}

// A replica launched for twice the sequences takes about twice the
// requests before it looks as loaded: concurrent leases split 2:1.
func TestLeastRequestSplitsByRunSlots(t *testing.T) {
	b := newBalancer(nil)
	b.randN = func(int) int { return 0 }
	candidates := []candidate{{instanceUUID: "big", nodeUUID: "n", slots: 32}, {instanceUUID: "small", nodeUUID: "n", slots: 16}}
	counts := map[string]int{}
	for range 48 {
		l, busy := b.pick(candidates, nil, allOnline, admission{})
		if l == nil || busy {
			t.Fatal("pick failed")
		}
		counts[l.c.instanceUUID]++
	}
	if counts["big"] != 32 || counts["small"] != 16 {
		t.Fatalf("48 concurrent leases split %v, want 32 on the 32-slot replica and 16 on the 16-slot one", counts)
	}
}

// One long-prompt request weighs as several short ones: the next request
// goes to the replica holding more, lighter requests.
func TestLeastRequestWeighsLeasesByCost(t *testing.T) {
	b := newBalancer(nil)
	candidates := []candidate{{instanceUUID: "heavy", nodeUUID: "n"}, {instanceUUID: "busy", nodeUUID: "n"}}
	b.take(candidates[0], admission{cost: costMaxUnits})
	for range 3 {
		b.take(candidates[1], admission{})
	}
	l, _ := b.pick(candidates, nil, allOnline, admission{})
	if l == nil || l.c.instanceUUID != "busy" {
		t.Fatalf("picked %v, want the replica with three one-unit requests over one with a %v-unit request", l, costMaxUnits)
	}
}

// KV usage weighs gradually: at 90% it counts as four requests, so a
// replica with three in flight is preferred, and one with five is not.
func TestLeastRequestKVPenaltyIsGradual(t *testing.T) {
	load := newEngineLoad()
	load.observe([]proto.MetricSample{{Metric: "gpuworks_infer_gpu_cache_usage_percent", Labels: map[string]string{"instance": "hot"}, Value: 90}})
	for _, tc := range []struct {
		others int
		want   string
	}{{3, "other"}, {5, "hot"}} {
		b := newBalancer(load)
		candidates := []candidate{{instanceUUID: "hot", nodeUUID: "n"}, {instanceUUID: "other", nodeUUID: "n"}}
		for range tc.others {
			b.take(candidates[1], admission{})
		}
		l, _ := b.pick(candidates, nil, allOnline, admission{})
		if l == nil || l.c.instanceUUID != tc.want {
			t.Fatalf("hot at 90%% KV against %d in flight: picked %v, want %s", tc.others, l, tc.want)
		}
	}
}

// Fractional costs given back leave nothing behind, so an idle replica
// scores as idle however many requests it served.
func TestReleasingEveryLeaseLeavesNoCost(t *testing.T) {
	b := newBalancer(nil)
	c := candidate{instanceUUID: "a", nodeUUID: "n"}
	var leases []*lease
	for i := range 1000 {
		leases = append(leases, b.take(c, admission{cost: 1 + float64(i%7)/3}))
	}
	for _, l := range leases {
		l.release(outcomeOK)
	}
	if s := b.states["a"]; s.cost != 0 || s.inflight.total != 0 {
		t.Fatalf("after releasing every lease: cost %v inflight %d, want 0", s.cost, s.inflight.total)
	}
}
