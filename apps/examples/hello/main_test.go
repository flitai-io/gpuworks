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
	b, err := os.ReadFile(filepath.Join("..", "..", "..", "internal", "server", "appentry", "testdata", "identity_golden.json"))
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
	onPlatform := handler("/app/hello", secret, platform{})
	offPlatform := handler("/", "", platform{})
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
	page, ok := web.Web.Page("run")
	if !ok || page.Path != "/run" {
		t.Fatalf("pages %+v", web.Web.Pages)
	}
	// The job's results open on that page, with the run's ID as id: the
	// GPUWORKS_JOB_RUN_ID its record is kept under.
	if param, ok := page.RunParam(); job.Job.ResultPage != "run" || !ok || param != "id" {
		t.Fatalf("result page %q, param %q %v", job.Job.ResultPage, param, ok)
	}
}

// A run on the platform is kept under the run ID the platform gave it, and
// the result page the console opens with that ID shows it.
func TestResultPageShowsThePlatformsRun(t *testing.T) {
	step = time.Millisecond
	dataDir = t.TempDir()
	env := map[string]string{"GPUWORKS_JOB_RUN_ID": "jobrun-0123456789ab", "DURATION": "1"}
	if code := job(func(k string) string { return env[k] }, make(chan os.Signal, 1)); code != 0 {
		t.Fatalf("exit code %d", code)
	}
	rr := httptest.NewRecorder()
	handler("/", "", platform{}).ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/run?id=jobrun-0123456789ab", nil))
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `&#34;id&#34;: &#34;jobrun-0123456789ab&#34;`) {
		t.Fatalf("result page: %d %s", rr.Code, rr.Body)
	}
}

// The tutorial quotes this app: its Go excerpts, the Dockerfile and the
// parts of compose.yaml it shows for the finished app are the files' own
// text, in both languages, so the page cannot drift from the code.
func TestTutorialQuotesTheApp(t *testing.T) {
	read := func(name string) string {
		b, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	mainGo, compose, dockerfile := read("main.go")+read("platform.go"), read("compose.yaml"), read("Dockerfile")
	for _, page := range []string{"docs", "docs-en"} {
		text := read(filepath.Join("..", "..", "..", page, "tutorials", "build-an-app.md"))
		var goBlocks, finished int
		parts := strings.Split(text, "```")
		// Odd parts are the fenced blocks: an info string, then the body.
		for i := 1; i < len(parts); i += 2 {
			lang, body, ok := strings.Cut(parts[i], "\n")
			if !ok {
				continue
			}
			switch {
			case lang == "go":
				goBlocks++
				if !strings.Contains(mainGo, body) {
					t.Errorf("%s: Go excerpt is not in main.go or platform.go:\n%s", page, body)
				}
			case lang == "dockerfile":
				if !strings.HasSuffix(dockerfile, body) {
					t.Errorf("%s: Dockerfile differs:\n%s", page, body)
				}
			case lang == "yaml" && (strings.HasPrefix(body, "  greet:") || strings.Contains(body, "        pages:") || strings.Contains(body, "platform: [jobs]") || strings.Contains(body, "GPUWORKS_PLATFORM_URL")):
				finished++
				if !strings.Contains(compose, body) {
					t.Errorf("%s: compose excerpt is not in compose.yaml:\n%s", page, body)
				}
			}
		}
		if goBlocks != 6 || finished != 4 {
			t.Errorf("%s: found %d Go excerpts and %d compose excerpts, want 6 and 4", page, goBlocks, finished)
		}
	}
}
