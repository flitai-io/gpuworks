package obsfan

import (
	"context"
	"strconv"
	"time"
)

// GPUPercent is the newest utilization sample since a time of every card, by
// node UUID and card number; a card without one has no entry. One question
// answers for the whole fleet.
func (r *Reader) GPUPercent(ctx context.Context, since time.Time) (map[string]map[int]float64, error) {
	res, err := r.LatestMetrics(ctx, "gpuworks_gpu_utilization", nil, since.UnixMilli())
	if err != nil {
		return nil, err
	}
	out := map[string]map[int]float64{}
	for _, p := range res.Points {
		card, err := strconv.Atoi(p.Labels["gpu"])
		if err != nil {
			continue // not a card's series
		}
		node := p.Labels["node"]
		if out[node] == nil {
			out[node] = map[int]float64{}
		}
		out[node][card] = p.Value
	}
	return out, nil
}
