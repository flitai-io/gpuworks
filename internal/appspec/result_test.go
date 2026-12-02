package appspec

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"
	"unicode/utf8"
)

// resultExample is the complete example of the reference page.
const resultExample = `{
  "schema": 1,
  "verdict": "warn",
  "headline": {"label": {"en": "Avg bus bandwidth", "zh": "平均总线带宽"}, "value": 1.78, "unit": "GB/s"},
  "checks": [
    {"id": "busbw", "status": "pass", "entity": {"kind": "node"},
     "metrics": [{"name": "avg_busbw", "value": 1.78, "unit": "GB/s"}],
     "title": {"en": "Bus bandwidth", "zh": "总线带宽"}},
    {"id": "temperature", "status": "warn", "entity": {"kind": "gpu", "gpu_index": 1},
     "code": "GPU_TEMPERATURE_HIGH", "params": {"limit": "85"},
     "metrics": [{"name": "max_temperature", "value": 91, "unit": "C"}],
     "title": {"en": "Temperature", "zh": "温度"}}
  ]
}`

func TestParseResultReadsTheExample(t *testing.T) {
	got, problem := ParseResult([]byte(resultExample))
	if problem != nil {
		t.Fatal(problem)
	}
	one := 1
	want := JobResult{
		Verdict:  VerdictWarn,
		Headline: &ResultHeadline{Label: Text{EN: "Avg bus bandwidth", ZH: "平均总线带宽"}, Value: 1.78, Unit: "GB/s"},
		Checks: []ResultCheck{
			{ID: "busbw", Status: "pass", Kind: EntityNode, Metrics: []ResultMetric{{Name: "avg_busbw", Value: 1.78, Unit: "GB/s"}},
				Title: Text{EN: "Bus bandwidth", ZH: "总线带宽"}},
			{ID: "temperature", Status: "warn", Kind: EntityGPU, GPUIndex: &one, Code: "GPU_TEMPERATURE_HIGH",
				Params: []ResultParam{{Key: "limit", Value: "85"}}, Metrics: []ResultMetric{{Name: "max_temperature", Value: 91, Unit: "C"}},
				Title: Text{EN: "Temperature", ZH: "温度"}},
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %+v\nwant %+v", got, want)
	}
	if minimal, problem := ParseResult([]byte(`{"schema":1,"verdict":"pass"}`)); problem != nil || minimal.Verdict != VerdictPass || minimal.Headline != nil {
		t.Fatalf("minimal = %+v %v", minimal, problem)
	}
}

// resultCases are files the parser refuses, each with the reason and path it
// reports; the JSON Schema must refuse the same ones (except too_large,
// which is a byte bound outside the schema).
var resultCases = []struct {
	name, file, reason, path string
}{
	{"not json", `{"schema":1,`, ResultNotJSON, ""},
	{"not an object", `[1]`, ResultNotJSON, ""},
	{"trailing", `{"schema":1,"verdict":"pass"} {}`, ResultNotJSON, ""},
	{"schema 2", `{"schema":2,"verdict":"pass"}`, ResultSchema, "schema"},
	{"no schema", `{"verdict":"pass"}`, ResultSchema, "schema"},
	{"verdict", `{"schema":1,"verdict":"ok"}`, ResultSchema, "verdict"},
	{"unknown key", `{"schema":1,"verdict":"pass","extra":1}`, ResultSchema, "extra"},
	{"unknown nested key", `{"schema":1,"verdict":"pass","checks":[{"id":"a","status":"pass","entity":{"kind":"node","x":1}}]}`, ResultSchema, "checks[0].entity.x"},
	{"wrong type", `{"schema":1,"verdict":"pass","headline":{"label":{"en":"x"},"value":"1"}}`, ResultSchema, "headline.value"},
	{"headline without label", `{"schema":1,"verdict":"pass","headline":{"value":1}}`, ResultSchema, "headline.label"},
	{"label without en", `{"schema":1,"verdict":"pass","headline":{"label":{"zh":"x"},"value":1}}`, ResultSchema, "headline.label.en"},
	{"status", `{"schema":1,"verdict":"pass","checks":[{"id":"a","status":"ok"}]}`, ResultSchema, "checks[0].status"},
	{"no id", `{"schema":1,"verdict":"pass","checks":[{"status":"pass"}]}`, ResultSchema, "checks[0].id"},
	{"gpu without index", `{"schema":1,"verdict":"pass","checks":[{"id":"a","status":"pass","entity":{"kind":"gpu"}}]}`, ResultSchema, "checks[0].entity.gpu_index"},
	{"node with index", `{"schema":1,"verdict":"pass","checks":[{"id":"a","status":"pass","entity":{"kind":"node","gpu_index":0}}]}`, ResultSchema, "checks[0].entity.gpu_index"},
	{"negative index", `{"schema":1,"verdict":"pass","checks":[{"id":"a","status":"pass","entity":{"kind":"gpu","gpu_index":-1}}]}`, ResultSchema, "checks[0].entity.gpu_index"},
	{"entity kind", `{"schema":1,"verdict":"pass","checks":[{"id":"a","status":"pass","entity":{"kind":"rack"}}]}`, ResultSchema, "checks[0].entity.kind"},
	{"code", `{"schema":1,"verdict":"pass","checks":[{"id":"a","status":"pass","code":"lower"}]}`, ResultSchema, "checks[0].code"},
	{"metric value", `{"schema":1,"verdict":"pass","checks":[{"id":"a","status":"pass","metrics":[{"name":"m"}]}]}`, ResultSchema, "checks[0].metrics[0].value"},
	{"long string", `{"schema":1,"verdict":"pass","checks":[{"id":"` + strings.Repeat("x", ResultMaxString+1) + `","status":"pass"}]}`, ResultSchema, "checks[0].id"},
	{"too many checks", `{"schema":1,"verdict":"pass","checks":[` + strings.TrimSuffix(strings.Repeat(`{"id":"a","status":"pass"},`, ResultMaxChecks+1), ",") + `]}`, ResultSchema, "checks"},
	{"too many metrics", `{"schema":1,"verdict":"pass","checks":[{"id":"a","status":"pass","metrics":[` + strings.TrimSuffix(strings.Repeat(`{"name":"m","value":1},`, ResultMaxMetrics+1), ",") + `]}]}`, ResultSchema, "checks[0].metrics"},
	{"too many params", `{"schema":1,"verdict":"pass","checks":[{"id":"a","status":"pass","params":{` + manyParams(ResultMaxParams+1) + `}}]}`, ResultSchema, "checks[0].params"},
	{"param not a string", `{"schema":1,"verdict":"pass","checks":[{"id":"a","status":"pass","params":{"k":1}}]}`, ResultSchema, "checks.params"},
	{"too large", `{"schema":1,"verdict":"pass","headline":{"label":{"en":"` + strings.Repeat("x", ResultMaxBytes) + `"},"value":1}}`, ResultTooLarge, ""},
}

func manyParams(n int) string {
	var parts []string
	for i := 0; i < n; i++ {
		parts = append(parts, `"k`+strings.Repeat("x", i)+`":"v"`)
	}
	return strings.Join(parts, ",")
}

func TestParseResultRefusesWhatBreaksTheSchema(t *testing.T) {
	for _, tc := range resultCases {
		t.Run(tc.name, func(t *testing.T) {
			_, problem := ParseResult([]byte(tc.file))
			if problem == nil || problem.Reason != tc.reason || problem.Path != tc.path {
				t.Fatalf("problem = %+v, want %s at %q", problem, tc.reason, tc.path)
			}
		})
	}
}

// The JSON Schema in docs/reference is the parser's: the example and the
// minimal file validate, and every file the parser refuses for its shape is
// refused by the schema too.
func TestResultSchemaFileIsTheParser(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "docs", "reference", "app-result.schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	schema, ok := decodeNumber(t, string(raw)).(map[string]any)
	if !ok {
		t.Fatal("the schema is not a JSON object")
	}
	v := schemaValidator{root: schema}
	for _, ok := range []string{resultExample, `{"schema":1,"verdict":"pass"}`} {
		if err := v.validate(decodeNumber(t, ok), schema, ""); err != "" {
			t.Fatalf("the schema refuses a valid file at %s", err)
		}
	}
	for _, tc := range resultCases {
		if tc.reason != ResultSchema {
			continue
		}
		if err := v.validate(decodeNumber(t, tc.file), schema, ""); err == "" {
			t.Fatalf("%s: the schema accepts a file the parser refuses", tc.name)
		}
	}
	// The bounds the schema states are the parser's.
	checks := schema["properties"].(map[string]any)["checks"].(map[string]any)
	item := checks["items"].(map[string]any)["properties"].(map[string]any)
	if checks["maxItems"].(json.Number).String() != "256" || item["metrics"].(map[string]any)["maxItems"].(json.Number).String() != "16" ||
		item["params"].(map[string]any)["maxProperties"].(json.Number).String() != "16" || ResultMaxChecks != 256 || ResultMaxMetrics != 16 || ResultMaxParams != 16 {
		t.Fatal("the schema's bounds differ from the parser's")
	}
}

func decodeNumber(t *testing.T, s string) any {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader([]byte(s)))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil
	}
	return v
}

func TestVerdictRules(t *testing.T) {
	if WorstVerdict(VerdictPass, VerdictFail, VerdictWarn) != VerdictFail || WorstVerdict(VerdictPass, VerdictWarn) != VerdictWarn || WorstVerdict() != "" {
		t.Fatal("WorstVerdict")
	}
	for _, tc := range []struct {
		verdict string
		exit    int
		want    bool
	}{{VerdictPass, 0, true}, {VerdictWarn, 0, true}, {VerdictFail, 0, false}, {VerdictFail, 1, true}, {VerdictPass, 1, false}} {
		if VerdictConsistent(tc.verdict, tc.exit) != tc.want {
			t.Fatalf("%s exit %d", tc.verdict, tc.exit)
		}
	}
}

// schemaValidator checks a decoded JSON value against the subset of JSON
// Schema the result schema uses (type, const, enum, required, properties,
// additionalProperties, items, maxItems, maxProperties, minLength,
// maxLength, pattern, minimum, $ref, allOf, if/then, not). It returns the
// path of the first violation, "" when there is none.
type schemaValidator struct{ root map[string]any }

func (v schemaValidator) validate(value any, schema map[string]any, at string) string {
	if value == nil {
		return at + " (not JSON)"
	}
	if ref, ok := schema["$ref"].(string); ok {
		name := strings.TrimPrefix(ref, "#/$defs/")
		return v.validate(value, v.root["$defs"].(map[string]any)[name].(map[string]any), at)
	}
	fail := func(why string) string { return at + " (" + why + ")" }
	if c, ok := schema["const"]; ok && !sameJSON(c, value) {
		return fail("const")
	}
	if enum, ok := schema["enum"].([]any); ok {
		found := false
		for _, e := range enum {
			found = found || sameJSON(e, value)
		}
		if !found {
			return fail("enum")
		}
	}
	if obj, ok := value.(map[string]any); ok {
		for _, r := range asList(schema["required"]) {
			if _, ok := obj[r.(string)]; !ok {
				return fail("required " + r.(string))
			}
		}
		if max, ok := schema["maxProperties"].(json.Number); ok {
			if n, _ := max.Int64(); int64(len(obj)) > n {
				return fail("maxProperties")
			}
		}
		props, _ := schema["properties"].(map[string]any)
		keys := make([]string, 0, len(obj))
		for k := range obj {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if sub, ok := props[k].(map[string]any); ok {
				if bad := v.validate(obj[k], sub, at+"."+k); bad != "" {
					return bad
				}
				continue
			}
			switch extra := schema["additionalProperties"].(type) {
			case bool:
				if !extra {
					return fail("additional " + k)
				}
			case map[string]any:
				if bad := v.validate(obj[k], extra, at+"."+k); bad != "" {
					return bad
				}
			}
		}
	} else if schema["type"] == "object" {
		return fail("type")
	}
	switch schema["type"] {
	case "array":
		list, ok := value.([]any)
		if !ok {
			return fail("type")
		}
		if max, ok := schema["maxItems"].(json.Number); ok {
			if n, _ := max.Int64(); int64(len(list)) > n {
				return fail("maxItems")
			}
		}
		if items, ok := schema["items"].(map[string]any); ok {
			for i, item := range list {
				if bad := v.validate(item, items, at+"["+string(rune('0'+i%10))+"]"); bad != "" {
					return bad
				}
			}
		}
	case "string":
		s, ok := value.(string)
		if !ok {
			return fail("type")
		}
		n := utf8.RuneCountInString(s)
		if min, ok := schema["minLength"].(json.Number); ok {
			if m, _ := min.Int64(); int64(n) < m {
				return fail("minLength")
			}
		}
		if max, ok := schema["maxLength"].(json.Number); ok {
			if m, _ := max.Int64(); int64(n) > m {
				return fail("maxLength")
			}
		}
		if pattern, ok := schema["pattern"].(string); ok && !regexp.MustCompile(pattern).MatchString(s) {
			return fail("pattern")
		}
	case "number", "integer":
		num, ok := value.(json.Number)
		if !ok {
			return fail("type")
		}
		if schema["type"] == "integer" {
			if _, err := num.Int64(); err != nil {
				return fail("type")
			}
		}
		if min, ok := schema["minimum"].(json.Number); ok {
			a, _ := num.Float64()
			b, _ := min.Float64()
			if a < b {
				return fail("minimum")
			}
		}
	}
	for _, sub := range asList(schema["allOf"]) {
		if bad := v.validate(value, sub.(map[string]any), at); bad != "" {
			return bad
		}
	}
	if cond, ok := schema["if"].(map[string]any); ok && v.validate(value, cond, at) == "" {
		if then, ok := schema["then"].(map[string]any); ok {
			if bad := v.validate(value, then, at); bad != "" {
				return bad
			}
		}
	}
	if not, ok := schema["not"].(map[string]any); ok && v.validate(value, not, at) == "" {
		return fail("not")
	}
	return ""
}

func asList(v any) []any {
	list, _ := v.([]any)
	return list
}

func sameJSON(a, b any) bool {
	ra, _ := json.Marshal(a)
	rb, _ := json.Marshal(b)
	return bytes.Equal(ra, rb)
}
