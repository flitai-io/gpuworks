package appspec

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"unicode/utf8"
)

// A job's progress file (docs/reference/app-format.md "Progress file"): while
// it runs, a job may rewrite ${GPUWORKS_PROGRESS_FILE}, atomically, with how
// far it got. The node reads it when it changes (at most every few seconds)
// and sends what it read; the server checks it here and keeps the latest
// snapshot of each rank, never a history: curves are the app's to keep. The
// JSON Schema of the file is docs/reference/app-progress.schema.json, which
// the tests hold to this code.

// Bounds of a progress file.
const (
	ProgressSchemaVersion = 1
	ProgressMaxBytes      = 4 << 10
	ProgressMaxMetrics    = 8
	ProgressMaxString     = 128
)

// JobProgress is a valid progress file. Step, Total and ETASeconds are nil
// when the file does not say; Message is empty when it says nothing.
type JobProgress struct {
	Step       *int64
	Total      *int64
	ETASeconds *int64
	Message    Text
	Metrics    []ResultMetric
}

type progressFile struct {
	Schema     *int           `json:"schema"`
	Step       *int64         `json:"step"`
	Total      *int64         `json:"total"`
	ETASeconds *int64         `json:"eta_seconds"`
	Message    *resultText    `json:"message"`
	Metrics    []resultMetric `json:"metrics"`
}

var progressKeys = resultShape{"schema": nil, "step": nil, "total": nil, "eta_seconds": nil,
	"message": &resultTextKeys, "metrics": &resultMetricKeys}

// ParseProgress checks a progress file against schema 1 and returns it, or
// the first thing wrong with it (a *ResultProblem with the result file's
// reasons). Unknown keys are refused.
func ParseProgress(data []byte) (JobProgress, *ResultProblem) {
	if len(data) > ProgressMaxBytes {
		return JobProgress{}, &ResultProblem{Reason: ResultTooLarge}
	}
	var generic any
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := dec.Decode(&generic); err != nil {
		return JobProgress{}, &ResultProblem{Reason: ResultNotJSON}
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return JobProgress{}, &ResultProblem{Reason: ResultNotJSON}
	}
	top, ok := generic.(map[string]any)
	if !ok {
		return JobProgress{}, &ResultProblem{Reason: ResultNotJSON}
	}
	if at := unknownKey(top, progressKeys, ""); at != "" {
		return JobProgress{}, schemaProblem(at)
	}
	var f progressFile
	if err := json.Unmarshal(data, &f); err != nil {
		var typed *json.UnmarshalTypeError
		if errors.As(err, &typed) {
			return JobProgress{}, schemaProblem(typed.Field)
		}
		return JobProgress{}, schemaProblem("")
	}
	return f.check()
}

func (f progressFile) check() (JobProgress, *ResultProblem) {
	if f.Schema == nil || *f.Schema != ProgressSchemaVersion {
		return JobProgress{}, schemaProblem("schema")
	}
	out := JobProgress{}
	for _, n := range []struct {
		v   *int64
		dst **int64
		at  string
	}{{f.Step, &out.Step, "step"}, {f.Total, &out.Total, "total"}, {f.ETASeconds, &out.ETASeconds, "eta_seconds"}} {
		if n.v == nil {
			continue
		}
		if *n.v < 0 {
			return JobProgress{}, schemaProblem(n.at)
		}
		v := *n.v
		*n.dst = &v
	}
	if f.Message != nil {
		if f.Message.EN == nil || !progressString(*f.Message.EN, true) {
			return JobProgress{}, schemaProblem("message.en")
		}
		out.Message.EN = *f.Message.EN
		if f.Message.ZH != nil {
			if !progressString(*f.Message.ZH, false) {
				return JobProgress{}, schemaProblem("message.zh")
			}
			out.Message.ZH = *f.Message.ZH
		}
	}
	if len(f.Metrics) > ProgressMaxMetrics {
		return JobProgress{}, schemaProblem("metrics")
	}
	for i, m := range f.Metrics {
		at := "metrics[" + strconv.Itoa(i) + "]"
		if m.Name == nil || !progressString(*m.Name, true) {
			return JobProgress{}, schemaProblem(at + ".name")
		}
		if m.Value == nil || !finite(*m.Value) {
			return JobProgress{}, schemaProblem(at + ".value")
		}
		unit := ""
		if m.Unit != nil {
			if !progressString(*m.Unit, false) {
				return JobProgress{}, schemaProblem(at + ".unit")
			}
			unit = *m.Unit
		}
		out.Metrics = append(out.Metrics, ResultMetric{Name: *m.Name, Value: *m.Value, Unit: unit})
	}
	return out, nil
}

// progressString: valid UTF-8, at most ProgressMaxString bytes, non-empty
// when required.
func progressString(s string, required bool) bool {
	return len(s) <= ProgressMaxString && utf8.ValidString(s) && (!required || s != "")
}
