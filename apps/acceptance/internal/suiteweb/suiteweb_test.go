package suiteweb

import (
	"context"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/apps/acceptance/internal/fakeplatform"
	"gpuworks.ai/gpuworks/apps/acceptance/internal/kit"
	"gpuworks.ai/gpuworks/apps/acceptance/internal/platformapi"
	"gpuworks.ai/gpuworks/apps/acceptance/internal/suite"
	"gpuworks.ai/gpuworks/apps/internal/runkit"
)

const secret = "6b1d4c9e0a7f3d2b8c5e1f4a9d7b3c6e2f8a1d5c9b4e7f0a3d6c2b8e5f1a4d7c"

func str(s string) *string { return &s }

// jobOptions is every test of the app as the fake platform's dictionary.
func jobOptions() []platformapi.JobOptions {
	var out []platformapi.JobOptions
	for _, name := range suite.TestOrder {
		o := platformapi.JobOptions{Job: platformapi.JobInfo{Name: name, Title: platformapi.Text{EN: "T " + name, ZH: "测 " + name},
			GPUVendors: []string{"nvidia"}}, GPUsMin: 1, NodesMin: 1, NodesMax: 1}
		switch name {
		case "nccl-multi":
			o.NodesMin, o.NodesMax = 2, 64
		case "storage-fio", "cpu-mem":
			o.GPUsOptional, o.Job.GPUVendors = true, nil
		}
		o.Job.Params = []platformapi.JobParam{{Name: "DURATION", Type: "int", Default: str("60"), Min: ptr(10), Max: ptr(100000), Title: platformapi.Text{EN: "Duration", ZH: "时长"}}}
		if name == "dcgm-diag" {
			o.Job.Params = []platformapi.JobParam{{Name: "LEVEL", Type: "enum", Default: str("2"), Options: []string{"1", "2", "3", "4"}}}
		}
		out = append(out, o)
	}
	return out
}

func ptr(f float64) *float64 { return &f }

type site struct {
	h     http.Handler
	fake  *fakeplatform.Platform
	m     *suite.Manager
	base  string
	data  string
	inst  string
	plain bool
}

// newSite is the resident as main builds it, below base, on the fake
// platform (or off the platform when plain).
func newSite(t *testing.T, base string, plain bool) *site {
	t.Helper()
	s := &site{base: base, data: t.TempDir(), inst: t.TempDir(), plain: plain}
	v := &kit.Viewer{Store: kit.Store{DataDir: s.data, App: kit.AppName, Kinds: []*kit.Kind{kit.NewCheckedKind("cpu-mem", kit.Text{EN: "CPU", ZH: "CPU"}, nil)}},
		BasePath: base, Title: kit.Text{EN: "Acceptance tests", ZH: "验收测试"}}
	web := &Handler{Viewer: v, DataDir: s.data, Secret: secret, ConsoleLinks: strings.HasPrefix(base, "/app/")}
	if !plain {
		node := platformapi.Node{NodeUUID: "n1", NodeName: "gpu-1", Online: true, AcceleratorVendor: "nvidia",
			GPUs: []platformapi.GPU{{Index: 0, Name: "H100", Idle: true}, {Index: 1, Name: "H100", Idle: true}}}
		s.fake = fakeplatform.New([]platformapi.Node{node}, jobOptions())
		srv := httptest.NewServer(s.fake)
		t.Cleanup(srv.Close)
		client := &platformapi.Client{URL: srv.URL + "/platform", Token: fakeplatform.Token}
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		s.m = &suite.Manager{Store: suite.Store{Dir: s.inst}, Platform: client, Poll: 10 * time.Millisecond}
		if err := s.m.Start(ctx); err != nil {
			t.Fatal(err)
		}
		web.Manager, web.Platform, web.Catalog = s.m, client, &suite.CatalogSource{Options: client.JobOptions}
	}
	v.Home = web.Home()
	var regErr error
	v.Routes = func(mux *http.ServeMux, b string) { regErr = web.Register(mux, b) }
	h, err := v.Handler()
	if err != nil || regErr != nil {
		t.Fatal(err, regErr)
	}
	s.h = runkit.RequireIdentity(h, secret, "/healthz", base+"healthz")
	return s
}

// identity signs an admin's identity header for the instance.
func identity(now time.Time) string {
	payload, _ := json.Marshal(map[string]any{"uid": 1, "usr": "admin", "role": "admin", "ins": "acceptance", "iat": now.Unix(), "exp": now.Add(time.Minute).Unix()})
	return sign(payload)
}

func (s *site) do(t *testing.T, method, path string, form url.Values, header ...string) *httptest.ResponseRecorder {
	t.Helper()
	var req *http.Request
	if form != nil {
		req = httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	} else {
		req = httptest.NewRequest(method, path, nil)
	}
	req.Header.Set(runkit.IdentityHeader, identity(time.Now()))
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	rr := httptest.NewRecorder()
	s.h.ServeHTTP(rr, req)
	return rr
}

// Off the platform the suite pages say so; the runs list still works.
func TestNeedsThePlatform(t *testing.T) {
	s := newSite(t, "/", true)
	for _, p := range []string{"/", "/new"} {
		rr := s.do(t, http.MethodGet, p+"?lang=en", nil)
		if rr.Code != 200 || !strings.Contains(rr.Body.String(), "Suites need the platform") {
			t.Fatalf("%s: %d %s", p, rr.Code, rr.Body.String())
		}
	}
	if rr := s.do(t, http.MethodPost, "/suites", url.Values{"preset": {"quick"}}); rr.Code != http.StatusConflict {
		t.Fatalf("post %d", rr.Code)
	}
	if rr := s.do(t, http.MethodGet, "/api/suites", nil); !strings.Contains(rr.Body.String(), `"platform": false`) {
		t.Fatalf("api %s", rr.Body.String())
	}
}

// Under a base path, with the console's hints: the form draws the preset's
// steps from the platform's dictionary, a post starts the suite for the
// signed-in account and redirects to its page with the hints, the page
// shows times in the hinted zone and the language asked for, and every
// link stays below the base with the hints.
func TestStartASuiteUnderABasePath(t *testing.T) {
	s := newSite(t, "/app/acceptance/", false)
	hints := "lang=en&theme=dark&tz=Asia%2FShanghai"
	form := s.do(t, http.MethodGet, "/app/acceptance/new?preset=quick&"+hints, nil)
	body := form.Body.String()
	for _, want := range []string{`data-theme="dark"`, "T dcgm-diag", `name="p.0.LEVEL"`, `<option value="1" selected>`, `name="node" value="n1" checked`,
		`action="/app/acceptance/suites?` + strings.ReplaceAll(hints, "&", "&amp;") + `"`} {
		if !strings.Contains(body, want) {
			t.Errorf("form lacks %q", want)
		}
	}
	if form.Header().Get("Content-Security-Policy") != kit.ContentSecurityPolicy || strings.Contains(body, "<script") {
		t.Fatalf("csp %q", form.Header().Get("Content-Security-Policy"))
	}
	// A cross-site post is refused.
	f := url.Values{"preset": {"quick"}, "node": {"n1"}, "step": {"0", "1"}, "p.0.LEVEL": {"1"}, "p.1.DURATION": {"30"}, "stop.1": {"on"}, "busy_wait": {"30"}}
	if rr := s.do(t, http.MethodPost, "/app/acceptance/suites?"+hints, f, "Sec-Fetch-Site", "cross-site"); rr.Code != http.StatusForbidden {
		t.Fatalf("cross-site %d", rr.Code)
	}
	if rr := s.do(t, http.MethodPost, "/app/acceptance/suites?"+hints, f, "Origin", "http://evil.example"); rr.Code != http.StatusForbidden {
		t.Fatalf("other origin %d", rr.Code)
	}
	rr := s.do(t, http.MethodPost, "/app/acceptance/suites?"+hints, f, "Sec-Fetch-Site", "same-origin")
	loc := rr.Header().Get("Location")
	if rr.Code != http.StatusSeeOther || !strings.HasPrefix(loc, "/app/acceptance/suite?id=acc-") || !strings.HasSuffix(loc, hints) {
		t.Fatalf("post %d %q %s", rr.Code, loc, rr.Body.String())
	}
	id := regexp.MustCompile(`acc-[0-9-]+[0-9a-f]+`).FindString(loc)
	st, ok := s.m.Get(id)
	if !ok || st.Def.CreatedBy != "admin" || len(st.Def.Steps) != 2 || st.Def.Steps[0].Params["LEVEL"] != "1" || !st.Def.Steps[1].StopNodeOnFail || st.Def.BusyWaitSeconds != 1800 {
		t.Fatalf("suite %+v", st.Def)
	}
	deadline := time.Now().Add(5 * time.Second)
	for len(s.fake.Active()) == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if len(s.fake.OnBehalf) == 0 || s.fake.OnBehalf[0] == "" {
		t.Fatalf("identity not forwarded: %v", s.fake.OnBehalf)
	}
	page := s.do(t, http.MethodGet, loc, nil).Body.String()
	for _, want := range []string{"Nodes by tests", "CST", "http-equiv=\"refresh\"", "gpu-1", "/app/acceptance/suites/" + id + "/nodes/n1?", "Cancel suite"} {
		if !strings.Contains(page, want) {
			t.Errorf("suite page lacks %q", want)
		}
	}
	zh := s.do(t, http.MethodGet, "/app/acceptance/suite?id="+id+"&lang=zh", nil).Body.String()
	if !strings.Contains(zh, "节点 × 测试") || !strings.Contains(zh, "UTC") {
		t.Errorf("zh page")
	}
	// The API other apps read, and the exports.
	var api suite.Report
	if err := json.Unmarshal(s.do(t, http.MethodGet, "/app/acceptance/api/suites/"+id, nil).Body.Bytes(), &api); err != nil || api.Suite.Def.ID != id || len(api.Rows) != 1 {
		t.Fatalf("api %+v %v", api.Status, err)
	}
	exp := s.do(t, http.MethodGet, "/app/acceptance/suites/"+id+"/report.html?lang=en", nil)
	if exp.Header().Get("Content-Security-Policy") != reportCSP || !strings.Contains(exp.Header().Get("Content-Disposition"), id+".html") ||
		!strings.Contains(exp.Body.String(), "<style>") || strings.Contains(exp.Body.String(), "<link") || strings.Contains(exp.Body.String(), "<script") {
		t.Fatalf("report export %v", exp.Header())
	}
	if j := s.do(t, http.MethodGet, "/app/acceptance/suites/"+id+"/export.json", nil); !strings.Contains(j.Header().Get("Content-Disposition"), id+".json") {
		t.Fatalf("json export %v", j.Header())
	}
	// Cancel through the page.
	if rr := s.do(t, http.MethodPost, "/app/acceptance/suites/"+id+"/cancel?lang=en", nil); rr.Code != http.StatusSeeOther {
		t.Fatalf("cancel %d", rr.Code)
	}
	// Without an identity nothing is served (the platform always adds one).
	req := httptest.NewRequest(http.MethodGet, "/app/acceptance/", nil)
	rr2 := httptest.NewRecorder()
	s.h.ServeHTTP(rr2, req)
	if rr2.Code != http.StatusUnauthorized {
		t.Fatalf("no identity %d", rr2.Code)
	}
}

// A form the platform would refuse is drawn again with why.
func TestInvalidFormIsRedrawn(t *testing.T) {
	s := newSite(t, "/", false)
	f := url.Values{"preset": {"quick"}, "step": {"1"}, "p.1.DURATION": {"5"}, "busy_wait": {"30"}}
	rr := s.do(t, http.MethodPost, "/suites?lang=en", f)
	if rr.Code != http.StatusUnprocessableEntity || !strings.Contains(rr.Body.String(), "no node selected") || !strings.Contains(rr.Body.String(), "below the minimum 10") {
		t.Fatalf("%d %s", rr.Code, rr.Body.String())
	}
}

// Every string a template uses is in both languages.
func TestEveryStringInBothLanguages(t *testing.T) {
	for k, v := range messages {
		if v.EN == "" || v.ZH == "" {
			t.Errorf("message %s: %+v", k, v)
		}
	}
	used := regexp.MustCompile(`\.T\.([a-z_]+)`)
	shared := (&kit.Viewer{}).Common(httptest.NewRequest("GET", "/", nil), "").T
	err := fs.WalkDir(templateFS, "templates", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		raw, _ := fs.ReadFile(templateFS, p)
		for _, m := range used.FindAllStringSubmatch(string(raw), -1) {
			if _, ok := messages[m[1]]; !ok {
				if _, ok := shared[m[1]]; !ok {
					t.Errorf("%s uses .T.%s, which no language has", p, m[1])
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, code := range []string{suite.ReasonStopped, suite.ReasonNeedsFailed, suite.ReasonVendor, suite.ReasonBusyTimeout, suite.ReasonRefused,
		suite.ReasonTooFewNodes, suite.ReasonCancelled, suite.ReasonRunFailed, suite.ReasonNotApplicable, suite.ReasonRunLost,
		suite.ReasonInconsistent, suite.ReasonNotParticipant} {
		if _, ok := messages["r_"+code]; !ok {
			t.Errorf("reason %s has no text", code)
		}
	}
	for _, st := range []string{"pass", "warn", "fail", "error", "skip", "na", "cancelled", "running", "starting", "pending"} {
		if _, ok := messages["st_"+st]; !ok {
			t.Errorf("status %s has no text", st)
		}
	}
	if got := reasonText("zh", suite.ReasonTooFewNodes, map[string]string{"nodes": "1", "min": "2"}); got != "已跳过：满足条件的节点只有 1 个，至少需要 2 个" {
		t.Fatalf("reason %q", got)
	}
}
