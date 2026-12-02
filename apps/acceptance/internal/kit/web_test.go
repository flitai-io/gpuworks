package kit

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

type testRecord struct {
	Header
	GPUName string `json:"gpu_name"`
}

const (
	runPassed     = "20261201T101500Z-0a1b2c3d"
	runUnfinished = "20261201T111500Z-00000001"
	runCorrupt    = "20261201T121500Z-00000002"
	runWrongID    = "20261201T131500Z-00000003"
	runSymlink    = "20261201T141500Z-00000004"
	runMisfiled   = "20261201T151500Z-00000005"
	runStray      = "20261201T161500Z-00000006"
	runOther      = "20261201T111000Z-0000000f"
	secretText    = "TOP-SECRET-OUTSIDE-THE-DATA-DIR"
)

// payload is markup and quotes a record or a log could carry.
const payload = `<script>alert("x")</script><img src=x onerror='alert(1)'>`

// testData lays out a data directory: a finished run whose message, GPU
// name and log carry payload, an unfinished run, a corrupt and a
// mislabelled result, a run directory that is a symbolic link out of the
// data directory, and a secret file beside the data directory.
func testData(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "secret.txt"), []byte(secretText), 0o644); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(root, "outside-run")
	data := filepath.Join(root, "data")
	runs := filepath.Join(data, RunsDir, "job")
	for _, d := range []string{runPassed, runUnfinished, runCorrupt, runWrongID, "not-a-run"} {
		if err := os.MkdirAll(filepath.Join(runs, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	start := time.Date(2026, 12, 1, 10, 15, 0, 0, time.UTC)
	rec := testRecord{Header: Header{ID: runPassed, App: "test", Job: "job", Status: StatusPassed, Message: payload,
		StartedAt: start, EndedAt: start.Add(90 * time.Second), DurationSeconds: 90}, GPUName: payload}
	mustJSON(t, filepath.Join(runs, runPassed, ResultFile), rec)
	mustWrite(t, filepath.Join(runs, runPassed, LogFile), "starting\n"+payload+"\r\n10.0% first\r20.0% second\nlast line\n")
	mustWrite(t, filepath.Join(runs, runUnfinished, LogFile), "still going\n")
	mustWrite(t, filepath.Join(runs, runCorrupt, ResultFile), `{"id": "`+runCorrupt+`", "status": `)
	other := rec
	other.ID = runPassed
	mustJSON(t, filepath.Join(runs, runWrongID, ResultFile), other)
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	leak := rec
	leak.ID = runSymlink
	leak.Message = secretText
	mustJSON(t, filepath.Join(outside, ResultFile), leak)
	if err := os.Symlink(outside, filepath.Join(runs, runSymlink)); err != nil {
		t.Fatal(err)
	}

	// A run of the other kind, in its own directory, and the same kind of
	// record misfiled under job/.
	otherRuns := filepath.Join(data, RunsDir, "other")
	for _, d := range []string{filepath.Join(otherRuns, runOther), filepath.Join(runs, runMisfiled)} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	o := otherRecord{Header: Header{ID: runOther, App: "test", Job: "other", Status: StatusFailed,
		StartedAt: start.Add(time.Hour), EndedAt: start.Add(time.Hour + time.Second), DurationSeconds: 1}, Size: 4096}
	mustJSON(t, filepath.Join(otherRuns, runOther, ResultFile), o)
	misfiled := o
	misfiled.ID = runMisfiled
	mustJSON(t, filepath.Join(runs, runMisfiled, ResultFile), misfiled)

	// What no kind owns: a record directly under runs/, a kind no job
	// writes, a stray file.
	for _, d := range []string{filepath.Join(data, RunsDir, runStray), filepath.Join(data, RunsDir, "unknown-kind", runStray)} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		stray := rec
		stray.ID = runStray
		mustJSON(t, filepath.Join(d, ResultFile), stray)
	}
	mustWrite(t, filepath.Join(data, RunsDir, "notes.txt"), "not a run\n")
	return data
}

// otherRecord is the record of a second kind.
type otherRecord struct {
	Header
	Size int64 `json:"size"`
}

func mustWrite(t *testing.T, path, s string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

func mustJSON(t *testing.T, path string, v any) {
	t.Helper()
	if err := WriteJSONAtomic(path, v); err != nil {
		t.Fatal(err)
	}
}

var testDetail = fstest.MapFS{"detail.html": {Data: []byte(
	`{{define "content"}}<h1>{{.ID}}</h1>{{template "runheader" .}}{{with .Result}}<p class="gpu">{{.GPUName}}</p>{{end}}{{template "logtail" .}}{{end}}`)}}

var otherDetail = fstest.MapFS{"other.html": {Data: []byte(
	`{{define "content"}}<h1>{{.ID}}</h1>{{template "runheader" .}}{{with .Result}}<p class="size">{{bytes .Size}} {{$.T.extra}}</p>{{end}}{{template "logtail" .}}{{end}}`)}}

// testKinds are two kinds: "job" (testRecord) and "other" (otherRecord).
func testKinds() []*Kind {
	return []*Kind{
		NewKind(Kind{Job: "job", Title: Text{EN: "Job kind", ZH: "任务类"}, Detail: testDetail, DetailFile: "detail.html"},
			func(r *testRecord) Summary { return Summary{GPUs: 1, Headline: r.GPUName} }),
		NewKind(Kind{Job: "other", Title: Text{EN: "Other kind", ZH: "其他类"}, Detail: otherDetail, DetailFile: "other.html",
			Messages: map[string]Text{"extra": {EN: "extra-en", ZH: "extra-zh"}}},
			func(r *otherRecord) Summary { return Summary{Headline: FormatBytes(r.Size)} }),
	}
}

func testServer(t *testing.T, data, base string) *httptest.Server {
	t.Helper()
	v := &Viewer{
		Store:    Store{DataDir: data, Kinds: testKinds()},
		BasePath: base,
		Title:    Text{EN: "Test app", ZH: "测试应用"},
	}
	h, err := v.Handler()
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv
}

type response struct {
	status int
	header http.Header
	body   string
}

// get sends rawPath exactly as given (no client-side cleaning) and does not
// follow redirects.
func get(t *testing.T, srv *httptest.Server, rawPath string, header ...string) response {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, srv.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.URL.Opaque = rawPath
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return response{resp.StatusCode, resp.Header, string(body)}
}

func checkSecurityHeaders(t *testing.T, path string, r response) {
	t.Helper()
	if got := r.header.Get("Content-Security-Policy"); got != ContentSecurityPolicy {
		t.Errorf("%s: Content-Security-Policy %q", path, got)
	}
	if !strings.Contains(ContentSecurityPolicy, "frame-ancestors 'self'") || !strings.Contains(ContentSecurityPolicy, "script-src 'none'") {
		t.Fatalf("policy lost its framing or script rule: %s", ContentSecurityPolicy)
	}
	if got := r.header.Get("X-Content-Type-Options"); got != "nosniff" {
		t.Errorf("%s: X-Content-Type-Options %q", path, got)
	}
	if got := r.header.Get("X-Frame-Options"); got != "SAMEORIGIN" {
		t.Errorf("%s: X-Frame-Options %q", path, got)
	}
}

// apiRun is RunJSON as a client reads it, with the record decoded into
// the fields both test kinds share plus the first kind's.
type apiRun struct {
	ID       string      `json:"id"`
	Kind     string      `json:"kind"`
	Finished bool        `json:"finished"`
	Result   *testRecord `json:"result"`
	LogTail  []string    `json:"log_tail"`
}

func TestViewerUnderEachBasePath(t *testing.T) {
	for _, base := range []string{"/", "/apps/x/"} {
		t.Run(base, func(t *testing.T) {
			srv := testServer(t, testData(t), base)

			list := get(t, srv, base)
			if list.status != http.StatusOK || !strings.HasPrefix(list.header.Get("Content-Type"), "text/html") {
				t.Fatalf("list: %d %s", list.status, list.header.Get("Content-Type"))
			}
			checkSecurityHeaders(t, base, list)
			for _, want := range []string{
				`href="` + base + `runs/` + runPassed + `"`,
				`href="` + base + `runs/` + runUnfinished + `"`,
				`href="` + base + `static/style.css"`,
				`href="` + base + `api/runs"`,
			} {
				if !strings.Contains(list.body, want) {
					t.Errorf("list lacks %s", want)
				}
			}
			for _, skipped := range []string{runCorrupt, runWrongID, runSymlink, runMisfiled, runStray, "not-a-run", "notes.txt"} {
				if strings.Contains(list.body, skipped) {
					t.Errorf("list shows %s", skipped)
				}
			}
			// Both kinds in one list, newest first, each row naming its kind
			// and linking to its filter.
			iu, io, ip := strings.Index(list.body, runUnfinished), strings.Index(list.body, `href="`+base+`runs/`+runOther+`"`), strings.Index(list.body, runPassed)
			if iu < 0 || io < 0 || ip < 0 || iu > io || io > ip {
				t.Errorf("runs are not newest first across kinds: %d %d %d", iu, io, ip)
			}
			for _, want := range []string{`href="` + base + `runs?kind=other">其他类</a>`, `href="` + base + `runs?kind=job">任务类</a>`, "4 KiB", "<strong>全部</strong>"} {
				if !strings.Contains(list.body, want) {
					t.Errorf("list lacks %s", want)
				}
			}

			// One kind only.
			only := get(t, srv, base+"?kind=other", "Accept-Language", "en")
			if only.status != http.StatusOK || !strings.Contains(only.body, runOther) || strings.Contains(only.body, runPassed) ||
				strings.Contains(only.body, runUnfinished) || !strings.Contains(only.body, "<strong>Other kind</strong>") ||
				!strings.Contains(only.body, `href="`+base+`api/runs?kind=other"`) {
				t.Fatalf("filtered list: %d\n%s", only.status, only.body)
			}
			if r := get(t, srv, base+"?kind=nope"); r.status != http.StatusBadRequest {
				t.Fatalf("unknown kind: %d", r.status)
			}
			if r := get(t, srv, base+"api/runs?kind=nope"); r.status != http.StatusBadRequest || !strings.HasPrefix(r.header.Get("Content-Type"), "application/json") {
				t.Fatalf("unknown kind, api: %d", r.status)
			}

			// A run of the other kind is drawn by its own template with its
			// own strings.
			od := get(t, srv, base+"runs/"+runOther, "Accept-Language", "en")
			if od.status != http.StatusOK || !strings.Contains(od.body, `<p class="size">4 KiB extra-en</p>`) || !strings.Contains(od.body, "Other kind") {
				t.Fatalf("other detail: %d\n%s", od.status, od.body)
			}

			css := get(t, srv, base+"static/style.css")
			if css.status != http.StatusOK || !strings.HasPrefix(css.header.Get("Content-Type"), "text/css") {
				t.Fatalf("stylesheet: %d %s", css.status, css.header.Get("Content-Type"))
			}

			detail := get(t, srv, base+"runs/"+runPassed)
			if detail.status != http.StatusOK {
				t.Fatalf("detail: %d", detail.status)
			}
			if !strings.Contains(detail.body, `href="`+base+`api/runs/`+runPassed+`"`) || !strings.Contains(detail.body, `href="`+base+`"`) {
				t.Error("detail links do not start with the base path")
			}
			// The log shows the last rewrite of a '\r' line.
			if !strings.Contains(detail.body, "20.0% second") || strings.Contains(detail.body, "10.0% first") {
				t.Error("log tail does not collapse carriage returns")
			}

			health := get(t, srv, base+"healthz")
			if health.status != http.StatusOK || health.body != "ok\n" {
				t.Fatalf("healthz: %d %q", health.status, health.body)
			}

			// The declared page "run" opens a run by its id parameter.
			run := get(t, srv, base+"run?id="+runPassed+"&lang=zh")
			if run.status != http.StatusFound || run.header.Get("Location") != base+"runs/"+runPassed+"?lang=zh" {
				t.Fatalf("run page: %d %q", run.status, run.header.Get("Location"))
			}
			if run := get(t, srv, base+"run?id="+runPassed+"&lang=fr"); run.header.Get("Location") != base+"runs/"+runPassed {
				t.Fatalf("run page, other lang: %q", run.header.Get("Location"))
			}
			for _, bad := range []string{"run", "run?id=../secret", "run?id=" + strings.Repeat("x", 30)} {
				if r := get(t, srv, base+bad); r.status != http.StatusNotFound {
					t.Fatalf("%s: %d", bad, r.status)
				}
			}

			var all struct {
				Runs []apiRun `json:"runs"`
			}
			api := get(t, srv, base+"api/runs")
			if err := json.Unmarshal([]byte(api.body), &all); err != nil || api.status != http.StatusOK {
				t.Fatalf("api list: %d %v", api.status, err)
			}
			if len(all.Runs) != 3 || all.Runs[0].ID != runUnfinished || all.Runs[0].Kind != "job" || all.Runs[0].Finished || all.Runs[0].Result != nil ||
				all.Runs[1].ID != runOther || all.Runs[1].Kind != "other" || all.Runs[1].Result.Job != "other" ||
				all.Runs[2].ID != runPassed || all.Runs[2].Kind != "job" || !all.Runs[2].Finished || all.Runs[2].Result.GPUName != payload {
				t.Fatalf("api list %+v", all.Runs)
			}
			// The record keeps its kind's own fields.
			if !strings.Contains(api.body, `"size": 4096`) {
				t.Errorf("api list lacks the other kind's field:\n%s", api.body)
			}
			api = get(t, srv, base+"api/runs?kind=job")
			if err := json.Unmarshal([]byte(api.body), &all); err != nil || len(all.Runs) != 2 || all.Runs[0].Kind != "job" || all.Runs[1].Kind != "job" {
				t.Fatalf("api list of one kind: %v %+v", err, all.Runs)
			}
			var one apiRun
			api = get(t, srv, base+"api/runs/"+runPassed)
			if err := json.Unmarshal([]byte(api.body), &one); err != nil || one.Kind != "job" || one.Result == nil || one.Result.Status != StatusPassed || len(one.LogTail) == 0 {
				t.Fatalf("api detail: %v %+v", err, one)
			}
			if api = get(t, srv, base+"api/runs/"+runOther); !strings.Contains(api.body, `"kind": "other"`) {
				t.Fatalf("api detail of the other kind:\n%s", api.body)
			}
			if strings.Contains(api.body, "<script>") {
				t.Error("JSON carries raw markup")
			}

			if base != "/" {
				redirect := get(t, srv, strings.TrimSuffix(base, "/"))
				if redirect.status != http.StatusMovedPermanently || redirect.header.Get("Location") != base {
					t.Fatalf("redirect: %d %q", redirect.status, redirect.header.Get("Location"))
				}
				checkSecurityHeaders(t, "redirect", redirect)
				if outside := get(t, srv, "/runs/"+runPassed); outside.status != http.StatusNotFound {
					t.Fatalf("a route outside the base path answered %d", outside.status)
				}
				if probe := get(t, srv, "/healthz"); probe.status != http.StatusOK {
					t.Fatalf("root healthz: %d", probe.status)
				}
			}
			if post := get(t, srv, base+"api/runs/"+runPassed+"/x"); post.status != http.StatusNotFound {
				t.Fatalf("unknown route answered %d", post.status)
			}
		})
	}
}

func TestViewerEscapesEverythingFromARecordOrLog(t *testing.T) {
	srv := testServer(t, testData(t), "/apps/x/")
	for _, path := range []string{"/apps/x/", "/apps/x/runs/" + runPassed} {
		r := get(t, srv, path)
		if strings.Contains(r.body, "<script>") || strings.Contains(r.body, "<img") || strings.Contains(r.body, `onerror='`) {
			t.Fatalf("%s carries unescaped markup:\n%s", path, r.body)
		}
		if !strings.Contains(r.body, "&lt;script&gt;alert(&#34;x&#34;)&lt;/script&gt;&lt;img src=x onerror=&#39;alert(1)&#39;&gt;") {
			t.Fatalf("%s does not show the escaped payload:\n%s", path, r.body)
		}
	}
	detail := get(t, srv, "/apps/x/runs/"+runPassed).body
	// Message, GPU name and log line: three escaped copies.
	if n := strings.Count(detail, "&lt;script&gt;"); n < 3 {
		t.Fatalf("payload escaped %d times on the detail page, want message, GPU name and log", n)
	}
}

func TestViewerRefusesPathsOutOfTheDataDirectory(t *testing.T) {
	srv := testServer(t, testData(t), "/apps/x/")
	for _, path := range []string{
		"/apps/x/runs/..%2F..%2Fsecret.txt",
		"/apps/x/runs/..%2f..%2fsecret.txt",
		"/apps/x/runs/%2e%2e%2f%2e%2e%2fsecret.txt",
		"/apps/x/runs/%2E%2E",
		"/apps/x/runs/..",
		"/apps/x/runs/../../secret.txt",
		"/apps/x/api/runs/..%2F..%2Fsecret.txt",
		"/apps/x/api/runs/%2e%2e%2F%2e%2e%2Fsecret.txt",
		"/apps/x/runs/" + runPassed + "%2F..%2F..%2F..%2Fsecret.txt",
		"/apps/x/runs/" + runSymlink,
		"/apps/x/api/runs/" + runSymlink,
		"/apps/x/runs/" + runCorrupt,
		"/apps/x/runs/" + runMisfiled,
		"/apps/x/runs/" + runStray,
		"/apps/x/api/runs/" + runStray,
		"/apps/x/runs/job%2F" + runPassed,
		"/apps/x/runs/not-a-run",
		"/apps/x/static/..%2F..%2F..%2Fsecret.txt",
		"/apps/x/static/../../../secret.txt",
	} {
		r := get(t, srv, path)
		if r.status == http.StatusOK || strings.Contains(r.body, secretText) {
			t.Errorf("%s: %d %q", path, r.status, r.body)
		}
		redirected := r.status == http.StatusMovedPermanently || r.status == http.StatusTemporaryRedirect
		if r.status != http.StatusNotFound && !redirected {
			t.Errorf("%s: unexpected status %d", path, r.status)
		}
		if redirected {
			// The server cleans a path with dot segments by redirecting to
			// the cleaned path; following it still finds nothing.
			if again := get(t, srv, r.header.Get("Location")); again.status == http.StatusOK || strings.Contains(again.body, secretText) {
				t.Errorf("%s -> %s: %d", path, r.header.Get("Location"), again.status)
			}
		}
		checkSecurityHeaders(t, path, r)
	}
}

func TestViewerWithNoRuns(t *testing.T) {
	for _, data := range []string{t.TempDir(), filepath.Join(t.TempDir(), "missing")} {
		srv := testServer(t, data, "/")
		r := get(t, srv, "/", "Accept-Language", "en-US,en;q=0.9")
		if r.status != http.StatusOK || !strings.Contains(r.body, "No runs yet") {
			t.Fatalf("empty list: %d\n%s", r.status, r.body)
		}
		api := get(t, srv, "/api/runs")
		if api.status != http.StatusOK || strings.ReplaceAll(strings.ReplaceAll(api.body, " ", ""), "\n", "") != `{"runs":[]}` {
			t.Fatalf("empty api: %d %s", api.status, api.body)
		}
		if missing := get(t, srv, "/api/runs/"+runPassed); missing.status != http.StatusNotFound ||
			!strings.HasPrefix(missing.header.Get("Content-Type"), "application/json") {
			t.Fatalf("missing run: %d %s", missing.status, missing.header.Get("Content-Type"))
		}
	}
}

func TestViewerSpeaksTheRequestedLanguage(t *testing.T) {
	srv := testServer(t, testData(t), "/")
	if r := get(t, srv, "/", "Accept-Language", "en"); !strings.Contains(r.body, "Runs") || !strings.Contains(r.body, `lang="en"`) {
		t.Fatalf("English page:\n%s", r.body)
	}
	if r := get(t, srv, "/"); !strings.Contains(r.body, "运行记录") || !strings.Contains(r.body, `lang="zh"`) {
		t.Fatalf("default page:\n%s", r.body)
	}
}

func TestPickLanguage(t *testing.T) {
	for header, want := range map[string]string{
		"":                           "zh",
		"fr-FR":                      "zh",
		"en":                         "en",
		"en-US,en;q=0.9":             "en",
		"zh-CN,zh;q=0.9,en;q=0.8":    "zh",
		"fr;q=1, en;q=0.5, zh;q=0.6": "zh",
		"de, EN-gb;q=0.7":            "en",
	} {
		if got := PickLanguage(header); got != want {
			t.Errorf("PickLanguage(%q) = %s, want %s", header, got, want)
		}
	}
}

func TestNormalizeBasePath(t *testing.T) {
	for in, want := range map[string]string{"": "/", "/": "/", "/apps/x": "/apps/x/", "/apps/x/": "/apps/x/", "/a.b/c_d-e~/": "/a.b/c_d-e~/"} {
		if got, err := NormalizeBasePath(in); err != nil || got != want {
			t.Errorf("NormalizeBasePath(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"apps/x", "/apps//x/", "/apps/../x/", "/apps/./x", "/apps/{id}/", "/apps x/", "/apps/%2e/", "//evil.example/", "/a?b"} {
		if got, err := NormalizeBasePath(bad); err == nil {
			t.Errorf("NormalizeBasePath(%q) = %q, want an error", bad, got)
		}
	}
	v := &Viewer{BasePath: "/../", Store: Store{Kinds: testKinds()}}
	if _, err := v.Handler(); err == nil {
		t.Fatal("Handler accepted a bad base path")
	}
}

func TestViewerRefusesIncompleteKinds(t *testing.T) {
	k := testKinds()
	for name, kinds := range map[string][]*Kind{
		"no kinds":         nil,
		"not from NewKind": {{Job: "job", Detail: testDetail, DetailFile: "detail.html"}},
		"twice":            {k[0], k[0]},
		"bad job name":     {NewKind[testRecord](Kind{Job: "Bad/Name", Detail: testDetail, DetailFile: "detail.html"}, nil)},
		"bad template":     {NewKind[testRecord](Kind{Job: "job", Detail: fstest.MapFS{"d.html": {Data: []byte("{{")}}, DetailFile: "d.html"}, nil)},
	} {
		if _, err := (&Viewer{BasePath: "/", Store: Store{Kinds: kinds}}).Handler(); err == nil {
			t.Errorf("%s: Handler accepted it", name)
		}
	}
}
