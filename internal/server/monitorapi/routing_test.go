package monitorapi

import (
	"context"
	"errors"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/monitor"
	"gpuworks.ai/gpuworks/internal/server/routingrules"
	"gpuworks.ai/gpuworks/internal/server/tsdb"
)

func TestRoutingShareIsEachInstancesPartOfEachBucket(t *testing.T) {
	at := func(minute int) int64 { return baseTime.Add(time.Duration(minute) * time.Minute).UnixMilli() }
	series := []tsdb.Series{
		{Labels: map[string]string{"instance": "a"}, Points: []tsdb.Point{{TimeMS: at(0), Value: 100}, {TimeMS: at(1), Value: 130}, {TimeMS: at(2), Value: 160}}},
		// b's counter restarted between minute 1 and 2: it read 10 after.
		{Labels: map[string]string{"instance": "b"}, Points: []tsdb.Point{{TimeMS: at(0), Value: 50}, {TimeMS: at(1), Value: 60}, {TimeMS: at(2), Value: 10}}},
		// c was routed nothing in the range.
		{Labels: map[string]string{"instance": "c"}, Points: []tsdb.Point{{TimeMS: at(0), Value: 7}, {TimeMS: at(2), Value: 7}}},
	}
	share, recent := routingShare(series, at(1))
	if len(share) != 2 || share[0].Labels["instance"] != "a" || share[1].Labels["instance"] != "b" {
		t.Fatalf("series %+v, want a and b", share)
	}
	// Minute 1: a 30, b 10 -> 75/25. Minute 2: a 30, b 10 (restart) -> 75/25.
	for _, s := range share {
		want := map[string]float64{"a": 75, "b": 25}[s.Labels["instance"]]
		if len(s.Points) != 2 || s.Points[0][1] != want || s.Points[1][1] != want || s.Points[0][0] != float64(at(1)) {
			t.Fatalf("%s points %v, want %v at minutes 1 and 2", s.Labels["instance"], s.Points, want)
		}
	}
	if recent["a"] != 75 || recent["b"] != 25 || len(recent) != 2 {
		t.Fatalf("recent %v", recent)
	}
	if _, none := routingShare(series[2:], at(1)); none != nil {
		t.Fatalf("nothing routed: recent %v, want nil", none)
	}
}

// The observation joins the gateway's view with where each replica runs,
// its recent share (0 for one routed nothing lately, null with no samples
// at all) and the routing changes; a deployment the rules do not apply to
// has none.
func TestRoutingObservationJoinsGatewayViewShareAndEvents(t *testing.T) {
	store := newTestStore(t)
	now := baseTime.Add(10 * time.Minute)
	for i, v := range []float64{0, 40, 80} {
		writeSample(t, store, RoutedTotalMetric, map[string]string{"deployment": "7", "instance": "a", "node": "server"}, v, now.Add(time.Duration(i-2)*time.Minute))
	}
	var askedLimit int
	svc := &Service{deps: Deps{
		TSDB: store,
		Now:  func() time.Time { return now },
		Routing: func(id uint) ([]routingrules.ReplicaView, bool) {
			if id != 7 {
				return nil, false
			}
			return []routingrules.ReplicaView{
				{InstanceUUID: "a", State: routingrules.StateServing, Inflight: 3, RunSlots: 32, TTFTMs: 400, TTFTSamples: 30, TTFTRatio: 1.1},
				{InstanceUUID: "b", State: routingrules.StateLimited, Limit: 8, Cap: 8},
			}, true
		},
		RoutingEvents: func(id uint, limit int) ([]RoutingEventRef, error) {
			askedLimit = limit
			return []RoutingEventRef{{InstanceUUID: "b", Code: routingrules.EventControlChanged, Data: `{"mode":"limit","limit":8}`, CreatedAtMS: now.UnixMilli()}}, nil
		},
	}}
	instances := []monitor.InstanceRef{{UUID: "a", DeploymentID: 7, NodeUUID: "n1", GPUIndexes: []int{0}}, {UUID: "b", DeploymentID: 7, NodeUUID: "n2", GPUIndexes: []int{1, 2}}}
	obs, applicable, err := svc.routingObservation(context.Background(), 7, instances, map[string]string{"n1": "gpu-a", "n2": "gpu-b"}, now, time.Hour)
	if err != nil || !applicable || obs == nil {
		t.Fatalf("observation %+v applicable=%v err=%v", obs, applicable, err)
	}
	a, b := obs.Replicas[0], obs.Replicas[1]
	if a.NodeName != "gpu-a" || a.SharePct == nil || *a.SharePct != 100 || a.TTFTMs == nil || *a.TTFTMs != 400 || a.TTFTRatio == nil || a.Control.Mode != "normal" {
		t.Fatalf("replica a %+v", a)
	}
	if b.NodeName != "gpu-b" || len(b.GPUIndexes) != 2 || b.SharePct == nil || *b.SharePct != 0 || b.TTFTMs != nil || b.Control.Mode != "limit" || b.Control.Limit != 8 {
		t.Fatalf("replica b %+v", b)
	}
	if len(obs.Share) != 1 || obs.Share[0].Labels["instance"] != "a" {
		t.Fatalf("share %+v", obs.Share)
	}
	if askedLimit != routingEventLimit || len(obs.Events) != 1 || obs.Events[0].Params.Limit != 8 || obs.Events[0].Code != routingrules.EventControlChanged {
		t.Fatalf("events %+v (limit asked %d)", obs.Events, askedLimit)
	}
	if obs, applicable, err := svc.routingObservation(context.Background(), 8, nil, nil, now, time.Hour); obs != nil || applicable || err != nil {
		t.Fatalf("not applicable: %+v %v %v", obs, applicable, err)
	}
	failing := *svc
	failing.deps.RoutingEvents = func(uint, int) ([]RoutingEventRef, error) { return nil, errors.New("timeline down") }
	if _, _, err := failing.routingObservation(context.Background(), 7, instances, nil, now, time.Hour); err == nil {
		t.Fatal("a failed timeline read was swallowed")
	}
	// No samples at all: shares are unknown, not zero.
	empty := *svc
	empty.deps.TSDB = newTestStore(t)
	obs, _, _ = empty.routingObservation(context.Background(), 7, instances, nil, now, time.Hour)
	if obs.Replicas[0].SharePct != nil || len(obs.Share) != 0 {
		t.Fatalf("no samples: %+v", obs.Replicas[0])
	}
}
