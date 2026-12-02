// Command hello is the example app of the tutorial "Build and package your
// first app" (docs/tutorials/build-an-app.md). One binary has two roles:
//
//	hello serve   the resident service: a page listing the job's results,
//	              and a button that starts three greetings as a group
//	hello job     the job: works for DURATION seconds and writes one result
//
// It uses the Go standard library only and knows nothing about the platform
// beyond a few environment variables, each with a default, so the same
// image runs under plain `docker compose` and on the platform.
package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// dataDir is where compose mounts the instance's data directory: read-only
// for the page, read-write for the job.
var dataDir = "/data"

// step is how long one unit of the job's work takes (shorter in tests).
var step = time.Second

func main() {
	switch strings.Join(os.Args[1:], " ") {
	case "serve":
		addr := net.JoinHostPort(env(os.Getenv, "GPUWORKS_WEB_HOST", "0.0.0.0"), env(os.Getenv, "GPUWORKS_WEB_PORT", "8080"))
		log.Printf("hello: listening on %s", addr)
		log.Fatal(http.ListenAndServe(addr, handler(env(os.Getenv, "GPUWORKS_BASE_PATH", "/"), os.Getenv("GPUWORKS_IDENTITY_SECRET"),
			platform{url: os.Getenv("GPUWORKS_PLATFORM_URL"), token: os.Getenv("GPUWORKS_PLATFORM_TOKEN")})))
	case "job":
		stop := make(chan os.Signal, 1)
		// The platform cancels a job with SIGTERM (Ctrl-C locally is SIGINT).
		signal.Notify(stop, syscall.SIGTERM, syscall.SIGINT)
		os.Exit(job(os.Getenv, stop))
	default:
		fmt.Fprintln(os.Stderr, "usage: hello serve | hello job")
		os.Exit(2)
	}
}

// env reads a variable, or def when it is unset or empty.
func env(getenv func(string) string, name, def string) string {
	if v := getenv(name); v != "" {
		return v
	}
	return def
}

// ---- the resident service ----

// handler serves the app below base: "/" off the platform, "/app/<instance>"
// when the console opens it on its own origin. The platform forwards the
// full path, prefix included, so the prefix is stripped here and every link
// on the pages is relative.
func handler(base, secret string, plat platform) http.Handler {
	prefix := strings.TrimSuffix(base, "/")
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/runs", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, readRuns()) })
	mux.HandleFunc("GET /api/runs/{id}", func(w http.ResponseWriter, r *http.Request) {
		if run := findRun(r.PathValue("id")); run != nil {
			writeJSON(w, run)
		} else {
			http.NotFound(w, r)
		}
	})
	mux.HandleFunc("GET /run", func(w http.ResponseWriter, r *http.Request) {
		if run := findRun(r.URL.Query().Get("id")); run != nil {
			b, _ := json.MarshalIndent(run, "", "  ")
			render(w, r, secret, plat, nil, string(b))
		} else {
			http.NotFound(w, r)
		}
	})
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) { render(w, r, secret, plat, readRuns(), "") })
	// On the platform: start three greetings as one run group.
	mux.HandleFunc("POST /greet-group", func(w http.ResponseWriter, r *http.Request) {
		if plat.url == "" {
			http.Error(w, "not on the platform: run the job with docker compose run", http.StatusConflict)
			return
		}
		// Forward who asked, so the platform records the user beside
		// the runs.
		group, err := plat.greetGroup(r.Header.Get("X-GPUWorks-Identity"), 3)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		// Relative, so it stays below the base path.
		w.Header().Set("Location", "./?group="+group)
		w.WriteHeader(http.StatusSeeOther)
	})

	strip := http.StripPrefix(prefix, mux)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The platform probes health_path at the root of the port, not below
		// the base path, and without an identity: answer it in both places.
		if r.URL.Path == "/healthz" || r.URL.Path == prefix+"/healthz" {
			fmt.Fprintln(w, "ok")
			return
		}
		// On the platform every other request comes through its entry, which
		// signs who it is for.
		if secret != "" {
			if _, err := verify(r.Header.Get("X-GPUWorks-Identity"), secret, time.Now()); err != nil {
				http.Error(w, err.Error(), http.StatusUnauthorized)
				return
			}
		}
		strip.ServeHTTP(w, r)
	})
}

var page = template.Must(template.New("page").Parse(`<!doctype html>
<meta charset="utf-8"><title>Hello app</title>
<style>body{font:15px system-ui;margin:2em}td,th{padding:4px 12px;text-align:left}</style>
<h1>Hello app</h1>
<p>Signed in: <b>{{.Who}}</b></p>
{{if .Platform}}<form method="post" action="greet-group"><button>Run 3 greetings as a group</button></form>{{end}}
{{if .Detail}}<p><a href="./">All runs</a></p><pre>{{.Detail}}</pre>{{else}}
<table><tr><th>Run</th><th>Greeting</th><th>Status</th><th>Steps</th><th>GPUs</th><th>Started</th></tr>
{{range .Runs}}<tr><td><a href="run?id={{.ID}}">{{.ID}}</a></td><td>{{.Greeting}}</td><td>{{.Status}}</td>
<td>{{.Done}}/{{.Seconds}}</td><td>{{len .Devices}}</td><td>{{.Started.Format "2006-01-02 15:04:05"}}</td></tr>
{{else}}<tr><td colspan="6">No runs yet: run the job "greet".</td></tr>{{end}}</table>{{end}}`))

func render(w http.ResponseWriter, r *http.Request, secret string, plat platform, runs []result, detail string) {
	who := "nobody: not on the platform, so no identity to trust"
	if id, err := verify(r.Header.Get("X-GPUWorks-Identity"), secret, time.Now()); err == nil {
		who = id.String()
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = page.Execute(w, map[string]any{"Who": who, "Runs": runs, "Detail": detail, "Platform": plat.url != ""})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

// ---- the identity header ----

// identity is the part of the signed payload this app uses; it ignores the
// keys it does not know (the payload only grows).
type identity struct {
	Sub     string `json:"sub"` // "" a signed-in account, "app" another app
	User    string `json:"usr"`
	Role    string `json:"role"`
	App     string `json:"app"`
	From    string `json:"ins_from"`
	Expires int64  `json:"exp"`
}

func (id identity) String() string {
	if id.Sub == "app" {
		return "app " + id.App + " (instance " + id.From + ")"
	}
	return id.User + " (" + id.Role + ")"
}

// verify checks a header value: base64url(JSON) "." base64url(HMAC-SHA256
// keyed with the secret string, over the first part), both unpadded.
func verify(header, secret string, now time.Time) (identity, error) {
	var id identity
	if secret == "" {
		return id, errors.New("no identity secret: not running on the platform")
	}
	payload, sig, _ := strings.Cut(header, ".")
	got, err := base64.RawURLEncoding.DecodeString(sig)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(payload))
	if err != nil || !hmac.Equal(got, mac.Sum(nil)) {
		return id, errors.New("missing or invalid identity header")
	}
	raw, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil || json.Unmarshal(raw, &id) != nil || (id.Sub != "" && id.Sub != "app") {
		return id, errors.New("invalid identity payload")
	}
	if now.Unix() >= id.Expires {
		return id, errors.New("identity header has expired")
	}
	return id, nil
}

// ---- results, written by the job and read by the page ----

type result struct {
	ID       string     `json:"id"`
	Greeting string     `json:"greeting"`
	Seconds  int        `json:"seconds"`
	Done     int        `json:"done"`
	Status   string     `json:"status"` // running, passed, failed, canceled
	Devices  []string   `json:"devices"`
	Started  time.Time  `json:"started"`
	Finished *time.Time `json:"finished,omitempty"`
}

func readRuns() []result {
	runs := []result{}
	files, _ := filepath.Glob(filepath.Join(dataDir, "runs", "*.json"))
	for _, f := range files {
		var r result
		if b, err := os.ReadFile(f); err == nil && json.Unmarshal(b, &r) == nil {
			runs = append(runs, r)
		}
	}
	slices.SortFunc(runs, func(a, b result) int { return b.Started.Compare(a.Started) })
	return runs
}

// findRun is one run, or nil when there is no such run.
func findRun(id string) *result {
	for _, r := range readRuns() {
		if r.ID == id {
			return &r
		}
	}
	return nil
}

// save writes the result whole (temporary file, then rename), so the page
// never reads half a file.
func save(r result) error {
	dir := filepath.Join(dataDir, "runs")
	if err := os.MkdirAll(dir, 0o775); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(r, "", "  ")
	tmp := filepath.Join(dir, "."+r.ID+".tmp")
	if err := os.WriteFile(tmp, b, 0o664); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, r.ID+".json"))
}

// ---- the job ----

// job reads its parameters from the environment, works for DURATION steps
// and returns the exit code, which is the run's verdict: 0 passed, 1
// failed (FAIL=true), 2 bad parameters, 143 canceled.
func job(getenv func(string) string, stop <-chan os.Signal) int {
	greeting := env(getenv, "GREETING", "hello")
	seconds, err := strconv.Atoi(env(getenv, "DURATION", "10"))
	if err != nil || seconds < 1 || seconds > 3600 {
		fmt.Fprintln(os.Stderr, "DURATION must be an integer from 1 to 3600")
		return 2
	}
	fail, err := strconv.ParseBool(env(getenv, "FAIL", "false"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "FAIL must be true or false")
		return 2
	}
	// The platform names each job run; off the platform, make up a name.
	id := env(getenv, "GPUWORKS_JOB_RUN_ID", "local-"+time.Now().UTC().Format("20060102T150405Z"))
	// The GPUs the container can see: the ones the platform granted, the
	// ones a local device section gave, or none.
	devices, _ := filepath.Glob("/dev/nvidia[0-9]*")
	r := result{ID: id, Greeting: greeting, Seconds: seconds, Status: "running", Devices: append([]string{}, devices...), Started: time.Now().UTC()}
	fmt.Printf("run %s: %d GPU device(s) visible %v\n", id, len(devices), devices)
	finish := func(status string, code int) int {
		if status != "running" {
			now := time.Now().UTC()
			r.Status, r.Finished = status, &now
			fmt.Printf("run %s: %s\n", id, status)
		}
		if err := save(r); err != nil {
			fmt.Fprintln(os.Stderr, "saving the result:", err)
			return 1
		}
		return code
	}
	if finish("running", 0) != 0 {
		return 1
	}
	tick := time.NewTicker(step)
	defer tick.Stop()
	for r.Done < seconds {
		select {
		case <-stop:
			return finish("canceled", 143)
		case <-tick.C:
			r.Done++
			fmt.Printf("%s, step %d/%d\n", greeting, r.Done, seconds)
			_ = save(r)
		}
	}
	if fail {
		writeResultFile(getenv, r, false)
		return finish("failed", 1)
	}
	writeResultFile(getenv, r, true)
	return finish("passed", 0)
}
