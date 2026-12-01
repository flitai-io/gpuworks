package main

import "gpuworks.ai/gpuworks/apps/internal/runkit"

// Parameter names, the environment variables the burn job reads. The
// compose file declares the same names, types and defaults; a test holds
// the two together.
const (
	paramDuration      = "DURATION"
	paramMemoryPercent = "MEMORY_PERCENT"
	paramPrecision     = "PRECISION"
)

// Precisions.
const (
	precisionSingle = "single"
	precisionDouble = "double"
)

// maxDurationSeconds is a week: a burn-in longer than that is a mistake.
const maxDurationSeconds = 7 * 24 * 3600

var burnParams = []runkit.Param{
	{Name: paramDuration, Type: runkit.ParamInt, Default: "600", Min: runkit.Bound(10), Max: runkit.Bound(maxDurationSeconds)},
	{Name: paramMemoryPercent, Type: runkit.ParamInt, Default: "90", Min: runkit.Bound(10), Max: runkit.Bound(100)},
	{Name: paramPrecision, Type: runkit.ParamEnum, Default: precisionSingle, Options: []string{precisionSingle, precisionDouble}},
}

// Params are the burn job's parameters as the run record keeps them.
type Params struct {
	DurationSeconds int    `json:"duration_seconds"`
	MemoryPercent   int    `json:"memory_percent"`
	Precision       string `json:"precision"`
}

func paramsFrom(v runkit.Values) Params {
	return Params{
		DurationSeconds: v.Int(paramDuration),
		MemoryPercent:   v.Int(paramMemoryPercent),
		Precision:       v.String(paramPrecision),
	}
}
