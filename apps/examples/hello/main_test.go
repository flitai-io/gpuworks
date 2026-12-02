package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/apps/internal/apptest"
)

// The shared golden vectors of the identity header: the platform's signer
// pins the same values.
func TestVerifyAcceptsTheGoldenVectors(t *testing.T) {
	var golden struct {
		Secret  string `json:"secret"`
		Header  string `json:"header"`
		AppCall struct {
			Header string `json:"header"`
		} `json:"app_call"`
	}
	b, err := os.ReadFile(filepath.Join("..", "..", "internal", "runkit", "testdata", "identity_golden.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &golden); err != nil {
		t.Fatal(err)
	}
	issued := time.Unix(1796126400, 0)
	id, err := verify(golden.Header, golden.Secret, issued)
	if err != nil || id.String() != "alice (admin)" {
		t.Fatalf("account vector: %+v %v", id, err)
	}
	id, err = verify(golden.AppCall.Header, golden.Secret, issued)
	if err != nil || id.String() != "app flows (instance pipeline)" {
		t.Fatalf("app call vector: %+v %v", id, err)
	}
	for name, c := range map[string]struct {
		header, secret string
		now            time.Time
	}{
		"expired":      {golden.Header, golden.Secret, time.Unix(1796126460, 0)},
		"wrong secret": {golden.Header, strings.Repeat("0", 64), issued},
		"no secret":    {golden.Header, "", issued},
		"no header":    {"", golden.Secret, issued},
		"tampered":     {"x" + golden.Header, golden.Secret, issued},
		"unknown sub":  {sign(t, golden.Secret, `{"sub":"robot","ins":"notes","exp":1796126460}`), golden.Secret, issued},
	} {
		if _, err := verify(c.header, c.secret, c.now); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func sign(t *testing.T, secret, payload string) string {
	t.Helper()
	p := base64.RawURLEncoding.EncodeToString([]byte(payload))
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(p))
	return p + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// Below a base path every page, the API and the health path answer under
// the prefix; on the platform only the health probe passes without a
// signed identity; off the platform there is nothing to check.
func TestHandlerServesBelowTheBasePath(t *testing.T) {
	dataDir = t.TempDir()
	secret := strings.Repeat("ab", 32)
	good := sign(t, secret, `{"uid":1,"usr":"admin","role":"admin","ins":"hello","exp":`+jsonInt(time.Now().Add(time.Minute).Unix())+`}`)
	if err := save(result{ID: "r1", Greeting: "hi", Seconds: 1, Status: "passed", Started: time.Now()}); err != nil {
		t.Fatal(err)
	}
	onPlatform := handler("/app/hello", secret)
	offPlatform := handler("/", "")
	for _, c := range []struct {
		h        http.Handler
		path     string
		identity string
		code     int
		body     string
	}{
		{onPlatform, "/app/hello/healthz", "", 200, "ok"},
		{onPlatform, "/app/hello/", "", 401, "identity"},
		{onPlatform, "/app/hello/", good, 200, "Signed in: <b>admin (admin)</b>"},
		{onPlatform, "/app/hello/api/runs", good, 200, `"id":"r1"`},
		{onPlatform, "/app/hello/api/runs/r1", good, 200, `"greeting":"hi"`},
		{onPlatform, "/app/hello/api/runs/nope", good, 404, ""},
		{onPlatform, "/app/hello/run?id=r1", good, 200, `href="./"`},
		{onPlatform, "/healthz", "", 200, "ok"},
		{onPlatform, "/", good, 404, ""},
		{offPlatform, "/", "", 200, `<a href="run?id=r1">r1</a>`},
		{offPlatform, "/", good, 200, "nobody: not on the platform"},
		{offPlatform, "/api/runs", "", 200, `"status":"passed"`},
	} {
		req := httptest.NewRequest(http.MethodGet, c.path, nil)
		if c.identity != "" {
			req.Header.Set("X-GPUWorks-Identity", c.identity)
		}
		rr := httptest.NewRecorder()
		c.h.ServeHTTP(rr, req)
		if rr.Code != c.code || !strings.Contains(rr.Body.String(), c.body) {
			t.Errorf("%s (identity %t): %d %q, want %d containing %q", c.path, c.identity != "", rr.Code, rr.Body.String(), c.code, c.body)
		}
	}
}

func jsonInt(v int64) string { b, _ := json.Marshal(v); return string(b) }

// The exit code is the verdict, and the result file says the same.
func TestJobExitCodes(t *testing.T) {
	step = time.Millisecond
	for _, c := range []struct {
		name   string
		env    map[string]string
		cancel bool
		code   int
		status string
	}{
		{"defaults", nil, false, 0, "passed"},
		{"fail", map[string]string{"FAIL": "true", "DURATION": "2"}, false, 1, "failed"},
		{"bad duration", map[string]string{"DURATION": "0"}, false, 2, ""},
		{"not a number", map[string]string{"DURATION": "ten"}, false, 2, ""},
		{"bad bool", map[string]string{"FAIL": "maybe"}, false, 2, ""},
		{"canceled", map[string]string{"DURATION": "3600"}, true, 143, "canceled"},
	} {
		t.Run(c.name, func(t *testing.T) {
			dataDir = t.TempDir()
			env := map[string]string{"GPUWORKS_JOB_RUN_ID": "run-1"}
			for k, v := range c.env {
				env[k] = v
			}
			stop := make(chan os.Signal, 1)
			if c.cancel {
				stop <- os.Interrupt
			}
			if code := job(func(k string) string { return env[k] }, stop); code != c.code {
				t.Fatalf("exit code %d, want %d", code, c.code)
			}
			runs := readRuns()
			if c.status == "" {
				if len(runs) != 0 {
					t.Fatalf("bad parameters wrote %+v", runs)
				}
				return
			}
			if len(runs) != 1 || runs[0].ID != "run-1" || runs[0].Status != c.status || runs[0].Finished == nil {
				t.Fatalf("results %+v", runs)
			}
		})
	}
}

// The compose file passes the platform's reader, and its job declares the
// parameters the binary reads with the same defaults.
func TestComposeMatchesTheBinary(t *testing.T) {
	spec := apptest.Load(t, ".")
	job := apptest.Job(t, spec, "greet")
	var names []string
	for _, p := range job.Job.Params {
		names = append(names, p.Name)
	}
	if !slices.Equal(names, []string{"GREETING", "DURATION", "FAIL"}) {
		t.Fatalf("params %v", names)
	}
	apptest.PassesParamsThroughEnvironment(t, job)
	defaults := job.Job.Defaults()
	if defaults["GREETING"] != "hello" || defaults["DURATION"] != "10" || defaults["FAIL"] != "false" {
		t.Fatalf("defaults %v", defaults)
	}
	web := spec.Resident()
	if web == nil || web.Web == nil || !web.Web.BasePath || web.Web.HealthPath != "/healthz" {
		t.Fatalf("resident %+v", web)
	}
	if len(web.APIs) != 1 || web.APIs[0].Path != "/api/runs" {
		t.Fatalf("apis %+v", web.APIs)
	}
	if page, ok := web.Web.Page("run"); !ok || page.Path != "/run" {
		t.Fatalf("pages %+v", web.Web.Pages)
	}
}

