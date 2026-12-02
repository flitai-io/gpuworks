package burn

import (
	"strconv"

	"gpuworks.ai/gpuworks/apps/acceptance/internal/kit"
	"gpuworks.ai/gpuworks/apps/internal/runkit"
)

// resultFile is the run's result file for the platform, per GPU by its
// host index: a burn check (its faulty results held to at most 0, mean
// Gflop/s as a further metric, the problem's reason code when it did not
// pass) and a temperature check (the peak, held to maxTempC when set);
// as the headline, how many GPUs passed.
func resultFile(lookup func(string) (string, bool), gpus []GPUResult, status kit.Status, maxTempC int) runkit.Result {
	out := runkit.Result{Verdict: runkit.VerdictPass}
	if status != kit.StatusPassed {
		out.Verdict = runkit.VerdictFail
	}
	passed := 0
	for _, g := range gpus {
		host := runkit.HostGPUIndex(lookup, g.Index)
		c := runkit.Check{ID: "burn", Status: runkit.CheckPass, Entity: runkit.GPU(host),
			Title:   &runkit.Text{EN: "Burn-in", ZH: "烤机"},
			Metrics: []runkit.Metric{{Name: "errors", Value: float64(g.Errors)}},
			Params:  map[string]string{"max": "0"}}
		if g.GflopsMean != nil {
			c.Metrics = append(c.Metrics, runkit.Metric{Name: "gflops_mean", Value: *g.GflopsMean, Unit: "Gflop/s"})
		}
		if g.Passed {
			passed++
		} else if code := problemCode(g); code != reasonGPUTooHot {
			c.Status, c.Code = runkit.CheckFail, code
		}
		out.Checks = append(out.Checks, c)
		if g.PeakTempC != nil {
			tc := runkit.Check{ID: "burn_temperature", Status: runkit.CheckPass, Entity: runkit.GPU(host),
				Title:   &runkit.Text{EN: "Peak temperature", ZH: "最高温度"},
				Metrics: []runkit.Metric{{Name: "peak_temperature", Value: float64(*g.PeakTempC), Unit: "C"}}}
			if maxTempC > 0 {
				tc.Params = map[string]string{"max": strconv.Itoa(maxTempC)}
				if *g.PeakTempC > maxTempC {
					tc.Status, tc.Code = runkit.CheckFail, reasonGPUTooHot
				}
			}
			out.Checks = append(out.Checks, tc)
		}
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
	case g.Iterations <= 0:
		return reasonGPUNoWork
	}
	return reasonGPUTooHot
}
