//go:build docker

package l3

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/agent/apps"
	"gpuworks.ai/gpuworks/internal/agent/runtime"
	dockerdrv "gpuworks.ai/gpuworks/internal/agent/runtime/docker"
	"gpuworks.ai/gpuworks/internal/proto"
)

// jobRig is an agent apps manager on the real docker runtime with the job
// statuses it reported.
type jobRig struct {
	m        *apps.Manager
	mu       sync.Mutex
	statuses []proto.AppJobRunStatus
	ids      []string
}

func newJobRig(t *testing.T) *jobRig {
	t.Helper()
	if _, err := exec.LookPath("docker"); err != nil {
		skipDocker(t, err)
	}
	if err := exec.Command("docker", "info").Run(); err != nil {
		skipDocker(t, err)
	}
	if err := exec.Command("docker", "image", "inspect", jobImage).Run(); err != nil {
		if out, err := exec.Command("docker", "pull", jobImage).CombinedOutput(); err != nil {
			skipDocker(t, &pullError{out: string(out), err: err})
		}
	}
	r := &jobRig{}
	driver := dockerdrv.New()
	r.m = apps.New(apps.Config{
		Log:      slog.Default(),
		Driver:   func() runtime.Driver { return driver },
		StateDir: t.TempDir(),
		JobPoll:  200 * time.Millisecond,
		ReportJob: func(st proto.AppJobRunStatus) {
			r.mu.Lock()
			r.statuses = append(r.statuses, st)
			r.mu.Unlock()
		},
	})
	t.Cleanup(r.m.Close)
	t.Cleanup(func() {
		for _, id := range r.ids {
			_ = exec.Command("docker", "rm", "-f", apps.JobContainerName(id, 0, 0)).Run()
		}
	})
	return r
}

func (r *jobRig) run(t *testing.T, script string) proto.AppJobRun {
	id := newJobRunID(t)
	r.ids = append(r.ids, id)
	return proto.AppJobRun{ID: id, Instance: "app-0123456789ab", App: "probe", Job: "probe", Image: jobImage,
		Entrypoint: []string{"sh", "-c", script}, Env: map[string]string{"GPUWORKS_JOB_RUN_ID": id}}
}

func (r *jobRig) wait(t *testing.T, id string, ok func(proto.AppJobRunStatus) bool, within time.Duration) proto.AppJobRunStatus {
	t.Helper()
	deadline := time.Now().Add(within)
	for time.Now().Before(deadline) {
		r.mu.Lock()
		for _, st := range r.statuses {
			if st.ID == id && ok(st) {
				r.mu.Unlock()
				return st
			}
		}
		r.mu.Unlock()
		time.Sleep(50 * time.Millisecond)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	t.Fatalf("run %s: no such status within %s: %+v", id, within, r.statuses)
	return proto.AppJobRunStatus{}
}

func final(st proto.AppJobRunStatus) bool   { return proto.AppJobRunFinal(st.State) }
func running(st proto.AppJobRunStatus) bool { return st.State == proto.AppJobRunning }

func containerGone(name string) bool {
	return exec.Command("docker", "inspect", name).Run() != nil
}

// A cancel gives a job its declared grace: one that traps SIGTERM exits
// within it and ends canceled with its own code; one that ignores SIGTERM
// is killed once the grace has passed.
//
//	go test -tags=docker ./test/l3/ -run TestDockerJobCancelGrace -v
func TestDockerJobCancelGrace(t *testing.T) {
	r := newJobRig(t)
	trapping := r.run(t, `trap 'echo saved checkpoint; exit 0' TERM; while true; do sleep 0.2; done`)
	trapping.CancelGraceSeconds = 20
	ignoring := r.run(t, `trap '' TERM; while true; do sleep 0.2; done`)
	ignoring.CancelGraceSeconds = 3
	r.m.ApplyJobRunsSync(context.Background(), []proto.AppJobRun{trapping, ignoring}, false)
	r.wait(t, trapping.ID, running, 60*time.Second)
	r.wait(t, ignoring.ID, running, 60*time.Second)
	trapping.Cancel, ignoring.Cancel = true, true
	start := time.Now()
	r.m.ApplyJobRunsUpdate([]proto.AppJobRun{trapping, ignoring}, nil)
	st := r.wait(t, trapping.ID, final, 30*time.Second)
	if st.State != proto.AppJobCanceled || st.ExitCode == nil || *st.ExitCode != 0 || time.Since(start) > 15*time.Second {
		t.Fatalf("trapping run = %+v after %s", st, time.Since(start))
	}
	st = r.wait(t, ignoring.ID, final, 30*time.Second)
	if elapsed := time.Since(start); st.State != proto.AppJobCanceled || st.ExitCode == nil || *st.ExitCode != 137 || elapsed < 3*time.Second {
		t.Fatalf("ignoring run = %+v after %s (grace 3s)", st, elapsed)
	}
}

// An exited job's container is removed once its log is captured; the log
// is still served, with the usual answer.
//
//	go test -tags=docker ./test/l3/ -run TestDockerJobLogIsKeptAfterItsContainer -v
func TestDockerJobLogIsKeptAfterItsContainer(t *testing.T) {
	r := newJobRig(t)
	run := r.run(t, `echo first line; echo second line; exit 3`)
	r.m.ApplyJobRunsSync(context.Background(), []proto.AppJobRun{run}, false)
	if st := r.wait(t, run.ID, final, 60*time.Second); st.State != proto.AppJobFailed || st.Code != proto.ErrorAppJobExited {
		t.Fatalf("final = %+v", st)
	}
	name := apps.JobContainerName(run.ID, 0, 0)
	for deadline := time.Now().Add(20 * time.Second); !containerGone(name); time.Sleep(100 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the exited container was not removed")
		}
	}
	var out bytes.Buffer
	if err := r.m.StreamLogsAnswered(context.Background(), run.ID, true, &out); err != nil {
		t.Fatal(err)
	}
	if out.String() != "{}\nfirst line\nsecond line\n" {
		t.Fatalf("logs = %q", out.String())
	}
}

// A model is bound read-only: the job reads it and cannot write into it.
//
//	go test -tags=docker ./test/l3/ -run TestDockerJobModelIsReadOnly -v
func TestDockerJobModelIsReadOnly(t *testing.T) {
	r := newJobRig(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(`{"model_type":"tiny"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o777); err != nil {
		t.Fatal(err)
	}
	run := r.run(t, `grep -q tiny "$BASE_PATH/config.json" || exit 2; if touch "$BASE_PATH/written" 2>/dev/null; then exit 3; fi; exit 0`)
	run.Env["BASE_PATH"] = "/gpuworks/models/BASE"
	run.ModelMounts = []proto.AppJobModelMount{{Param: "BASE", HostPath: dir, Target: "/gpuworks/models/BASE"}}
	r.m.ApplyJobRunsSync(context.Background(), []proto.AppJobRun{run}, false)
	if st := r.wait(t, run.ID, final, 60*time.Second); st.State != proto.AppJobSucceeded {
		t.Fatalf("final = %+v (2: the model was not readable; 3: it was writable)", st)
	}
	if _, err := os.Stat(filepath.Join(dir, "written")); err == nil {
		t.Fatal("the job wrote into the model's directory")
	}
}

// A job that declares rdma: true gets the RDMA options on its container
// (the verbs devices when the host has them, an unlimited locked-memory
// limit and IPC_LOCK), without being privileged. The server sends the
// device whether or not the node has it; on a host without
// /dev/infiniband the agent leaves it out and the job still starts.
//
//	go test -tags=docker ./test/l3/ -run TestDockerJobRDMAOptions -v
func TestDockerJobRDMAOptions(t *testing.T) {
	r := newJobRig(t)
	run := r.run(t, `sleep 30`)
	run.DockerArgs = []string{"--device", "/dev/infiniband", "--ulimit", "memlock=-1", "--cap-add", "IPC_LOCK"}
	_, err := os.Stat("/dev/infiniband")
	hasIB := err == nil
	if !hasIB {
		t.Log("this host has no /dev/infiniband: the job must start without the device")
	}
	r.m.ApplyJobRunsSync(context.Background(), []proto.AppJobRun{run}, false)
	r.wait(t, run.ID, running, 60*time.Second)
	out, err := exec.Command("docker", "inspect", "--format",
		"{{.HostConfig.Privileged}} {{.HostConfig.CapAdd}} {{range .HostConfig.Ulimits}}{{.Name}}={{.Soft}}:{{.Hard}} {{end}}{{range .HostConfig.Devices}}{{.PathOnHost}} {{end}}",
		apps.JobContainerName(run.ID, 0, 0)).CombinedOutput()
	if err != nil {
		t.Fatalf("inspect: %v %s", err, out)
	}
	got := string(out)
	if !strings.HasPrefix(got, "false ") || !strings.Contains(got, "IPC_LOCK") || !strings.Contains(got, "memlock=-1:-1") ||
		hasIB != strings.Contains(got, "/dev/infiniband") {
		t.Fatalf("container options = %q", got)
	}
}
