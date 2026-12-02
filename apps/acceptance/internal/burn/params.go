package burn

import "gpuworks.ai/gpuworks/apps/acceptance/internal/kit"

// Parameter names, the environment variables the burn job reads. The
// compose file declares the same names, types and defaults; a test holds
// the two together.
const (
	paramDuration      = "DURATION"
	paramMemoryPercent = "MEMORY_PERCENT"
	paramPrecision     = "PRECISION"
	paramMaxTemp       = "MAX_TEMP_C"
)

// Precisions.
const (
	precisionSingle = "single"
	precisionDouble = "double"
)

// maxDurationSeconds is a week: a burn-in longer than that is a mistake.
const maxDurationSeconds = 7 * 24 * 3600

var burnParams = []kit.Param{
	{Name: paramDuration, Type: kit.ParamInt, Default: "60", Min: kit.Bound(10), Max: kit.Bound(maxDurationSeconds)},
	{Name: paramMemoryPercent, Type: kit.ParamInt, Default: "90", Min: kit.Bound(10), Max: kit.Bound(100)},
	{Name: paramPrecision, Type: kit.ParamEnum, Default: precisionSingle, Options: []string{precisionSingle, precisionDouble}},
	{Name: paramMaxTemp, Type: kit.ParamInt, Default: "0", Min: kit.Bound(0), Max: kit.Bound(150)},
}

// Params are the burn job's parameters as the run record keeps them.
type Params struct {
	DurationSeconds int    `json:"duration_seconds"`
	MemoryPercent   int    `json:"memory_percent"`
	Precision       string `json:"precision"`
	// MaxTempC fails a GPU whose peak temperature went above it; 0 for no
	// limit. A GPU passes only with no faulty result: that limit is fixed.
	MaxTempC int `json:"max_temp_c"`
}

func paramsFrom(v kit.Values) Params {
	return Params{
		DurationSeconds: v.Int(paramDuration),
		MemoryPercent:   v.Int(paramMemoryPercent),
		Precision:       v.String(paramPrecision),
		MaxTempC:        v.Int(paramMaxTemp),
	}
}
