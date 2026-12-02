package dcgm

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"gpuworks.ai/gpuworks/apps/acceptance/internal/kit"
	"gpuworks.ai/gpuworks/apps/internal/runkit"
)

// The parser reads `dcgmi diag -r <level> -i <gpus> -j` of DCGM 4.8.0 (the
// version the job installs), as captured on real GPUs (testdata/captured-*):
//
//	{"DCGM Diagnostic": {
//	   "test_categories": [{"category": "Deployment", "tests": [
//	       {"name": "software", "results": [
//	           {"entity_group": "GPU", "entity_id": 0, "status": "Fail",
//	            "warnings": [{"error_id": 29, "error_severity": 5, "warning": "..."}],
//	            "info": ["..."]}],
//	        "test_summary": {"status": "Fail", "info": [...]}}]}],
//	   "runtime_error": "..."},          // instead, when the diag could not run
//	 "entity_groups": [...], "metadata": {"version": "4.8.0", ...}}
//
// Statuses are Pass, Fail, Warn, Skip and "Not Run" (any case).
type report struct {
	Diag struct {
		Categories []struct {
			Category string `json:"category"`
			Tests    []struct {
				Name    string         `json:"name"`
				Results []entityResult `json:"results"`
			} `json:"tests"`
		} `json:"test_categories"`
		RuntimeError string `json:"runtime_error"`
		Version      string `json:"version"`
	} `json:"DCGM Diagnostic"`
	Metadata struct {
		Version string `json:"version"`
		Driver  string `json:"Driver Version Detected"`
	} `json:"metadata"`
}

type entityResult struct {
	EntityGroup string   `json:"entity_group"`
	EntityID    int      `json:"entity_id"`
	Status      string   `json:"status"`
	Info        []string `json:"info"`
	Warnings    []struct {
		ErrorID       int    `json:"error_id"`
		ErrorCategory int    `json:"error_category"`
		ErrorSeverity int    `json:"error_severity"`
		Warning       string `json:"warning"`
	} `json:"warnings"`
}

// Finding is one test's result on one entity.
type Finding struct {
	Category string
	Test     string
	// GPU is the DCGM GPU ID (the container's index); -1 for another
	// entity (the CPU, the node).
	GPU     int
	Status  string // pass, warn, fail, skip
	ErrorID int
	Message string
	Info    []string
}

// Parsed is a diag's output read.
type Parsed struct {
	Version      string
	RuntimeError string
	Findings     []Finding
}

// ErrNotDiagOutput is returned for output that is not a diag report.
var ErrNotDiagOutput = errors.New("not a dcgmi diag JSON report")

// Parse reads one diag's JSON output. dcgmi may print an "Environment
// Variable Information" notice before the JSON
// (testdata/captured-level1-gpu0-env-warning.txt); it is skipped.
func Parse(raw []byte) (Parsed, error) {
	if i := bytes.IndexByte(raw, '{'); i > 0 {
		raw = raw[i:]
	}
	var r report
	if err := json.Unmarshal(raw, &r); err != nil {
		return Parsed{}, fmt.Errorf("%w: %v", ErrNotDiagOutput, err)
	}
	p := Parsed{Version: r.Metadata.Version, RuntimeError: strings.TrimSpace(r.Diag.RuntimeError)}
	if p.Version == "" {
		p.Version = r.Diag.Version
	}
	if p.RuntimeError == "" && len(r.Diag.Categories) == 0 {
		return p, ErrNotDiagOutput
	}
	for _, c := range r.Diag.Categories {
		for _, t := range c.Tests {
			for _, e := range t.Results {
				f := Finding{Category: c.Category, Test: t.Name, GPU: -1, Status: normalStatus(e.Status), Info: e.Info}
				if strings.EqualFold(e.EntityGroup, "GPU") {
					f.GPU = e.EntityID
				}
				if len(e.Warnings) > 0 {
					f.ErrorID, f.Message = e.Warnings[0].ErrorID, strings.TrimSpace(e.Warnings[0].Warning)
				}
				p.Findings = append(p.Findings, f)
			}
		}
	}
	return p, nil
}

func normalStatus(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "pass":
		return runkit.CheckPass
	case "warn", "warning":
		return runkit.CheckWarn
	case "fail":
		return runkit.CheckFail
	}
	return runkit.CheckSkip
}

// infoMetric reads an info line "<label>:<tabs><number> <unit>" (the pcie
// plugin's bandwidths and latencies).
var infoMetric = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9 /_-]{0,60}):\s+([-+0-9.eE]+)\s*([A-Za-z/%]{0,12})\s*$`)

var nonWord = regexp.MustCompile(`[^a-z0-9]+`)

// infoFigures are the figures the stress plugins print in prose (level 3
// and up, testdata/captured-level3-gpu0.json).
var infoFigures = []struct {
	re         *regexp.Regexp
	name, unit string
}{
	{regexp.MustCompile(`calculated at approximately ([0-9.]+) gigaflops`), "gflops", "Gflop/s"},
	{regexp.MustCompile(`max power: ([0-9.]+) W`), "max_power", "W"},
	{regexp.MustCompile(`average power usage: ([0-9.]+) W`), "average_power", "W"},
	{regexp.MustCompile(`relative stress level\s+([0-9.]+)`), "stress_level", ""},
}

// metrics are the numbers among a finding's info lines.
func metrics(info []string) []runkit.Metric {
	var out []runkit.Metric
	for _, line := range info {
		for _, f := range infoFigures {
			if m := f.re.FindStringSubmatch(line); m != nil {
				if v, err := strconv.ParseFloat(m[1], 64); err == nil && len(out) < kit.MaxCheckMetrics {
					out = append(out, runkit.Metric{Name: f.name, Value: v, Unit: f.unit})
				}
			}
		}
		m := infoMetric.FindStringSubmatch(strings.TrimSpace(line))
		if m == nil {
			continue
		}
		v, err := strconv.ParseFloat(m[2], 64)
		if err != nil {
			continue
		}
		name := strings.Trim(nonWord.ReplaceAllString(strings.ToLower(m[1]), "_"), "_")
		out = append(out, runkit.Metric{Name: name, Value: v, Unit: m[3]})
		if len(out) == kit.MaxCheckMetrics {
			break
		}
	}
	return out
}

// Checks turns the findings into the result's checks, one per test and
// GPU (by host index through hostIndex) or other entity.
func Checks(p Parsed, hostIndex func(int) int) []runkit.Check {
	var out []runkit.Check
	for _, f := range p.Findings {
		c := runkit.Check{
			ID:      "dcgm_" + strings.Trim(nonWord.ReplaceAllString(strings.ToLower(f.Test), "_"), "_"),
			Status:  f.Status,
			Entity:  runkit.Node(),
			Metrics: metrics(f.Info),
			Title:   &runkit.Text{EN: "DCGM " + f.Test, ZH: "DCGM " + f.Test},
		}
		if f.GPU >= 0 {
			c.Entity = runkit.GPU(hostIndex(f.GPU))
		}
		if f.ErrorID != 0 || f.Message != "" {
			c.Code = "DCGM_ERROR_" + strconv.Itoa(f.ErrorID)
			c.Params = map[string]string{"message": kit.Clip(f.Message), "category": kit.Clip(f.Category)}
		}
		out = append(out, c)
	}
	return out
}
