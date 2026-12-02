package main

import (
	"slices"
	"strconv"
	"testing"

	"gpuworks.ai/gpuworks/apps/acceptance/internal/allreduce"
	"gpuworks.ai/gpuworks/apps/acceptance/internal/burn"
	"gpuworks.ai/gpuworks/apps/acceptance/internal/kit"
	"gpuworks.ai/gpuworks/apps/internal/apptest"
	"gpuworks.ai/gpuworks/internal/appspec"
)

// The compose file passes the platform's reader; it has one resident
// viewer and one job per subcommand of the binary, all on one image; and
// each job declares exactly the parameters its code reads.
func TestComposeMatchesTheBinary(t *testing.T) {
	spec := apptest.Load(t, ".")
	if spec.Name != kit.AppName {
		t.Fatalf("app name %q", spec.Name)
	}
	web := spec.Resident()
	if web == nil || web.Web == nil || !web.Web.BasePath || web.Web.HealthPath != "/healthz" {
		t.Fatalf("resident %+v", web)
	}
	if !slices.Equal(web.Command, []string{"acceptance-app", "serve", "--data", "/data"}) {
		t.Fatalf("web command %v", web.Command)
	}
	if len(web.Volumes) != 1 || !web.Volumes[0].ReadOnly || web.Volumes[0].Target != "/data" || web.Volumes[0].Base != appspec.VarAppData {
		t.Fatalf("web volumes %+v", web.Volumes)
	}

	var jobs, subcommands []string
	for _, j := range spec.Jobs() {
		jobs = append(jobs, j.Name)
	}
	for _, j := range app.Jobs {
		subcommands = append(subcommands, j.Name)
	}
	if !slices.Equal(jobs, []string{burn.Job, allreduce.Job}) || !slices.Equal(subcommands, jobs) {
		t.Fatalf("compose jobs %v, binary jobs %v", jobs, subcommands)
	}
	tables := map[string][]kit.Param{burn.Job: burn.ParamTable(), allreduce.Job: allreduce.ParamTable()}
	for _, job := range spec.Jobs() {
		sameParams(t, job, tables[job.Name])
		apptest.PassesParamsThroughEnvironment(t, job)
		if job.Job.GPUs.Min != 1 || !job.Job.GPUs.Exclusive {
			t.Errorf("%s: gpus %+v", job.Name, job.Job.GPUs)
		}
		if !slices.Equal(job.Command, []string{"acceptance-app", job.Name, "--data", "/data"}) {
			t.Errorf("%s: command %v", job.Name, job.Command)
		}
		if len(job.Volumes) != 1 || job.Volumes[0].Target != "/data" || job.Volumes[0].ReadOnly || job.Volumes[0].Base != appspec.VarAppData {
			t.Errorf("%s: volumes %+v", job.Name, job.Volumes)
		}
		if job.Image != web.Image || job.Image != "gpuworks/app-acceptance:0.2.0" {
			t.Errorf("%s: image %s, viewer %s", job.Name, job.Image, web.Image)
		}
	}

	// Burn-in runs on one node with the default network.
	b := apptest.Job(t, spec, burn.Job)
	if b.Job.MultiNode() || b.Job.Network == appspec.NetworkHost {
		t.Errorf("burn %+v", b.Job)
	}
	// The collective test may span 1 to 64 nodes on the host network and
	// asks for a 1 GiB /dev/shm, which NCCL's shared-memory transport needs
	// (plain compose honours it too).
	ar := apptest.Job(t, spec, allreduce.Job)
	if ar.Job.Network != appspec.NetworkHost || ar.Job.Nodes != (appspec.NodeRange{Min: 1, Max: 64}) || !ar.Job.MultiNode() || ar.ShmBytes != 1<<30 {
		t.Errorf("all-reduce %+v shm %d", ar.Job, ar.ShmBytes)
	}
}

// sameParams fails unless the job declares exactly table: the same names
// in the same order, with the same type, default, bounds and options. It
// also checks that reading the table asks the environment for every
// declared name, so a declared parameter the binary ignores cannot pass,
// and that the declared defaults pass the binary's own checks.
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
			t.Errorf("%s: declared default %v, code %q", d.Name, d.Default, c.Default)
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
