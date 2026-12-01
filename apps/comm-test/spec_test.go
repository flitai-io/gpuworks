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
	// The job may span 1 to 64 nodes and asks for a 1 GiB /dev/shm, which
	// NCCL's shared-memory transport needs (plain compose honours it too).
	if job.Job.Nodes != (appspec.NodeRange{Min: 1, Max: 64}) || !job.Job.MultiNode() {
		t.Fatalf("job nodes %+v", job.Job.Nodes)
	}
	if job.ShmBytes != 1<<30 {
		t.Fatalf("job shm_size %d", job.ShmBytes)
	}
	// The rank contract comes from the platform, not from the form: each
	// rank variable the binary reads is passed through the environment with
	// the default that makes plain compose a one-node run, and none is a
	// job parameter.
	env := map[string]string{}
	for _, e := range job.Environment {
		env[e.Name] = e.Value
	}
	for name, want := range map[string]string{
		envNNodes:     "${NNODES:-1}",
		envNodeRank:   "${NODE_RANK:-0}",
		envMasterAddr: "${MASTER_ADDR:-127.0.0.1}",
		envMasterPort: "${MASTER_PORT:-29500}",
	} {
		if env[name] != want {
			t.Errorf("environment %s = %q, want %q", name, env[name], want)
		}
		if _, ok := job.Job.Param(name); ok {
			t.Errorf("%s is declared as a job parameter", name)
		}
	}
	// A one-node run, which is what plain compose and a single-node run on
	// the platform both resolve to, reads as one node.
	one, problems := spec.Resolve(jobName, appspec.Values{AppData: "/data"}, nil)
	if len(problems) > 0 {
		t.Fatal(problems)
	}
	oneEnv := map[string]string{}
	for _, e := range one.Environment {
		oneEnv[e.Name] = e.Value
	}
	if world, err := readWorld(func(name string) (string, bool) { v, ok := oneEnv[name]; return v, ok }); err != nil || world.MultiNode() || world.Rank != 0 {
		t.Fatalf("the defaults read as %+v, %v", world, err)
	}
	if one.ShmBytes != 1<<30 {
		t.Fatalf("resolved shm %d", one.ShmBytes)
	}
	// Two ranks of a run get the platform's values.
	rank1, problems := spec.Resolve(jobName, appspec.Values{AppData: "/data",
		Rank: &appspec.RankValues{NNodes: 2, NodeRank: 1, NodeAddr: "10.0.0.2", MasterAddr: "10.0.0.1", MasterPort: 41001}}, nil)
	if len(problems) > 0 {
		t.Fatal(problems)
	}
	rankEnv := map[string]string{}
	for _, e := range rank1.Environment {
		rankEnv[e.Name] = e.Value
	}
	world, err := readWorld(func(name string) (string, bool) { v, ok := rankEnv[name]; return v, ok })
	if err != nil || world != (World{Size: 2, Rank: 1, MasterAddr: "10.0.0.1", MasterPort: 41001}) {
		t.Fatalf("rank 1 reads as %+v, %v", world, err)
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
