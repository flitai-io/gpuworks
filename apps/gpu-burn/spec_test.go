package main

import (
	"slices"
	"testing"

	"gpuworks.ai/gpuworks/apps/internal/apptest"
	"gpuworks.ai/gpuworks/internal/appspec"
)

// The compose file passes the platform's reader, and the burn job declares
// exactly the parameters the binary reads.
func TestComposeMatchesTheBinary(t *testing.T) {
	spec := apptest.Load(t, ".")
	if spec.Name != appName {
		t.Fatalf("app name %q", spec.Name)
	}
	job := apptest.Job(t, spec, jobName)
	apptest.SameParams(t, job, burnParams)
	apptest.PassesParamsThroughEnvironment(t, job)
	if job.Job.GPUs.Min != 1 || !job.Job.GPUs.Exclusive {
		t.Fatalf("gpus %+v", job.Job.GPUs)
	}
	if !slices.Equal(job.Command, []string{"gpu-burn-app", jobName, "--data", "/data"}) {
		t.Fatalf("job command %v", job.Command)
	}
	if len(job.Volumes) != 1 || job.Volumes[0].Target != "/data" || job.Volumes[0].ReadOnly || job.Volumes[0].Base != appspec.VarAppData {
		t.Fatalf("job volumes %+v", job.Volumes)
	}

	web := spec.Resident()
	if web == nil || web.Web == nil || !web.Web.BasePath || web.Web.HealthPath != "/healthz" {
		t.Fatalf("resident %+v", web)
	}
	if !slices.Equal(web.Command, []string{"gpu-burn-app", "serve", "--data", "/data"}) {
		t.Fatalf("web command %v", web.Command)
	}
	if len(web.Volumes) != 1 || !web.Volumes[0].ReadOnly || web.Volumes[0].Target != "/data" {
		t.Fatalf("web volumes %+v", web.Volumes)
	}
	if web.Image != job.Image {
		t.Fatalf("web and job images differ: %s %s", web.Image, job.Image)
	}
}
