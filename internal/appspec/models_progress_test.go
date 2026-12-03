package appspec

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// modelJob is a job taking a model parameter MODEL, used by its id and its
// derived path and name.
func modelJob(env, params string) string {
	return jobBlock{env: env, params: params}.yaml()
}

// A model parameter is a job's: its value is a platform model's ID, and the
// job may use the variables it derives (NAME_PATH, NAME_NAME), which count
// as using the parameter and take any default. Resolve fills them from the
// values the platform gives for the run.
func TestModelParameters(t *testing.T) {
	text := doc("", modelJob(`{M: "${MODEL:-}", P: "${MODEL_PATH:-./model}", N: "${MODEL_NAME:-local}"}`,
		"[{name: MODEL, type: model, required: true, title: {en: Model, zh: 模型}}]"))
	spec := mustParseText(t, text)
	burn, _ := spec.Service("burn")
	if got := burn.Job.ModelParams(); len(got) != 1 || got[0].Name != "MODEL" || got[0].Type != ParamModel || !got[0].Required {
		t.Fatalf("model params = %+v", got)
	}
	values := Values{Models: map[string]ModelValue{"MODEL": {Path: ModelMountPath("MODEL"), Name: "Qwen3 0.6B"}}}
	resolved, problems := spec.Resolve("burn", values, map[string]string{"MODEL": "7"})
	if len(problems) > 0 {
		t.Fatal(problems)
	}
	want := []EnvVar{{Name: "M", Value: "7"}, {Name: "P", Value: "/gpuworks/models/MODEL"}, {Name: "N", Value: "Qwen3 0.6B"}}
	if !reflect.DeepEqual(resolved.Environment, want) {
		t.Fatalf("environment = %+v", resolved.Environment)
	}
	for _, bad := range []string{"0", "x", "-1", "07", "4294967296"} {
		if _, problems := spec.Resolve("burn", values, map[string]string{"MODEL": bad}); len(problems) != 1 || problems[0].Code != CodeParamValue {
			t.Fatalf("model id %q: %v", bad, problems)
		}
	}
	if _, problems := spec.Resolve("burn", values, nil); len(problems) != 1 || problems[0].Code != CodeParamRequired {
		t.Fatalf("no model: %v", problems)
	}
	// Using only the derived path counts as using the parameter.
	mustParseText(t, doc("", modelJob(`{P: "${MODEL_PATH:-./m}"}`, "[{name: MODEL, type: model}]")))

	at := "services.burn.x-gpuworks.job.params"
	runProblemCases(t, []problemCase{
		{"default", doc("", modelJob(`{M: "${MODEL:-3}"}`, "[{name: MODEL, type: model, default: 3}]")),
			[]string{at + "[0].default " + CodeParamModelField}},
		{"options", doc("", modelJob(`{M: "${MODEL:-}"}`, "[{name: MODEL, type: model, options: [a]}]")),
			[]string{at + "[0].options " + CodeParamOptionsType}},
		{"derived name taken", doc("", modelJob(`{M: "${MODEL:-}", Q: "${MODEL_PATH:-x}"}`,
			"[{name: MODEL, type: model}, {name: MODEL_PATH, type: string, default: x}]")),
			[]string{at + "[1] " + CodeParamModelVariable}},
		{"string command", doc("", jobBlock{env: "-", params: "[{name: MODEL, type: model}]", svc: []string{`command: "run ${MODEL_PATH:-x}"`}}.yaml()),
			[]string{"services.burn.command " + CodeCommandParam}},
		{"page parameter", doc("", webService("x-gpuworks: {web: {pages: [{key: r, path: /r, title: {en: T, zh: 标题}, params: [{name: m, type: model}]}]}}")),
			[]string{"services.web.x-gpuworks.web.pages[0].params[0].type " + CodeParamModelPage}},
	})
}

// GPUWORKS_CONSOLE_URL is any service's and may resolve empty.
func TestConsoleURLVariable(t *testing.T) {
	spec := mustParseText(t, doc("", webService(`environment: {C: "${GPUWORKS_CONSOLE_URL:-}"}`)))
	resolved, problems := spec.Resolve("web", Values{}, nil)
	if len(problems) > 0 || resolved.Environment[0].Value != "" {
		t.Fatalf("unknown console URL: %+v %v", resolved.Environment, problems)
	}
	resolved, _ = spec.Resolve("web", Values{ConsoleURL: "https://gpu.example.com"}, nil)
	if resolved.Environment[0].Value != "https://gpu.example.com" {
		t.Fatalf("console URL = %+v", resolved.Environment)
	}
	mustParseText(t, doc("", jobBlock{env: `{N: "${N:-5}", C: "${GPUWORKS_CONSOLE_URL:-}"}`}.yaml()))
}

const progressExample = `{"schema":1,"step":120,"total":1000,"eta_seconds":340,
  "message":{"en":"Epoch 2 of 8","zh":"第 2 轮，共 8 轮"},
  "metrics":[{"name":"loss","value":1.23,"unit":""},{"name":"lr","value":0.0003}]}`

var progressCases = []struct {
	name, file, reason, path string
}{
	{"not json", `{`, ResultNotJSON, ""},
	{"array", `[]`, ResultNotJSON, ""},
	{"no schema", `{"step":1}`, ResultSchema, "schema"},
	{"schema 2", `{"schema":2}`, ResultSchema, "schema"},
	{"unknown key", `{"schema":1,"loss":1}`, ResultSchema, "loss"},
	{"negative step", `{"schema":1,"step":-1}`, ResultSchema, "step"},
	{"fractional step", `{"schema":1,"step":1.5}`, ResultSchema, "step"},
	{"negative eta", `{"schema":1,"eta_seconds":-3}`, ResultSchema, "eta_seconds"},
	{"message without en", `{"schema":1,"message":{"zh":"中"}}`, ResultSchema, "message.en"},
	{"message key", `{"schema":1,"message":{"en":"a","fr":"b"}}`, ResultSchema, "message.fr"},
	{"long message", `{"schema":1,"message":{"en":"` + strings.Repeat("x", 129) + `"}}`, ResultSchema, "message.en"},
	{"metric without value", `{"schema":1,"metrics":[{"name":"loss"}]}`, ResultSchema, "metrics[0].value"},
	{"metric key", `{"schema":1,"metrics":[{"name":"loss","value":1,"step":2}]}`, ResultSchema, "metrics[0].step"},
	{"too many metrics", `{"schema":1,"metrics":[` + strings.TrimSuffix(strings.Repeat(`{"name":"m","value":1},`, 9), ",") + `]}`, ResultSchema, "metrics"},
}

func TestParseProgress(t *testing.T) {
	got, problem := ParseProgress([]byte(progressExample))
	if problem != nil {
		t.Fatal(problem)
	}
	if *got.Step != 120 || *got.Total != 1000 || *got.ETASeconds != 340 || got.Message.ZH != "第 2 轮，共 8 轮" ||
		!reflect.DeepEqual(got.Metrics, []ResultMetric{{Name: "loss", Value: 1.23}, {Name: "lr", Value: 0.0003}}) {
		t.Fatalf("progress = %+v", got)
	}
	minimal, problem := ParseProgress([]byte(`{"schema":1}`))
	if problem != nil || minimal.Step != nil || minimal.Total != nil || len(minimal.Metrics) != 0 {
		t.Fatalf("minimal = %+v %v", minimal, problem)
	}
	if _, problem := ParseProgress([]byte(`{"schema":1,"message":{"en":"` + strings.Repeat("x", ProgressMaxBytes) + `"}}`)); problem == nil || problem.Reason != ResultTooLarge {
		t.Fatalf("too large: %v", problem)
	}
	for _, tc := range progressCases {
		t.Run(tc.name, func(t *testing.T) {
			_, problem := ParseProgress([]byte(tc.file))
			if problem == nil || problem.Reason != tc.reason || problem.Path != tc.path {
				t.Fatalf("problem = %+v, want %s at %q", problem, tc.reason, tc.path)
			}
		})
	}
}

// The progress JSON Schema in docs/reference is the parser's.
func TestProgressSchemaFileIsTheParser(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "docs", "reference", "app-progress.schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	schema, ok := decodeNumber(t, string(raw)).(map[string]any)
	if !ok {
		t.Fatal("the schema is not a JSON object")
	}
	v := schemaValidator{root: schema}
	for _, ok := range []string{progressExample, `{"schema":1}`} {
		if err := v.validate(decodeNumber(t, ok), schema, ""); err != "" {
			t.Fatalf("the schema refuses a valid file at %s", err)
		}
	}
	for _, tc := range progressCases {
		if tc.reason != ResultSchema {
			continue
		}
		if err := v.validate(decodeNumber(t, tc.file), schema, ""); err == "" {
			t.Fatalf("%s: the schema accepts a file the parser refuses", tc.name)
		}
	}
	metrics := schema["properties"].(map[string]any)["metrics"].(map[string]any)
	if metrics["maxItems"].(json.Number).String() != "8" || ProgressMaxMetrics != 8 {
		t.Fatal("the schema's bounds differ from the parser's")
	}
}
