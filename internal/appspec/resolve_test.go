package appspec

import (
	"reflect"
	"testing"
)

var platformValues = Values{
	WebPort:        28001,
	BasePath:       "/apps/gpu-burn/",
	GatewayURL:     "http://127.0.0.1:28002/v1",
	GatewayKey:     "sk-app",
	GatewayPort:    28002,
	AppData:        "/mnt/storage/.gpuworks/apps/gpu-burn",
	InstanceData:   "/mnt/storage/.gpuworks/apps/gpu-burn/app-0123456789ab",
	IdentitySecret: "s3cret",
}

func TestResolveResidentService(t *testing.T) {
	spec := mustParse(t, readFixture(t, "gpu-burn"))
	got, problems := spec.Resolve("web", platformValues, nil)
	if len(problems) > 0 {
		t.Fatal(problems)
	}
	want := Resolved{
		Service: "web",
		Image:   "python:3.12-slim",
		Command: []string{"python3", "-m", "http.server", "28001", "--bind", "127.0.0.1", "--directory", "/data"},
		Binds:   []Bind{{Source: "/mnt/storage/.gpuworks/apps/gpu-burn", Target: "/data", ReadOnly: true}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("resolved =\n%+v\nwant\n%+v", got, want)
	}
}

// With its declared defaults, a job resolves to what plain compose makes of
// the file without the platform's variables: the parameter's default, $$
// read as $.
func TestResolveJobWithDefaultsMatchesPlainCompose(t *testing.T) {
	spec := mustParse(t, readFixture(t, "gpu-burn"))
	got, problems := spec.Resolve("burn", platformValues, nil)
	if len(problems) > 0 {
		t.Fatal(problems)
	}
	want := Resolved{
		Service:     "burn",
		Image:       "oguzpastirmaci/gpu-burn:latest",
		Entrypoint:  []string{"sh", "-c", `./gpu_burn "$DURATION" 2>&1 | tee "/data/burn-$(date +%Y%m%d-%H%M%S).log"`},
		Environment: []EnvVar{{Name: "DURATION", Value: "600"}},
		Binds:       []Bind{{Source: "/mnt/storage/.gpuworks/apps/gpu-burn", Target: "/data"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("resolved =\n%+v\nwant\n%+v", got, want)
	}
	// The defaults passed explicitly give the same.
	again, problems := spec.Resolve("burn", platformValues, spec.Services[1].Job.Defaults())
	if len(problems) > 0 || !reflect.DeepEqual(again, want) {
		t.Fatalf("explicit defaults: %+v %v", again, problems)
	}
	over, problems := spec.Resolve("burn", platformValues, map[string]string{"DURATION": "60"})
	if len(problems) > 0 || !reflect.DeepEqual(over.Environment, []EnvVar{{Name: "DURATION", Value: "60"}}) {
		t.Fatalf("DURATION=60: %+v %v", over.Environment, problems)
	}
}

func TestResolveChecksParameters(t *testing.T) {
	burn := mustParse(t, readFixture(t, "gpu-burn"))
	tools := mustParse(t, readFixture(t, "job-only"))
	for _, tc := range []struct {
		name    string
		spec    *Spec
		service string
		params  map[string]string
		want    []string // "path CODE"
	}{
		{"below min", burn, "burn", map[string]string{"DURATION": "5"}, []string{"params.DURATION " + CodeParamValueRange}},
		{"not an int", burn, "burn", map[string]string{"DURATION": "abc"}, []string{"params.DURATION " + CodeParamValue}},
		{"unknown parameter", burn, "burn", map[string]string{"SPEED": "1"}, []string{"params.SPEED " + CodeParamUnknown}},
		{"parameter for the resident service", burn, "web", map[string]string{"DURATION": "60"}, []string{"params.DURATION " + CodeParamUnknown}},
		{"missing required", tools, "convert", map[string]string{"FORMAT": ""}, []string{"params.FORMAT " + CodeParamRequired}},
		{"not an option", tools, "convert", map[string]string{"FORMAT": "xml"}, []string{"params.FORMAT " + CodeParamValueOption}},
		{"not a bool", tools, "convert", map[string]string{"SHUFFLE": "yes"}, []string{"params.SHUFFLE " + CodeParamValue}},
		{"unknown service", burn, "db", nil, []string{" " + CodeServiceUnknown}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, problems := tc.spec.Resolve(tc.service, platformValues, tc.params)
			if got := keys(problems); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("problems = %q, want %q (%v)", got, tc.want, problems)
			}
		})
	}
}

func TestResolveRequiredParameterWithoutDefault(t *testing.T) {
	spec := mustParse(t, []byte(doc("", jobBlock{env: `{N: "${N}"}`, params: "[{name: N, type: number, required: true, min: 0.5, max: 2}]"}.yaml())))
	if _, problems := spec.Resolve("burn", Values{}, nil); !reflect.DeepEqual(keys(problems), []string{"params.N " + CodeParamRequired}) {
		t.Fatalf("problems = %v", problems)
	}
	if _, problems := spec.Resolve("burn", Values{}, map[string]string{"N": "2.5"}); !reflect.DeepEqual(keys(problems), []string{"params.N " + CodeParamValueRange}) {
		t.Fatalf("problems = %v", problems)
	}
	got, problems := spec.Resolve("burn", Values{}, map[string]string{"N": "1.5"})
	if len(problems) > 0 || got.Environment[0].Value != "1.5" {
		t.Fatalf("N=1.5: %+v %v", got, problems)
	}
	// An optional parameter left out is empty, as an unset variable is
	// under compose.
	spec = mustParse(t, []byte(doc("", jobBlock{env: `{N: "x${N}y"}`, params: "[{name: N, type: string}]"}.yaml())))
	if got, problems := spec.Resolve("burn", Values{}, nil); len(problems) > 0 || got.Environment[0].Value != "xy" {
		t.Fatalf("optional: %+v %v", got, problems)
	}
}

// Every platform variable resolves to the platform's value, never its
// default; data directories bind parents first.
func TestResolvePlatformVariables(t *testing.T) {
	spec := mustParse(t, []byte(doc("data: {prefer: shared}", webService(
		`command: "serve ${GPUWORKS_WEB_HOST:-0.0.0.0}:${GPUWORKS_WEB_PORT:-80} --root ${GPUWORKS_BASE_PATH:-/} --price $$5"`,
		`environment:`,
		`  URL: ${GPUWORKS_GATEWAY_URL:-http://localhost/v1}`,
		`  KEY: ${GPUWORKS_GATEWAY_KEY:-}`,
		`  PORT: ${GPUWORKS_GATEWAY_PORT:-81}`,
		`  SECRET: ${GPUWORKS_IDENTITY_SECRET:-}`,
		`volumes:`,
		`  - ${GPUWORKS_INSTANCE_DATA:-./i}/out/runs:/data/out/runs`,
		`  - ${GPUWORKS_APP_DATA:-./a}:/data`,
		`  - ${GPUWORKS_INSTANCE_DATA:-./i}/out:/data/out:ro`,
		"x-gpuworks: {web: {base_path: true}, gateway: true}"))))
	got, problems := spec.Resolve("web", platformValues, nil)
	if len(problems) > 0 {
		t.Fatal(problems)
	}
	want := Resolved{
		Service: "web",
		Image:   "example/web:1",
		Command: []string{"serve", "127.0.0.1:28001", "--root", "/apps/gpu-burn/", "--price", "$5"},
		Environment: []EnvVar{
			{Name: "URL", Value: "http://127.0.0.1:28002/v1"},
			{Name: "KEY", Value: "sk-app"},
			{Name: "PORT", Value: "28002"},
			{Name: "SECRET", Value: "s3cret"},
		},
		Binds: []Bind{
			{Source: "/mnt/storage/.gpuworks/apps/gpu-burn", Target: "/data"},
			{Source: "/mnt/storage/.gpuworks/apps/gpu-burn/app-0123456789ab/out", Target: "/data/out", ReadOnly: true},
			{Source: "/mnt/storage/.gpuworks/apps/gpu-burn/app-0123456789ab/out/runs", Target: "/data/out/runs"},
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("resolved =\n%+v\nwant\n%+v", got, want)
	}
	// A variable the service uses needs a value.
	_, problems = spec.Resolve("web", Values{WebPort: 1, GatewayURL: "u", GatewayKey: "k", GatewayPort: 2, AppData: "/a", InstanceData: "/i", IdentitySecret: "s"}, nil)
	if !reflect.DeepEqual(keys(problems), []string{" " + CodePlatformValueMissing}) || problems[0].Params["variable"] != VarBasePath {
		t.Fatalf("problems = %v", problems)
	}
}
