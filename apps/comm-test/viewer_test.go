package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/apps/internal/apptest"
	"gpuworks.ai/gpuworks/apps/internal/runkit"
)

const injected = `<script>alert('x')</script>"quoted"`

func writeRun(t *testing.T, data string, rec Result, log string) {
	t.Helper()
	dir := filepath.Join(data, runkit.RunsDir, rec.ID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := runkit.WriteJSONAtomic(filepath.Join(dir, runkit.ResultFile), rec); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, runkit.LogFile), []byte(log), 0o644); err != nil {
		t.Fatal(err)
	}
}

func get(t *testing.T, h http.Handler, path string) *httptest.ResponseRecorder {
	t.Helper()
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, path, nil))
	return rr
}

// The bandwidth table is shown, two ranks of a multi-node run are labelled,
// and markup from the record or the log is escaped.
func TestViewerShowsTablesAndRanksEscaped(t *testing.T) {
	data := t.TempDir()
	start := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	wrong, zero, avg, oob := int64(1048576), int64(0), 172.526, int64(1)
	world := World{Size: 2, MasterAddr: "10.0.0.1", MasterPort: 29500}
	rank0 := Result{
		Header: runkit.Header{ID: "20261201T100000Z-00000000", App: appName, Job: jobName, Status: runkit.StatusFailed,
			Reason: reasonWrongValues, Message: injected, StartedAt: start, EndedAt: start.Add(time.Minute), DurationSeconds: 60},
		Params: &Params{Test: "all_reduce", MinBytes: "8", MaxBytes: "128M", Iters: 20, Check: true},
		World:  world,
		GPUs:   []runkit.Device{{Index: 0, Name: "NVIDIA B200"}},
		Ranks:  []RankDevice{{Rank: 0, Host: injected, Device: 0, PCI: "0000:00:05", Name: injected}},
		Rows: []Row{
			{SizeBytes: 536870912, Count: 134217728, Type: "float", Redop: "sum", Root: -1,
				OutOfPlace: Measure{TimeUS: 5919.2, AlgBWGBs: 90.7, BusBWGBs: 170.06, Wrong: &zero},
				InPlace:    Measure{TimeUS: 5919.22, AlgBWGBs: 90.7, BusBWGBs: 170.06, Wrong: &wrong}},
			{SizeBytes: 8, Count: 2, Type: "float", Redop: "sum", Root: -1},
		},
		OutOfBounds: &oob, AvgBusBandwidthGBs: &avg, ToolVersion: "2.22.0", Notes: []string{injected},
	}
	rank1 := rank0
	rank1.ID = "20261201T100000Z-00000001"
	rank1.World.Rank = 1
	rank1.Status, rank1.Reason, rank1.Message = runkit.StatusPassed, "", "rank 1 of 2 completed"
	rank1.Rows, rank1.Ranks, rank1.OutOfBounds, rank1.AvgBusBandwidthGBs, rank1.Notes = nil, nil, nil, nil, nil
	writeRun(t, data, rank0, injected+"\n")
	writeRun(t, data, rank1, "")

	h, err := newViewer(data, "/apps/comm-test/", nil).Handler()
	if err != nil {
		t.Fatal(err)
	}
	list := get(t, h, "/apps/comm-test/").Body.String()
	for _, want := range []string{"rank 0 / 2", "rank 1 / 2", "all_reduce · 172.53 GB/s"} {
		if !strings.Contains(list, want) {
			t.Errorf("list lacks %q", want)
		}
	}
	detail := get(t, h, "/apps/comm-test/runs/"+rank0.ID)
	body := detail.Body.String()
	if detail.Code != http.StatusOK || strings.Contains(body, "<script>") || strings.Contains(body, `"quoted"`) {
		t.Fatalf("detail %d:\n%s", detail.Code, body)
	}
	escaped := "&lt;script&gt;alert(&#39;x&#39;)&lt;/script&gt;&#34;quoted&#34;"
	// Message, host, device name, note and log line.
	if n := strings.Count(body, escaped); n != 5 {
		t.Fatalf("escaped payload %d times, want 5:\n%s", n, body)
	}
	for _, want := range []string{"512 MiB", "170.06", ">1048576<", "N/A", "172.53 GB/s", "10.0.0.1:29500", "2.22.0"} {
		if !strings.Contains(body, want) {
			t.Errorf("detail lacks %q", want)
		}
	}
	other := get(t, h, "/apps/comm-test/runs/"+rank1.ID).Body.String()
	if !strings.Contains(other, "Only rank 0 prints") && !strings.Contains(other, "只有 0 号节点") {
		t.Fatalf("rank 1 page does not point to rank 0:\n%s", other)
	}
	if r := get(t, h, "/apps/comm-test/api/runs/..%2F..%2Fetc%2Fpasswd"); r.Code != http.StatusNotFound {
		t.Fatalf("traversal: %d", r.Code)
	}
	// What the app offers other apps is what the viewer serves.
	apptest.OffersRuns(t, apptest.Load(t, "."), h, "/apps/comm-test/", rank0.ID)
}

func TestMainSubcommands(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := app.Main([]string{"burn"}, &out, &errOut); code != runkit.ExitError || !strings.Contains(errOut.String(), "comm-test-app serve|all-reduce") {
		t.Fatalf("usage: %d %q", code, errOut.String())
	}
}
