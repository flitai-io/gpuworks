package allreduce

import (
	"gpuworks.ai/gpuworks/apps/acceptance/internal/kit"
	"gpuworks.ai/gpuworks/apps/internal/runkit"
)

// resultFile is the run's result file for the platform: the average bus
// bandwidth as the headline (rank 0 prints the table; another rank has
// none) and one check of the node with the sizes that came back wrong and
// the bandwidth as metrics, its reason code when it did not pass.
func resultFile(rep TestReport, status kit.Status, reason string) runkit.Result {
	out := runkit.Result{Verdict: runkit.VerdictPass}
	check := runkit.Check{ID: "allreduce", Status: runkit.CheckPass, Entity: runkit.Node(),
		Title: &runkit.Text{EN: "Collective communication", ZH: "集合通信"}}
	if status != kit.StatusPassed {
		out.Verdict, check.Status, check.Code = runkit.VerdictFail, runkit.CheckFail, reason
	}
	wrong := int64(0)
	for _, r := range rep.Rows {
		if r.wrongTotal() > 0 {
			wrong++
		}
	}
	if rep.OutOfBounds != nil {
		wrong = max(wrong, *rep.OutOfBounds)
	}
	check.Metrics = []runkit.Metric{{Name: "wrong", Value: float64(wrong)}}
	if bw := rep.AvgBusBandwidthGBs; bw != nil {
		out.Headline = &runkit.Headline{Label: runkit.Text{EN: "Avg bus bandwidth", ZH: "平均总线带宽"}, Value: *bw, Unit: "GB/s"}
		check.Metrics = append(check.Metrics, runkit.Metric{Name: "avg_busbw", Value: *bw, Unit: "GB/s"})
	}
	out.Checks = []runkit.Check{check}
	return out
}
