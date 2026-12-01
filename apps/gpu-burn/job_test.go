package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/apps/internal/nvidia"
	"gpuworks.ai/gpuworks/apps/internal/runkit"
)

// The test binary doubles as the fake nvidia-smi and the fake gpu_burn
// when FAKE_GPU_TOOLS is set: the job under test starts it as both.
func TestMain(m *testing.M) {
	if os.Getenv("FAKE_GPU_TOOLS") == "1" {
		os.Exit(fakeTool(os.Args[1:]))
	}
	os.Exit(m.Run())
}

func fakeTool(args []string) int {
	switch {
	case len(args) > 0 && strings.HasPrefix(args[0], "--query-gpu"):
		os.Stdout.WriteString(os.Getenv("FAKE_SMI_OUTPUT"))
		code, _ := strconv.Atoi(os.Getenv("FAKE_SMI_EXIT"))
		return code
	case len(args) > 0 && args[0] == "fake-sleep":
		// A grandchild that ignores SIGTERM: only the group SIGKILL ends it.
		signal.Ignore(syscall.SIGTERM)
		time.Sleep(time.Hour)
		return 0
	}
	// gpu_burn.
	_ = os.WriteFile(os.Getenv("FAKE_ARGS_FILE"), []byte(strings.Join(args, "\n")), 0o644)
	_ = os.WriteFile(os.Getenv("FAKE_PID_FILE"), []byte(strconv.Itoa(os.Getpid())), 0o644)
	if fixture := os.Getenv("FAKE_FIXTURE"); fixture != "" {
		data, _ := os.ReadFile(fixture)
		os.Stdout.Write(data)
	}
	if os.Getenv("FAKE_HANG") == "1" {
		self, _ := os.Executable()
		child, err := os.StartProcess(self, []string{self, "fake-sleep"}, &os.ProcAttr{Env: os.Environ()})
		if err == nil {
			_ = os.WriteFile(os.Getenv("FAKE_CHILD_PID_FILE"), []byte(strconv.Itoa(child.Pid)), 0o644)
		}
		os.Stdout.WriteString("\r50.0%  proc'd: 81 (47174 Gflop/s)   errors: 0   temps: 50 C ")
		time.Sleep(time.Hour)
	}
	code, _ := strconv.Atoi(os.Getenv("FAKE_EXIT"))
	return code
}

type fakeRun struct {
	t       *testing.T
	dir     string
	env     map[string]string
	burner  *nvidiaBurner
	stdout  bytes.Buffer
	dataDir string
}

const twoGPUs = "0, NVIDIA GeForce RTX 4090, GPU-0a1ac16e-d52a-607f-2a7e-d42cdeeb833f\n1, NVIDIA GeForce RTX 4090, GPU-ef3a2d12-f399-d913-4c15-65015ff34fc2\n"

func newFakeRun(t *testing.T, smiOutput, fixture string, toolExit int) *fakeRun {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	f := &fakeRun{t: t, dir: dir, env: map[string]string{}, dataDir: filepath.Join(dir, "data")}
	t.Setenv("FAKE_GPU_TOOLS", "1")
	t.Setenv("FAKE_SMI_OUTPUT", smiOutput)
	t.Setenv("FAKE_SMI_EXIT", "0")
	t.Setenv("FAKE_ARGS_FILE", filepath.Join(dir, "args"))
	t.Setenv("FAKE_PID_FILE", filepath.Join(dir, "pid"))
	t.Setenv("FAKE_CHILD_PID_FILE", filepath.Join(dir, "child-pid"))
	t.Setenv("FAKE_EXIT", strconv.Itoa(toolExit))
	t.Setenv("FAKE_HANG", "0")
	t.Setenv("CUDA_VISIBLE_DEVICES", "")
	os.Unsetenv("CUDA_VISIBLE_DEVICES")
	if fixture != "" {
		abs, _ := filepath.Abs(filepath.Join("testdata", fixture))
		t.Setenv("FAKE_FIXTURE", abs)
	} else {
		t.Setenv("FAKE_FIXTURE", "")
	}
	f.burner = &nvidiaBurner{Tool: self, Prober: nvidia.Prober{SMI: self}}
	return f
}

func (f *fakeRun) run(ctx context.Context) int {
	return runBurn(ctx, jobEnv{
		DataDir: f.dataDir,
		Lookup: func(name string) (string, bool) {
			v, ok := f.env[name]
			return v, ok
		},
		Burners: []Burner{f.burner},
		Runner:  runkit.Runner{Grace: 300 * time.Millisecond, Drain: time.Second},
		Stdout:  &f.stdout,
		Now:     time.Now,
	})
}

// record reads the one run record the job wrote, and checks that the run
// directory holds nothing but the log and the result.
func (f *fakeRun) record() (Result, string) {
	f.t.Helper()
	runs, err := os.ReadDir(filepath.Join(f.dataDir, runkit.RunsDir))
	if err != nil || len(runs) != 1 {
		f.t.Fatalf("runs: %v %v", runs, err)
	}
	dir := filepath.Join(f.dataDir, runkit.RunsDir, runs[0].Name())
	files, _ := os.ReadDir(dir)
	var names []string
	for _, e := range files {
		names = append(names, e.Name())
	}
	if strings.Join(names, ",") != "output.log,result.json" {
		f.t.Fatalf("run directory holds %v, want output.log and result.json only", names)
	}
	data, err := os.ReadFile(filepath.Join(dir, runkit.ResultFile))
	if err != nil {
		f.t.Fatal(err)
	}
	var r Result
	if err := json.Unmarshal(data, &r); err != nil {
		f.t.Fatalf("result.json: %v\n%s", err, data)
	}
	if r.ID != runs[0].Name() || !runkit.ValidRunID(r.ID) {
		f.t.Fatalf("record id %q in directory %q", r.ID, runs[0].Name())
	}
	log, _ := os.ReadFile(filepath.Join(dir, runkit.LogFile))
	return r, string(log)
}

func (f *fakeRun) toolArgs() []string {
	data, err := os.ReadFile(filepath.Join(f.dir, "args"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return strings.Split(string(data), "\n")
}

func TestBurnPasses(t *testing.T) {
	f := newFakeRun(t, twoGPUs, "issue96-two-gpus-ok.txt", 0)
	if code := f.run(context.Background()); code != 0 {
		t.Fatalf("exit %d\n%s", code, f.stdout.String())
	}
	r, log := f.record()
	if r.Status != runkit.StatusPassed || r.App != appName || r.Job != jobName || r.Backend != "nvidia" {
		t.Fatalf("record %+v", r.Header)
	}
	if r.ToolExitCode == nil || *r.ToolExitCode != 0 {
		t.Fatalf("tool exit code %v", r.ToolExitCode)
	}
	if *r.Params != (Params{DurationSeconds: 600, MemoryPercent: 90, Precision: "single"}) {
		t.Fatalf("params %+v", *r.Params)
	}
	if len(r.GPUs) != 2 || r.GPUs[1].Name != "NVIDIA GeForce RTX 4090" || r.GPUs[1].UUID != "GPU-ef3a2d12-f399-d913-4c15-65015ff34fc2" || !r.GPUs[1].Passed {
		t.Fatalf("gpus %+v", r.GPUs)
	}
	if got := strings.Join(f.toolArgs(), " "); got != "-m 90% -stts 5 600" {
		t.Fatalf("gpu_burn args %q", got)
	}
	// The progress went to stdout (the platform's log) and to output.log.
	for _, out := range []string{f.stdout.String(), log} {
		if !strings.Contains(out, "100.0%  proc'd: 567") || !strings.Contains(out, "Tested 2 GPUs:") {
			t.Fatalf("output missing the tool's progress:\n%s", out)
		}
	}
	if r.EndedAt.Before(r.StartedAt) || r.DurationSeconds < 0 {
		t.Fatalf("times %v %v %v", r.StartedAt, r.EndedAt, r.DurationSeconds)
	}
}

func TestBurnPassesParametersToTheTool(t *testing.T) {
	f := newFakeRun(t, twoGPUs, "issue96-two-gpus-ok.txt", 0)
	f.env = map[string]string{"DURATION": "30", "MEMORY_PERCENT": "50", "PRECISION": "double"}
	if code := f.run(context.Background()); code != 0 {
		t.Fatalf("exit %d\n%s", code, f.stdout.String())
	}
	if got := strings.Join(f.toolArgs(), " "); got != "-d -m 50% -stts 5 30" {
		t.Fatalf("gpu_burn args %q", got)
	}
	r, _ := f.record()
	if *r.Params != (Params{DurationSeconds: 30, MemoryPercent: 50, Precision: "double"}) {
		t.Fatalf("params %+v", *r.Params)
	}
}

func TestBurnFailsWhenTheToolExitsNonZero(t *testing.T) {
	f := newFakeRun(t, twoGPUs, "issue96-two-gpus-ok.txt", 3)
	if code := f.run(context.Background()); code != runkit.ExitFailed {
		t.Fatalf("exit %d", code)
	}
	r, _ := f.record()
	if r.Status != runkit.StatusFailed || r.Reason != runkit.ReasonToolExit || r.ToolExitCode == nil || *r.ToolExitCode != 3 {
		t.Fatalf("record %+v", r.Header)
	}
}

func TestBurnFailsOnAFaultyGPUThoughTheToolExitsZero(t *testing.T) {
	three := twoGPUs + "2, NVIDIA GeForce RTX 4090, GPU-33\n"
	f := newFakeRun(t, three, "issue12-sixteen-faulty.txt", 0)
	if code := f.run(context.Background()); code != runkit.ExitFailed {
		t.Fatalf("exit %d", code)
	}
	r, _ := f.record()
	if r.Status != runkit.StatusFailed || r.Reason != reasonGPUFaulty || *r.ToolExitCode != 0 {
		t.Fatalf("record %+v", r.Header)
	}
	if failedCount(r.GPUs) != 16 {
		t.Fatalf("failed GPUs %d", failedCount(r.GPUs))
	}
}

func TestBurnFailsOnErrorsTheToolCalledOK(t *testing.T) {
	three := twoGPUs + "2, NVIDIA GeForce RTX 4090, GPU-33\n"
	f := newFakeRun(t, three, "issue67-errors-after-last-summary.txt", 0)
	if code := f.run(context.Background()); code != runkit.ExitFailed {
		t.Fatalf("exit %d", code)
	}
	r, _ := f.record()
	if r.Reason != reasonGPUErrors || r.GPUs[0].Passed || r.GPUs[0].Errors != 1 || !r.GPUs[1].Passed {
		t.Fatalf("record %+v %+v", r.Header, r.GPUs)
	}
}

func TestBurnCancelledBySIGTERM(t *testing.T) {
	f := newFakeRun(t, twoGPUs, "", 0)
	t.Setenv("FAKE_HANG", "1")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan int, 1)
	go func() { done <- f.run(ctx) }()

	childPIDFile := filepath.Join(f.dir, "child-pid")
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(childPIDFile); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the fake tool did not start")
		}
		time.Sleep(10 * time.Millisecond)
	}
	// The run is in progress: no result yet.
	runs, _ := os.ReadDir(filepath.Join(f.dataDir, runkit.RunsDir))
	if _, err := os.Stat(filepath.Join(f.dataDir, runkit.RunsDir, runs[0].Name(), runkit.ResultFile)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("result.json exists while the tool runs: %v", err)
	}
	cancel()
	var code int
	select {
	case code = <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the job did not stop after cancellation")
	}
	if code != runkit.ExitCancelled {
		t.Fatalf("exit %d, want %d", code, runkit.ExitCancelled)
	}
	r, _ := f.record()
	if r.Status != runkit.StatusCancelled || r.Reason != runkit.ReasonCancelled || r.ToolExitCode != nil {
		t.Fatalf("record %+v", r.Header)
	}
	for _, file := range []string{"pid", "child-pid"} {
		data, _ := os.ReadFile(filepath.Join(f.dir, file))
		pid, _ := strconv.Atoi(string(data))
		if pid <= 0 {
			t.Fatalf("%s: no pid", file)
		}
		waitGone(t, pid)
	}
}

// waitGone fails unless process pid is gone (or a zombie of this test
// process, which it reaps).
func waitGone(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		var ws syscall.WaitStatus
		_, _ = syscall.Wait4(pid, &ws, syscall.WNOHANG, nil)
		if err := syscall.Kill(pid, 0); errors.Is(err, syscall.ESRCH) {
			return
		}
		if state, _ := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat")); strings.Contains(string(state), ") Z ") {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("process %d is still running", pid)
}

func TestBurnWithoutAnAccelerator(t *testing.T) {
	t.Run("nvidia-smi finds no GPU", func(t *testing.T) {
		f := newFakeRun(t, "No devices were found\n", "issue96-two-gpus-ok.txt", 0)
		t.Setenv("FAKE_SMI_EXIT", "6")
		if code := f.run(context.Background()); code != runkit.ExitError {
			t.Fatalf("exit %d", code)
		}
		r, _ := f.record()
		if r.Status != runkit.StatusError || r.Reason != runkit.ReasonNoAccelerator ||
			!strings.Contains(r.Message, "no supported accelerator") || !strings.Contains(r.Message, "No devices were found") {
			t.Fatalf("record %+v", r.Header)
		}
		if f.toolArgs() != nil {
			t.Fatal("the tool ran without an accelerator")
		}
	})
	t.Run("no nvidia-smi", func(t *testing.T) {
		f := newFakeRun(t, twoGPUs, "issue96-two-gpus-ok.txt", 0)
		f.burner.Prober.SMI = filepath.Join(f.dir, "missing", "nvidia-smi")
		if code := f.run(context.Background()); code != runkit.ExitError {
			t.Fatalf("exit %d", code)
		}
		r, _ := f.record()
		if r.Reason != runkit.ReasonNoAccelerator || !strings.Contains(r.Message, "nvidia") {
			t.Fatalf("record %+v", r.Header)
		}
		if !strings.Contains(f.stdout.String(), "no supported accelerator") {
			t.Fatalf("stdout does not say why:\n%s", f.stdout.String())
		}
	})
	t.Run("CUDA_VISIBLE_DEVICES hides every GPU", func(t *testing.T) {
		f := newFakeRun(t, twoGPUs, "issue96-two-gpus-ok.txt", 0)
		t.Setenv("CUDA_VISIBLE_DEVICES", "")
		if code := f.run(context.Background()); code != runkit.ExitError {
			t.Fatalf("exit %d", code)
		}
		if r, _ := f.record(); r.Reason != runkit.ReasonNoAccelerator {
			t.Fatalf("record %+v", r.Header)
		}
	})
}

func TestBurnRefusesInvalidParameters(t *testing.T) {
	f := newFakeRun(t, twoGPUs, "issue96-two-gpus-ok.txt", 0)
	f.env = map[string]string{"DURATION": "5", "MEMORY_PERCENT": "abc", "PRECISION": "half"}
	if code := f.run(context.Background()); code != runkit.ExitError {
		t.Fatalf("exit %d", code)
	}
	if f.toolArgs() != nil {
		t.Fatal("the tool ran with invalid parameters")
	}
	r, _ := f.record()
	if r.Status != runkit.StatusError || r.Reason != runkit.ReasonParamInvalid || r.Params != nil {
		t.Fatalf("record %+v", r.Header)
	}
	for _, want := range []string{"DURATION", "MEMORY_PERCENT", "PRECISION"} {
		if !strings.Contains(r.Message, want) {
			t.Errorf("message %q does not name %s", r.Message, want)
		}
	}
}

func TestBurnToolThatCannotStart(t *testing.T) {
	f := newFakeRun(t, twoGPUs, "", 0)
	f.burner.Tool = filepath.Join(f.dir, "missing", "gpu_burn")
	if code := f.run(context.Background()); code != runkit.ExitError {
		t.Fatalf("exit %d", code)
	}
	if r, _ := f.record(); r.Reason != runkit.ReasonToolStart {
		t.Fatalf("record %+v", r.Header)
	}
}

func TestBurnCannotWriteItsRecord(t *testing.T) {
	f := newFakeRun(t, twoGPUs, "issue96-two-gpus-ok.txt", 0)
	f.dataDir = filepath.Join(f.dir, "file")
	if err := os.WriteFile(f.dataDir, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if code := f.run(context.Background()); code != runkit.ExitError {
		t.Fatalf("exit %d", code)
	}
	if f.toolArgs() != nil {
		t.Fatal("the tool ran although no record could be kept")
	}
}
