package obsfan

import (
	"maps"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/tsdb"
)

// The use of every card of the fleet comes with one question to each member,
// however many nodes there are.
func TestGPUPercentAnswersForTheWholeFleetAtOnce(t *testing.T) {
	c := newCluster(t)
	now := time.Now()
	write := func(member uint64, node, card string, at time.Time, v float64) {
		err := c.readers[member].Metrics.WriteBatch([]tsdb.Sample{{Metric: "gpuworks_gpu_utilization",
			Labels: map[string]string{"node": node, "gpu": card}, Value: v, TimeMS: at.UnixMilli()}})
		if err != nil {
			t.Fatal(err)
		}
	}
	write(1, "n1", "0", now.Add(-30*time.Second), 90)
	write(1, "n1", "0", now.Add(-5*time.Second), 3)
	write(1, "n1", "1", now.Add(-10*time.Minute), 50) // too old
	write(2, "n2", "7", now.Add(-5*time.Second), 80)
	got, err := c.readers[1].GPUPercent(t.Context(), now.Add(-time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]map[int]float64{"n1": {0: 3}, "n2": {7: 80}}
	if !maps.EqualFunc(got, want, func(a, b map[int]float64) bool { return maps.Equal(a, b) }) {
		t.Errorf("got %v, want %v", got, want)
	}
	if c.asked() != 2 {
		t.Errorf("%d questions, want one to each other member", c.asked())
	}
}
