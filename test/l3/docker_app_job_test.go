//go:build docker

package l3

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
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
	"gpuworks.ai/gpuworks/internal/agent/storagefiles"
	"gpuworks.ai/gpuworks/internal/proto"
)

// jobImage is a small image the job containers run; the case pulls nothing
// it does not have to.
const jobImage = "busybox:1.36"

// CPU-only job runs through the real agent apps manager on the real docker
// runtime: a run reads the instance's data directory and exits 0 and
// succeeds, with its logs read after it ended; a non-zero exit fails with
// its code; a cancel sends SIGTERM (a job that traps it ends canceled with
// its code) and kills one that ignores it after the grace; a removed run's
// container goes. Cards are granted by the engine's device injection, which
// a CPU-only job does not need, so the grant here is a recording stub that
// must not be called.
//
//	go test -tags=docker ./test/l3/ -run TestDockerAppJobRunsEndToEnd -v
func TestDockerAppJobRunsEndToEnd(t *testing.T) {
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
	storage := t.TempDir()
	data := filepath.Join(storage, ".gpuworks", "apps", "probe")
	if err := os.MkdirAll(data, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(data, "in.txt"), []byte("from-the-instance\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var statuses []proto.AppJobRunStatus
	granted := false
	driver := dockerdrv.New()
	m := apps.New(apps.Config{
		Log:    slog.Default(),
		Driver: func() runtime.Driver { return driver },
		StorageRoot: func(uint) (storagefiles.Root, error) {
			return storagefiles.Root{Dir: storage, Ready: true, Writable: true}, nil
		},
		StateDir:       t.TempDir(),
		JobPoll:        200 * time.Millisecond,
		JobCancelGrace: 2 * time.Second,
		GrantDevices: func(*runtime.WorkloadSpec, []int) error {
			granted = true
			return nil
		},
		ReportJob: func(st proto.AppJobRunStatus) {
			mu.Lock()
			statuses = append(statuses, st)
			mu.Unlock()
		},
	})
	t.Cleanup(m.Close)
	var ids []string
	t.Cleanup(func() {
		for _, id := range ids {
			_ = exec.Command("docker", "rm", "-f", apps.JobContainerName(id, 0, 0)).Run()
		}
	})
	final := func(id string) proto.AppJobRunStatus {
		t.Helper()
		deadline := time.Now().Add(90 * time.Second)
		for time.Now().Before(deadline) {
			mu.Lock()
			for _, st := range statuses {
				if st.ID == id && proto.AppJobRunFinal(st.State) {
					mu.Unlock()
					return st
				}
			}
			mu.Unlock()
			time.Sleep(100 * time.Millisecond)
		}
		t.Fatalf("run %s did not end: %+v", id, statuses)
		return proto.AppJobRunStatus{}
	}
	running := func(id string) {
		t.Helper()
		deadline := time.Now().Add(60 * time.Second)
		for time.Now().Before(deadline) {
			mu.Lock()
			for _, st := range statuses {
				if st.ID == id && st.State == proto.AppJobRunning {
					mu.Unlock()
					return
				}
			}
			mu.Unlock()
			time.Sleep(100 * time.Millisecond)
		}
		t.Fatalf("run %s never ran: %+v", id, statuses)
	}
	run := func(id, script string) proto.AppJobRun {
		ids = append(ids, id)
		return proto.AppJobRun{
			ID: id, Instance: "app-0123456789ab", App: "probe", Job: "probe", Image: jobImage,
			Entrypoint: []string{"sh", "-c", script},
			Env:        map[string]string{"GPUWORKS_JOB_RUN_ID": id, "GREETING": "hello"},
			Mounts:     []proto.AppMount{{StorageID: 1, Rel: ".gpuworks/apps/probe", Target: "/data", ReadOnly: true}},
		}
	}
	ok := run(newJobRunID(t), `echo "$GREETING $GPUWORKS_JOB_RUN_ID"; cat /data/in.txt`)
	failing := run(newJobRunID(t), `echo failing; exit 3`)
	trapping := run(newJobRunID(t), `trap 'echo got TERM; exit 143' TERM; while true; do sleep 0.2; done`)
	ignoring := run(newJobRunID(t), `trap '' TERM; while true; do sleep 0.2; done`)
	for _, r := range []proto.AppJobRun{ok, failing, trapping, ignoring} {
		if !proto.ValidAppJobRunID(r.ID) {
			t.Fatalf("test run id %q is not a run id", r.ID)
		}
	}
	m.ApplyJobRunsSync(context.Background(), []proto.AppJobRun{ok, failing, trapping, ignoring}, false)

	if st := final(ok.ID); st.State != proto.AppJobSucceeded || st.ExitCode == nil || *st.ExitCode != 0 {
		t.Fatalf("ok run = %+v", st)
	}
	var logs bytes.Buffer
	if err := m.StreamLogs(context.Background(), ok.ID, false, &logs); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(logs.String(), "hello "+ok.ID) || !strings.Contains(logs.String(), "from-the-instance") {
		t.Fatalf("logs after the run = %q", logs.String())
	}
	if st := final(failing.ID); st.State != proto.AppJobFailed || st.Code != proto.ErrorAppJobExited || st.ExitCode == nil || *st.ExitCode != 3 {
		t.Fatalf("failing run = %+v", st)
	}

	running(trapping.ID)
	running(ignoring.ID)
	trapping.Cancel, ignoring.Cancel = true, true
	began := time.Now()
	m.ApplyJobRunsUpdate([]proto.AppJobRun{trapping, ignoring}, nil)
	if st := final(trapping.ID); st.State != proto.AppJobCanceled || st.ExitCode == nil || *st.ExitCode != 143 {
		t.Fatalf("trapping run = %+v", st)
	}
	if st := final(ignoring.ID); st.State != proto.AppJobCanceled || st.ExitCode == nil || *st.ExitCode != 137 {
		t.Fatalf("ignoring run = %+v", st)
	}
	if elapsed := time.Since(began); elapsed < 2*time.Second {
		t.Fatalf("the job ignoring SIGTERM was killed after %s, before its grace", elapsed)
	}
	if granted {
		t.Fatal("a CPU-only job was granted cards")
	}

	m.ApplyJobRunsUpdate(nil, []string{ok.ID})
	deadline := time.Now().Add(30 * time.Second)
	for {
		st, err := driver.Status(context.Background(), apps.JobContainerName(ok.ID, 0, 0))
		if err == nil && !st.Exists {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the removed run's container is still there: %+v %v", st, err)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

type pullError struct {
	out string
	err error
}

func (e *pullError) Error() string {
	return "docker pull " + jobImage + ": " + e.err.Error() + ": " + e.out
}

func newJobRunID(t *testing.T) string {
	t.Helper()
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		t.Fatal(err)
	}
	return "jobrun-" + hex.EncodeToString(b[:])
}
