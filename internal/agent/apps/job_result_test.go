package apps

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/internal/proto"
)

// privilegedDriver is the jobs' fake driver that can run privileged
// containers, as docker and nerdctl can.
type privilegedDriver struct{ *signalDriver }

func (privilegedDriver) PrivilegedContainers() bool { return true }

// writeResult writes what the job leaves in its result directory, through
// the bind the container got (the source of its result mount).
func writeResult(t *testing.T, ws runtime.WorkloadSpec, name string, data []byte) string {
	t.Helper()
	for _, m := range ws.Mounts {
		if m.Target == proto.AppJobResultDir {
			path := filepath.Join(m.Source, name)
			if err := os.WriteFile(path, data, 0o644); err != nil {
				t.Fatal(err)
			}
			return m.Source
		}
	}
	t.Fatalf("no result mount in %+v", ws.Mounts)
	return ""
}

// What the job wrote to $GPUWORKS_RESULT_FILE goes, as written, with the
// run's final status; the directory is writable by any user the image runs
// as and starts empty; it goes with the run.
func TestJobResultFileGoesWithTheEnd(t *testing.T) {
	j := newJobHarness(t)
	dir := j.m.jobResultDir(jobID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "stale.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	j.m.ApplyJobRunsSync(context.Background(), []proto.AppJobRun{j.run()}, false)
	j.jobs.wait(t, proto.AppJobRunning)
	ws := j.driver.lastRun()
	if info, err := os.Stat(dir); err != nil || info.Mode().Perm() != 0o777 {
		t.Fatalf("result directory: %v %v", info, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "stale.json")); !os.IsNotExist(err) {
		t.Fatalf("an earlier attempt's file is still there: %v", err)
	}
	want := []byte(`{"schema":1,"verdict":"pass"}`)
	writeResult(t, ws, proto.AppJobResultName, want)
	j.driver.exit(ws.Name, 0)
	final := j.jobs.wait(t, proto.AppJobSucceeded)
	if !bytes.Equal(final.ResultFile, want) || final.ResultError != "" {
		t.Fatalf("final = %+v", final)
	}
	j.m.ApplyJobRunsSync(context.Background(), nil, false)
	eventually(t, "the result directory goes with the run", func() bool { _, err := os.Stat(dir); return os.IsNotExist(err) })
}

// A file above the bound, a link out of the directory and a directory in
// its place are not sent; the run still ends by its exit code; no file at
// all sends nothing.
func TestJobResultFileIsBounded(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(outside, []byte(`{"schema":1,"verdict":"pass"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		write func(t *testing.T, dir string)
		code  int
		state string
		file  []byte
		error string
	}{
		{"none", func(*testing.T, string) {}, 0, proto.AppJobSucceeded, nil, ""},
		{"too large", func(t *testing.T, dir string) {
			if err := os.WriteFile(filepath.Join(dir, proto.AppJobResultName), []byte(strings.Repeat("x", proto.AppJobResultMax+1)), 0o644); err != nil {
				t.Fatal(err)
			}
		}, 1, proto.AppJobFailed, nil, proto.AppJobResultTooLarge},
		{"a link out", func(t *testing.T, dir string) {
			if err := os.Symlink(outside, filepath.Join(dir, proto.AppJobResultName)); err != nil {
				t.Fatal(err)
			}
		}, 0, proto.AppJobSucceeded, nil, proto.AppJobResultUnreadable},
		{"a directory", func(t *testing.T, dir string) {
			if err := os.Mkdir(filepath.Join(dir, proto.AppJobResultName), 0o755); err != nil {
				t.Fatal(err)
			}
		}, 0, proto.AppJobSucceeded, nil, proto.AppJobResultUnreadable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			j := newJobHarness(t)
			j.m.ApplyJobRunsSync(context.Background(), []proto.AppJobRun{j.run()}, false)
			j.jobs.wait(t, proto.AppJobRunning)
			ws := j.driver.lastRun()
			tc.write(t, j.m.jobResultDir(jobID))
			j.driver.exit(ws.Name, tc.code)
			final := j.jobs.wait(t, tc.state)
			if final.ResultFile != nil || final.ResultError != tc.error {
				t.Fatalf("final = %+v", final)
			}
		})
	}
}

// A privileged run is refused on a runtime that cannot run one, before any
// container exists; on one that can, the workload asks for it, and the
// cards are still granted the usual way.
func TestPrivilegedJobRun(t *testing.T) {
	j := newJobHarness(t)
	run := j.run()
	run.Privileged = true
	j.m.ApplyJobRunsSync(context.Background(), []proto.AppJobRun{run}, false)
	failed := j.jobs.wait(t, proto.AppJobFailed)
	if failed.Code != proto.ErrorAppPrivilegedUnsupported || j.driver.runCount() != 0 {
		t.Fatalf("failed = %+v, runs %d", failed, j.driver.runCount())
	}

	k := newJobHarness(t)
	k.m.cfg.Driver = func() runtime.Driver { return privilegedDriver{k.sig} }
	k.m.ApplyJobRunsSync(context.Background(), []proto.AppJobRun{run}, false)
	k.jobs.wait(t, proto.AppJobRunning)
	ws := k.driver.lastRun()
	if !ws.Privileged || len(k.grants) != 1 || ws.Env["NVIDIA_VISIBLE_DEVICES"] != "granted" {
		t.Fatalf("workload = %+v grants %v", ws, k.grants)
	}
	plain := k.run()
	plain.ID = "jobrun-0123456789ac"
	if buildJobWorkload(plain, "img", nil, proto.NetworkConfig{}, "").Privileged {
		t.Fatal("an unprivileged run asks for privileges")
	}
}
