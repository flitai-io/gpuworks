// Package apptest holds the apps' compose files to the platform's own
// reader in tests: each app's compose.yaml must pass it with no problem,
// and a job receives each parameter it declares through the environment
// variable of the same name. It is test support only; no app binary
// imports it.
package apptest

import (
	"testing"

	"gpuworks.ai/gpuworks/internal/appspec"
)

// Load parses the app in dir with the platform's reader and fails on any
// problem.
func Load(t *testing.T, dir string) *appspec.Spec {
	t.Helper()
	spec, problems, err := appspec.LoadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range problems {
		t.Errorf("%s", p)
	}
	if len(problems) > 0 {
		t.FailNow()
	}
	return spec
}

// Job returns the job service named name.
func Job(t *testing.T, spec *appspec.Spec, name string) *appspec.Service {
	t.Helper()
	svc, ok := spec.Service(name)
	if !ok || svc.Job == nil {
		t.Fatalf("compose file has no job %q", name)
	}
	return svc
}

// PassesParamsThroughEnvironment fails unless the job's environment sets
// each declared parameter from the variable of the same name, which is how
// the binary receives it.
func PassesParamsThroughEnvironment(t *testing.T, job *appspec.Service) {
	t.Helper()
	env := map[string]string{}
	for _, e := range job.Environment {
		env[e.Name] = e.Value
	}
	for _, p := range job.Job.Params {
		want := "${" + p.Name + "}"
		if p.Default != nil {
			want = "${" + p.Name + ":-" + *p.Default + "}"
		}
		if env[p.Name] != want {
			t.Errorf("environment %s = %q, want %q", p.Name, env[p.Name], want)
		}
	}
}

// Result parses a job's result file with the platform's own reader and
// fails on any problem: what an app writes is what the platform takes.
func Result(t *testing.T, raw []byte) appspec.JobResult {
	t.Helper()
	r, problem := appspec.ParseResult(raw)
	if problem != nil {
		t.Fatalf("the platform refuses the result file: %v\n%s", problem, raw)
	}
	return r
}
