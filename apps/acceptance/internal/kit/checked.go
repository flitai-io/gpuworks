package kit

import (
	"embed"
	"strconv"

	"gpuworks.ai/gpuworks/apps/internal/runkit"
)

// CheckedRecord is the run record of a job that reports in checks, the
// shape of the platform's result file: the verdict, a headline and one
// check per finding (a GPU by its host index, or the node), each with its
// metrics and, when one applies, the threshold it was held to (the check's
// params "min" or "max"). The record keeps the same result the job writes
// to $GPUWORKS_RESULT_FILE, so the app's own pages and the platform show
// the same findings.
type CheckedRecord struct {
	Header
	// Params are the job's parameters as it read them; nil when they were
	// refused.
	Params map[string]string `json:"params"`
	// GPUs are the devices visible to the job (indexes as the tool saw
	// them) with their host indexes.
	GPUs   []HostDevice  `json:"gpus"`
	Result runkit.Result `json:"result"`
	// Notes are lines worth keeping from the tool's output (its errors).
	Notes []string `json:"notes,omitempty"`
}

// HostDevice is a visible device and its index on the host.
type HostDevice struct {
	Device
	HostIndex int `json:"host_index"`
}

// HostDevices pairs each visible device with its host index from
// $GPUWORKS_GPU_INDEXES.
func HostDevices(lookup func(string) (string, bool), devs []Device) []HostDevice {
	out := make([]HostDevice, 0, len(devs))
	for _, d := range devs {
		out = append(out, HostDevice{Device: d, HostIndex: runkit.HostGPUIndex(lookup, d.Index)})
	}
	return out
}

// Limits of a result file the platform takes (docs/reference/
// app-result.schema.json).
const (
	MaxChecks       = 256
	MaxCheckMetrics = 16
	MaxCheckParams  = 16
	MaxString       = 256
)

// Clip shortens s to what a result file string may hold, at a rune
// boundary.
func Clip(s string) string {
	if len(s) <= MaxString {
		return s
	}
	cut := MaxString - 3
	for cut > 0 && s[cut]&0xC0 == 0x80 {
		cut--
	}
	return s[:cut] + "..."
}

// Verdict is the result's verdict over checks: fail when any failed, warn
// when any warned, pass otherwise (skip and na do not fail a run).
func Verdict(checks []runkit.Check) string {
	v := runkit.VerdictPass
	for _, c := range checks {
		switch c.Status {
		case runkit.CheckFail:
			return runkit.VerdictFail
		case runkit.CheckWarn:
			v = runkit.VerdictWarn
		}
	}
	return v
}

// Threshold is what a metric is held to: at least Min, or at most Max
// (zero for none).
type Threshold struct {
	Min float64
	Max float64
}

// Judge returns c with its status and threshold params set from its first
// metric against t: fail with code when the metric is below Min or above
// Max, pass otherwise (also when no threshold is set). A check already
// failed stays failed.
func (t Threshold) Judge(c runkit.Check, code string) runkit.Check {
	if c.Status == "" {
		c.Status = runkit.CheckPass
	}
	if len(c.Metrics) == 0 {
		return c
	}
	v := c.Metrics[0].Value
	if c.Params == nil && (t.Min > 0 || t.Max > 0) {
		c.Params = map[string]string{}
	}
	if t.Min > 0 {
		c.Params["min"] = FormatNumber(t.Min)
		if v < t.Min {
			c.Status, c.Code = runkit.CheckFail, code
		}
	}
	if t.Max > 0 {
		c.Params["max"] = FormatNumber(t.Max)
		if v > t.Max {
			c.Status, c.Code = runkit.CheckFail, code
		}
	}
	return c
}

// FormatNumber shows a threshold or metric without trailing zeros.
func FormatNumber(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }

// Report ends a run that measured something: it writes the result file
// for the platform and the record (whose Result is res), and returns the
// exit code: 1 when the verdict is fail, 0 otherwise.
func (s *Session) Report(rec *CheckedRecord, res runkit.Result, message string) int {
	res.Schema = 1
	if len(res.Checks) > MaxChecks {
		res.Checks = res.Checks[:MaxChecks]
	}
	rec.Result = res
	if err := runkit.WriteResult(s.lookup, res); err != nil {
		s.Logf("write the platform result file: %v", err)
	}
	status, reason := StatusPassed, ""
	if res.Verdict == runkit.VerdictFail {
		status, reason = StatusFailed, firstFailure(res.Checks)
	}
	return s.End(status, reason, message)
}

func firstFailure(checks []runkit.Check) string {
	for _, c := range checks {
		if c.Status == runkit.CheckFail && c.Code != "" {
			return c.Code
		}
	}
	return "CHECK_FAILED"
}

//go:embed web/checked.html
var checkedFS embed.FS

// NewCheckedKind is how the viewer shows the records of a job that
// reports in checks: the shared detail page of its checks.
func NewCheckedKind(job string, title Text, summarize func(*CheckedRecord) Summary) *Kind {
	if summarize == nil {
		summarize = SummarizeChecked
	}
	return NewKind(Kind{Job: job, Title: title, Detail: checkedFS, DetailFile: "web/checked.html", Messages: checkedMessages}, summarize)
}

// SummarizeChecked is the run list's columns of a checked record: the
// GPUs it saw, the checks that failed and its headline.
func SummarizeChecked(r *CheckedRecord) Summary {
	s := Summary{GPUs: len(r.GPUs)}
	for _, c := range r.Result.Checks {
		if c.Status == runkit.CheckFail {
			s.Failures++
		}
	}
	if h := r.Result.Headline; h != nil {
		s.Headline = FormatNumber(roundTo(h.Value, 2)) + " " + h.Unit
	}
	return s
}

func roundTo(f float64, digits int) float64 {
	p, _ := strconv.ParseFloat(strconv.FormatFloat(f, 'f', digits, 64), 64)
	return p
}

var checkedMessages = map[string]Text{
	"verdict":   {EN: "Verdict", ZH: "结论"},
	"headline":  {EN: "Headline", ZH: "关键指标"},
	"checks":    {EN: "Checks", ZH: "检查项"},
	"check":     {EN: "Check", ZH: "检查"},
	"entity":    {EN: "On", ZH: "对象"},
	"node":      {EN: "node", ZH: "节点"},
	"gpu_n":     {EN: "GPU", ZH: "GPU"},
	"metrics":   {EN: "Measured", ZH: "测得"},
	"threshold": {EN: "Threshold", ZH: "阈值"},
	"code":      {EN: "Code", ZH: "代码"},
	"details":   {EN: "Details", ZH: "详情"},
	"devices":   {EN: "Devices", ZH: "设备"},
	"host_idx":  {EN: "Host index", ZH: "主机卡号"},
	"model":     {EN: "Model", ZH: "型号"},
	"notes":     {EN: "Tool errors", ZH: "工具报错"},
	"v_pass":    {EN: "pass", ZH: "通过"},
	"v_warn":    {EN: "warn", ZH: "警告"},
	"v_fail":    {EN: "fail", ZH: "失败"},
	"v_skip":    {EN: "skip", ZH: "跳过"},
	"v_na":      {EN: "n/a", ZH: "不适用"},
}
