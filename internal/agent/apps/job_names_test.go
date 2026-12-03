package apps

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/internal/proto"
)

// The container of a run on one node keeps the name it always had; every
// rank of a run over several nodes has its own, and the name tells the run
// back whatever the rank.
func TestJobContainerNames(t *testing.T) {
	if got := JobContainerName(jobID, 0, 0); got != "gwjob-"+jobID {
		t.Fatalf("one node: %s", got)
	}
	if got := JobContainerName(jobID, 0, 1); got != "gwjob-"+jobID {
		t.Fatalf("one rank: %s", got)
	}
	if got := JobContainerName(jobID, 0, 2); got != "gwjob-"+jobID+"-r0" {
		t.Fatalf("rank 0 of 2: %s", got)
	}
	if got := JobContainerName(jobID, 11, 12); got != "gwjob-"+jobID+"-r11" {
		t.Fatalf("rank 11 of 12: %s", got)
	}
	for name, want := range map[string]string{
		"gwjob-" + jobID:          jobID,
		"gwjob-" + jobID + "-r0":  jobID,
		"gwjob-" + jobID + "-r17": jobID,
		"gwjob-" + jobID + "-r":   "",
		"gwjob-" + jobID + "-rx":  "",
		"gwjob-" + jobID + "-1":   "",
		"gwjob-jobrun-xyz-r1":     "",
		"gwapp-" + jobID:          "",
		"gwjob-":                  "",
	} {
		got, ok := jobRunOfContainer(name)
		if got != want || ok != (want != "") {
			t.Errorf("jobRunOfContainer(%q) = %q, %v", name, got, ok)
		}
	}
}

// twoNodes is two agents sharing one container runtime (two logical nodes
// on one host), each with its own state directory, holding rank 0 and rank
// 1 of the same run.
type twoNodes struct {
	a          *jobHarness
	bm         *Manager
	bjobs      *jobRecorder
	runA, runB proto.AppJobRun
}

func newTwoNodes(t *testing.T) *twoNodes {
	t.Helper()
	a := newJobHarness(t, func(c *Config) { c.Owner = c.StateDir })
	n := &twoNodes{a: a, bjobs: &jobRecorder{}}
	cfgB := a.cfg
	cfgB.StateDir = t.TempDir()
	cfgB.Owner = cfgB.StateDir
	cfgB.ReportJob = n.bjobs.report
	n.bm = New(cfgB)
	t.Cleanup(n.bm.Close)
	n.runA = a.rankRun()
	n.runA.Rank, n.runA.WaitForRanks = 0, false
	n.runB = a.rankRun()
	n.runB.WaitForRanks = false
	n.runB.GPUIndexes, n.runB.GPUIdents = []int{0}, []string{"GPU-a"}
	return n
}

// Two ranks of one run on two agents that share a container runtime each
// run their own container, labelled with their rank and their agent; each
// agent reports, reads the logs of and removes its own, and neither agent's
// orphan sweep takes the other's job or app containers.
func TestTwoRanksOfOneRunShareAContainerRuntime(t *testing.T) {
	n := newTwoNodes(t)
	a := n.a
	a.m.ApplyJobRunsSync(context.Background(), []proto.AppJobRun{n.runA}, false)
	n.bm.ApplyJobRunsSync(context.Background(), []proto.AppJobRun{n.runB}, false)
	a.jobs.wait(t, proto.AppJobRunning)
	n.bjobs.wait(t, proto.AppJobRunning)
	nameA, nameB := JobContainerName(jobID, 0, 2), JobContainerName(jobID, 1, 2)
	if a.driver.runCount() != 2 || !a.driver.has(nameA) || !a.driver.has(nameB) {
		t.Fatalf("containers: %d runs, %s %v, %s %v", a.driver.runCount(), nameA, a.driver.has(nameA), nameB, a.driver.has(nameB))
	}
	labels := func(name string) map[string]string {
		insp, err := a.driver.InspectWorkload(context.Background(), name)
		if err != nil {
			t.Fatal(err)
		}
		return insp.Labels
	}
	if l := labels(nameA); l[LabelJobRun] != jobID || l[LabelJobRank] != "0" || l[runtime.LabelStateDir] != a.cfg.StateDir {
		t.Fatalf("rank 0 labels = %v", l)
	}
	if l := labels(nameB); l[LabelJobRank] != "1" || l[runtime.LabelStateDir] != n.bm.cfg.StateDir {
		t.Fatalf("rank 1 labels = %v", l)
	}

	// Each agent's logs are its own rank's, found by its created marker
	// (a manager that holds no run yet, as after a restart).
	for _, side := range []struct {
		cfg  Config
		want string
	}{{a.cfg, nameA}, {n.bm.cfg, nameB}} {
		logs := &jobLogDriver{signalDriver: a.sig, asked: new(string)}
		cfg := side.cfg
		cfg.Driver = func() runtime.Driver { return logs }
		reader := New(cfg)
		var out bytes.Buffer
		err := reader.StreamLogs(context.Background(), jobID, false, &out)
		reader.Close()
		if err != nil || *logs.asked != side.want {
			t.Fatalf("logs from %q, want %q: %v", *logs.asked, side.want, err)
		}
	}

	// A's exit is A's: B's rank keeps running.
	a.driver.exit(nameA, 0)
	a.jobs.wait(t, proto.AppJobSucceeded)
	if st, _ := a.driver.Status(context.Background(), nameB); !st.Running {
		t.Fatal("rank 1 stopped with rank 0")
	}
	for _, st := range n.bjobs.snapshot() {
		if proto.AppJobRunFinal(st.State) {
			t.Fatalf("rank 1 reported %+v for rank 0's exit", st)
		}
	}

	// A resident app of B's: neither its container nor B's job is A's to
	// sweep, while A no longer holds the run.
	a.driver.set(func(d *fakeDriver) {
		d.containers[ContainerName(orphanID)] = &fakeContainer{running: true, labels: map[string]string{runtime.LabelStateDir: n.bm.cfg.StateDir}}
		d.containers[JobContainerName("jobrun-cccccccccccc", 0, 0)] = &fakeContainer{labels: map[string]string{runtime.LabelStateDir: n.bm.cfg.StateDir}}
		d.containers[JobContainerName("jobrun-dddddddddddd", 0, 0)] = &fakeContainer{}
	})
	a.m.ApplyJobRunsSync(context.Background(), nil, true)
	if err := a.m.CleanupOrphans(context.Background()); err != nil {
		t.Fatal(err)
	}
	eventually(t, "rank 0's container removed with its run", func() bool { return !a.driver.has(nameA) })
	for _, kept := range []string{nameB, ContainerName(orphanID), JobContainerName("jobrun-cccccccccccc", 0, 0)} {
		if !a.driver.has(kept) {
			t.Errorf("A's sweep removed %s, another agent's", kept)
		}
	}
	if a.driver.has(JobContainerName("jobrun-dddddddddddd", 0, 0)) {
		t.Error("an unlabelled orphan job container survived the sweep")
	}

	// B's removal of the run removes B's container only.
	n.bm.ApplyJobRunsUpdate(nil, []string{jobID})
	eventually(t, "B's worker gone", func() bool { return len(n.bm.JobRunIDs()) == 0 })
	if a.driver.has(nameB) {
		t.Fatal("rank 1's container outlived its removal")
	}
	if n.bm.jobMarked(jobID) {
		t.Fatal("B's marker outlived its rank")
	}
}

// An agent upgraded while a rank of a run over several nodes ran finds the
// container its earlier version created under the run's bare name, through
// the created marker that version wrote (empty): it adopts it, reports its
// exit, reads its logs and removes it, and never creates the rank's
// container under its new name.
func TestAnUpgradedAgentAdoptsARankUnderItsEarlierName(t *testing.T) {
	j := newJobHarness(t)
	legacy := "gwjob-" + jobID
	marker := filepath.Join(j.cfg.StateDir, "apps", "jobs", jobID+".created")
	mustMkdir(t, filepath.Dir(marker))
	if err := os.WriteFile(marker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	j.driver.set(func(d *fakeDriver) {
		d.containers[legacy] = &fakeContainer{running: true, labels: map[string]string{LabelJobRun: jobID}}
	})
	run := j.rankRun()
	run.WaitForRanks, run.Started = false, true
	j.m.ApplyJobRunsSync(context.Background(), []proto.AppJobRun{run}, false)
	j.jobs.wait(t, proto.AppJobRunning)

	logs := &jobLogDriver{signalDriver: j.sig, asked: new(string)}
	cfg := j.cfg
	cfg.Driver = func() runtime.Driver { return logs }
	reader := New(cfg)
	t.Cleanup(reader.Close)
	var out bytes.Buffer
	if err := reader.StreamLogs(context.Background(), jobID, false, &out); err != nil || *logs.asked != legacy {
		t.Fatalf("logs from %q, %v", *logs.asked, err)
	}

	j.driver.exit(legacy, 3)
	failed := j.jobs.wait(t, proto.AppJobFailed)
	if failed.ExitCode == nil || *failed.ExitCode != 3 || failed.Code != proto.ErrorAppJobExited {
		t.Fatalf("verdict = %+v", failed)
	}
	if j.driver.runCount() != 0 || j.driver.has(JobContainerName(jobID, 1, 2)) {
		t.Fatal("the upgraded agent created the rank again")
	}
	j.m.ApplyJobRunsUpdate(nil, []string{jobID})
	eventually(t, "the worker gone", func() bool { return len(j.m.JobRunIDs()) == 0 })
	if j.driver.has(legacy) {
		t.Fatal("the earlier container outlived the run")
	}
	if j.m.jobMarked(jobID) {
		t.Fatal("the marker outlived the run")
	}
}

// A restarted agent told only that a rank's run ended (a body by ID, no
// rank) stops the rank's container it made, found by its marker, keeps
// its log and removes the container; the run's removal takes the rest.
func TestADoneRunWithoutItsRankFindsTheRankByItsMarker(t *testing.T) {
	j := newJobHarness(t)
	first := New(j.cfg)
	run := j.rankRun()
	run.WaitForRanks = false
	first.ApplyJobRunsSync(context.Background(), []proto.AppJobRun{run}, false)
	j.jobs.wait(t, proto.AppJobRunning)
	first.Close()
	name := JobContainerName(jobID, 1, 2)
	if st, _ := j.driver.Status(context.Background(), name); !st.Running {
		t.Fatalf("rank container %s not running", name)
	}
	j.m.ApplyJobRunsSync(context.Background(), []proto.AppJobRun{{ID: jobID, Done: true}}, false)
	eventually(t, "the ended rank's container stopped and retired", func() bool {
		st, _ := j.driver.Status(context.Background(), name)
		return !st.Exists
	})
	if sent := j.sig.sent(); len(sent) == 0 || sent[0] != "TERM" {
		t.Fatalf("signals = %v", sent)
	}
	j.m.ApplyJobRunsSync(context.Background(), nil, false)
	eventually(t, "the worker gone", func() bool { return len(j.m.JobRunIDs()) == 0 })
	if j.driver.has(name) || j.m.jobMarked(jobID) {
		t.Fatal("the rank's container or marker outlived the run")
	}
	if j.driver.runCount() != 1 {
		t.Fatalf("%d containers created", j.driver.runCount())
	}
}
