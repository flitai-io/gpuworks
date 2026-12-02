package main

import (
	"bytes"
	"io"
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

const injected = `<script>alert('gpu')</script>"quoted"`

// A record whose GPU name, problem, notes and log carry markup is shown
// escaped on the app's own detail page.
func TestViewerEscapesRecordAndLog(t *testing.T) {
	data := t.TempDir()
	id := "20261201T101500Z-0a1b2c3d"
	dir := filepath.Join(data, runkit.RunsDir, id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 12, 1, 10, 15, 0, 0, time.UTC)
	temp, peak := 71, 52502.0
	rec := Result{
		Header: runkit.Header{ID: id, App: appName, Job: jobName, Status: runkit.StatusFailed, Reason: reasonGPUErrors,
			Message: "GPU 0: " + injected, StartedAt: start, EndedAt: start.Add(time.Minute), DurationSeconds: 60, Backend: "nvidia"},
		Params: &Params{DurationSeconds: 60, MemoryPercent: 90, Precision: precisionSingle},
		GPUs: []GPUResult{
			{Index: 0, Name: injected, UUID: "GPU-" + injected, Errors: 3, Iterations: 10, PeakTempC: &temp, GflopsPeak: &peak, GflopsMean: &peak, Problem: injected},
			{Index: 1, Name: "NVIDIA GeForce RTX 4090", Passed: true, ToolVerdict: VerdictOK, Iterations: 10},
		},
		Notes: []string{injected},
	}
	if err := runkit.WriteJSONAtomic(filepath.Join(dir, runkit.ResultFile), rec); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, runkit.LogFile), []byte("Tested "+injected+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	h, err := newViewer(data, "/apps/gpu-burn/", nil).Handler()
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/apps/gpu-burn/", "/apps/gpu-burn/runs/" + id} {
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, path, nil))
		body := rr.Body.String()
		if rr.Code != http.StatusOK {
			t.Fatalf("%s: %d", path, rr.Code)
		}
		if strings.Contains(body, "<script>") || strings.Contains(body, `"quoted"`) {
			t.Fatalf("%s: unescaped markup:\n%s", path, body)
		}
		if rr.Header().Get("Content-Security-Policy") != runkit.ContentSecurityPolicy || rr.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Fatalf("%s: security headers %v", path, rr.Header())
		}
	}
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/apps/gpu-burn/runs/"+id, nil))
	body := rr.Body.String()
	escaped := "&lt;script&gt;alert(&#39;gpu&#39;)&lt;/script&gt;&#34;quoted&#34;"
	// Message, GPU name, UUID, problem, note and log line.
	if n := strings.Count(body, escaped); n != 6 {
		t.Fatalf("escaped payload appears %d times, want 6:\n%s", n, body)
	}
	for _, want := range []string{"NVIDIA GeForce RTX 4090", "52502", ">71<", `href="/apps/gpu-burn/api/runs/` + id + `"`} {
		if !strings.Contains(body, want) {
			t.Errorf("detail lacks %q", want)
		}
	}
	// What the app offers other apps is what the viewer serves.
	apptest.OffersRuns(t, apptest.Load(t, "."), h, "/apps/gpu-burn/", id)
}

func TestRunSubcommands(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := app.Main(nil, &out, &errOut); code != runkit.ExitError || !strings.Contains(errOut.String(), "usage") {
		t.Fatalf("no args: %d %q", code, errOut.String())
	}
	if code := app.Main([]string{"bogus"}, &out, &errOut); code != runkit.ExitError {
		t.Fatalf("unknown subcommand: %d", code)
	}
	if code := app.Main([]string{"serve", "--nope"}, &out, &errOut); code != runkit.ExitError {
		t.Fatalf("bad flag: %d", code)
	}
	t.Setenv(runkit.EnvBasePath, "/../")
	if code := app.Main([]string{"serve", "--data", t.TempDir()}, &out, io.Discard); code != runkit.ExitError {
		t.Fatalf("bad base path: %d", code)
	}
}
