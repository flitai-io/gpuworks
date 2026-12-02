package dcgm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/apps/acceptance/internal/kit"
	"gpuworks.ai/gpuworks/apps/internal/apptest"
	"gpuworks.ai/gpuworks/apps/internal/runkit"
)

// The fixtures named captured-* are dcgmi diag 4.8.0 output captured on a node
// with a Quadro RTX 8000 (GPU 0) and a GeForce RTX 2080 Ti (GPU 1), driver
// 580.126.09, persistence mode off and GPU 0 on a PCIe x8 link.
func fixture(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestParseCapturedReports(t *testing.T) {
	for _, tc := range []struct {
		file    string
		version string
		want    []string // test:gpu:status
	}{
		{"captured-level1-gpu0.json", "4.8.0", []string{"software:0:fail"}},
		{"captured-level1-gpu0-env-warning.txt", "4.8.0", []string{"software:0:fail"}},
		{"captured-level2-gpu0.json", "4.8.0", []string{"software:0:fail", "memory:0:pass", "pcie:0:fail"}},
		{"captured-level2-gpu1.json", "4.8.0", []string{"software:1:fail", "memory:1:skip", "pcie:1:skip"}},
		{"captured-level3-gpu0.json", "4.8.0", []string{"software:0:fail", "memory:0:pass", "diagnostic:0:pass", "nvbandwidth:0:skip",
			"pcie:0:fail", "targeted_stress:0:pass", "targeted_power:0:pass"}},
	} {
		t.Run(tc.file, func(t *testing.T) {
			p, err := Parse(fixture(t, tc.file))
			if err != nil || p.Version != tc.version || p.RuntimeError != "" {
				t.Fatalf("%+v %v", p, err)
			}
			var got []string
			for _, f := range p.Findings {
				got = append(got, f.Test+":"+itoa(f.GPU)+":"+f.Status)
			}
			if strings.Join(got, " ") != strings.Join(tc.want, " ") {
				t.Fatalf("findings %v, want %v", got, tc.want)
			}
		})
	}
	p, err := Parse(fixture(t, "captured-mixed-models-runtime-error.json"))
	if err != nil || !strings.Contains(p.RuntimeError, "homogeneous") || len(p.Findings) != 0 {
		t.Fatalf("runtime error %+v %v", p, err)
	}
	for _, bad := range []string{"", "not json", `{"DCGM Diagnostic": {}}`, `{"other": 1}`} {
		if _, err := Parse([]byte(bad)); !errors.Is(err, ErrNotDiagOutput) {
			t.Errorf("%q: %v", bad, err)
		}
	}
}

func itoa(i int) string {
	b, _ := json.Marshal(i)
	return string(b)
}

// Checks carry the host index, DCGM's error as the code with its message,
// and the numbers the plugins print as metrics.
func TestChecksFromLevel3(t *testing.T) {
	p, err := Parse(fixture(t, "captured-level3-gpu0.json"))
	if err != nil {
		t.Fatal(err)
	}
	checks := Checks(p, func(i int) int { return i + 4 })
	byID := map[string]runkit.Check{}
	for _, c := range checks {
		if c.Entity == nil || c.Entity.GPUIndex == nil || *c.Entity.GPUIndex != 4 {
			t.Fatalf("entity %+v", c.Entity)
		}
		byID[c.ID] = c
	}
	sw := byID["dcgm_software"]
	if sw.Status != runkit.CheckFail || sw.Code != "DCGM_ERROR_29" || !strings.Contains(sw.Params["message"], "Persistence mode") {
		t.Fatalf("software %+v", sw)
	}
	pcie := byID["dcgm_pcie"]
	if pcie.Code != "DCGM_ERROR_46" || metric(pcie, "gpu_to_host_bandwidth") != 6.61 || metric(pcie, "host_to_gpu_latency") <= 0 {
		t.Fatalf("pcie %+v", pcie)
	}
	if d := byID["dcgm_diagnostic"]; d.Status != runkit.CheckPass || metric(d, "gflops") != 33803.16 {
		t.Fatalf("diagnostic %+v", d)
	}
	if tp := byID["dcgm_targeted_power"]; metric(tp, "max_power") != 255.1 || metric(tp, "average_power") != 245.9 {
		t.Fatalf("targeted power %+v", tp)
	}
	if byID["dcgm_nvbandwidth"].Status != runkit.CheckSkip {
		t.Fatalf("nvbandwidth %+v", byID["dcgm_nvbandwidth"])
	}
	raw, _ := json.Marshal(runkit.Result{Schema: 1, Verdict: kit.Verdict(checks), Checks: checks})
	if got := apptest.Result(t, raw); got.Verdict != "fail" {
		t.Fatalf("verdict %s", got.Verdict)
	}
}

func metric(c runkit.Check, name string) float64 {
	for _, m := range c.Metrics {
		if m.Name == name {
			return m.Value
		}
	}
	return -1
}

func TestModelGroups(t *testing.T) {
	devs := []kit.Device{{Index: 0, Name: "Quadro RTX 8000"}, {Index: 1, Name: "RTX 2080 Ti"}, {Index: 2, Name: "Quadro RTX 8000"}}
	got := modelGroups(devs)
	if len(got) != 2 || len(got[0]) != 2 || got[0][1] != 2 || got[1][0] != 1 {
		t.Fatalf("groups %v", got)
	}
}

type fakeProber struct {
	devs []kit.Device
	err  error
}

func (f fakeProber) Devices(context.Context, func(string) (string, bool)) ([]kit.Device, error) {
	return f.devs, f.err
}

type fakeEnv struct {
	env     env
	stdout  bytes.Buffer
	data    string
	result  string
	diags   []string
	stopped bool
	vars    map[string]string
}

// newEnv runs the job against fixtures: one diag per model, each printing
// the fixture named for its GPU IDs.
func newEnv(t *testing.T, devs []kit.Device, outputs map[string]string) *fakeEnv {
	f := &fakeEnv{data: t.TempDir()}
	f.result = filepath.Join(t.TempDir(), "result.json")
	f.vars = map[string]string{runkit.EnvResultFile: f.result, runkit.EnvGPUIndexes: "3,5", "LEVEL": "2"}
	f.env = env{
		DataDir: f.data,
		Lookup:  func(k string) (string, bool) { v, ok := f.vars[k]; return v, ok },
		Prober:  fakeProber{devs: devs},
		Install: func(context.Context, string, string, func(string, ...any)) error { return nil },
		Engine: func(context.Context, func(string, ...any)) (func(), error) {
			return func() { f.stopped = true }, nil
		},
		Diag: func(level string, ids []int) kit.Command {
			key := level + ":" + strings.Trim(strings.ReplaceAll(itoaList(ids), " ", ","), "[]")
			f.diags = append(f.diags, key)
			path, _ := filepath.Abs(filepath.Join("testdata", outputs[key]))
			return kit.Command{Path: "/bin/cat", Args: []string{path}}
		},
		Runner: kit.Runner{Grace: time.Second, Drain: time.Second},
		Stdout: &f.stdout,
		Now:    time.Now,
	}
	return f
}

func itoaList(ids []int) string {
	b, _ := json.Marshal(ids)
	return string(b)
}

func (f *fakeEnv) readResult(t *testing.T) runkit.Result {
	t.Helper()
	raw, err := os.ReadFile(f.result)
	if err != nil {
		t.Fatal(err)
	}
	apptest.Result(t, raw)
	var r runkit.Result
	_ = json.Unmarshal(raw, &r)
	return r
}

// Two models: one diag each, checks by host index, the run fails as DCGM
// does, and the host engine is stopped.
func TestRunOneDiagPerModel(t *testing.T) {
	devs := []kit.Device{{Index: 0, Name: "Quadro RTX 8000"}, {Index: 1, Name: "NVIDIA GeForce RTX 2080 Ti"}}
	f := newEnv(t, devs, map[string]string{"2:0": "captured-level2-gpu0.json", "2:1": "captured-level2-gpu1.json"})
	if code := run(context.Background(), f.env); code != kit.ExitFailed {
		t.Fatalf("exit %d\n%s", code, f.stdout.String())
	}
	if strings.Join(f.diags, " ") != "2:0 2:1" || !f.stopped {
		t.Fatalf("diags %v stopped %v", f.diags, f.stopped)
	}
	r := f.readResult(t)
	if r.Verdict != runkit.VerdictFail || len(r.Checks) != 6 || r.Headline == nil || r.Headline.Value != 3 {
		t.Fatalf("result %+v", r)
	}
	if *r.Checks[0].Entity.GPUIndex != 3 || *r.Checks[3].Entity.GPUIndex != 5 {
		t.Fatalf("host indexes %+v %+v", r.Checks[0].Entity, r.Checks[3].Entity)
	}
}

// A diag DCGM could not run is one failed check of the node with DCGM's
// message; refused parameters, no GPU, a failed fetch and a host engine
// that does not start end the run as an error before any diag.
func TestRunFailures(t *testing.T) {
	devs := []kit.Device{{Index: 0, Name: "A"}, {Index: 1, Name: "A"}}
	f := newEnv(t, devs, map[string]string{"2:0,1": "captured-mixed-models-runtime-error.json"})
	if code := run(context.Background(), f.env); code != kit.ExitFailed {
		t.Fatalf("exit %d", code)
	}
	r := f.readResult(t)
	if len(r.Checks) != 1 || r.Checks[0].Code != reasonRuntime || r.Checks[0].Params["gpus"] != "3,5" {
		t.Fatalf("runtime error %+v", r)
	}

	f = newEnv(t, devs, map[string]string{"2:0,1": "missing.json"})
	run(context.Background(), f.env)
	if r := f.readResult(t); r.Checks[0].Code != reasonOutput {
		t.Fatalf("no output %+v", r)
	}

	for name, mutate := range map[string]func(*fakeEnv){
		kit.ReasonParamInvalid:  func(f *fakeEnv) { f.vars["LEVEL"] = "5" },
		kit.ReasonNoAccelerator: func(f *fakeEnv) { f.env.Prober = fakeProber{} },
		reasonFetch: func(f *fakeEnv) {
			f.env.Install = func(context.Context, string, string, func(string, ...any)) error {
				return errors.New("download libdcgm: HTTP 404")
			}
		},
		reasonHostEngine: func(f *fakeEnv) {
			f.env.Engine = func(context.Context, func(string, ...any)) (func(), error) { return nil, errors.New("no listen") }
		},
	} {
		f := newEnv(t, devs, nil)
		mutate(f)
		if code := run(context.Background(), f.env); code != kit.ExitError {
			t.Errorf("%s: exit %d", name, code)
		}
		if r := f.readResult(t); r.Verdict != runkit.VerdictFail || r.Checks[0].Code != name {
			t.Errorf("%s: result %+v", name, r)
		}
		if len(f.diags) != 0 {
			t.Errorf("%s: ran a diag", name)
		}
	}
}

// The fetcher keeps the packages, downloads only what is missing or
// corrupt, and refuses a download whose digest does not match.
func TestFetcherChecksDigests(t *testing.T) {
	dir := t.TempDir()
	saved := Packages
	defer func() { Packages = saved }()
	Packages = []Package{{File: "a.deb", SHA256: "2c26b46b68ffc68ff99b453c1d30413413422d706483bfa0f98a5e886266e7ae"}} // "foo"
	served := map[string]string{"/a.deb": "foo"}
	calls := 0
	srv := newServer(t, served, &calls)
	f := Fetcher{Dir: dir, Repo: srv}
	paths, err := f.Ensure(context.Background())
	if err != nil || len(paths) != 1 || calls != 1 {
		t.Fatalf("%v %v calls %d", paths, err, calls)
	}
	if _, err := f.Ensure(context.Background()); err != nil || calls != 1 {
		t.Fatalf("cached: %v calls %d", err, calls)
	}
	_ = os.WriteFile(paths[0], []byte("bar"), 0o644)
	if _, err := f.Ensure(context.Background()); err != nil || calls != 2 {
		t.Fatalf("corrupt: %v calls %d", err, calls)
	}
	served["/a.deb"] = "evil"
	_ = os.Remove(paths[0])
	if _, err := f.Ensure(context.Background()); err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Fatalf("bad digest: %v", err)
	}
	if _, err := os.Stat(paths[0]); !os.IsNotExist(err) {
		t.Fatalf("kept a bad download: %v", err)
	}
	delete(served, "/a.deb")
	if _, err := f.Ensure(context.Background()); err == nil || !strings.Contains(err.Error(), "404") {
		t.Fatalf("missing: %v", err)
	}
}
