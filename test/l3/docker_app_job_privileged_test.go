//go:build docker

package l3

import (
	"context"
	"encoding/json"
	"log/slog"
	"os/exec"
	"sync"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/agent/apps"
	"gpuworks.ai/gpuworks/internal/agent/runtime"
	dockerdrv "gpuworks.ai/gpuworks/internal/agent/runtime/docker"
	"gpuworks.ai/gpuworks/internal/proto"
)

// A privileged job run on the real docker runtime can do what an
// unprivileged one cannot (mount a tmpfs, which needs CAP_SYS_ADMIN), and
// the unprivileged variant cannot; both write their result file through the
// directory the agent binds and it comes back, as written, with the end.
//
//	go test -tags=docker ./test/l3/ -run TestDockerPrivilegedJobRun -v
func TestDockerPrivilegedJobRun(t *testing.T) {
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
	var mu sync.Mutex
	var statuses []proto.AppJobRunStatus
	driver := dockerdrv.New()
	m := apps.New(apps.Config{
		Log:      slog.Default(),
		Driver:   func() runtime.Driver { return driver },
		StateDir: t.TempDir(),
		JobPoll:  200 * time.Millisecond,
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
	// The job mounts a tmpfs; it writes whether that worked as its result
	// and exits by it.
	// It lingers a moment first, so the container can be inspected while it
	// runs: an exited job's container is removed once its log is kept.
	script := `sleep 2; mkdir -p /tmp/m; if mount -t tmpfs none /tmp/m 2>/dev/null; then v=pass; c=0; else v=fail; c=1; fi; ` +
		`printf '{"schema":1,"verdict":"%s","checks":[{"id":"mount","status":"%s","entity":{"kind":"node"}}]}' "$v" "$v" > "$GPUWORKS_RESULT_FILE.tmp" && ` +
		`mv "$GPUWORKS_RESULT_FILE.tmp" "$GPUWORKS_RESULT_FILE"; exit $c`
	run := func(privileged bool) proto.AppJobRun {
		id := newJobRunID(t)
		ids = append(ids, id)
		return proto.AppJobRun{ID: id, Instance: "app-0123456789ab", App: "probe", Job: "probe", Image: jobImage,
			Entrypoint: []string{"sh", "-c", script}, Env: map[string]string{"GPUWORKS_JOB_RUN_ID": id}, Privileged: privileged}
	}
	privileged, plain := run(true), run(false)
	m.ApplyJobRunsSync(context.Background(), []proto.AppJobRun{privileged, plain}, false)
	inspected := ""
	for deadline := time.Now().Add(60 * time.Second); time.Now().Before(deadline) && inspected == ""; time.Sleep(100 * time.Millisecond) {
		out, err := exec.Command("docker", "inspect", "--format", "{{.HostConfig.Privileged}}", apps.JobContainerName(privileged.ID, 0, 0)).CombinedOutput()
		if err == nil {
			inspected = string(out)
		}
	}
	if inspected != "true\n" {
		t.Fatalf("docker inspect of the privileged container: %q", inspected)
	}

	verdict := func(st proto.AppJobRunStatus) string {
		var r struct {
			Verdict string `json:"verdict"`
		}
		if err := json.Unmarshal(st.ResultFile, &r); err != nil {
			t.Fatalf("result file of %s: %v %q", st.ID, err, st.ResultFile)
		}
		return r.Verdict
	}
	if st := final(privileged.ID); st.State != proto.AppJobSucceeded || verdict(st) != "pass" {
		t.Fatalf("privileged run = %+v %s", st, st.ResultFile)
	}
	if st := final(plain.ID); st.State != proto.AppJobFailed || st.Code != proto.ErrorAppJobExited || verdict(st) != "fail" {
		t.Fatalf("unprivileged run = %+v %s", st, st.ResultFile)
	}
}
