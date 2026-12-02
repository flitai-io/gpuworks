package burn

import (
	"math"
	"regexp"
	"strconv"
	"strings"
)

// The parser reads the output of wilicc/gpu-burn as printed by
// gpu_burn-drv.cpp at commit 0d19c94dcb2e9b6858b7586a4c327674cd67113b (the
// commit the Dockerfile builds). The shapes it relies on, from that source:
//
//   - listenClients prints a progress line, rewritten in place with '\r':
//     "\r%.1f%%  proc'd: " then per GPU "%d (%.0f Gflop/s) " joined by "- ",
//     "  errors: " then per GPU "%d " plus " (WARNING!)" when the count is
//     non-zero or " (DIED!)" when the worker died (proc'd is then -1),
//     "  temps: " then per GPU "%d C " or "-- ".
//   - Every 10 % it prints "\n\tSummary at:   <date>" and resets the error
//     counts, so the errors on a progress line are those since the last
//     summary; the run's total is the sum over the periods.
//   - At the end: "\nTested %d GPUs:\n" then "\tGPU %d: OK|FAULTY" per GPU.
//     main returns 0 whatever this report says, which is why the wrapper
//     decides pass or fail from the output (upstream issue #12).
//   - A GPU is marked FAULTY only from the error counts it printed, so an
//     error count on a progress line is itself a failure here (upstream
//     issue #67 lost errors seen after the last summary).
//   - Error counts are C ints and have been seen negative after overflow
//     (issue #12), so any non-zero count is an error.
var (
	progressLine = regexp.MustCompile(`^\s*([0-9]+(?:\.[0-9]+)?)%\s+proc'd:(.*?)\s+errors:(.*?)\s+temps:(.*)$`)
	procdItem    = regexp.MustCompile(`(-?[0-9]+) \(([0-9]+(?:\.[0-9]+)?) Gflop/s\)`)
	errorsItem   = regexp.MustCompile(`(-?[0-9]+)\s*(?:\((WARNING|DIED)!\))?`)
	tempsItem    = regexp.MustCompile(`([0-9]+) C|--`)
	summaryLine  = regexp.MustCompile(`^\s*Summary at:`)
	testedLine   = regexp.MustCompile(`^\s*Tested ([0-9]+) GPUs:\s*$`)
	verdictLine  = regexp.MustCompile(`^\s*GPU ([0-9]+): (OK|FAULTY)\s*$`)
	problemLine  = regexp.MustCompile(`(?i)(couldn't|could not|failure|error|no clients are alive|no cuda devices|terminate called|what\(\))`)
)

// maxProblems bounds the error lines kept for the record.
const maxProblems = 5

type gpuBurnParser struct {
	gpus     map[int]*gpuState
	tested   *int
	inReport bool
	problems []string
}

type gpuState struct {
	report GPUReport
	// periodErrors is the count since the last summary; errors already
	// summed are in report.Errors.
	periodErrors int64
	gflopsSum    float64
	gflopsN      int
}

func newGPUBurnParser() *gpuBurnParser {
	return &gpuBurnParser{gpus: map[int]*gpuState{}}
}

func (p *gpuBurnParser) gpu(i int) *gpuState {
	g, ok := p.gpus[i]
	if !ok {
		g = &gpuState{report: GPUReport{Index: i}}
		p.gpus[i] = g
	}
	return g
}

// Line reads one line (the caller splits at '\n' and '\r').
func (p *gpuBurnParser) Line(line string) {
	switch {
	case p.progress(line):
	case summaryLine.MatchString(line):
		for _, g := range p.gpus {
			g.report.Errors += abs(g.periodErrors)
			g.periodErrors = 0
		}
	case testedLine.MatchString(line):
		n, _ := strconv.Atoi(testedLine.FindStringSubmatch(line)[1])
		p.tested = &n
		p.inReport = true
	case p.inReport && verdictLine.MatchString(line):
		m := verdictLine.FindStringSubmatch(line)
		i, _ := strconv.Atoi(m[1])
		p.gpu(i).report.Verdict = m[2]
	default:
		if problemLine.MatchString(line) {
			p.problem(line)
		}
	}
}

func (p *gpuBurnParser) problem(line string) {
	if len(p.problems) < maxProblems {
		p.problems = append(p.problems, strings.TrimSpace(line))
	}
}

// progress reads a progress line; a line whose three per-GPU lists do not
// agree in length is not taken as one.
func (p *gpuBurnParser) progress(line string) bool {
	m := progressLine.FindStringSubmatch(line)
	if m == nil {
		return false
	}
	procd := procdItem.FindAllStringSubmatch(m[2], -1)
	errs := errorsItem.FindAllStringSubmatch(m[3], -1)
	temps := tempsItem.FindAllStringSubmatch(m[4], -1)
	if len(procd) == 0 || len(procd) != len(errs) || len(procd) != len(temps) {
		return false
	}
	// A worker's error goes to stderr unbuffered and can land on the end of
	// the progress line it interrupted.
	if tail := m[4]; problemLine.MatchString(tail) {
		p.problem(tail[problemLine.FindStringIndex(tail)[0]:])
	}
	for i := range procd {
		g := p.gpu(i)
		done, err := strconv.ParseInt(procd[i][1], 10, 64)
		if err != nil {
			continue
		}
		if done < 0 || errs[i][2] == "DIED" {
			g.report.Died = true
		} else {
			g.report.Iterations = done
		}
		if gf, err := strconv.ParseFloat(procd[i][2], 64); err == nil && gf > 0 {
			g.report.GflopsPeak = math.Max(g.report.GflopsPeak, gf)
			g.gflopsSum += gf
			g.gflopsN++
		}
		if n, err := strconv.ParseInt(errs[i][1], 10, 64); err == nil {
			g.periodErrors = n
		}
		if temps[i][1] != "" {
			t, _ := strconv.Atoi(temps[i][1])
			if g.report.PeakTempC == nil || t > *g.report.PeakTempC {
				g.report.PeakTempC = &t
			}
		}
	}
	return true
}

// Report is the output read so far, the GPUs in index order.
func (p *gpuBurnParser) Report() BurnReport {
	r := BurnReport{Tested: p.tested, Problems: p.problems}
	maxIndex := -1
	for i := range p.gpus {
		maxIndex = max(maxIndex, i)
	}
	for i := 0; i <= maxIndex; i++ {
		g, ok := p.gpus[i]
		if !ok {
			continue
		}
		rep := g.report
		rep.Errors += abs(g.periodErrors)
		if g.gflopsN > 0 {
			rep.GflopsMean = math.Round(g.gflopsSum/float64(g.gflopsN)*10) / 10
		}
		r.GPUs = append(r.GPUs, rep)
	}
	return r
}

func abs(n int64) int64 {
	if n < 0 {
		return -n
	}
	return n
}
