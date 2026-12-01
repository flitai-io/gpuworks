package main

import (
	"slices"
	"testing"

	"gpuworks.ai/gpuworks/apps/internal/apptest"
	"gpuworks.ai/gpuworks/internal/appspec"
)

// The compose file passes the platform's reader, and the job declares
// exactly the parameters the binary reads.
func TestComposeMatchesTheBinary(t *testing.T) {
	spec := apptest.Load(t, ".")
	if spec.Name != appName {
		t.Fatalf("app name %q", spec.Name)
	}
	job := apptest.Job(t, spec, jobName)
	apptest.SameParams(t, job, testParams)
	apptest.PassesParamsThroughEnvironment(t, job)
	if job.Job.GPUs.Min != 1 || !job.Job.GPUs.Exclusive || job.Job.Network != appspec.NetworkHost {
		t.Fatalf("job %+v", job.Job)
	}
	if !slices.Equal(job.Command, []string{"comm-test-app", jobName, "--data", "/data"}) {
		t.Fatalf("job command %v", job.Command)
	}
	// The rank contract comes from the platform, not from the form.
	for _, p := range job.Job.Params {
		if slices.Contains([]string{envNNodes, envNodeRank, envMasterAddr, envMasterPort}, p.Name) {
			t.Fatalf("%s is declared as a job parameter", p.Name)
		}
	}
	web := spec.Resident()
	if web == nil || web.Web == nil || !web.Web.BasePath || web.Web.HealthPath != "/healthz" ||
		!slices.Equal(web.Command, []string{"comm-test-app", "serve", "--data", "/data"}) ||
		len(web.Volumes) != 1 || !web.Volumes[0].ReadOnly {
		t.Fatalf("resident %+v", web)
	}
	if web.Image != job.Image {
		t.Fatalf("web and job images differ: %s %s", web.Image, job.Image)
	}
}
