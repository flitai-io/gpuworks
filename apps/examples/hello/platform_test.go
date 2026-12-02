package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/apps/internal/apptest"
)

// The button starts three greetings as one group through the platform API,
// with the app's platform token and the identity of the user who pressed
// it; a refusal (no idle card left) is shown, not hidden.
func TestGreetGroupStartsThreeRuns(t *testing.T) {
	var mu sync.Mutex
	var bodies []map[string]any
	var auth, onBehalf []string
	refuseAfter := 3
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Method != http.MethodPost || r.URL.Path != "/platform/v1/job-runs" {
			http.NotFound(w, r)
			return
		}
		var body map[string]any
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		bodies = append(bodies, body)
		auth, onBehalf = append(auth, r.Header.Get("Authorization")), append(onBehalf, r.Header.Get("X-GPUWorks-On-Behalf-Of"))
		if len(bodies) > refuseAfter {
			w.WriteHeader(http.StatusConflict)
			_, _ = io.WriteString(w, `{"code":"APP_JOB_CARDS_SHORT"}`)
			return
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"id":"jobrun-0123456789ab"}`)
	}))
	defer fake.Close()
	h := handler("/", "", platform{url: fake.URL + "/platform", token: "gwplat_x"})
	req := httptest.NewRequest(http.MethodPost, "/greet-group", nil)
	req.Header.Set("X-GPUWorks-Identity", "signed.identity")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusSeeOther || !strings.HasPrefix(rr.Header().Get("Location"), "./?group=greet-") {
		t.Fatalf("answer: %d %v", rr.Code, rr.Header())
	}
	mu.Lock()
	if len(bodies) != 3 || bodies[0]["job"] != "greet" || !strings.HasPrefix(bodies[0]["group"].(string), "greet-") ||
		bodies[0]["group"] != bodies[2]["group"] || bodies[0]["gpus"].(map[string]any)["rule"] != "count" ||
		auth[0] != "Bearer gwplat_x" || onBehalf[2] != "signed.identity" {
		t.Fatalf("requests: %v %v %v", bodies, auth, onBehalf)
	}
	refuseAfter = 4
	mu.Unlock()
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/greet-group", nil))
	if rr.Code != http.StatusBadGateway || !strings.Contains(rr.Body.String(), "APP_JOB_CARDS_SHORT") {
		t.Fatalf("a refusal: %d %s", rr.Code, rr.Body)
	}
	// Off the platform there is nothing to call, and no button.
	rr = httptest.NewRecorder()
	handler("/", "", platform{}).ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/greet-group", nil))
	if rr.Code != http.StatusConflict {
		t.Fatalf("off the platform: %d", rr.Code)
	}
	rr = httptest.NewRecorder()
	handler("/", "", platform{}).ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/", nil))
	if strings.Contains(rr.Body.String(), "greet-group") {
		t.Fatal("the button shows off the platform")
	}
}

// The job writes the result file the platform asks for, one the platform
// takes; it writes none off the platform.
func TestJobWritesItsResultFile(t *testing.T) {
	dataDir, step = t.TempDir(), time.Millisecond
	path := filepath.Join(t.TempDir(), "result.json")
	getenv := func(name string) string {
		return map[string]string{"DURATION": "2", "GPUWORKS_JOB_RUN_ID": "jobrun-0123456789ab", "GPUWORKS_RESULT_FILE": path}[name]
	}
	if code := job(getenv, make(chan os.Signal)); code != 0 {
		t.Fatalf("exit %d", code)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	r := apptest.Result(t, raw)
	if r.Verdict != "pass" || r.Headline == nil || r.Headline.Value != 2 || len(r.Checks) != 1 {
		t.Fatalf("result = %+v", r)
	}
}
