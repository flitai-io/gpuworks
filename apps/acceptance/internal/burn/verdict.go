package burn

import (
	"fmt"

	"gpuworks.ai/gpuworks/apps/acceptance/internal/kit"
)

// Reason codes of a burn run besides the shared ones.
const (
	reasonGPUFaulty    = "GPU_FAULTY"
	reasonGPUErrors    = "GPU_ERRORS"
	reasonGPUDied      = "GPU_DIED"
	reasonGPUNoWork    = "GPU_NO_WORK"
	reasonGPUNotTested = "GPU_NOT_TESTED"
	reasonGPUTooHot    = "GPU_TOO_HOT"
)

// GPUResult is one device in the run record.
type GPUResult struct {
	Index int    `json:"index"`
	Name  string `json:"name,omitempty"`
	UUID  string `json:"uuid,omitempty"`
	// Passed is the wrapper's verdict: the tool tested the device, did work
	// on it, counted no error and did not call it faulty.
	Passed bool `json:"passed"`
	// ToolVerdict is gpu-burn's own final word (OK, FAULTY) or empty.
	ToolVerdict string   `json:"tool_verdict,omitempty"`
	Errors      int64    `json:"errors"`
	Died        bool     `json:"died,omitempty"`
	Iterations  int64    `json:"iterations"`
	PeakTempC   *int     `json:"peak_temp_c"`
	GflopsPeak  *float64 `json:"gflops_peak"`
	GflopsMean  *float64 `json:"gflops_mean"`
	// Problem says why the device did not pass; empty when it did.
	Problem string `json:"problem,omitempty"`
}

// judge turns what the tool printed and how it exited into per-device
// results and the run's status. The tool's exit code alone is not enough:
// gpu-burn exits 0 with FAULTY GPUs.
func judge(devices []kit.Device, rep BurnReport, exitCode int, maxTempC int) ([]GPUResult, kit.Status, string, string) {
	byIndex := map[int]GPUReport{}
	for _, g := range rep.GPUs {
		byIndex[g.Index] = g
	}
	n := len(devices)
	for _, g := range rep.GPUs {
		n = max(n, g.Index+1)
	}
	results := make([]GPUResult, 0, n)
	firstReason, firstMessage := "", ""
	failed := 0
	for i := 0; i < n; i++ {
		g, seen := byIndex[i]
		res := GPUResult{Index: i, ToolVerdict: g.Verdict, Errors: g.Errors, Died: g.Died, Iterations: g.Iterations, PeakTempC: g.PeakTempC}
		if g.GflopsPeak > 0 {
			peak, mean := g.GflopsPeak, g.GflopsMean
			res.GflopsPeak, res.GflopsMean = &peak, &mean
		}
		if i < len(devices) {
			res.Name, res.UUID = devices[i].Name, devices[i].UUID
		}
		reason, problem := "", ""
		switch {
		case g.Verdict == VerdictFaulty:
			reason, problem = reasonGPUFaulty, "gpu-burn reported the GPU FAULTY"
			if g.Errors != 0 {
				problem += fmt.Sprintf(" (%d faulty results)", g.Errors)
			}
		case g.Errors != 0:
			reason, problem = reasonGPUErrors, fmt.Sprintf("%d faulty results", g.Errors)
		case g.Died:
			reason, problem = reasonGPUDied, "the GPU's worker died"
		case !seen || g.Verdict == "":
			reason, problem = reasonGPUNotTested, "the tool gave no final verdict for this GPU"
		case g.Iterations <= 0:
			reason, problem = reasonGPUNoWork, "no work completed on this GPU"
		case maxTempC > 0 && g.PeakTempC != nil && *g.PeakTempC > maxTempC:
			reason, problem = reasonGPUTooHot, fmt.Sprintf("peak temperature %d °C is above %d °C", *g.PeakTempC, maxTempC)
		}
		res.Passed = reason == "" && g.Verdict == VerdictOK
		if reason != "" {
			res.Problem = problem
			failed++
			if firstReason == "" {
				firstReason, firstMessage = reason, fmt.Sprintf("GPU %d: %s", i, problem)
			}
		}
		results = append(results, res)
	}

	switch {
	case exitCode != 0:
		msg := fmt.Sprintf("gpu-burn exited with %d", exitCode)
		if len(rep.Problems) > 0 {
			msg += ": " + rep.Problems[0]
		}
		return results, kit.StatusFailed, kit.ReasonToolExit, msg
	case rep.Tested == nil:
		msg := "gpu-burn ended without its final report"
		if len(rep.Problems) > 0 {
			msg += ": " + rep.Problems[0]
		}
		return results, kit.StatusFailed, kit.ReasonOutputIncomplete, msg
	case failed > 0:
		if failed > 1 {
			firstMessage += fmt.Sprintf(" (%d of %d GPUs failed)", failed, len(results))
		}
		return results, kit.StatusFailed, firstReason, firstMessage
	case len(results) == 0:
		return results, kit.StatusFailed, kit.ReasonOutputIncomplete, "gpu-burn reported no GPU"
	}
	return results, kit.StatusPassed, "", fmt.Sprintf("%d GPUs passed", len(results))
}

// failedCount is the number of devices that did not pass.
func failedCount(gpus []GPUResult) int {
	n := 0
	for _, g := range gpus {
		if !g.Passed {
			n++
		}
	}
	return n
}
