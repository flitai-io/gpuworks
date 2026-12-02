package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/apps/acceptance/internal/burn"
	"gpuworks.ai/gpuworks/apps/acceptance/internal/dcgm"
	"gpuworks.ai/gpuworks/apps/acceptance/internal/kit"
	"gpuworks.ai/gpuworks/apps/acceptance/internal/nccl"
	"gpuworks.ai/gpuworks/apps/acceptance/internal/nvbw"
	"gpuworks.ai/gpuworks/apps/internal/apptest"
	"gpuworks.ai/gpuworks/apps/internal/runkit"
	"gpuworks.ai/gpuworks/internal/appspec"
)

const (
	burnID = "20261201T100000Z-0000000b"
	commID = "20261201T110000Z-0000000c"
	// runningID is a burn run that has not written its record yet.
	runningID = "20261201T120000Z-0000000d"
)

func writeRecord(t *testing.T, data, job, id string, rec any) {
	t.Helper()
	dir := filepath.Join(data, kit.RunsDir, job, id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if rec != nil {
		if err := kit.WriteJSONAtomic(filepath.Join(dir, kit.ResultFile), rec); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, kit.LogFile), []byte(job+" output\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// testData is a data directory with a finished run of each kind, a burn
// run still going, and what no kind owns: a stray file and directory below
// runs/, a kind no job writes, a record of another app.
func testData(t *testing.T) string {
	t.Helper()
	data := t.TempDir()
	start := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	header := func(id, job string, s kit.Status) kit.Header {
		return kit.Header{ID: id, App: kit.AppName, Job: job, Status: s, StartedAt: start, EndedAt: start.Add(time.Minute), DurationSeconds: 60, Backend: "nvidia"}
	}
	writeRecord(t, data, burn.Job, burnID, burn.Result{
		Header: header(burnID, burn.Job, kit.StatusPassed),
		Params: &burn.Params{DurationSeconds: 60, MemoryPercent: 90, Precision: "single"},
		GPUs:   []burn.GPUResult{{Index: 0, Name: "NVIDIA H20", Passed: true, ToolVerdict: burn.VerdictOK, Iterations: 10}},
	})
	avg := 172.526
	writeRecord(t, data, nccl.Single.Job, commID, nccl.Result{
		Header: header(commID, nccl.Single.Job, kit.StatusPassed),
		Params: &nccl.Params{Test: "all_reduce", MinBytes: "8", MaxBytes: "128M", Iters: 20, Check: true},
		World:  nccl.World{Size: 1},
		GPUs:   []kit.Device{{Index: 0, Name: "NVIDIA H20"}},
		Rows: []nccl.Row{{SizeBytes: 134217728, Count: 33554432, Type: "float", Redop: "sum", Root: -1,
			OutOfPlace: nccl.Measure{TimeUS: 900, AlgBWGBs: 149.1, BusBWGBs: 260.9}}},
		AvgBusBandwidthGBs: &avg,
	})
	writeRecord(t, data, burn.Job, runningID, nil)

	other := header("20261201T130000Z-0000000e", burn.Job, kit.StatusPassed)
	other.App = "someone-else"
	writeRecord(t, data, burn.Job, other.ID, burn.Result{Header: other})
	writeRecord(t, data, "unknown-kind", "20261201T140000Z-0000000f", burn.Result{Header: header("20261201T140000Z-0000000f", "unknown-kind", kit.StatusPassed)})
	if err := os.MkdirAll(filepath.Join(data, kit.RunsDir, "20261201T150000Z-00000010"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(data, kit.RunsDir, "README"), []byte("not a run\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return data
}

func get(t *testing.T, h http.Handler, path string, header ...string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

// One page lists the runs of every check with their kind, filters to one
// kind, draws each run with its kind's page, and the JSON names each
// record's kind; what no kind owns is passed over.
func TestViewerListsEveryKind(t *testing.T) {
	data := testData(t)
	for _, base := range []string{"/", "/apps/acceptance/"} {
		h, err := newViewer(data, base, nil).Handler()
		if err != nil {
			t.Fatal(err)
		}
		list := get(t, h, base+"runs", "Accept-Language", "en")
		body := list.Body.String()
		if list.Code != http.StatusOK {
			t.Fatalf("%s: %d", base, list.Code)
		}
		for _, want := range []string{"Acceptance tests", "GPU burn-in", "NCCL (one node)", "all_reduce · 172.53 GB/s", "single · 1m00s",
			`href="` + base + `runs/` + burnID + `"`, `href="` + base + `runs/` + commID + `"`, `href="` + base + `runs/` + runningID + `"`,
			`href="` + base + `runs?kind=burn"`, `href="` + base + `runs?kind=nccl-single"`} {
			if !strings.Contains(body, want) {
				t.Errorf("%s: list lacks %q", base, want)
			}
		}
		for _, absent := range []string{"0000000e", "0000000f", "00000010", "README"} {
			if strings.Contains(body, absent) {
				t.Errorf("%s: list shows %s", base, absent)
			}
		}
		if !(strings.Index(body, runningID) < strings.Index(body, commID) && strings.Index(body, commID) < strings.Index(body, burnID)) {
			t.Errorf("%s: runs not newest first", base)
		}

		only := get(t, h, base+"runs?kind=nccl-single").Body.String()
		if !strings.Contains(only, commID) || strings.Contains(only, burnID) || strings.Contains(only, runningID) {
			t.Errorf("%s: filtered list:\n%s", base, only)
		}

		// Each kind's own page.
		if d := get(t, h, base+"runs/"+burnID, "Accept-Language", "en").Body.String(); !strings.Contains(d, "gpu-burn verdict") || !strings.Contains(d, "NVIDIA H20") {
			t.Errorf("%s: burn page:\n%s", base, d)
		}
		if d := get(t, h, base+"runs/"+commID, "Accept-Language", "en").Body.String(); !strings.Contains(d, "busbw (GB/s)") || !strings.Contains(d, "260.9") || !strings.Contains(d, "128 MiB") {
			t.Errorf("%s: all-reduce page:\n%s", base, d)
		}

		var all struct {
			Runs []struct {
				ID       string          `json:"id"`
				Kind     string          `json:"kind"`
				Finished bool            `json:"finished"`
				Result   json.RawMessage `json:"result"`
			} `json:"runs"`
		}
		if err := json.Unmarshal(get(t, h, base+"api/runs").Body.Bytes(), &all); err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, r := range all.Runs {
			got = append(got, r.ID+" "+r.Kind)
		}
		if !slices.Equal(got, []string{runningID + " burn", commID + " nccl-single", burnID + " burn"}) || all.Runs[0].Finished || string(all.Runs[0].Result) != "null" {
			t.Fatalf("%s: api runs %v", base, got)
		}
		var comm struct {
			Kind   string `json:"kind"`
			Result struct {
				Job                string  `json:"job"`
				AvgBusBandwidthGBs float64 `json:"avg_bus_bandwidth_gbs"`
			} `json:"result"`
		}
		if err := json.Unmarshal(get(t, h, base+"api/runs/"+commID).Body.Bytes(), &comm); err != nil || comm.Kind != nccl.Single.Job || comm.Result.Job != nccl.Single.Job || comm.Result.AvgBusBandwidthGBs != avgBusBW {
			t.Fatalf("%s: api run %+v %v", base, comm, err)
		}

		if health := get(t, h, base+"healthz"); health.Code != http.StatusOK {
			t.Fatalf("%s: healthz %d", base, health.Code)
		}
		if health := get(t, h, "/healthz"); health.Code != http.StatusOK {
			t.Fatalf("%s: root healthz %d", base, health.Code)
		}
		// What the app offers other apps is what the viewer serves.
		offersRuns(t, apptest.Load(t, "."), h, base, commID)
	}
}

const avgBusBW = 172.526

// offersRuns fails unless the app's resident service offers its run
// records to other apps the way the viewer serves them: the API runs below
// /api/runs (GET and HEAD only), the page run at /run taking the required
// id, and the identity secret passed through (the binary checks the header
// with it); and viewer serving each below base.
func offersRuns(t *testing.T, spec *appspec.Spec, viewer http.Handler, base, runID string) {
	t.Helper()
	web := spec.Resident()
	if web == nil || web.Web == nil {
		t.Fatal("no resident web service")
	}
	if len(web.APIs) != 2 || web.APIs[0].Name != "runs" || web.APIs[0].Path != "/api/runs" || !slices.Equal(web.APIs[0].Methods, []string{"GET", "HEAD"}) ||
		web.APIs[1].Name != "suites" || web.APIs[1].Path != "/api/suites" || !slices.Equal(web.APIs[1].Methods, []string{"GET", "HEAD"}) {
		t.Fatalf("apis %+v", web.APIs)
	}
	page, ok := web.Web.Page("run")
	if !ok || page.Path != "/run" || len(page.Params) != 1 || page.Params[0].Name != "id" || !page.Params[0].Required || page.Params[0].Type != appspec.ParamString {
		t.Fatalf("pages %+v", web.Web.Pages)
	}
	env := map[string]string{}
	for _, e := range web.Environment {
		env[e.Name] = e.Value
	}
	if env[runkit.EnvIdentitySecret] != "${"+appspec.VarIdentitySecret+":-}" {
		t.Fatalf("environment %s = %q", runkit.EnvIdentitySecret, env[runkit.EnvIdentitySecret])
	}
	query, problems := page.Query(map[string]string{"id": runID})
	if len(problems) > 0 {
		t.Fatal(problems)
	}
	for path, want := range map[string]int{
		base + strings.TrimPrefix(web.APIs[0].Path, "/"):                     http.StatusOK,
		base + strings.TrimPrefix(web.APIs[0].Path, "/") + "/" + runID:       http.StatusOK,
		base + strings.TrimPrefix(page.Path, "/") + "?" + query:              http.StatusFound,
		base + strings.TrimPrefix(page.Path, "/") + "?" + query + "&lang=zh": http.StatusFound,
	} {
		if rr := get(t, viewer, path); rr.Code != want {
			t.Errorf("%s: %d, want %d", path, rr.Code, want)
		}
	}
}

func TestRunSubcommands(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := app.Main(nil, &out, &errOut); code != kit.ExitError || !strings.Contains(errOut.String(), "usage: acceptance-app serve|dcgm-diag|burn|nvbandwidth|nccl-single|nccl-multi|nccl-nic|storage-fio|cpu-mem [--data DIR]") {
		t.Fatalf("no args: %d %q", code, errOut.String())
	}
	if code := app.Main([]string{"bogus"}, &out, &errOut); code != kit.ExitError {
		t.Fatalf("unknown subcommand: %d", code)
	}
	if code := app.Main([]string{"serve", "--nope"}, &out, &errOut); code != kit.ExitError {
		t.Fatalf("bad flag: %d", code)
	}
	t.Setenv(kit.EnvBasePath, "/../")
	if code := app.Main([]string{"serve", "--data", t.TempDir()}, &out, io.Discard); code != kit.ExitError {
		t.Fatalf("bad base path: %d", code)
	}
}

// Each job, run where no GPU is visible (this test's environment has no
// nvidia-smi on PATH), records an error run of its own kind and exits 2.
func TestJobsWithoutAGPURecordAnError(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	data := t.TempDir()
	gpuJobs := []string{dcgm.Job, burn.Job, nvbw.Job, nccl.Single.Job}
	for _, job := range gpuJobs {
		var out bytes.Buffer
		if code := app.Main([]string{job, "--data", data}, &out, io.Discard); code != kit.ExitError {
			t.Fatalf("%s: exit %d\n%s", job, code, out.String())
		}
	}
	h, err := newViewer(data, "/", nil).Handler()
	if err != nil {
		t.Fatal(err)
	}
	var all struct {
		Runs []struct {
			Kind   string `json:"kind"`
			Result struct {
				Status string `json:"status"`
				Reason string `json:"reason"`
			} `json:"result"`
		} `json:"runs"`
	}
	if err := json.Unmarshal(get(t, h, "/api/runs").Body.Bytes(), &all); err != nil || len(all.Runs) != len(gpuJobs) {
		t.Fatalf("runs %+v %v", all.Runs, err)
	}
	kinds := map[string]bool{}
	for _, r := range all.Runs {
		kinds[r.Kind] = true
		if r.Result.Status != string(kit.StatusError) || r.Result.Reason != kit.ReasonNoAccelerator {
			t.Errorf("%s: %+v", r.Kind, r.Result)
		}
	}
	if len(kinds) != len(gpuJobs) {
		t.Fatalf("kinds %v", kinds)
	}
}
