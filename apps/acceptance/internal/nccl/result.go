package nccl

import (
	"gpuworks.ai/gpuworks/apps/acceptance/internal/kit"
	"gpuworks.ai/gpuworks/apps/internal/runkit"
)

// resultFile is the run's result file for the platform: the average bus
// bandwidth as the headline (rank 0 prints the table; another rank has
// none) and one check of the node holding the bandwidth against the job's
// least (params "min"), the sizes that came back wrong and, for nccl-nic,
// the transport NCCL used; its reason code when it did not pass.
func resultFile(m Mode, p Params, rep TestReport, status kit.Status, reason string) runkit.Result {
	out := runkit.Result{Verdict: runkit.VerdictPass}
	title := runkit.Text{EN: "Collective communication", ZH: "集合通信"}
	if m.ForceNet {
		title = runkit.Text{EN: "Collective through the NICs", ZH: "经网卡的集合通信"}
	}
	check := runkit.Check{ID: "nccl_busbw", Status: runkit.CheckPass, Entity: runkit.Node(), Title: &title,
		Params: map[string]string{"test": p.Test}}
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
	if bw := rep.AvgBusBandwidthGBs; bw != nil {
		out.Headline = &runkit.Headline{Label: runkit.Text{EN: "Avg bus bandwidth", ZH: "平均总线带宽"}, Value: *bw, Unit: "GB/s"}
		check.Metrics = append(check.Metrics, runkit.Metric{Name: "avg_busbw", Value: *bw, Unit: "GB/s"})
	}
	check.Metrics = append(check.Metrics, runkit.Metric{Name: "wrong", Value: float64(wrong)})
	if p.MinBusBWGBs > 0 {
		check.Params["min"] = kit.FormatNumber(p.MinBusBWGBs)
	}
	if t := transportSummary(rep.Transports); t != "" {
		check.Params["transport"] = kit.Clip(t)
	}
	out.Checks = []runkit.Check{check}
	return out
}
