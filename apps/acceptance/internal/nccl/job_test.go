package nccl

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/apps/acceptance/internal/kit"
	"gpuworks.ai/gpuworks/apps/acceptance/internal/nvidia"
)

// The test binary doubles as the fake nvidia-smi and the fake
// <collective>_perf when FAKE_NCCL_TOOLS is set.
func TestMain(m *testing.M) {
	if os.Getenv("FAKE_NCCL_TOOLS") == "1" {
		os.Exit(fakeTool(os.Args[1:]))
	}
	os.Exit(m.Run())
}

func fakeTool(args []string) int {
	if len(args) > 0 && strings.HasPrefix(args[0], "--query-gpu") {
		os.Stdout.WriteString(os.Getenv("FAKE_SMI_OUTPUT"))
		code, _ := strconv.Atoi(os.Getenv("FAKE_SMI_EXIT"))
		return code
	}
	var env []string
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "NCCL_") || strings.HasPrefix(kv, "CUDA_DEVICE_ORDER=") {
			env = append(env, kv)
		}
	}
	record := filepath.Base(os.Args[0]) + "\n" + strings.Join(args, " ") + "\n" + strings.Join(env, " ")
	_ = os.WriteFile(os.Getenv("FAKE_ARGS_FILE"), []byte(record), 0o644)
	_ = os.WriteFile(os.Getenv("FAKE_PID_FILE"), []byte(strconv.Itoa(os.Getpid())), 0o644)
	if fixture := os.Getenv("FAKE_FIXTURE"); fixture != "" {
		data, _ := os.ReadFile(fixture)
		os.Stdout.Write(data)
	}
	if os.Getenv("FAKE_HANG") == "1" {
		time.Sleep(time.Hour)
	}
	code, _ := strconv.Atoi(os.Getenv("FAKE_EXIT"))
	return code
}

type fakeRun struct {
	t       *testing.T
	mode    Mode
	sysRoot string
	dir     string
	env     map[string]string
	tester  *ncclTester
	stdout  bytes.Buffer
	dataDir string
}

const twoGPUs = "0, NVIDIA GeForce RTX 5090, GPU-aaaa\n1, NVIDIA GeForce RTX 5090, GPU-bbbb\n"

// newFakeRun links the test binary as <dir>/bin/<test>_perf for every
// collective, the layout of the image.
func newFakeRun(t *testing.T, fixture string, toolExit int) *fakeRun {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	if err := os.Mkdir(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, c := range collectives {
		if err := os.Symlink(self, filepath.Join(bin, c+"_perf")); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("FAKE_NCCL_TOOLS", "1")
	t.Setenv("FAKE_SMI_OUTPUT", twoGPUs)
	t.Setenv("FAKE_SMI_EXIT", "0")
	t.Setenv("FAKE_ARGS_FILE", filepath.Join(dir, "args"))
	t.Setenv("FAKE_PID_FILE", filepath.Join(dir, "pid"))
	t.Setenv("FAKE_EXIT", strconv.Itoa(toolExit))
	t.Setenv("FAKE_HANG", "0")
	t.Setenv("NCCL_COMM_ID", "stale:1")
	fx := ""
	if fixture != "" {
		fx, _ = filepath.Abs(filepath.Join("testdata", fixture))
	}
	t.Setenv("FAKE_FIXTURE", fx)
	return &fakeRun{t: t, mode: Multi, dir: dir, env: map[string]string{}, dataDir: filepath.Join(dir, "data"), sysRoot: filepath.Join(dir, "sys"),
		tester: &ncclTester{Dir: bin, Prober: nvidia.Prober{SMI: self}}}
}

func (f *fakeRun) run(ctx context.Context) int {
	return runTest(ctx, jobEnv{
		Mode:    f.mode,
		SysRoot: f.sysRoot,
		DataDir: f.dataDir,
		Lookup:  lookupMap(f.env),
		Testers: []Tester{f.tester},
		Runner:  kit.Runner{Grace: 300 * time.Millisecond, Drain: time.Second},
		Stdout:  &f.stdout,
		Now:     time.Now,
	})
}

func (f *fakeRun) record() Result {
	f.t.Helper()
	runs, err := os.ReadDir(filepath.Join(f.dataDir, kit.RunsDir, f.mode.Job))
	if err != nil || len(runs) != 1 {
		f.t.Fatalf("runs: %v %v", runs, err)
	}
	dir := filepath.Join(f.dataDir, kit.RunsDir, f.mode.Job, runs[0].Name())
	files, _ := os.ReadDir(dir)
	if len(files) != 2 || files[0].Name() != kit.LogFile || files[1].Name() != kit.ResultFile {
		f.t.Fatalf("run directory holds %v", files)
	}
	data, _ := os.ReadFile(filepath.Join(dir, kit.ResultFile))
	var r Result
	if err := json.Unmarshal(data, &r); err != nil {
		f.t.Fatal(err)
	}
	return r
}

// tool is what the fake benchmark was started as: its name, arguments and
// NCCL environment; nil when it never ran.
func (f *fakeRun) tool() []string {
	data, err := os.ReadFile(filepath.Join(f.dir, "args"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return strings.Split(string(data), "\n")
}

func TestSingleNodeRunPasses(t *testing.T) {
	f := newFakeRun(t, "issue290-one-node-eight-gpus.txt", 0)
	if code := f.run(context.Background()); code != 0 {
		t.Fatalf("exit %d\n%s", code, f.stdout.String())
	}
	tool := f.tool()
	if tool[0] != "all_reduce_perf" || tool[1] != "-b 8 -e 128M -f 2 -g 2 -n 20 -c 1" || tool[2] != "CUDA_DEVICE_ORDER=PCI_BUS_ID" {
		t.Fatalf("tool %q (a stale NCCL_COMM_ID must not reach a one-node run)", tool)
	}
	r := f.record()
	if r.Status != kit.StatusPassed || r.World != (World{Size: 1}) || len(r.Rows) != 6 || len(r.GPUs) != 2 ||
		r.AvgBusBandwidthGBs == nil || *r.AvgBusBandwidthGBs != 439.369 || r.Params.Test != "all_reduce" {
		t.Fatalf("record %+v", r)
	}
	if !strings.Contains(f.stdout.String(), "4294967296    1073741824") {
		t.Fatal("the table did not reach stdout")
	}
}

func TestMultiNodeRankPassesTheContractOn(t *testing.T) {
	f := newFakeRun(t, "", 0)
	f.env = map[string]string{"TEST": "all_gather", "MIN_BYTES": "1M", "MAX_BYTES": "1G", "ITERS": "5", "CHECK": "false",
		"NNODES": "2", "NODE_RANK": "1", "MASTER_ADDR": "10.1.2.3", "MASTER_PORT": "29500"}
	if code := f.run(context.Background()); code != 0 {
		t.Fatalf("exit %d\n%s", code, f.stdout.String())
	}
	tool := f.tool()
	if tool[0] != "all_gather_perf" || tool[1] != "-b 1M -e 1G -f 2 -g 2 -n 5 -c 0" ||
		tool[2] != "NCCL_COMM_ID=10.1.2.3:29500 NCCL_TESTS_COMM_NRANKS=2 NCCL_TESTS_COMM_RANK=1 NCCL_TESTS_COMM_LOCAL_RANK=0 CUDA_DEVICE_ORDER=PCI_BUS_ID" {
		t.Fatalf("tool %q", tool)
	}
	r := f.record()
	if r.Status != kit.StatusPassed || r.World != (World{Size: 2, Rank: 1, MasterAddr: "10.1.2.3", MasterPort: 29500}) || !strings.Contains(r.Message, "rank 0's record") {
		t.Fatalf("record %+v", r.Header)
	}
}

func TestRunFailsOnWrongValuesAndToolErrors(t *testing.T) {
	f := newFakeRun(t, "issue131-wrong-values.txt", 0)
	if code := f.run(context.Background()); code != kit.ExitFailed {
		t.Fatalf("exit %d", code)
	}
	if r := f.record(); r.Reason != reasonWrongValues || *r.OutOfBounds != 50 {
		t.Fatalf("record %+v", r.Header)
	}

	f = newFakeRun(t, "issue287-nccl-failure.txt", 3)
	if code := f.run(context.Background()); code != kit.ExitFailed {
		t.Fatalf("exit %d", code)
	}
	r := f.record()
	if r.Reason != kit.ReasonToolExit || *r.ToolExitCode != 3 || !strings.Contains(r.Message, "Test NCCL failure") || len(r.Notes) == 0 {
		t.Fatalf("record %+v", r.Header)
	}
}

func TestRunCancelledBySIGTERM(t *testing.T) {
	f := newFakeRun(t, "issue389-cut-mid-table.txt", 0)
	t.Setenv("FAKE_HANG", "1")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan int, 1)
	go func() { done <- f.run(ctx) }()
	deadline := time.Now().Add(10 * time.Second)
	for f.tool() == nil {
		if time.Now().After(deadline) {
			t.Fatal("the fake tool did not start")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	select {
	case code := <-done:
		if code != kit.ExitCancelled {
			t.Fatalf("exit %d", code)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the job did not stop")
	}
	r := f.record()
	if r.Status != kit.StatusCancelled || r.ToolExitCode != nil {
		t.Fatalf("record %+v", r.Header)
	}
	data, _ := os.ReadFile(filepath.Join(f.dir, "pid"))
	pid, _ := strconv.Atoi(string(data))
	if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("tool %d still there: %v", pid, err)
	}
}

func TestRunRefusesBadInputBeforeTheTool(t *testing.T) {
	for name, env := range map[string]map[string]string{
		"parameters": {"TEST": "all_to_none", "MIN_BYTES": "1.5M", "ITERS": "0", "CHECK": "maybe"},
		"sizes":      {"MIN_BYTES": "1G", "MAX_BYTES": "1M"},
		"contract":   {"NNODES": "2", "NODE_RANK": "1"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeRun(t, "", 0)
			f.env = env
			if code := f.run(context.Background()); code != kit.ExitError {
				t.Fatalf("exit %d", code)
			}
			if f.tool() != nil {
				t.Fatal("the tool ran")
			}
			r := f.record()
			want := kit.ReasonParamInvalid
			if name == "contract" {
				want = reasonWorldInvalid
			}
			if r.Status != kit.StatusError || r.Reason != want {
				t.Fatalf("record %+v", r.Header)
			}
		})
	}
}

func TestRunWithoutAnAccelerator(t *testing.T) {
	f := newFakeRun(t, "", 0)
	t.Setenv("FAKE_SMI_OUTPUT", "No devices were found\n")
	t.Setenv("FAKE_SMI_EXIT", "6")
	if code := f.run(context.Background()); code != kit.ExitError {
		t.Fatalf("exit %d", code)
	}
	if r := f.record(); r.Reason != kit.ReasonNoAccelerator || !strings.Contains(r.Message, "nvidia") || f.tool() != nil {
		t.Fatalf("record %+v", r.Header)
	}
}

func TestRunToolMissing(t *testing.T) {
	f := newFakeRun(t, "", 0)
	f.tester.Dir = filepath.Join(f.dir, "nowhere")
	if code := f.run(context.Background()); code != kit.ExitError {
		t.Fatalf("exit %d", code)
	}
	if r := f.record(); r.Reason != kit.ReasonToolStart {
		t.Fatalf("record %+v", r.Header)
	}
}
