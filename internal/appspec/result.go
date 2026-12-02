package appspec

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"math"
	"regexp"
	"sort"
	"strconv"
	"unicode/utf8"
)

// CheckStatuses are the statuses a check of a result file takes: the five
// check statuses of the platform (proto.CheckStatuses, ADR 0067), which
// this leaf package does not import; a test holds the two lists equal.
var CheckStatuses = []string{"pass", "warn", "fail", "skip", "na"}

func validCheckStatus(s string) bool {
	for _, status := range CheckStatuses {
		if s == status {
			return true
		}
	}
	return false
}

// A job's result file (docs/reference/app-format.md "Result file"): a job
// may write a structured result to ${GPUWORKS_RESULT_FILE} before it exits;
// the node ships it with the run's end and the server checks it here before
// storing it. The exit code stays the verdict of success or failure: the
// file says what was measured and found, the platform does not interpret it
// beyond these bounds. The JSON Schema of the file is
// docs/reference/app-result.schema.json, which the tests hold to this code.

// Bounds of a result file.
const (
	ResultSchemaVersion = 1
	ResultMaxBytes      = 64 << 10
	ResultMaxChecks     = 256
	ResultMaxMetrics    = 16
	ResultMaxParams     = 16
	ResultMaxString     = 256
)

// Verdicts of a result file.
const (
	VerdictPass = "pass"
	VerdictWarn = "warn"
	VerdictFail = "fail"
)

// Entity kinds a check is about.
const (
	EntityNode = "node"
	EntityGPU  = "gpu"
	EntityLink = "link"
)

// Why a result file was not taken (ResultProblem.Reason).
const (
	ResultTooLarge   = "too_large"   // above ResultMaxBytes
	ResultNotJSON    = "json"        // not one JSON object
	ResultSchema     = "schema"      // a field breaks the schema; Path says which
	ResultUnreadable = "unreadable"  // the node could not read it
	ResultNotWritten = "not_written" // never reported: no problem, no result
)

// JobResult is a valid result file.
type JobResult struct {
	Verdict string
	// Headline is the one figure to show for the run; nil when none.
	Headline *ResultHeadline
	Checks   []ResultCheck
}

// ResultHeadline is the run's one figure: what it is, its value and unit.
type ResultHeadline struct {
	Label Text
	Value float64
	Unit  string
}

// ResultCheck is one finding. Status is one of CheckStatuses; Entity what it is about (Kind "" when it says nothing);
// GPUIndex a host device index, nil unless the entity names a card.
type ResultCheck struct {
	ID       string
	Status   string
	Kind     string
	GPUIndex *int
	Code     string
	Params   []ResultParam
	Metrics  []ResultMetric
	Title    Text
}

// ResultParam is one parameter of a check's code, in key order.
type ResultParam struct {
	Key, Value string
}

// ResultMetric is one measured value of a check.
type ResultMetric struct {
	Name  string
	Value float64
	Unit  string
}

// ResultProblem says why a result file was not taken: a reason
// (ResultTooLarge, ResultNotJSON, ResultSchema) and, for the schema, the
// JSON path of the first field at fault.
type ResultProblem struct {
	Reason string
	Path   string
}

func (p *ResultProblem) Error() string {
	if p.Path == "" {
		return "result file: " + p.Reason
	}
	return "result file: " + p.Reason + " at " + p.Path
}

// resultFile is the file as decoded; pointers tell a missing field.
type resultFile struct {
	Schema   *int            `json:"schema"`
	Verdict  *string         `json:"verdict"`
	Headline *resultHeadline `json:"headline"`
	Checks   []resultCheck   `json:"checks"`
}

type resultText struct {
	EN *string `json:"en"`
	ZH *string `json:"zh"`
}

type resultHeadline struct {
	Label *resultText `json:"label"`
	Value *float64    `json:"value"`
	Unit  *string     `json:"unit"`
}

type resultEntity struct {
	Kind     *string `json:"kind"`
	GPUIndex *int    `json:"gpu_index"`
}

type resultMetric struct {
	Name  *string  `json:"name"`
	Value *float64 `json:"value"`
	Unit  *string  `json:"unit"`
}

type resultCheck struct {
	ID      *string           `json:"id"`
	Status  *string           `json:"status"`
	Entity  *resultEntity     `json:"entity"`
	Code    *string           `json:"code"`
	Params  map[string]string `json:"params"`
	Metrics []resultMetric    `json:"metrics"`
	Title   *resultText       `json:"title"`
}

var resultCodeRE = regexp.MustCompile(`^[A-Z][A-Z0-9]*(_[A-Z0-9]+)*$`)

// ParseResult checks a result file against schema 1 and returns it, or the
// first thing wrong with it. Unknown keys are refused, like the app
// format's: a field the platform would silently drop is a mistake.
func ParseResult(data []byte) (JobResult, *ResultProblem) {
	if len(data) > ResultMaxBytes {
		return JobResult{}, &ResultProblem{Reason: ResultTooLarge}
	}
	var generic any
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := dec.Decode(&generic); err != nil {
		return JobResult{}, &ResultProblem{Reason: ResultNotJSON}
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return JobResult{}, &ResultProblem{Reason: ResultNotJSON}
	}
	top, ok := generic.(map[string]any)
	if !ok {
		return JobResult{}, &ResultProblem{Reason: ResultNotJSON}
	}
	if at := unknownKey(top, resultKeys, ""); at != "" {
		return JobResult{}, schemaProblem(at)
	}
	var f resultFile
	if err := json.Unmarshal(data, &f); err != nil {
		var typed *json.UnmarshalTypeError
		if errors.As(err, &typed) {
			return JobResult{}, schemaProblem(typed.Field)
		}
		return JobResult{}, schemaProblem("")
	}
	return f.check()
}

// resultShape is the keys an object of the file may hold, and the shape of
// the ones that are objects or lists of objects.
type resultShape map[string]*resultShape

var (
	resultTextKeys   = resultShape{"en": nil, "zh": nil}
	resultMetricKeys = resultShape{"name": nil, "value": nil, "unit": nil}
	resultCheckKeys  = resultShape{"id": nil, "status": nil, "entity": {"kind": nil, "gpu_index": nil},
		"code": nil, "params": nil, "metrics": &resultMetricKeys, "title": &resultTextKeys}
	resultKeys = resultShape{"schema": nil, "verdict": nil,
		"headline": {"label": &resultTextKeys, "value": nil, "unit": nil}, "checks": &resultCheckKeys}
)

// unknownKey is the path of the first key of v that shape does not allow,
// "" when there is none. Values of the wrong type are left to the typed
// decoding that follows.
func unknownKey(v map[string]any, shape resultShape, at string) string {
	keys := make([]string, 0, len(v))
	for k := range v {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		sub, ok := shape[k]
		path := k
		if at != "" {
			path = at + "." + k
		}
		if !ok {
			return path
		}
		if sub == nil {
			continue
		}
		switch child := v[k].(type) {
		case map[string]any:
			if bad := unknownKey(child, *sub, path); bad != "" {
				return bad
			}
		case []any:
			for i, item := range child {
				if m, ok := item.(map[string]any); ok {
					if bad := unknownKey(m, *sub, path+"["+strconv.Itoa(i)+"]"); bad != "" {
						return bad
					}
				}
			}
		}
	}
	return ""
}

func schemaProblem(path string) *ResultProblem {
	return &ResultProblem{Reason: ResultSchema, Path: path}
}

func (f resultFile) check() (JobResult, *ResultProblem) {
	if f.Schema == nil || *f.Schema != ResultSchemaVersion {
		return JobResult{}, schemaProblem("schema")
	}
	var out JobResult
	if f.Verdict == nil || (*f.Verdict != VerdictPass && *f.Verdict != VerdictWarn && *f.Verdict != VerdictFail) {
		return JobResult{}, schemaProblem("verdict")
	}
	out.Verdict = *f.Verdict
	if h := f.Headline; h != nil {
		label, bad := resultTextOf(h.Label, "headline.label", true)
		if bad != nil {
			return JobResult{}, bad
		}
		if h.Value == nil || !finite(*h.Value) {
			return JobResult{}, schemaProblem("headline.value")
		}
		unit, ok := optionalString(h.Unit)
		if !ok {
			return JobResult{}, schemaProblem("headline.unit")
		}
		out.Headline = &ResultHeadline{Label: label, Value: *h.Value, Unit: unit}
	}
	if len(f.Checks) > ResultMaxChecks {
		return JobResult{}, schemaProblem("checks")
	}
	for i, c := range f.Checks {
		check, bad := c.check("checks[" + strconv.Itoa(i) + "]")
		if bad != nil {
			return JobResult{}, bad
		}
		out.Checks = append(out.Checks, check)
	}
	return out, nil
}

func (c resultCheck) check(at string) (ResultCheck, *ResultProblem) {
	var out ResultCheck
	if c.ID == nil || !boundedString(*c.ID, true) {
		return out, schemaProblem(at + ".id")
	}
	out.ID = *c.ID
	if c.Status == nil || !validCheckStatus(*c.Status) {
		return out, schemaProblem(at + ".status")
	}
	out.Status = *c.Status
	if e := c.Entity; e != nil {
		if e.Kind == nil || (*e.Kind != EntityNode && *e.Kind != EntityGPU && *e.Kind != EntityLink) {
			return out, schemaProblem(at + ".entity.kind")
		}
		out.Kind = *e.Kind
		switch {
		case e.GPUIndex != nil && (*e.GPUIndex < 0 || out.Kind == EntityNode):
			return out, schemaProblem(at + ".entity.gpu_index")
		case e.GPUIndex == nil && out.Kind == EntityGPU:
			return out, schemaProblem(at + ".entity.gpu_index")
		case e.GPUIndex != nil:
			index := *e.GPUIndex
			out.GPUIndex = &index
		}
	}
	if c.Code != nil {
		if !resultCodeRE.MatchString(*c.Code) || len(*c.Code) > ResultMaxString {
			return out, schemaProblem(at + ".code")
		}
		out.Code = *c.Code
	}
	if len(c.Params) > ResultMaxParams {
		return out, schemaProblem(at + ".params")
	}
	for k, v := range c.Params {
		if !boundedString(k, true) || !boundedString(v, false) {
			return out, schemaProblem(at + ".params." + k)
		}
		out.Params = append(out.Params, ResultParam{Key: k, Value: v})
	}
	sort.Slice(out.Params, func(i, j int) bool { return out.Params[i].Key < out.Params[j].Key })
	if len(c.Metrics) > ResultMaxMetrics {
		return out, schemaProblem(at + ".metrics")
	}
	for i, m := range c.Metrics {
		mat := at + ".metrics[" + strconv.Itoa(i) + "]"
		if m.Name == nil || !boundedString(*m.Name, true) {
			return out, schemaProblem(mat + ".name")
		}
		if m.Value == nil || !finite(*m.Value) {
			return out, schemaProblem(mat + ".value")
		}
		unit, ok := optionalString(m.Unit)
		if !ok {
			return out, schemaProblem(mat + ".unit")
		}
		out.Metrics = append(out.Metrics, ResultMetric{Name: *m.Name, Value: *m.Value, Unit: unit})
	}
	if c.Title != nil {
		title, bad := resultTextOf(c.Title, at+".title", true)
		if bad != nil {
			return out, bad
		}
		out.Title = title
	}
	return out, nil
}

// resultTextOf reads {en, zh}: en required when the text is, zh optional.
func resultTextOf(t *resultText, at string, required bool) (Text, *ResultProblem) {
	if t == nil {
		if required {
			return Text{}, schemaProblem(at)
		}
		return Text{}, nil
	}
	if t.EN == nil || !boundedString(*t.EN, true) {
		return Text{}, schemaProblem(at + ".en")
	}
	zh, ok := optionalString(t.ZH)
	if !ok {
		return Text{}, schemaProblem(at + ".zh")
	}
	return Text{EN: *t.EN, ZH: zh}, nil
}

func optionalString(s *string) (string, bool) {
	if s == nil {
		return "", true
	}
	return *s, boundedString(*s, false)
}

// boundedString: valid UTF-8, at most ResultMaxString bytes, non-empty when
// required.
func boundedString(s string, required bool) bool {
	return len(s) <= ResultMaxString && utf8.ValidString(s) && (!required || s != "")
}

func finite(f float64) bool { return !math.IsNaN(f) && !math.IsInf(f, 0) }

// WorstVerdict is the worst of verdicts (fail over warn over pass); "" for
// none.
func WorstVerdict(verdicts ...string) string {
	rank := map[string]int{VerdictPass: 1, VerdictWarn: 2, VerdictFail: 3}
	out := ""
	for _, v := range verdicts {
		if rank[v] > rank[out] {
			out = v
		}
	}
	return out
}

// VerdictConsistent reports whether a result's verdict agrees with the
// job's exit code: a fail verdict from a job that exited 0, or a pass or
// warn verdict from one that exited otherwise, is inconsistent. The exit
// code stays the run's verdict either way; the result is kept as reported
// and flagged.
func VerdictConsistent(verdict string, exitCode int) bool {
	if verdict == VerdictFail {
		return exitCode != 0
	}
	return exitCode == 0
}
