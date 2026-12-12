package monitorapi

import (
	"context"
	"encoding/json"
	"math"
	"sort"
	"strconv"
	"time"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/monitor"
	"gpuworks.ai/gpuworks/internal/server/routingrules"
	"gpuworks.ai/gpuworks/internal/server/tsdb"
)

// RoutedTotalMetric is the gateway's counter of the requests it routed to
// each instance (labels deployment, instance): the routing views' share.
const RoutedTotalMetric = "gpuworks_proxy_routed_total"

// routingShareWindow is the span of a replica's current share.
const routingShareWindow = 5 * time.Minute

// routingEventLimit bounds the routing changes a view lists.
const routingEventLimit = 20

// RoutingEventRef is one routing change of a deployment's replica, as the
// timeline stores it.
type RoutingEventRef struct {
	InstanceUUID string
	Code         string
	Data         string
	CreatedAtMS  int64
}

// Routing is what the serving gateway does with a deployment's replicas
// (dto.RoutingObservation), and whether the routing rules apply to it; the
// observation is nil when they do not. The deployment page's routing tab
// and the service page both read it, so the two never tell it apart.
func (s *Service) Routing(ctx context.Context, id uint, rng time.Duration) (*dto.RoutingObservation, bool, error) {
	read, _ := s.readMetrics(ctx)
	inv, err := read.deps.Inventory(ctx)
	if err != nil {
		return nil, false, err
	}
	if _, ok := findDeployment(inv.Deployments, id); !ok {
		return nil, false, read.deps.NotFound
	}
	var instances []monitor.InstanceRef
	for _, inst := range inv.Instances {
		if inst.DeploymentID == id {
			instances = append(instances, inst)
		}
	}
	return read.routingObservation(ctx, id, instances, nodeNameIndex(inv.Nodes), read.deps.now(), rng)
}

// routingObservation builds a deployment's routing observation; nil and
// false when the routing rules do not apply to it.
func (s *Service) routingObservation(ctx context.Context, id uint, instances []monitor.InstanceRef, nodeNames map[string]string, now time.Time, rng time.Duration) (*dto.RoutingObservation, bool, error) {
	if s.deps.Routing == nil {
		return nil, false, nil
	}
	views, applicable := s.deps.Routing(id)
	if !applicable {
		return nil, false, nil
	}
	out := &dto.RoutingObservation{Replicas: []dto.RoutingReplica{}, Share: []dto.MonitorSeries{}, Events: []dto.RoutingEvent{}}
	var recent map[string]float64
	if s.deps.TSDB != nil {
		step := max(time.Minute, rng/60)
		series, err := s.deps.TSDB.QueryRange(RoutedTotalMetric, map[string]string{"deployment": strconv.FormatUint(uint64(id), 10)},
			now.Add(-rng-step).UnixMilli(), now.UnixMilli(), step.Milliseconds())
		if err != nil {
			return nil, true, err
		}
		out.Share, recent = routingShare(series, now.Add(-routingShareWindow).UnixMilli())
	}
	where := make(map[string]monitor.InstanceRef, len(instances))
	for _, inst := range instances {
		where[inst.UUID] = inst
	}
	for _, v := range views {
		inst := where[v.InstanceUUID]
		row := routingReplicaDTO(v, nodeNames[inst.NodeUUID], inst.GPUIndexes)
		if share, ok := recent[v.InstanceUUID]; ok {
			row.SharePct = &share
		} else if recent != nil {
			zero := 0.0
			row.SharePct = &zero
		}
		out.Replicas = append(out.Replicas, row)
	}
	if s.deps.RoutingEvents != nil {
		refs, err := s.deps.RoutingEvents(id, routingEventLimit)
		if err != nil {
			return nil, true, err
		}
		for _, ref := range refs {
			ev := dto.RoutingEvent{TimeMS: ref.CreatedAtMS, InstanceUUID: ref.InstanceUUID, Code: ref.Code}
			if ref.Data != "" {
				// The timeline stores the params as JSON of the code's own
				// names (routingrules.EventCodes); one that does not read
				// leaves them empty.
				_ = json.Unmarshal([]byte(ref.Data), &ev.Params)
			}
			out.Events = append(out.Events, ev)
		}
	}
	return out, true, nil
}

// RoutingReplicas is the serving gateway's word on each replica of a
// deployment the routing rules apply to, without where it runs, shares or
// events: what the routing use cases measure by. ok is false when the rules
// do not apply.
func (s *Service) RoutingReplicas(id uint) ([]dto.RoutingReplica, bool) {
	if s.deps.Routing == nil {
		return nil, false
	}
	views, applicable := s.deps.Routing(id)
	if !applicable {
		return nil, false
	}
	out := make([]dto.RoutingReplica, 0, len(views))
	for _, v := range views {
		out = append(out, routingReplicaDTO(v, "", nil))
	}
	return out, true
}

// routingReplicaDTO is one replica of the gateway's view on the wire.
func routingReplicaDTO(v routingrules.ReplicaView, nodeName string, gpus []int) dto.RoutingReplica {
	row := dto.RoutingReplica{InstanceUUID: v.InstanceUUID, NodeName: nodeName, GPUIndexes: append([]int{}, gpus...),
		State: string(v.State), Inflight: v.Inflight, RunSlots: v.RunSlots, Cap: v.Cap, Load: v.Load,
		SlowStartRemainingSeconds: v.SlowStartRemainingSeconds, TTFTSamples: v.TTFTSamples, KeepPercent: v.KeepPercent}
	control := routingrules.ControlOf(v.Paused, v.Limit)
	row.Control = dto.RoutingControl{Mode: string(control.Mode), Limit: control.Limit}
	if v.TTFTSamples > 0 {
		ttft := v.TTFTMs
		row.TTFTMs = &ttft
	}
	if v.TTFTRatio > 0 {
		ratio := v.TTFTRatio
		row.TTFTRatio = &ratio
	}
	return row
}

// routingShare turns each instance's cumulative routed count into its
// share of the deployment's routed requests per bucket, in percent, and its
// share since recentFromMS (nil when nothing was routed then). A counter
// that goes down restarted: what it reads after is all new.
func routingShare(series []tsdb.Series, recentFromMS int64) ([]dto.MonitorSeries, map[string]float64) {
	type bucket struct {
		total float64
		by    map[string]float64
	}
	buckets := map[int64]*bucket{}
	recent := map[string]float64{}
	recentTotal := 0.0
	for _, s := range series {
		instance := s.Labels["instance"]
		for i := 1; i < len(s.Points); i++ {
			prev, cur := s.Points[i-1], s.Points[i]
			delta := cur.Value - prev.Value
			if delta < 0 {
				delta = cur.Value
			}
			if delta <= 0 {
				continue
			}
			b := buckets[cur.TimeMS]
			if b == nil {
				b = &bucket{by: map[string]float64{}}
				buckets[cur.TimeMS] = b
			}
			b.total += delta
			b.by[instance] += delta
			if cur.TimeMS > recentFromMS {
				recent[instance] += delta
				recentTotal += delta
			}
		}
	}
	times := make([]int64, 0, len(buckets))
	for t := range buckets {
		times = append(times, t)
	}
	sort.Slice(times, func(i, j int) bool { return times[i] < times[j] })
	byInstance := map[string][]dto.Point{}
	var instances []string
	for _, t := range times {
		b := buckets[t]
		for instance, n := range b.by {
			if _, ok := byInstance[instance]; !ok {
				instances = append(instances, instance)
			}
			byInstance[instance] = append(byInstance[instance], dto.Point{float64(t), round1(n / b.total * 100)})
		}
	}
	sort.Strings(instances)
	out := make([]dto.MonitorSeries, 0, len(instances))
	for _, instance := range instances {
		out = append(out, dto.MonitorSeries{Labels: map[string]string{"instance": instance}, Points: byInstance[instance]})
	}
	if recentTotal == 0 {
		return out, nil
	}
	for instance, n := range recent {
		recent[instance] = math.Round(n/recentTotal*1000) / 10
	}
	return out, recent
}
