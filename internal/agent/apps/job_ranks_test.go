package apps

import (
	"context"
	"errors"
	"maps"
	"slices"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
)

// rankRun is rank 1 of a run over two nodes as the server renders it: the
// rank variables and the compute network's selection in its environment,
// the network's container options, /dev/shm of 1 GiB, the node's network,
// and the other rank not ready yet.
func (j *jobHarness) rankRun() proto.AppJobRun {
	run := j.run()
	run.Rank, run.Ranks, run.WaitForRanks = 1, 2, true
	run.ShmBytes = 1 << 30
	run.Env = map[string]string{
		"NNODES": "2", "NODE_RANK": "1", "NODE_ADDR": "192.168.177.52", "MASTER_ADDR": "192.168.177.51", "MASTER_PORT": "28300",
		"NCCL_SOCKET_IFNAME": "enp1s0f1np1", "NCCL_IB_HCA": "rocep1s0f1:1", "GPUWORKS_JOB_RUN_ID": jobID,
	}
	run.DockerArgs = []string{"--device", "/dev/infiniband", "--ulimit", "memlock=-1", "--cap-add", "IPC_LOCK"}
	return run
}

// A rank that waits pulls its image and reports ready, creates nothing and
// holds its cards; once a body without WaitForRanks arrives it creates its
// container exactly once, with the rank variables exactly as sent, the
// shm size, the node's network and the network's options.
func TestARankWaitsForTheOthersThenStartsWithItsEnvironment(t *testing.T) {
	j := newJobHarness(t)
	j.driver.set(func(d *fakeDriver) { delete(d.images, "example/burn:1") })
	run := j.rankRun()
	j.m.ApplyJobRunsSync(context.Background(), []proto.AppJobRun{run}, false)
	j.jobs.wait(t, proto.AppJobReady)
	time.Sleep(50 * time.Millisecond)
	if j.driver.runCount() != 0 {
		t.Fatal("a rank that waits for the others created its container")
	}
	if idents, _ := j.cards(); !slices.Equal(idents, []string{"GPU-b", "GPU-d"}) {
		t.Fatalf("held cards while waiting = %v", idents)
	}
	pullCount := func() int {
		j.driver.mu.Lock()
		defer j.driver.mu.Unlock()
		return len(j.driver.pulls)
	}
	pulls := pullCount()
	// The same body again changes nothing.
	j.m.ApplyJobRunsUpdate([]proto.AppJobRun{run}, nil)
	time.Sleep(30 * time.Millisecond)
	if j.driver.runCount() != 0 {
		t.Fatal("a repeated body started the rank")
	}
	released := run
	released.WaitForRanks = false
	j.m.ApplyJobRunsUpdate([]proto.AppJobRun{released}, nil)
	j.jobs.wait(t, proto.AppJobRunning)
	if pullCount() != pulls {
		t.Fatalf("the image was pulled again on release: %d pulls", pullCount())
	}
	ws := j.driver.lastRun()
	want := map[string]string{
		"NNODES": "2", "NODE_RANK": "1", "NODE_ADDR": "192.168.177.52", "MASTER_ADDR": "192.168.177.51", "MASTER_PORT": "28300",
		"NCCL_SOCKET_IFNAME": "enp1s0f1np1", "NCCL_IB_HCA": "rocep1s0f1:1",
	}
	got := map[string]string{}
	for k := range want {
		got[k] = ws.Env[k]
	}
	if !maps.Equal(got, want) {
		t.Fatalf("rank env = %v", ws.Env)
	}
	if !ws.HostNetwork || ws.ShmBytes != 1<<30 || !slices.Equal(ws.DockerArgs, run.DockerArgs) || !slices.Equal(ws.GPUIndexes, []int{1, 3}) {
		t.Fatalf("workload = %+v", ws)
	}
	if ws.Name != "gwjob-"+jobID+"-r1" || j.driver.containers[ws.Name].labels[LabelJobRank] != "1" {
		t.Fatalf("rank container %s, labels %v", ws.Name, j.driver.containers[ws.Name].labels)
	}
	j.driver.exit(JobContainerName(jobID, 1, 2), 0)
	j.jobs.wait(t, proto.AppJobSucceeded)
	if j.driver.runCount() != 1 {
		t.Fatalf("%d containers for one rank", j.driver.runCount())
	}
}

// A rank canceled while it waits never starts; one whose image cannot be
// pulled fails with the pull's code before any rank starts.
func TestAWaitingRankCanceledOrUnpullable(t *testing.T) {
	j := newJobHarness(t)
	run := j.rankRun()
	j.m.ApplyJobRunsSync(context.Background(), []proto.AppJobRun{run}, false)
	j.jobs.wait(t, proto.AppJobReady)
	canceled := run
	canceled.Cancel = true
	j.m.ApplyJobRunsUpdate([]proto.AppJobRun{canceled}, nil)
	j.jobs.wait(t, proto.AppJobCanceled)
	if j.driver.runCount() != 0 {
		t.Fatal("a canceled rank started")
	}

	k := newJobHarness(t)
	k.driver.set(func(d *fakeDriver) {
		delete(d.images, "example/burn:1")
		d.pullErr["example/burn:1"] = errors.New("manifest unknown")
	})
	k.m.ApplyJobRunsSync(context.Background(), []proto.AppJobRun{k.rankRun()}, false)
	failed := k.jobs.wait(t, proto.AppJobFailed)
	if failed.Code != proto.ErrorAppImagePull || k.driver.runCount() != 0 {
		t.Fatalf("unpullable rank = %+v, runs %d", failed, k.driver.runCount())
	}
	for _, st := range k.jobs.snapshot() {
		if st.State == proto.AppJobReady {
			t.Fatalf("an unpullable rank reported ready: %+v", k.jobs.snapshot())
		}
	}
}

// The agent offers ranks with job runs, and only when it can grant cards.
func TestRanksAreOfferedWithJobRuns(t *testing.T) {
	j := newJobHarness(t)
	if caps := j.m.Capabilities(); !slices.Contains(caps, proto.CapAppJobs) || !slices.Contains(caps, proto.CapAppJobRanks) {
		t.Fatalf("caps = %v", caps)
	}
	h := newHarness(t)
	if caps := h.m.Capabilities(); slices.Contains(caps, proto.CapAppJobRanks) {
		t.Fatalf("an agent that cannot grant cards offers ranks: %v", caps)
	}
}

// A resident app's shm_size reaches its container.
func TestAnAppsShmSizeReachesItsContainer(t *testing.T) {
	spec := proto.AppDesiredState{ID: testID, App: "notes", Running: true, Generation: 1, Image: "example/notes:1", ShmBytes: 512 << 20}
	ws := buildWorkload(spec, "example/notes:1", nil, proto.NetworkConfig{}, "", "")
	if ws.ShmBytes != 512<<20 {
		t.Fatalf("shm = %d", ws.ShmBytes)
	}
}
