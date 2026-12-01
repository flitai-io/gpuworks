package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/apps/internal/runkit"
)

// Fixtures under testdata/. The issueNN files are gpu-burn output copied
// verbatim from the bodies of upstream issues at
// https://github.com/wilicc/gpu-burn/issues/NN (cut to the output; in
// issue67 the progress lines and the final report are two blocks of the
// same issue, joined). Pasted into an issue, the '\r' that separates
// progress rewrites became '\n'; parseFixture also feeds each file with
// the progress lines joined by '\r', the way the tool writes them.
// source-derived-one-gpu-died.txt is written from the printf calls of
// gpu_burn-drv.cpp at the pinned commit (no real sample of a dying worker
// was available); garbage.txt is not gpu-burn output at all.
func parseFixture(t *testing.T, name string, carriageReturns bool) BurnReport {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	if carriageReturns {
		text = strings.ReplaceAll(text, " \n", " \r")
	}
	p := newGPUBurnParser()
	w := runkit.NewLineWriter(p.Line)
	// Feed in odd-sized pieces: a line may arrive in several writes.
	for i := 0; i < len(text); i += 7 {
		_, _ = w.Write([]byte(text[i:min(i+7, len(text))]))
	}
	_ = w.Close()
	return p.Report()
}

func devicesN(n int) []runkit.Device {
	out := make([]runkit.Device, n)
	for i := range out {
		out[i] = runkit.Device{Index: i, Name: "GPU model", UUID: "GPU-x"}
	}
	return out
}

func TestParseRealOutputs(t *testing.T) {
	cases := []struct {
		fixture    string
		devices    int
		exitCode   int
		status     runkit.Status
		reason     string
		tested     int // -1: no final report
		failed     []int
		errors     map[int]int64
		peakTemp   map[int]int
		iterations map[int]int64
	}{
		{
			fixture: "issue96-two-gpus-ok.txt", devices: 2, status: runkit.StatusPassed, tested: 2,
			peakTemp: map[int]int{0: 71, 1: 68}, iterations: map[int]int64{0: 567, 1: 486},
		},
		{
			fixture: "issue12-sixteen-faulty.txt", devices: 16, status: runkit.StatusFailed, reason: reasonGPUFaulty, tested: 16,
			// GPU 0 had no error on the progress line yet the tool called
			// every GPU FAULTY; GPU 1 shows the negative (overflowed) count.
			failed: []int{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15},
			errors: map[int]int64{0: 0, 1: 524288000, 5: 0},
		},
		{
			fixture: "issue67-errors-after-last-summary.txt", devices: 3, status: runkit.StatusFailed, reason: reasonGPUErrors, tested: 3,
			// gpu-burn said OK for every GPU; GPU 0 counted an error.
			failed: []int{0}, errors: map[int]int64{0: 1, 1: 0, 2: 0},
		},
		{
			// gpu-burn said OK for every GPU, but none did any work.
			fixture: "issue123-init-failed-no-work.txt", devices: 8, status: runkit.StatusFailed, reason: reasonGPUNoWork, tested: 8,
			failed: []int{0, 1, 2, 3, 4, 5, 6, 7},
		},
		{
			fixture: "issue124-a500-no-report.txt", devices: 1, status: runkit.StatusFailed, reason: runkit.ReasonOutputIncomplete, tested: -1,
			failed: []int{0}, iterations: map[int]int64{0: 30}, peakTemp: map[int]int{0: 53},
		},
		{
			fixture: "issue124-a2000-no-progress.txt", devices: 1, status: runkit.StatusFailed, reason: reasonGPUNoWork, tested: 1,
			failed: []int{0},
		},
		{
			fixture: "issue96-cut-before-report.txt", devices: 2, status: runkit.StatusFailed, reason: runkit.ReasonOutputIncomplete, tested: -1,
			failed: []int{0, 1},
		},
		{
			fixture: "source-derived-one-gpu-died.txt", devices: 2, status: runkit.StatusFailed, reason: reasonGPUDied, tested: 2,
			failed: []int{1}, iterations: map[int]int64{0: 3372, 1: 281},
		},
		{
			fixture: "garbage.txt", devices: 1, status: runkit.StatusFailed, reason: runkit.ReasonOutputIncomplete, tested: -1,
			failed: []int{0},
		},
		{
			// A clean report does not save a run whose tool exited non-zero.
			fixture: "issue96-two-gpus-ok.txt", devices: 2, exitCode: 123, status: runkit.StatusFailed, reason: runkit.ReasonToolExit, tested: 2,
		},
	}
	for _, tc := range cases {
		for _, cr := range []bool{false, true} {
			name := tc.fixture
			if cr {
				name += "/carriage-returns"
			}
			t.Run(name, func(t *testing.T) {
				rep := parseFixture(t, tc.fixture, cr)
				if tc.tested < 0 {
					if rep.Tested != nil {
						t.Fatalf("Tested = %d, want no final report", *rep.Tested)
					}
				} else if rep.Tested == nil || *rep.Tested != tc.tested {
					t.Fatalf("Tested = %v, want %d", rep.Tested, tc.tested)
				}
				gpus, status, reason, msg := judge(devicesN(tc.devices), rep, tc.exitCode)
				if status != tc.status || reason != tc.reason {
					t.Fatalf("judge = %s %s (%s), want %s %s", status, reason, msg, tc.status, tc.reason)
				}
				if len(gpus) != tc.devices {
					t.Fatalf("%d GPUs in the record, want %d", len(gpus), tc.devices)
				}
				if tc.exitCode == 0 {
					var failed []int
					for _, g := range gpus {
						if !g.Passed {
							failed = append(failed, g.Index)
							if g.Problem == "" {
								t.Errorf("GPU %d failed without a problem", g.Index)
							}
						}
					}
					if !equalInts(failed, tc.failed) {
						t.Fatalf("failed GPUs = %v, want %v", failed, tc.failed)
					}
				}
				for i, want := range tc.errors {
					if gpus[i].Errors != want {
						t.Errorf("GPU %d errors = %d, want %d", i, gpus[i].Errors, want)
					}
				}
				for i, want := range tc.peakTemp {
					if gpus[i].PeakTempC == nil || *gpus[i].PeakTempC != want {
						t.Errorf("GPU %d peak temp = %v, want %d", i, gpus[i].PeakTempC, want)
					}
				}
				for i, want := range tc.iterations {
					if gpus[i].Iterations != want {
						t.Errorf("GPU %d iterations = %d, want %d", i, gpus[i].Iterations, want)
					}
				}
			})
		}
	}
}

func TestParseSumsErrorsAcrossSummaries(t *testing.T) {
	p := newGPUBurnParser()
	for _, l := range []string{
		"10.0%  proc'd: 10 (100 Gflop/s)   errors: 2  (WARNING!)  temps: 40 C ",
		"\tSummary at:   Mon Jan 15 07:36:03 AM CET 2024",
		"20.0%  proc'd: 20 (100 Gflop/s)   errors: 0   temps: 41 C ",
		"30.0%  proc'd: 30 (100 Gflop/s)   errors: 3  (WARNING!)  temps: 42 C ",
	} {
		p.Line(l)
	}
	rep := p.Report()
	if got := rep.GPUs[0].Errors; got != 5 {
		t.Fatalf("errors = %d, want 2 + 3", got)
	}
}

func TestParseKeepsWorkerErrors(t *testing.T) {
	rep := parseFixture(t, "source-derived-one-gpu-died.txt", false)
	if len(rep.Problems) == 0 || !strings.HasPrefix(rep.Problems[0], "Failure during compute") {
		t.Fatalf("problems = %q", rep.Problems)
	}
	rep = parseFixture(t, "issue123-init-failed-no-work.txt", false)
	if len(rep.Problems) == 0 || !strings.Contains(rep.Problems[0], "CUDA_ERROR_UNKNOWN") {
		t.Fatalf("problems = %q", rep.Problems)
	}
}

func TestJudgeFlagsGPUsMissingFromTheReport(t *testing.T) {
	// Three GPUs visible, the tool's report covers two.
	rep := parseFixture(t, "issue96-two-gpus-ok.txt", false)
	gpus, status, reason, _ := judge(devicesN(3), rep, 0)
	if status != runkit.StatusFailed || reason != reasonGPUNotTested || gpus[2].Passed {
		t.Fatalf("judge = %s %s, GPU 2 passed %v", status, reason, gpus[2].Passed)
	}
}

func equalInts(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
