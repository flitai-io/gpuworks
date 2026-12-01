package appspec

import (
	"reflect"
	"strings"
	"testing"
)

func TestJobProblems(t *testing.T) {
	job := func(lines ...string) string { return doc("", jobService(nil, lines)) }
	at := "services.burn.x-gpuworks.job."
	runProblemCases(t, []problemCase{
		{"unknown job field", job("retries: 3"), []string{at + "retries " + CodeExtensionKeyUnknown}},
		{"no title", doc("", strings.Replace(jobService(nil, nil), "title: {en: Burn, zh: 烤机}", "description: {en: d, zh: d}", 1)), []string{"services.burn.x-gpuworks.job.title " + CodeFieldRequired}},
		{"job not a mapping", doc("", service("burn", "image: a", "profiles: [job]", "x-gpuworks: {job: yes}")), []string{at[:len(at)-1] + " " + CodeWrongType}},
		{"shared GPUs", job("gpus: {min: 1, exclusive: false}"), []string{at + "gpus.exclusive " + CodeGPUsShared}},
		{"negative min", job("gpus: {min: -1}"), []string{at + "gpus.min " + CodeGPUsMin}},
		{"min not an integer", job("gpus: {min: one}"), []string{at + "gpus.min " + CodeWrongType}},
		{"gpus field", job("gpus: {max: 2}"), []string{at + "gpus.max " + CodeExtensionKeyUnknown}},
		{"network", job("network: bridge"), []string{at + "network " + CodeNetworkUnsupported}},
	})
}

func TestParamProblems(t *testing.T) {
	// params builds a job whose environment references each of refs, written
	// as the inside of ${...}.
	params := func(list string, refs ...string) string {
		env := []string{}
		for _, r := range refs {
			name, _, _ := strings.Cut(r, ":-")
			env = append(env, name+`: "${`+r+`}"`)
		}
		return doc("", jobBlock{env: "{" + strings.Join(env, ", ") + "}", params: list}.yaml())
	}
	at := "services.burn.x-gpuworks.job.params[0]."
	runProblemCases(t, []problemCase{
		{"lower-case name", params("[{name: duration, type: int}]"), []string{at + "name " + CodeParamName}},
		{"platform prefix", params("[{name: GPUWORKS_X, type: int}]"), []string{at + "name " + CodeParamNameReserved}},
		{"no name", params("[{type: int}]"), []string{at + "name " + CodeFieldRequired}},
		{"no type", params("[{name: N}]", "N"), []string{at + "type " + CodeFieldRequired}},
		{"duplicate", params("[{name: N, type: int}, {name: N, type: string}]", "N"), []string{"services.burn.x-gpuworks.job.params[1].name " + CodeParamDuplicate}},
		{"bad type", params("[{name: N, type: float}]", "N"), []string{at + "type " + CodeParamType}},
		{"int default", params("[{name: N, type: int, default: abc}]", "N:-abc"), []string{at + "default " + CodeParamDefault}},
		{"fractional int default", params("[{name: N, type: int, default: 1.5}]", "N:-1.5"), []string{at + "default " + CodeParamDefault}},
		{"number default", params("[{name: N, type: number, default: fast}]", "N:-fast"), []string{at + "default " + CodeParamDefault}},
		{"bool default", params("[{name: N, type: bool, default: yes}]", "N:-yes"), []string{at + "default " + CodeParamDefault}},
		{"below min", params("[{name: N, type: int, default: 5, min: 10}]", "N:-5"), []string{at + "default " + CodeParamDefaultRange}},
		{"above max", params("[{name: N, type: number, default: 2.5, max: 2}]", "N:-2.5"), []string{at + "default " + CodeParamDefaultRange}},
		{"min above max", params("[{name: N, type: int, min: 10, max: 1}]", "N"), []string{at + "max " + CodeParamRangeInvalid}},
		{"min on a string", params("[{name: N, type: string, min: 1}]", "N"), []string{at + "min " + CodeParamRangeType}},
		{"min not a number", params("[{name: N, type: int, min: low}]", "N"), []string{at + "min " + CodeWrongType}},
		{"enum without options", params("[{name: N, type: enum, default: a}]", "N:-a"), []string{at + "options " + CodeParamOptionsMissing}},
		{"enum with empty options", params("[{name: N, type: enum, options: []}]", "N"), []string{at + "options " + CodeParamOptionsMissing}},
		{"options on an int", params("[{name: N, type: int, options: [a]}]", "N"), []string{at + "options " + CodeParamOptionsType}},
		{"option twice", params("[{name: N, type: enum, options: [a, a]}]", "N"), []string{at + "options[1] " + CodeParamOptionDup}},
		{"default not an option", params("[{name: N, type: enum, options: [a, b], default: c}]", "N:-c"), []string{at + "default " + CodeParamDefaultOption}},
		{"param field", params("[{name: N, type: int, secret: true}]", "N"), []string{at + "secret " + CodeExtensionKeyUnknown}},
		{"param title", params("[{name: N, type: int, title: {en: n}}]", "N"), []string{at + "title " + CodeTextIncomplete}},
		{"required not a bool", params("[{name: N, type: int, required: 1}]", "N"), []string{at + "required " + CodeWrongType}},
		{"params not a list", params("{name: N}"), []string{"services.burn.x-gpuworks.job.params " + CodeWrongType}},
	})
}

func TestVariableProblems(t *testing.T) {
	gw := "x-gpuworks: {gateway: true}"
	env := func(value string) string { return `environment: {V: "` + value + `"}` }
	runProblemCases(t, []problemCase{
		// Interpolation forms.
		{"unbraced", doc("", webService(env("$GPUWORKS_WEB_PORT"))), []string{"services.web.environment.V " + CodeInterpolationUnsupported}},
		{"dash default", doc("", webService(env("${GPUWORKS_WEB_PORT-80}"))), []string{"services.web.environment.V " + CodeInterpolationUnsupported}},
		{"required form", doc("", webService(env("${GPUWORKS_WEB_PORT:?set it}"))), []string{"services.web.environment.V " + CodeInterpolationUnsupported}},
		{"alternative form", doc("", webService(env("${GPUWORKS_WEB_PORT:+x}"))), []string{"services.web.environment.V " + CodeInterpolationUnsupported}},
		{"nested default", doc("", webService(env("${GPUWORKS_WEB_PORT:-${P}}"))), []string{"services.web.environment.V " + CodeInterpolationUnsupported}},
		{"lone dollar", doc("", webService(env("cost $"))), []string{"services.web.environment.V " + CodeInterpolationInvalid}},
		{"dollar digit", doc("", webService(env("$5"))), []string{"services.web.environment.V " + CodeInterpolationInvalid}},
		{"unclosed", doc("", webService(env("${GPUWORKS_WEB_PORT"))), []string{"services.web.environment.V " + CodeInterpolationInvalid}},
		// Platform variables.
		{"no default", doc("", webService(web, env("${GPUWORKS_WEB_PORT}"))), []string{"services.web.environment.V " + CodePlatformDefaultMissing}},
		{"unknown platform variable", doc("", webService(env("${GPUWORKS_NODE:-a}"))), []string{"services.web.environment.V " + CodePlatformVariableUnknown}},
		{"data directory in environment", doc("", webService(env("${GPUWORKS_APP_DATA:-./d}"))), []string{"services.web.environment.V " + CodeDataVariablePlacement}},
		{"web port without web", doc("", webService(`command: [serve, "${GPUWORKS_WEB_PORT:-80}"]`)), []string{"services.web.command[1] " + CodeVariableNeedsCapability}},
		{"web host on a job", doc("", jobService([]string{`command: [serve, "${GPUWORKS_WEB_HOST:-0.0.0.0}"]`}, nil)), []string{"services.burn.command[1] " + CodeVariableNeedsCapability}},
		{"identity secret without web", doc("", webService(env("${GPUWORKS_IDENTITY_SECRET:-}"))), []string{"services.web.environment.V " + CodeVariableNeedsCapability}},
		{"base path without base_path", doc("", webService(web, env("${GPUWORKS_BASE_PATH:-/}"))), []string{"services.web.environment.V " + CodeVariableNeedsCapability}},
		{"gateway without gateway", doc("", webService(env("${GPUWORKS_GATEWAY_KEY:-}"))), []string{"services.web.environment.V " + CodeVariableNeedsCapability}},
		{"unsafe default in a string command", doc("", webService(gw, `command: "run ${GPUWORKS_GATEWAY_KEY:-a b}"`)), []string{"services.web.command " + CodeCommandDefault}},
		// The resident service takes only platform variables.
		{"variable in the resident service", doc("", webService(env("${HOME:-/root}"))), []string{"services.web.environment.V " + CodeVariableInResident}},
		// A job takes only its parameters, each used, with its default.
		{"undeclared variable", doc("", jobBlock{env: `{N: "${N:-5}", M: "${M}"}`}.yaml()), []string{"services.burn.environment.M " + CodeVariableUndeclared}},
		{"unreferenced parameter", doc("", jobBlock{env: "{A: b}"}.yaml()), []string{"services.burn.x-gpuworks.job.params[0] " + CodeParamUnreferenced}},
		{"default differs", doc("", jobBlock{env: `{N: "${N:-6}"}`}.yaml()), []string{"services.burn.environment.N " + CodeParamDefaultDiffers}},
		{"default written, none declared", doc("", jobBlock{env: `{N: "${N:-6}"}`, params: "[{name: N, type: int}]"}.yaml()), []string{"services.burn.environment.N " + CodeParamDefaultDiffers}},
		{"declared default not written", doc("", jobBlock{env: `{N: "${N}"}`}.yaml()), []string{"services.burn.environment.N " + CodeParamRefNoDefault}},
		{"parameter in a string command", doc("", jobBlock{env: "-", svc: []string{`command: "burn ${N:-5}"`}}.yaml()), []string{"services.burn.command " + CodeCommandParam}},
	})
}

// A file with several independent mistakes reports each, in document order,
// in one pass.
func TestEveryProblemIsReportedInOnePass(t *testing.T) {
	yaml := "name: Demo\n" + // bad name
		"version: \"3\"\n" + // refused key
		"x-gpuworks:\n" +
		"  schema: 3\n" + // unsupported schema
		"  title: {en: Demo, zh: 演示}\n" +
		"  description: {en: A demo, zh: 演示应用}\n" +
		"services:\n" +
		"  web:\n" +
		"    image: example/web:1\n" +
		"    restart: always\n" + // refused key
		"    command: [serve, \"${GPUWORKS_WEB_PORT}\"]\n" + // no default, no web
		"  burn:\n" +
		"    image: example/burn:1\n" +
		"    profiles: [job]\n" +
		"    environment: {N: \"${N:-5}\"}\n" + // param default differs
		"    x-gpuworks:\n" +
		"      job:\n" +
		"        title: {en: Burn, zh: 烤机}\n" +
		"        gpus: {exclusive: false}\n" + // shared GPUs
		"        params: [{name: N, type: int, default: 6}]\n"
	want := []Problem{
		{Path: "name", Line: 1, Column: 7, Code: CodeNameInvalid},
		{Path: "version", Line: 2, Column: 1, Code: CodeKeyUnsupported},
		{Path: "x-gpuworks.schema", Line: 4, Column: 11, Code: CodeSchemaUnsupported},
		{Path: "services.web.restart", Line: 10, Column: 5, Code: CodeKeyUnsupported},
		{Path: "services.web.command[1]", Line: 11, Column: 22, Code: CodePlatformDefaultMissing},
		{Path: "services.web.command[1]", Line: 11, Column: 22, Code: CodeVariableNeedsCapability},
		{Path: "services.burn.environment.N", Line: 15, Column: 22, Code: CodeParamDefaultDiffers},
		{Path: "services.burn.x-gpuworks.job.gpus.exclusive", Line: 19, Column: 27, Code: CodeGPUsShared},
	}
	for range 3 {
		spec, problems := Parse([]byte(yaml))
		if spec != nil {
			t.Fatal("spec for a broken file")
		}
		got := make([]Problem, len(problems))
		for i, p := range problems {
			got[i] = Problem{Path: p.Path, Line: p.Line, Column: p.Column, Code: p.Code}
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("problems =\n%#v\nwant\n%#v", got, want)
		}
	}
	_, problems := Parse([]byte(yaml))
	if p := problems[6]; p.Params["declared"] != "6" || p.Params["written"] != "5" || p.Params["param"] != "N" {
		t.Fatalf("params = %v", p.Params)
	}
}
