package nccl

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/apps/acceptance/internal/kit"
)

const injected = `<script>alert('x')</script>"quoted"`

func writeRun(t *testing.T, data string, rec Result, log string) {
	t.Helper()
	dir := filepath.Join(data, kit.RunsDir, Multi.Job, rec.ID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := kit.WriteJSONAtomic(filepath.Join(dir, kit.ResultFile), rec); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, kit.LogFile), []byte(log), 0o644); err != nil {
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
		Header: kit.Header{ID: "20261201T100000Z-00000000", App: appName, Job: Multi.Job, Status: kit.StatusFailed,
			Reason: reasonWrongValues, Message: injected, StartedAt: start, EndedAt: start.Add(time.Minute), DurationSeconds: 60},
		Params: &Params{Test: "all_reduce", MinBytes: "8", MaxBytes: "128M", Iters: 20, Check: true},
		World:  world,
		GPUs:   []kit.Device{{Index: 0, Name: "NVIDIA B200"}},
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
	rank1.Status, rank1.Reason, rank1.Message = kit.StatusPassed, "", "rank 1 of 2 completed"
	rank1.Rows, rank1.Ranks, rank1.OutOfBounds, rank1.AvgBusBandwidthGBs, rank1.Notes = nil, nil, nil, nil, nil
	writeRun(t, data, rank0, injected+"\n")
	writeRun(t, data, rank1, "")

	h, err := (&kit.Viewer{Store: kit.Store{DataDir: data, App: appName, Kinds: []*kit.Kind{Multi.Kind()}}, BasePath: "/apps/acceptance/"}).Handler()
	if err != nil {
		t.Fatal(err)
	}
	list := get(t, h, "/apps/acceptance/").Body.String()
	for _, want := range []string{"rank 0 / 2", "rank 1 / 2", "all_reduce · 172.53 GB/s"} {
		if !strings.Contains(list, want) {
			t.Errorf("list lacks %q", want)
		}
	}
	detail := get(t, h, "/apps/acceptance/runs/"+rank0.ID)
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
	other := get(t, h, "/apps/acceptance/runs/"+rank1.ID).Body.String()
	if !strings.Contains(other, "Only rank 0 prints") && !strings.Contains(other, "只有 0 号节点") {
		t.Fatalf("rank 1 page does not point to rank 0:\n%s", other)
	}
	if r := get(t, h, "/apps/acceptance/api/runs/..%2F..%2Fetc%2Fpasswd"); r.Code != http.StatusNotFound {
		t.Fatalf("traversal: %d", r.Code)
	}
}
