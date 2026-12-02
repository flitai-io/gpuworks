package burn

import (
	"gpuworks.ai/gpuworks/apps/acceptance/internal/kit"
	"gpuworks.ai/gpuworks/apps/internal/runkit"
)

// resultFile is the run's result file for the platform: one check per GPU
// by its host index (errors, peak temperature and mean Gflop/s as
// metrics, the problem's reason code when it did not pass) and, as the
// headline, how many GPUs passed.
func resultFile(lookup func(string) (string, bool), gpus []GPUResult, status kit.Status) runkit.Result {
	out := runkit.Result{Verdict: runkit.VerdictPass}
	if status != kit.StatusPassed {
		out.Verdict = runkit.VerdictFail
	}
	passed := 0
	for _, g := range gpus {
		c := runkit.Check{ID: "burn", Status: runkit.CheckPass, Entity: runkit.GPU(runkit.HostGPUIndex(lookup, g.Index)),
			Title:   &runkit.Text{EN: "Burn-in", ZH: "烤机"},
			Metrics: []runkit.Metric{{Name: "errors", Value: float64(g.Errors)}}}
		if g.PeakTempC != nil {
			c.Metrics = append(c.Metrics, runkit.Metric{Name: "peak_temperature", Value: float64(*g.PeakTempC), Unit: "C"})
		}
		if g.GflopsMean != nil {
			c.Metrics = append(c.Metrics, runkit.Metric{Name: "gflops_mean", Value: *g.GflopsMean, Unit: "Gflop/s"})
		}
		if g.Passed {
			passed++
		} else {
			c.Status, c.Code = runkit.CheckFail, problemCode(g)
		}
		out.Checks = append(out.Checks, c)
	}
	out.Headline = &runkit.Headline{Label: runkit.Text{EN: "GPUs passed", ZH: "通过的 GPU"}, Value: float64(passed)}
	return out
}

// problemCode is the reason code of a GPU that did not pass, as judge
// words it.
func problemCode(g GPUResult) string {
	switch {
	case g.ToolVerdict == VerdictFaulty:
		return reasonGPUFaulty
	case g.Errors != 0:
		return reasonGPUErrors
	case g.Died:
		return reasonGPUDied
	case g.ToolVerdict == "":
		return reasonGPUNotTested
	}
	return reasonGPUNoWork
}
