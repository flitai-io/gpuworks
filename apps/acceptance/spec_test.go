package main

import (
	"slices"
	"strconv"
	"testing"

	"gpuworks.ai/gpuworks/apps/acceptance/internal/burn"
	"gpuworks.ai/gpuworks/apps/acceptance/internal/dcgm"
	"gpuworks.ai/gpuworks/apps/acceptance/internal/fio"
	"gpuworks.ai/gpuworks/apps/acceptance/internal/kit"
	"gpuworks.ai/gpuworks/apps/acceptance/internal/nccl"
	"gpuworks.ai/gpuworks/apps/acceptance/internal/nvbw"
	"gpuworks.ai/gpuworks/apps/acceptance/internal/platformapi"
	"gpuworks.ai/gpuworks/apps/acceptance/internal/stress"
	"gpuworks.ai/gpuworks/apps/acceptance/internal/suite"
	"gpuworks.ai/gpuworks/apps/internal/apptest"
	"gpuworks.ai/gpuworks/internal/appspec"
)

const image = "gpuworks/app-acceptance:0.4.0"

// paramTables are the parameters each job's code reads.
var paramTables = map[string][]kit.Param{
	dcgm.Job:        dcgm.ParamTable(),
	burn.Job:        burn.ParamTable(),
	nvbw.Job:        nvbw.ParamTable(),
	nccl.Single.Job: nccl.Single.ParamTable(),
	nccl.Multi.Job:  nccl.Multi.ParamTable(),
	nccl.NIC.Job:    nccl.NIC.ParamTable(),
	fio.Job:         fio.ParamTable(),
	stress.Job:      stress.ParamTable(),
}

// The compose file passes the platform's reader; it has one resident
// service and one job per subcommand of the binary, all on one image; each
// job declares exactly the parameters its code reads; the suite catalog
// orders the same jobs.
func TestComposeMatchesTheBinary(t *testing.T) {
	spec := apptest.Load(t, ".")
	if spec.Name != kit.AppName {
		t.Fatalf("app name %q", spec.Name)
	}
	web := spec.Resident()
	if web == nil || web.Web == nil || !web.Web.BasePath || web.Web.HealthPath != "/healthz" {
		t.Fatalf("resident %+v", web)
	}
	if !slices.Equal(web.Command, []string{"acceptance-app", "serve", "--data", "/data", "--instance", "/instance"}) {
		t.Fatalf("web command %v", web.Command)
	}
	// The resident writes suites (instance data) and the editable presets
	// (app data), so both are read-write.
	if len(web.Volumes) != 2 || web.Volumes[0].ReadOnly || web.Volumes[0].Target != "/data" || web.Volumes[0].Base != appspec.VarAppData ||
		web.Volumes[1].ReadOnly || web.Volumes[1].Target != "/instance" || web.Volumes[1].Base != appspec.VarInstanceData {
		t.Fatalf("web volumes %+v", web.Volumes)
	}
	var caps []string
	for _, c := range spec.Capabilities() {
		caps = append(caps, c.Name)
	}
	for _, want := range []string{appspec.CapPlatformJobs, appspec.CapPrivileged, appspec.CapConsoleOrigin} {
		if !slices.Contains(caps, want) {
			t.Errorf("capabilities %v lack %s", caps, want)
		}
	}

	var jobs, subcommands []string
	for _, j := range spec.Jobs() {
		jobs = append(jobs, j.Name)
	}
	for _, j := range app.Jobs {
		subcommands = append(subcommands, j.Name)
	}
	if !slices.Equal(subcommands, jobs) {
		t.Fatalf("compose jobs %v, binary jobs %v", jobs, subcommands)
	}
	ordered := slices.Clone(suite.TestOrder)
	slices.Sort(ordered)
	sorted := slices.Clone(jobs)
	slices.Sort(sorted)
	if !slices.Equal(ordered, sorted) {
		t.Fatalf("suite tests %v, jobs %v", suite.TestOrder, jobs)
	}
	for _, job := range spec.Jobs() {
		sameParams(t, job, paramTables[job.Name])
		apptest.PassesParamsThroughEnvironment(t, job)
		if !slices.Equal(job.Command, []string{"acceptance-app", job.Name, "--data", "/data"}) {
			t.Errorf("%s: command %v", job.Name, job.Command)
		}
		if job.Volumes[0].Target != "/data" || job.Volumes[0].ReadOnly || job.Volumes[0].Base != appspec.VarAppData {
			t.Errorf("%s: volumes %+v", job.Name, job.Volumes)
		}
		if job.Image != web.Image || job.Image != image {
			t.Errorf("%s: image %s, viewer %s", job.Name, job.Image, web.Image)
		}
		if job.Job.ResultPage != "run" {
			t.Errorf("%s: result page %q", job.Name, job.Job.ResultPage)
		}
	}

	// GPU tests take cards (NVIDIA only); storage and CPU tests take none.
	for _, name := range []string{dcgm.Job, burn.Job, nvbw.Job, nccl.Single.Job, nccl.Multi.Job, nccl.NIC.Job} {
		j := apptest.Job(t, spec, name)
		if j.Job.GPUs.Min != 1 || !slices.Equal(j.Job.GPUs.Vendors, []string{"nvidia"}) {
			t.Errorf("%s: gpus %+v", name, j.Job.GPUs)
		}
	}
	for _, name := range []string{fio.Job, stress.Job} {
		if j := apptest.Job(t, spec, name); j.Job.GPUs.Min != 0 {
			t.Errorf("%s: gpus %+v", name, j.Job.GPUs)
		}
	}
	// Only nccl-nic is privileged (RDMA devices on one node), with nccl-multi
	// on the host network; nccl-multi alone spans nodes.
	for _, j := range spec.Jobs() {
		if j.Privileged != (j.Name == nccl.NIC.Job) {
			t.Errorf("%s: privileged %v", j.Name, j.Privileged)
		}
		host := j.Name == nccl.NIC.Job || j.Name == nccl.Multi.Job
		if (j.Job.Network == appspec.NetworkHost) != host {
			t.Errorf("%s: network %q", j.Name, j.Job.Network)
		}
		if j.Job.MultiNode() != (j.Name == nccl.Multi.Job) {
			t.Errorf("%s: nodes %+v", j.Name, j.Job.Nodes)
		}
	}
	multi := apptest.Job(t, spec, nccl.Multi.Job)
	if multi.Job.Nodes != (appspec.NodeRange{Min: 2, Max: 64}) || multi.ShmBytes != 1<<30 {
		t.Errorf("nccl-multi %+v shm %d", multi.Job.Nodes, multi.ShmBytes)
	}
	// The pages: run (a run's result) and suite (a suite's report).
	var pages []string
	for _, p := range web.Web.Pages {
		pages = append(pages, p.Key)
	}
	if !slices.Equal(pages, []string{"run", "suite"}) {
		t.Errorf("pages %v", pages)
	}
	var apis []string
	for _, a := range web.APIs {
		apis = append(apis, a.Path)
	}
	if !slices.Equal(apis, []string{"/api/runs", "/api/suites"}) {
		t.Errorf("apis %v", apis)
	}
}

// The shipped presets name only the app's tests, at their scopes, with
// parameters the jobs accept.
func TestPresetsFitTheJobs(t *testing.T) {
	spec := apptest.Load(t, ".")
	var cat suite.Catalog
	for _, name := range suite.TestOrder {
		j := apptest.Job(t, spec, name)
		tst := suite.Test{Name: name, Scope: suite.PerNode, NoGPUs: j.Job.GPUs.Min == 0}
		if j.Job.Nodes.Min > 1 {
			tst.Scope = suite.Cluster
		}
		for _, p := range paramTables[name] {
			def := p.Default
			tst.Params = append(tst.Params, jobParam(p, &def))
		}
		cat.Tests = append(cat.Tests, tst)
	}
	presets := suite.Builtin()
	for _, name := range []string{"quick", "standard", "full"} {
		pr, ok := presets.Preset(name)
		if !ok {
			t.Fatalf("no preset %s", name)
		}
		steps, err := pr.SuiteSteps(cat)
		if err != nil {
			t.Fatal(err)
		}
		def := suite.Definition{ID: "acc-20261202-000000-000000", Nodes: []suite.Target{{UUID: "a"}}, Steps: steps, BusyWaitSeconds: pr.BusyWaitMinutes * 60}
		if err := suite.Validate(def, cat); err != nil {
			t.Errorf("preset %s: %v", name, err)
		}
	}
}

// jobParam is a code parameter as the platform's form dictionary lists it.
func jobParam(p kit.Param, def *string) platformapi.JobParam {
	return platformapi.JobParam{Name: p.Name, Type: string(p.Type), Default: def, Min: p.Min, Max: p.Max, Options: p.Options}
}

func sameParams(t *testing.T, job *appspec.Service, table []kit.Param) {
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
			t.Errorf("%s.%s: declared default %v, code %q", job.Name, d.Name, d.Default, c.Default)
		}
		if !sameBound(d.Min, c.Min) || !sameBound(d.Max, c.Max) {
			t.Errorf("%s: declared range [%s, %s], code [%s, %s]", d.Name, bound(d.Min), bound(d.Max), bound(c.Min), bound(c.Max))
		}
		if !slices.Equal(d.Options, c.Options) {
			t.Errorf("%s: declared options %v, code %v", d.Name, d.Options, c.Options)
		}
	}
	var asked []string
	if _, err := kit.ReadParams(table, func(name string) (string, bool) {
		asked = append(asked, name)
		return "", false
	}); err != nil {
		t.Errorf("the code's defaults do not pass the binary's own checks: %v", err)
	}
	if !slices.Equal(asked, dn) {
		t.Errorf("the binary reads %v from the environment, the job declares %v", asked, dn)
	}
	resolvedDefaults := job.Job.Defaults()
	if _, err := kit.ReadParams(table, func(name string) (string, bool) {
		v, ok := resolvedDefaults[name]
		return v, ok
	}); err != nil {
		t.Errorf("declared defaults refused by the binary: %v", err)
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
