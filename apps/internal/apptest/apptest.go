// Package apptest holds the apps' compose files and their code together in
// tests: each app's compose.yaml must pass the platform's own reader with no
// problem, and each job's declared params must be exactly the parameter
// table its binary reads. It is test support only; no app binary imports it.
package apptest

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/apps/internal/runkit"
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

// SameParams fails unless the job declares exactly table: the same names in
// the same order, with the same type, default, bounds and options. It also
// checks that reading the table asks the environment for every declared
// name, so a declared parameter the binary ignores cannot pass.
func SameParams(t *testing.T, job *appspec.Service, table []runkit.Param) {
	t.Helper()
	declared := job.Job.Params
	var dn, tn []string
	for _, p := range declared {
		dn = append(dn, p.Name)
	}
	for _, p := range table {
		tn = append(tn, p.Name)
	}
	if !slices.Equal(dn, tn) {
		t.Fatalf("job %s declares %v, the binary reads %v", job.Name, dn, tn)
	}
	for i, d := range declared {
		c := table[i]
		if string(d.Type) != string(c.Type) {
			t.Errorf("%s: declared type %s, code %s", d.Name, d.Type, c.Type)
		}
		if d.Default == nil || *d.Default != c.Default {
			t.Errorf("%s: declared default %v, code %q", d.Name, deref(d.Default), c.Default)
		}
		if !sameBound(d.Min, c.Min) || !sameBound(d.Max, c.Max) {
			t.Errorf("%s: declared range [%s, %s], code [%s, %s]", d.Name, bound(d.Min), bound(d.Max), bound(c.Min), bound(c.Max))
		}
		if !slices.Equal(d.Options, c.Options) {
			t.Errorf("%s: declared options %v, code %v", d.Name, d.Options, c.Options)
		}
	}

	var asked []string
	if _, err := runkit.ReadParams(table, func(name string) (string, bool) {
		asked = append(asked, name)
		return "", false
	}); err != nil {
		t.Errorf("the declared defaults do not pass the binary's own checks: %v", err)
	}
	if !slices.Equal(asked, dn) {
		t.Errorf("the binary reads %v from the environment, the job declares %v", asked, dn)
	}

	// The defaults the platform would use pass the binary's checks, and so
	// do the compose defaults of the job's environment.
	resolvedDefaults := job.Job.Defaults()
	if _, err := runkit.ReadParams(table, func(name string) (string, bool) {
		v, ok := resolvedDefaults[name]
		return v, ok
	}); err != nil {
		t.Errorf("declared defaults refused by the binary: %v", err)
	}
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

func sameBound(a, b *float64) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func bound(b *float64) string {
	if b == nil {
		return "-"
	}
	return strconv.FormatFloat(*b, 'f', -1, 64)
}

func deref(s *string) string {
	if s == nil {
		return "<none>"
	}
	return *s
}

// OffersRuns fails unless the app's resident service offers its run records
// to other apps the way runkit's viewer serves them: the API runs below
// /api/runs (GET and HEAD only), the page run at /run taking the required
// id, and the identity secret passed through (runkit.App checks the header
// with it); and viewer serving each below base.
func OffersRuns(t *testing.T, spec *appspec.Spec, viewer http.Handler, base, runID string) {
	t.Helper()
	web := spec.Resident()
	if web == nil || web.Web == nil {
		t.Fatal("no resident web service")
	}
	if len(web.APIs) != 1 || web.APIs[0].Name != "runs" || web.APIs[0].Path != "/api/runs" || !slices.Equal(web.APIs[0].Methods, []string{"GET", "HEAD"}) {
		t.Fatalf("apis %+v", web.APIs)
	}
	page, ok := web.Web.Page("run")
	if !ok || page.Path != "/run" || len(page.Params) != 1 || page.Params[0].Name != "id" || !page.Params[0].Required || page.Params[0].Type != appspec.ParamString {
		t.Fatalf("pages %+v", web.Web.Pages)
	}
	env := map[string]string{}
	for _, e := range web.Environment {
		env[e.Name] = e.Value
	}
	if env[runkit.EnvIdentitySecret] != "${"+appspec.VarIdentitySecret+":-}" {
		t.Fatalf("environment %s = %q", runkit.EnvIdentitySecret, env[runkit.EnvIdentitySecret])
	}
	query, problems := page.Query(map[string]string{"id": runID})
	if len(problems) > 0 {
		t.Fatal(problems)
	}
	for path, want := range map[string]int{
		base + strings.TrimPrefix(web.APIs[0].Path, "/"):                     http.StatusOK,
		base + strings.TrimPrefix(web.APIs[0].Path, "/") + "/" + runID:       http.StatusOK,
		base + strings.TrimPrefix(page.Path, "/") + "?" + query:              http.StatusFound,
		base + strings.TrimPrefix(page.Path, "/") + "?" + query + "&lang=zh": http.StatusFound,
	} {
		rr := httptest.NewRecorder()
		viewer.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, path, nil))
		if rr.Code != want {
			t.Errorf("%s: %d, want %d", path, rr.Code, want)
		}
	}
}
