package apps

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/internal/proto"
)

// An exited job's log is captured into the state directory and the
// container removed; the log route then serves the captured log with the
// usual answer; a capture that fails keeps the container. A restarted agent
// that finds the container gone reports the recorded end, never a lost
// container; the run's removal and the orphan sweep take the files.
func TestExitedJobLogIsCapturedAndServed(t *testing.T) {
	j := newJobHarness(t)
	name := JobContainerName(jobID, 0, 0)
	j.driver.set(func(d *fakeDriver) { d.logText = map[string]string{name: "one\ntwo\nthree\n"} })
	j.m.ApplyJobRunsSync(context.Background(), []proto.AppJobRun{j.run()}, false)
	j.jobs.wait(t, proto.AppJobRunning)
	j.driver.exit(name, 2)
	j.jobs.wait(t, proto.AppJobFailed)
	eventually(t, "the container removed", func() bool { return !j.driver.has(name) })
	var out bytes.Buffer
	if err := j.m.StreamLogsAnswered(context.Background(), jobID, true, &out); err != nil {
		t.Fatal(err)
	}
	if out.String() != "{}\none\ntwo\nthree\n" {
		t.Fatalf("logs = %q", out.String())
	}
	if rc, err := j.m.capturedLog(jobID, 2); err != nil {
		t.Fatal(err)
	} else {
		var b bytes.Buffer
		_, _ = b.ReadFrom(rc)
		if b.String() != "two\nthree\n" {
			t.Fatalf("tail = %q", b.String())
		}
	}

	// A restarted agent: the container is gone, the marker and the
	// recorded end are there; the server has not taken the end yet.
	again := New(j.cfg)
	t.Cleanup(again.Close)
	before := len(j.jobs.snapshot())
	run := j.run()
	run.Started = true
	again.ApplyJobRunsSync(context.Background(), []proto.AppJobRun{run}, false)
	eventually(t, "the recorded end reported", func() bool {
		all := j.jobs.snapshot()
		return len(all) > before && all[len(all)-1].State == proto.AppJobFailed && all[len(all)-1].Code == proto.ErrorAppJobExited
	})
	for _, st := range j.jobs.snapshot()[before:] {
		if st.Code == proto.ErrorAppJobContainerLost {
			t.Fatalf("a recorded end reported as lost: %+v", st)
		}
	}
	again.ApplyJobRunsUpdate(nil, []string{jobID})
	eventually(t, "the run's files gone", func() bool {
		_, err := os.Stat(again.jobFile(jobID, jobLogSuffix))
		_, ferr := os.Stat(again.jobFile(jobID, jobFinalSuffix))
		return errors.Is(err, os.ErrNotExist) && errors.Is(ferr, os.ErrNotExist)
	})

	// Files of a run no one holds go with the orphan sweep.
	orphan := "jobrun-00000000dead"
	if err := os.WriteFile(again.jobFile(orphan, jobLogSuffix), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	again.sweepJobFiles(map[string]bool{})
	if _, err := os.Stat(again.jobFile(orphan, jobLogSuffix)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("an orphan log outlived the sweep")
	}
}

func TestJobLogCaptureFailureKeepsTheContainer(t *testing.T) {
	j := newJobHarness(t)
	name := JobContainerName(jobID, 0, 0)
	j.driver.set(func(d *fakeDriver) { d.logErr = errors.New("logs failed") })
	j.m.ApplyJobRunsSync(context.Background(), []proto.AppJobRun{j.run()}, false)
	j.jobs.wait(t, proto.AppJobRunning)
	j.driver.exit(name, 0)
	j.jobs.wait(t, proto.AppJobSucceeded)
	if !j.driver.has(name) {
		t.Fatal("a container whose log was not captured was removed")
	}
}

// tailBuffer keeps the last bytes only.
func TestTailBufferKeepsTheEnd(t *testing.T) {
	b := &tailBuffer{max: 5}
	_, _ = b.Write([]byte("abc"))
	_, _ = b.Write([]byte("defgh"))
	if string(b.bytes()) != "defgh" {
		t.Fatalf("tail = %q", b.bytes())
	}
}

// A model is bound read-only at its target; a model whose directory is not
// on the node fails the run with its code.
func TestJobModelsAreBoundReadOnly(t *testing.T) {
	j := newJobHarness(t)
	dir := t.TempDir()
	run := j.run()
	run.ModelMounts = []proto.AppJobModelMount{{Param: "MODEL", HostPath: dir, Target: "/gpuworks/models/MODEL"}}
	j.m.ApplyJobRunsSync(context.Background(), []proto.AppJobRun{run}, false)
	j.jobs.wait(t, proto.AppJobRunning)
	if ws := j.driver.lastRun(); !slices.Contains(ws.Mounts, runtime.Mount{Source: dir, Target: "/gpuworks/models/MODEL", ReadOnly: true}) {
		t.Fatalf("mounts = %+v", ws.Mounts)
	}

	k := newJobHarness(t)
	gone := k.run()
	gone.ModelMounts = []proto.AppJobModelMount{{Param: "MODEL", HostPath: filepath.Join(dir, "missing"), Target: "/gpuworks/models/MODEL"}}
	k.m.ApplyJobRunsSync(context.Background(), []proto.AppJobRun{gone}, false)
	if st := k.jobs.wait(t, proto.AppJobFailed); st.Code != proto.ErrorAppJobModelMount {
		t.Fatalf("failed = %+v", st)
	}
	if k.driver.runCount() != 0 {
		t.Fatal("a run whose model is missing was started")
	}
}

// A running job's progress file is read when it changed and sent once per
// change; the job is told where to write it.
func TestJobProgressIsSentOncePerChange(t *testing.T) {
	old := progressEvery
	progressEvery = 0
	t.Cleanup(func() { progressEvery = old })
	j := newJobHarness(t)
	j.m.ApplyJobRunsSync(context.Background(), []proto.AppJobRun{j.run()}, false)
	j.jobs.wait(t, proto.AppJobRunning)
	if env := j.driver.lastRun().Env[EnvProgressFile]; env != proto.AppJobResultDir+"/progress.json" {
		t.Fatalf("progress file = %q", env)
	}
	path := filepath.Join(j.m.jobResultDir(jobID), proto.AppJobProgressName)
	write := func(step int, at time.Time) {
		t.Helper()
		if err := os.WriteFile(path, []byte(`{"schema":1,"step":`+strconv.Itoa(step)+`}`), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatal(err)
		}
	}
	sent := func() []string {
		var out []string
		for _, st := range j.jobs.snapshot() {
			if st.ProgressFile != nil {
				out = append(out, string(st.ProgressFile))
			}
		}
		return out
	}
	base := time.Now().Add(-time.Hour)
	write(1, base)
	eventually(t, "the first progress", func() bool { return len(sent()) == 1 })
	time.Sleep(50 * time.Millisecond)
	if len(sent()) != 1 {
		t.Fatalf("an unchanged file was sent again: %v", sent())
	}
	write(2, base.Add(time.Second))
	eventually(t, "the second progress", func() bool { return len(sent()) == 2 && strings.Contains(sent()[1], `"step":2`) })
}

// What a job writes to its progress file in its last seconds, within the
// read interval, goes with its final status; a file unchanged since it was
// sent is not sent again, and one past the cap is not sent at all (the
// server checks the content of what is: an invalid file leaves the last
// snapshot there, as while it runs).
func TestJobLastProgressGoesWithTheFinalStatus(t *testing.T) {
	progressFile := func(j *jobHarness) string {
		return filepath.Join(j.m.jobResultDir(jobID), proto.AppJobProgressName)
	}
	write := func(t *testing.T, path, content string, at time.Time) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatal(err)
		}
	}
	runningProgress := func(j *jobHarness) int {
		n := 0
		for _, st := range j.jobs.snapshot() {
			if st.State == proto.AppJobRunning && st.ProgressFile != nil {
				n++
			}
		}
		return n
	}

	t.Run("written within the interval, then exit", func(t *testing.T) {
		j := newJobHarness(t)
		j.m.ApplyJobRunsSync(context.Background(), []proto.AppJobRun{j.run()}, false)
		// The first running report read the (absent) file: the next read
		// is progressEvery (5 s) away.
		j.jobs.wait(t, proto.AppJobRunning)
		final := `{"schema":1,"step":147,"total":147,"message":{"en":"Finished 147/147 steps"}}`
		write(t, progressFile(j), final, time.Now().Add(-time.Minute))
		j.driver.exit(JobContainerName(jobID, 0, 0), 0)
		done := j.jobs.wait(t, proto.AppJobSucceeded)
		if string(done.ProgressFile) != final {
			t.Fatalf("final progress = %q", done.ProgressFile)
		}
		if n := runningProgress(j); n != 0 {
			t.Fatalf("the progress went with %d running reports, not only the final one", n)
		}
		// The final status is recorded with it, for an agent that restarts
		// before the server took the report.
		if rec, ok := j.m.readFinal(jobID); !ok || string(rec.ProgressFile) != final {
			t.Fatalf("recorded final = %+v %v", rec, ok)
		}
	})

	t.Run("unchanged since sent", func(t *testing.T) {
		old := progressEvery
		progressEvery = 0
		t.Cleanup(func() { progressEvery = old })
		j := newJobHarness(t)
		j.m.ApplyJobRunsSync(context.Background(), []proto.AppJobRun{j.run()}, false)
		j.jobs.wait(t, proto.AppJobRunning)
		write(t, progressFile(j), `{"schema":1,"step":5,"total":5}`, time.Now().Add(-time.Minute))
		eventually(t, "the running progress", func() bool { return runningProgress(j) == 1 })
		j.driver.exit(JobContainerName(jobID, 0, 0), 0)
		if done := j.jobs.wait(t, proto.AppJobSucceeded); done.ProgressFile != nil {
			t.Fatalf("an unchanged file was sent again: %q", done.ProgressFile)
		}
	})

	t.Run("past the cap", func(t *testing.T) {
		j := newJobHarness(t)
		j.m.ApplyJobRunsSync(context.Background(), []proto.AppJobRun{j.run()}, false)
		j.jobs.wait(t, proto.AppJobRunning)
		write(t, progressFile(j), `{"schema":1,"message":{"en":"`+strings.Repeat("x", proto.AppJobProgressMax)+`"}}`, time.Now().Add(-time.Minute))
		j.driver.exit(JobContainerName(jobID, 0, 0), 3)
		if done := j.jobs.wait(t, proto.AppJobFailed); done.ProgressFile != nil || done.Code != proto.ErrorAppJobExited {
			t.Fatalf("failed = %+v", done)
		}
	})
}

// recordingOpener records the refs gateway streams are opened for and
// answers each connection with "ok".
type recordingOpener struct {
	mu   sync.Mutex
	refs []string
}

func (o *recordingOpener) open(_ context.Context, ref string) (net.Conn, error) {
	o.mu.Lock()
	o.refs = append(o.refs, ref)
	o.mu.Unlock()
	server, client := net.Pipe()
	go func() {
		_, _ = bufio.NewReader(server).ReadString('\n')
		_, _ = server.Write([]byte("ok\n"))
		_ = server.Close()
	}()
	return client, nil
}

// A run's endpoint listens on its port while the run runs, carries each
// connection on a gateway stream named by the run's ID, and closes when
// the run ends.
func TestJobEndpointLivesWithTheRun(t *testing.T) {
	j := newJobHarness(t)
	opener := &recordingOpener{}
	j.m.BindGateway(opener.open)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	run := j.run()
	run.EndpointPort = port
	j.m.ApplyJobRunsSync(context.Background(), []proto.AppJobRun{run}, false)
	j.jobs.wait(t, proto.AppJobRunning)
	conn, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		t.Fatalf("the endpoint is not listening: %v", err)
	}
	_, _ = conn.Write([]byte("hello\n"))
	reply, _ := bufio.NewReader(conn).ReadString('\n')
	_ = conn.Close()
	opener.mu.Lock()
	refs := slices.Clone(opener.refs)
	opener.mu.Unlock()
	if reply != "ok\n" || !slices.Equal(refs, []string{jobID}) {
		t.Fatalf("reply %q, refs %v", reply, refs)
	}
	j.driver.exit(JobContainerName(jobID, 0, 0), 0)
	j.jobs.wait(t, proto.AppJobSucceeded)
	eventually(t, "the endpoint closed", func() bool {
		c, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), 100*time.Millisecond)
		if err == nil {
			_ = c.Close()
		}
		return err != nil
	})
}

// The recorded end is the final status, as reported.
func TestFinalRecordRoundTrips(t *testing.T) {
	m := New(Config{StateDir: t.TempDir()})
	t.Cleanup(m.Close)
	code := 3
	st := proto.AppJobRunStatus{ID: jobID, State: proto.AppJobFailed, ExitCode: &code, Code: proto.ErrorAppJobExited}
	if err := m.writeFinal(jobID, st); err != nil {
		t.Fatal(err)
	}
	got, ok := m.readFinal(jobID)
	a, _ := json.Marshal(st)
	b, _ := json.Marshal(got)
	if !ok || string(a) != string(b) {
		t.Fatalf("final = %s", b)
	}
	if _, ok := m.readFinal("jobrun-00000000beef"); ok {
		t.Fatal("a final record of another run")
	}
}
