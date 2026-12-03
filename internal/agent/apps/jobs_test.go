package apps

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/internal/agent/storagefiles"
	"gpuworks.ai/gpuworks/internal/proto"
)

const jobID = "jobrun-0123456789ab"

// signalDriver is the fake runtime with the docker CLI's kill --signal: TERM
// ends the job with 143 unless it ignores TERM, KILL always ends it with
// 137; a container that is not running is no error. Signals are recorded.
type signalDriver struct {
	*fakeDriver
	smu        sync.Mutex
	signals    []string
	ignoreTERM bool
	signalErr  error
}

func (d *signalDriver) Signal(_ context.Context, name, signal string) error {
	d.smu.Lock()
	d.signals = append(d.signals, signal)
	ignore, err := d.ignoreTERM, d.signalErr
	d.smu.Unlock()
	if err != nil {
		return err
	}
	switch signal {
	case "TERM":
		if !ignore {
			d.exit(name, 143)
		}
	case "KILL":
		d.exit(name, 137)
	}
	return nil
}

func (d *signalDriver) sent() []string {
	d.smu.Lock()
	defer d.smu.Unlock()
	return append([]string(nil), d.signals...)
}

// jobRecorder collects the job run statuses a manager reports.
type jobRecorder struct {
	mu  sync.Mutex
	all []proto.AppJobRunStatus
}

func (r *jobRecorder) report(st proto.AppJobRunStatus) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.all = append(r.all, st)
}

func (r *jobRecorder) snapshot() []proto.AppJobRunStatus {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]proto.AppJobRunStatus(nil), r.all...)
}

func (r *jobRecorder) wait(t *testing.T, state string) proto.AppJobRunStatus {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		for _, st := range r.snapshot() {
			if st.State == state {
				return st
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("no %s status; got %+v", state, r.snapshot())
	return proto.AppJobRunStatus{}
}

// jobHarness is a manager over a signal-capable fake runtime that grants
// cards through a recording fake of the engine's device injection.
type jobHarness struct {
	*harness
	sig      *signalDriver
	jobs     *jobRecorder
	gmu      sync.Mutex
	grants   [][]int
	grantErr error
}

func newJobHarness(t *testing.T, tweak ...func(*Config)) *jobHarness {
	t.Helper()
	j := &jobHarness{jobs: &jobRecorder{}}
	h := newHarness(t, append([]func(*Config){func(c *Config) {
		c.ReportJob = j.jobs.report
		c.JobPoll = 10 * time.Millisecond
		c.JobCancelGrace = 150 * time.Millisecond
		c.GrantDevices = func(ws *runtime.WorkloadSpec, indexes []int) error {
			j.gmu.Lock()
			defer j.gmu.Unlock()
			if j.grantErr != nil {
				return j.grantErr
			}
			j.grants = append(j.grants, append([]int(nil), indexes...))
			ws.GPUIndexes = append([]int(nil), indexes...)
			ws.Env["NVIDIA_VISIBLE_DEVICES"] = "granted"
			return nil
		}
		c.Driver = func() runtime.Driver { return j.sig }
	}}, tweak...)...)
	j.harness = h
	j.sig = &signalDriver{fakeDriver: h.driver}
	h.driver.images["example/burn:1"] = true
	return j
}

func (j *jobHarness) run() proto.AppJobRun {
	return proto.AppJobRun{
		ID: jobID, Instance: testID, App: "burn", Job: "burn",
		Image:      "example/burn:1",
		Command:    []string{"burn", "--seconds", "60"},
		Env:        map[string]string{"DURATION": "60", "GPUWORKS_JOB_RUN_ID": jobID},
		Mounts:     []proto.AppMount{{StorageID: 2, Rel: ".gpuworks/apps/burn", Target: "/data"}},
		GPUIndexes: []int{1, 3}, GPUIdents: []string{"GPU-b", "GPU-d"},
		HostNetwork: true, CancelGraceSeconds: 30,
	}
}

func (j *jobHarness) cards() ([]string, []int) { return j.m.JobCards() }

// A run is pulled, mounted, granted its cards and created once; exit 0
// succeeds with its exit code; the cards are the agent's own while it runs
// and let go when it exits; the exited container is kept for its logs.
func TestJobRunToExitZeroSucceeds(t *testing.T) {
	j := newJobHarness(t, func(c *Config) {
		c.Network = func() proto.NetworkConfig { return proto.NetworkConfig{HTTPProxy: "http://proxy:3128"} }
	})
	j.driver.set(func(d *fakeDriver) { delete(d.images, "example/burn:1") })
	run := j.run()
	j.m.ApplyJobRunsSync(context.Background(), []proto.AppJobRun{run}, false)
	if idents, _ := j.cards(); !slices.Equal(idents, []string{"GPU-b", "GPU-d"}) {
		t.Fatalf("held cards = %v", idents)
	}
	j.jobs.wait(t, proto.AppJobPulling)
	j.jobs.wait(t, proto.AppJobRunning)
	ws := j.driver.lastRun()
	if ws.Name != "gwjob-"+jobID || !ws.HostNetwork || !slices.Equal(ws.GPUIndexes, []int{1, 3}) || !slices.Equal(ws.Cmd, run.Command) || len(ws.Entrypoint) != 0 {
		t.Fatalf("workload = %+v", ws)
	}
	if ws.Env["DURATION"] != "60" || ws.Env["GPUWORKS_JOB_RUN_ID"] != jobID || ws.Env["HTTP_PROXY"] != "http://proxy:3128" ||
		ws.Env["TZ"] != "Asia/Shanghai" || ws.Env["NVIDIA_VISIBLE_DEVICES"] != "granted" || ws.Env["NO_PROXY"] != "127.0.0.1,localhost,::1" {
		t.Fatalf("env = %v", ws.Env)
	}
	if ws.Env[EnvResultFile] != proto.AppJobResultDir+"/result.json" {
		t.Fatalf("result file = %q", ws.Env[EnvResultFile])
	}
	if !slices.Equal(ws.Mounts, []runtime.Mount{{Source: j.dataDir(".gpuworks/apps/burn"), Target: "/data"},
		{Source: j.m.jobResultDir(jobID), Target: proto.AppJobResultDir}}) {
		t.Fatalf("mounts = %+v", ws.Mounts)
	}
	labels := j.driver.containers[ws.Name].labels
	if labels[LabelJobRun] != jobID || labels[LabelJobInstance] != testID || labels[LabelJob] != "burn" || labels[LabelApp] != "burn" {
		t.Fatalf("labels = %v", labels)
	}
	j.driver.exit(JobContainerName(jobID, 0, 0), 0)
	done := j.jobs.wait(t, proto.AppJobSucceeded)
	if done.ExitCode == nil || *done.ExitCode != 0 || done.Code != "" {
		t.Fatalf("succeeded = %+v", done)
	}
	eventually(t, "the cards let go", func() bool { idents, indexes := j.cards(); return len(idents)+len(indexes) == 0 })
	// The exited container's log was captured, and the container removed
	// so it pins no image.
	if j.driver.has(JobContainerName(jobID, 0, 0)) {
		t.Fatal("the exited container was kept")
	}
	if rc, err := j.m.capturedLog(jobID, 0); err != nil {
		t.Fatalf("no captured log: %v", err)
	} else {
		_ = rc.Close()
	}
	// Redelivery of the same run, by update and by a full state, starts
	// nothing; a full state makes the worker report its end again.
	before := len(j.jobs.snapshot())
	j.m.ApplyJobRunsUpdate([]proto.AppJobRun{run}, nil)
	j.m.ApplyJobRunsSync(context.Background(), []proto.AppJobRun{run}, false)
	eventually(t, "the end reported again", func() bool { return len(j.jobs.snapshot()) > before })
	time.Sleep(50 * time.Millisecond)
	if j.driver.runCount() != 1 {
		t.Fatalf("%d containers created for one run", j.driver.runCount())
	}
}

// A non-zero exit fails with the code and APP_JOB_EXITED; an OOM kill is
// told apart.
func TestJobRunNonZeroExitAndOOMFail(t *testing.T) {
	for _, tc := range []struct {
		name string
		oom  bool
		code string
		exit int
	}{
		{"exit 3", false, proto.ErrorAppJobExited, 3},
		{"oom", true, proto.ErrorAppJobOOMKilled, 137},
	} {
		t.Run(tc.name, func(t *testing.T) {
			j := newJobHarness(t)
			j.m.ApplyJobRunsSync(context.Background(), []proto.AppJobRun{j.run()}, false)
			j.jobs.wait(t, proto.AppJobRunning)
			j.driver.set(func(d *fakeDriver) {
				c := d.containers[JobContainerName(jobID, 0, 0)]
				c.running, c.exitCode, c.oom = false, tc.exit, tc.oom
			})
			failed := j.jobs.wait(t, proto.AppJobFailed)
			if failed.ExitCode == nil || *failed.ExitCode != tc.exit || failed.Code != tc.code {
				t.Fatalf("failed = %+v", failed)
			}
		})
	}
}

// A cancel sends SIGTERM; a job that exits on it ends canceled with its code.
// One that ignores it is killed after the grace.
func TestJobRunCancel(t *testing.T) {
	for _, tc := range []struct {
		name   string
		ignore bool
		exit   int
		sent   []string
	}{
		{"exits on SIGTERM", false, 143, []string{"TERM"}},
		{"ignores SIGTERM", true, 137, []string{"TERM", "KILL"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			j := newJobHarness(t)
			j.sig.ignoreTERM = tc.ignore
			run := j.run()
			j.m.ApplyJobRunsSync(context.Background(), []proto.AppJobRun{run}, false)
			j.jobs.wait(t, proto.AppJobRunning)
			start := time.Now()
			run.Cancel = true
			j.m.ApplyJobRunsUpdate([]proto.AppJobRun{run}, nil)
			canceled := j.jobs.wait(t, proto.AppJobCanceled)
			if canceled.ExitCode == nil || *canceled.ExitCode != tc.exit || !slices.Equal(j.sig.sent(), tc.sent) {
				t.Fatalf("canceled = %+v, signals %v", canceled, j.sig.sent())
			}
			if tc.ignore && time.Since(start) < 150*time.Millisecond {
				t.Fatalf("killed after %s, before the grace", time.Since(start))
			}
			if idents, _ := j.cards(); len(idents) != 0 {
				t.Fatalf("a canceled run holds %v", idents)
			}
		})
	}
}

// A runtime that cannot signal is stopped instead; a cancel that arrives
// before the container exists starts nothing.
func TestJobRunCancelWithoutSignalsAndBeforeStart(t *testing.T) {
	j := newJobHarness(t)
	j.cfg.Driver = func() runtime.Driver { return j.driver }
	j.m = New(j.cfg)
	t.Cleanup(j.m.Close)
	run := j.run()
	j.m.ApplyJobRunsSync(context.Background(), []proto.AppJobRun{run}, false)
	j.jobs.wait(t, proto.AppJobRunning)
	run.Cancel = true
	j.m.ApplyJobRunsUpdate([]proto.AppJobRun{run}, nil)
	if canceled := j.jobs.wait(t, proto.AppJobCanceled); canceled.ExitCode == nil || *canceled.ExitCode != 137 {
		t.Fatalf("canceled = %+v", canceled)
	}

	k := newJobHarness(t)
	early := k.run()
	early.Cancel = true
	k.m.ApplyJobRunsSync(context.Background(), []proto.AppJobRun{early}, false)
	if canceled := k.jobs.wait(t, proto.AppJobCanceled); canceled.ExitCode != nil {
		t.Fatalf("canceled before start = %+v", canceled)
	}
	if k.driver.runCount() != 0 {
		t.Fatal("a run canceled before it started was created")
	}
}

// A restarted agent finds its runs again by container: a running one is
// adopted and its exit reported, an exited one reported, never created
// again; one whose container is gone after it was created fails
// APP_JOB_CONTAINER_LOST, whether the server or the agent's marker says so.
func TestRestartedAgentAdoptsJobContainers(t *testing.T) {
	t.Run("running", func(t *testing.T) {
		j := newJobHarness(t)
		j.driver.containers[JobContainerName(jobID, 0, 0)] = &fakeContainer{running: true, labels: map[string]string{LabelJobRun: jobID}}
		j.m.ApplyJobRunsSync(context.Background(), []proto.AppJobRun{j.run()}, false)
		j.jobs.wait(t, proto.AppJobRunning)
		j.driver.exit(JobContainerName(jobID, 0, 0), 0)
		j.jobs.wait(t, proto.AppJobSucceeded)
		if j.driver.runCount() != 0 {
			t.Fatal("an adopted run was created again")
		}
	})
	t.Run("exited", func(t *testing.T) {
		j := newJobHarness(t)
		j.driver.containers[JobContainerName(jobID, 0, 0)] = &fakeContainer{running: false, exitCode: 2}
		run := j.run()
		run.Started = true
		j.m.ApplyJobRunsSync(context.Background(), []proto.AppJobRun{run}, false)
		if failed := j.jobs.wait(t, proto.AppJobFailed); *failed.ExitCode != 2 || j.driver.runCount() != 0 {
			t.Fatalf("failed = %+v, runs %d", failed, j.driver.runCount())
		}
	})
	t.Run("gone, server saw it start", func(t *testing.T) {
		j := newJobHarness(t)
		run := j.run()
		run.Started = true
		j.m.ApplyJobRunsSync(context.Background(), []proto.AppJobRun{run}, false)
		if failed := j.jobs.wait(t, proto.AppJobFailed); failed.Code != proto.ErrorAppJobContainerLost || j.driver.runCount() != 0 {
			t.Fatalf("failed = %+v", failed)
		}
	})
	t.Run("gone, the agent made it", func(t *testing.T) {
		j := newJobHarness(t)
		first := New(j.cfg)
		first.ApplyJobRunsSync(context.Background(), []proto.AppJobRun{j.run()}, false)
		j.jobs.wait(t, proto.AppJobRunning)
		first.Close()
		j.driver.set(func(d *fakeDriver) { delete(d.containers, JobContainerName(jobID, 0, 0)) })
		j.jobs.mu.Lock()
		j.jobs.all = nil
		j.jobs.mu.Unlock()
		j.m.ApplyJobRunsSync(context.Background(), []proto.AppJobRun{j.run()}, false)
		if failed := j.jobs.wait(t, proto.AppJobFailed); failed.Code != proto.ErrorAppJobContainerLost || j.driver.runCount() != 1 {
			t.Fatalf("failed = %+v, runs %d", failed, j.driver.runCount())
		}
	})
}

// What stops a run before its container: an image no source gives, a node
// that cannot grant the cards, a runtime that refuses the container. Each
// fails with its code and creates nothing that runs.
func TestJobRunStartFailures(t *testing.T) {
	t.Run("pull", func(t *testing.T) {
		j := newJobHarness(t)
		j.driver.set(func(d *fakeDriver) {
			delete(d.images, "example/burn:1")
			d.pullErr["example/burn:1"] = errors.New("manifest unknown")
		})
		if failed := j.jobs.waitAfter(t, j, proto.AppJobFailed); failed.Code != proto.ErrorAppImagePull || j.driver.runCount() != 0 {
			t.Fatalf("failed = %+v", failed)
		}
	})
	t.Run("devices", func(t *testing.T) {
		j := newJobHarness(t)
		j.grantErr = errors.New("accelerator runtime unavailable: nvidia-container-toolkit is missing")
		failed := j.jobs.waitAfter(t, j, proto.AppJobFailed)
		if failed.Code != proto.ErrorAppJobDevices || !strings.Contains(failed.Message, "toolkit") || j.driver.runCount() != 0 || j.m.jobMarked(jobID) {
			t.Fatalf("failed = %+v", failed)
		}
	})
	t.Run("runtime", func(t *testing.T) {
		j := newJobHarness(t)
		j.driver.set(func(d *fakeDriver) {
			d.runErr = errors.New("docker: Error response from daemon: OCI runtime create failed")
		})
		if failed := j.jobs.waitAfter(t, j, proto.AppJobFailed); failed.Code != proto.ErrorAppJobStart {
			t.Fatalf("failed = %+v", failed)
		}
	})
	t.Run("no grants", func(t *testing.T) {
		j := newJobHarness(t)
		j.cfg.GrantDevices = nil
		m := New(j.cfg)
		t.Cleanup(m.Close)
		if slices.Contains(m.Capabilities(), proto.CapAppJobs) {
			t.Fatal("an agent that cannot grant cards offers job runs")
		}
		m.ApplyJobRunsSync(context.Background(), []proto.AppJobRun{j.run()}, false)
		if failed := j.jobs.wait(t, proto.AppJobFailed); failed.Code != proto.ErrorAppJobDevices {
			t.Fatalf("failed = %+v", failed)
		}
		if !slices.Contains(j.m.Capabilities(), proto.CapAppJobs) {
			t.Fatal("an agent that grants cards does not offer job runs")
		}
	})
	t.Run("mount outside the app's data", func(t *testing.T) {
		j := newJobHarness(t)
		run := j.run()
		run.Mounts = []proto.AppMount{{StorageID: 2, Rel: ".gpuworks/apps/other", Target: "/data", ReadOnly: true}}
		j.m.ApplyJobRunsSync(context.Background(), []proto.AppJobRun{run}, false)
		if failed := j.jobs.wait(t, proto.AppJobFailed); failed.Code != proto.ErrorAppMount || j.driver.runCount() != 0 {
			t.Fatalf("failed = %+v", failed)
		}
	})
	t.Run("storage not mounted", func(t *testing.T) {
		var j *jobHarness
		j = newJobHarness(t, func(c *Config) {
			c.StorageRoot = func(uint) (storagefiles.Root, error) {
				return storagefiles.Root{Dir: j.storage}, nil
			}
		})
		run := j.run()
		run.Mounts[0].ReadOnly = true
		j.m.ApplyJobRunsSync(context.Background(), []proto.AppJobRun{run}, false)
		if failed := j.jobs.wait(t, proto.AppJobFailed); failed.Code != proto.ErrorAppMount || j.driver.runCount() != 0 {
			t.Fatalf("failed = %+v", failed)
		}
	})
	// A job's read-only bind of its app's data on a fresh storage is created
	// like a writable one.
	t.Run("read-only mount on a fresh storage", func(t *testing.T) {
		j := newJobHarness(t)
		run := j.run()
		run.Mounts = []proto.AppMount{{StorageID: 2, Rel: ".gpuworks/apps/burn/" + testID + "/in", Target: "/in", ReadOnly: true}}
		j.m.ApplyJobRunsSync(context.Background(), []proto.AppJobRun{run}, false)
		j.jobs.wait(t, proto.AppJobRunning)
		want := []runtime.Mount{{Source: j.dataDir(".gpuworks/apps/burn/" + testID + "/in"), Target: "/in", ReadOnly: true},
			{Source: j.m.jobResultDir(jobID), Target: proto.AppJobResultDir}}
		if got := j.driver.lastRun().Mounts; !slices.Equal(got, want) {
			t.Fatalf("mounts = %+v", got)
		}
	})
	t.Run("cpu only", func(t *testing.T) {
		j := newJobHarness(t)
		run := j.run()
		run.GPUIndexes, run.GPUIdents = nil, nil
		j.m.ApplyJobRunsSync(context.Background(), []proto.AppJobRun{run}, false)
		j.jobs.wait(t, proto.AppJobRunning)
		if len(j.grants) != 0 || len(j.driver.lastRun().GPUIndexes) != 0 {
			t.Fatalf("a CPU-only job was granted %v", j.grants)
		}
	})
}

func (r *jobRecorder) waitAfter(t *testing.T, j *jobHarness, state string) proto.AppJobRunStatus {
	t.Helper()
	j.m.ApplyJobRunsSync(context.Background(), []proto.AppJobRun{j.run()}, false)
	return r.wait(t, state)
}

// The server's end of a run: a run the server has ended starts nothing and
// stops a container that still runs; removing a run removes its container
// and marker; the orphan sweep removes job containers no run lists and
// nothing else.
func TestJobRunsLeaveWithTheirContainers(t *testing.T) {
	j := newJobHarness(t)
	run := j.run()
	j.m.ApplyJobRunsSync(context.Background(), []proto.AppJobRun{run}, false)
	j.jobs.wait(t, proto.AppJobRunning)
	run.Done = true
	j.m.ApplyJobRunsUpdate([]proto.AppJobRun{run}, nil)
	eventually(t, "the done run's container stopped and retired", func() bool {
		st, _ := j.driver.Status(context.Background(), JobContainerName(jobID, 0, 0))
		return !st.Exists
	})
	if idents, _ := j.cards(); len(idents) != 0 {
		t.Fatalf("a done run holds %v", idents)
	}
	j.m.ApplyJobRunsUpdate(nil, []string{jobID, "not-a-run"})
	// The worker goes once the container and then the marker went: only
	// then is the marker's absence the removal's.
	eventually(t, "the worker gone", func() bool { return len(j.m.JobRunIDs()) == 0 })
	if j.driver.has(JobContainerName(jobID, 0, 0)) {
		t.Fatal("the run's container outlived the run")
	}
	if j.m.jobMarked(jobID) {
		t.Fatal("the marker outlived the run")
	}

	// Orphans: a job container nobody lists goes, an app's stays, a listed
	// run's stays.
	other := "jobrun-aaaaaaaaaaaa"
	j.driver.set(func(d *fakeDriver) {
		d.containers[JobContainerName(other, 0, 0)] = &fakeContainer{}
		d.containers[ContainerName(testID)] = &fakeContainer{running: true}
	})
	listed := j.run()
	listed.ID = "jobrun-bbbbbbbbbbbb"
	if err := os.MkdirAll(j.cfg.StateDir+"/apps/jobs", 0o700); err != nil {
		t.Fatal(err)
	}
	j.m.ApplyJobRunsSync(context.Background(), []proto.AppJobRun{listed}, true)
	if j.driver.has(JobContainerName(other, 0, 0)) || !j.driver.has(ContainerName(testID)) {
		t.Fatalf("after the sweep: orphan job %v, app container %v", j.driver.has(JobContainerName(other, 0, 0)), j.driver.has(ContainerName(testID)))
	}
	eventually(t, "the listed run running", func() bool {
		for _, st := range j.jobs.snapshot() {
			if st.ID == listed.ID && st.State == proto.AppJobRunning {
				return true
			}
		}
		return false
	})
	if !j.driver.has(JobContainerName(listed.ID, 0, 0)) {
		t.Fatal("a listed run's container was swept")
	}
	j.driver.set(func(d *fakeDriver) { d.listErr = errors.New("docker ps failed") })
	if err := j.m.cleanupJobOrphans(context.Background()); err == nil {
		t.Fatal("a failed listing reclaimed nothing silently")
	}
}

// A run's logs are its container's, while it runs and after.
func TestJobRunLogsAreItsContainers(t *testing.T) {
	j := newJobHarness(t)
	var asked string
	j.sig.fakeDriver.set(func(d *fakeDriver) {})
	logs := &jobLogDriver{signalDriver: j.sig, asked: &asked}
	j.cfg.Driver = func() runtime.Driver { return logs }
	m := New(j.cfg)
	t.Cleanup(m.Close)
	var out bytes.Buffer
	// No container yet (or ever: an image that never pulled): no logs, told
	// by the runtime's status, and the logs command is never run.
	if err := m.StreamLogs(context.Background(), jobID, false, &out); !errors.Is(err, ErrNoContainer) || asked != "" || out.Len() != 0 {
		t.Fatalf("logs without a container = %q from %q, %v", out.String(), asked, err)
	}
	if err := m.StreamLogsAnswered(context.Background(), jobID, false, &out); !errors.Is(err, ErrNoContainer) || out.String() != `{"code":"APP_JOB_LOGS_NONE"}`+"\n" || asked != "" {
		t.Fatalf("answered logs without a container = %q, %v", out.String(), err)
	}
	j.driver.set(func(d *fakeDriver) {
		d.containers[JobContainerName(jobID, 0, 0)] = &fakeContainer{labels: map[string]string{}}
	})
	out.Reset()
	if err := m.StreamLogs(context.Background(), jobID, false, &out); err != nil || asked != JobContainerName(jobID, 0, 0) || out.String() != "burn: ok\n" {
		t.Fatalf("logs = %q from %q, %v", out.String(), asked, err)
	}
	out.Reset()
	if err := m.StreamLogsAnswered(context.Background(), jobID, false, &out); err != nil || out.String() != "{}\nburn: ok\n" {
		t.Fatalf("answered logs = %q, %v", out.String(), err)
	}
	// A runtime that cannot say is unavailable, with its detail.
	j.driver.set(func(d *fakeDriver) { d.statusErr = errors.New("Cannot connect to the Docker daemon") })
	out.Reset()
	if err := m.StreamLogsAnswered(context.Background(), jobID, false, &out); err == nil ||
		out.String() != `{"code":"APP_JOB_LOGS_UNAVAILABLE","message":"Cannot connect to the Docker daemon"}`+"\n" {
		t.Fatalf("answered logs of a failing runtime = %q, %v", out.String(), err)
	}
	if err := m.StreamLogs(context.Background(), "nope", false, &out); err == nil {
		t.Fatal("logs of an unknown id")
	}
}

type jobLogDriver struct {
	*signalDriver
	asked *string
}

func (d *jobLogDriver) Logs(_ context.Context, name string, _ bool, _ int) (io.ReadCloser, error) {
	*d.asked = name
	return io.NopCloser(strings.NewReader("burn: ok\n")), nil
}
