package burn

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

const injected = `<script>alert('gpu')</script>"quoted"`

// A record whose GPU name, problem, notes and log carry markup is shown
// escaped on its kind's detail page.
func TestViewerEscapesRecordAndLog(t *testing.T) {
	data := t.TempDir()
	id := "20261201T101500Z-0a1b2c3d"
	dir := filepath.Join(data, kit.RunsDir, jobName, id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 12, 1, 10, 15, 0, 0, time.UTC)
	temp, peak := 71, 52502.0
	rec := Result{
		Header: kit.Header{ID: id, App: appName, Job: jobName, Status: kit.StatusFailed, Reason: reasonGPUErrors,
			Message: "GPU 0: " + injected, StartedAt: start, EndedAt: start.Add(time.Minute), DurationSeconds: 60, Backend: "nvidia"},
		Params: &Params{DurationSeconds: 60, MemoryPercent: 90, Precision: precisionSingle},
		GPUs: []GPUResult{
			{Index: 0, Name: injected, UUID: "GPU-" + injected, Errors: 3, Iterations: 10, PeakTempC: &temp, GflopsPeak: &peak, GflopsMean: &peak, Problem: injected},
			{Index: 1, Name: "NVIDIA GeForce RTX 4090", Passed: true, ToolVerdict: VerdictOK, Iterations: 10},
		},
		Notes: []string{injected},
	}
	if err := kit.WriteJSONAtomic(filepath.Join(dir, kit.ResultFile), rec); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, kit.LogFile), []byte("Tested "+injected+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	v := &kit.Viewer{Store: kit.Store{DataDir: data, App: appName, Kinds: []*kit.Kind{Kind()}}, BasePath: "/apps/acceptance/"}
	h, err := v.Handler()
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/apps/acceptance/", "/apps/acceptance/runs/" + id} {
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, path, nil))
		body := rr.Body.String()
		if rr.Code != http.StatusOK {
			t.Fatalf("%s: %d", path, rr.Code)
		}
		if strings.Contains(body, "<script>") || strings.Contains(body, `"quoted"`) {
			t.Fatalf("%s: unescaped markup:\n%s", path, body)
		}
		if rr.Header().Get("Content-Security-Policy") != kit.ContentSecurityPolicy || rr.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Fatalf("%s: security headers %v", path, rr.Header())
		}
	}
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/apps/acceptance/runs/"+id, nil))
	body := rr.Body.String()
	escaped := "&lt;script&gt;alert(&#39;gpu&#39;)&lt;/script&gt;&#34;quoted&#34;"
	// Message, GPU name, UUID, problem, note and log line.
	if n := strings.Count(body, escaped); n != 6 {
		t.Fatalf("escaped payload appears %d times, want 6:\n%s", n, body)
	}
	for _, want := range []string{"NVIDIA GeForce RTX 4090", "52502", ">71<", `href="/apps/acceptance/api/runs/` + id + `"`, "GPU 烤机"} {
		if !strings.Contains(body, want) {
			t.Errorf("detail lacks %q", want)
		}
	}
}
