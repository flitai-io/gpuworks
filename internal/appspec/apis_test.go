package appspec

import (
	"reflect"
	"strconv"
	"strings"
	"testing"
)

// apiService is the resident service with a web interface and the given
// x-gpuworks lines beside web.
func apiService(lines ...string) string {
	return webService("x-gpuworks:\n" + indent("web: {}\n"+strings.Join(lines, "\n"), "  "))
}

func TestAPIsAndCallsRead(t *testing.T) {
	spec := mustParse(t, []byte(doc("", webService(
		`environment: {URL: "${GPUWORKS_APPS_URL:-}", TOKEN: "${GPUWORKS_APPS_TOKEN:-}"}`,
		"x-gpuworks:",
		"  web:",
		"    pages:",
		"      - key: run",
		"        path: /runs/view",
		"        title: {en: Run, zh: 运行}",
		"        params:",
		"          - {name: id, type: string, required: true}",
		"          - {name: tab, type: enum, options: [log, gpus], default: gpus}",
		"  calls: true",
		"  api:",
		"    - {name: runs, path: /api/runs, methods: [GET], title: {en: Runs, zh: 运行}}",
		"    - {name: hooks, path: /hooks, title: {en: Hooks, zh: 钩子}, description: {en: Any method, zh: 任意方法}}",
	))))
	res := spec.Resident()
	if !res.Calls || len(res.APIs) != 2 || len(res.Web.Pages) != 1 {
		t.Fatalf("resident = %+v", res)
	}
	runs := res.APIs[0]
	if runs.Name != "runs" || runs.Path != "/api/runs" || !reflect.DeepEqual(runs.Methods, []string{"GET"}) || runs.Title.ZH != "运行" {
		t.Fatalf("runs = %+v", runs)
	}
	if !runs.Allows("GET") || runs.Allows("POST") || !reflect.DeepEqual(res.APIs[1].AllowedMethods(), APIMethods) || !res.APIs[1].Allows("DELETE") {
		t.Fatal("methods")
	}
	page, ok := res.Web.Page("run")
	if !ok || page.Path != "/runs/view" || len(page.Params) != 2 || !page.Params[0].Required || *page.Params[1].Default != "gpus" {
		t.Fatalf("page = %+v", page)
	}
	if _, ok := res.Web.Page("other"); ok {
		t.Fatal("unknown page found")
	}
	var none *Web
	if _, ok := none.Page("run"); ok {
		t.Fatal("page of no web")
	}

	// The platform substitutes the apps variables; plain compose its defaults.
	resolved, problems := spec.Resolve("web", Values{WebPort: 1, AppsURL: "http://127.0.0.1:2/apps", AppsToken: "tok"}, nil)
	if len(problems) > 0 {
		t.Fatal(problems)
	}
	env := map[string]string{}
	for _, e := range resolved.Environment {
		env[e.Name] = e.Value
	}
	if env["URL"] != "http://127.0.0.1:2/apps" || env["TOKEN"] != "tok" {
		t.Fatalf("env = %v", env)
	}
	if _, problems := spec.Resolve("web", Values{WebPort: 1}, nil); len(problems) != 2 || problems[0].Code != CodePlatformValueMissing {
		t.Fatalf("without the apps values: %v", problems)
	}
}

func TestAPIFor(t *testing.T) {
	svc := Service{APIs: []API{{Name: "a", Path: "/api"}, {Name: "b", Path: "/x/y"}}}
	for path, want := range map[string]string{
		"/api": "a", "/api/": "a", "/api/runs/1": "a", "/apix": "", "/ap": "", "/x/y/z": "b", "/x": "", "/x/yz": "", "/": "",
	} {
		got, ok := svc.APIFor(path)
		if (want == "") == ok || (ok && got.Name != want) {
			t.Errorf("%s: %+v %v, want %q", path, got, ok, want)
		}
	}
	root := Service{APIs: []API{{Name: "all", Path: "/"}}}
	if got, ok := root.APIFor("/anything/below"); !ok || got.Name != "all" {
		t.Fatal("the root covers every path")
	}
}

func TestAPIProblems(t *testing.T) {
	api := func(items string) string { return doc("", apiService("api: "+items)) }
	title := "title: {en: T, zh: 标题}"
	runProblemCases(t, []problemCase{
		{"empty", api("[]"), []string{"services.web.x-gpuworks.api " + CodeAPICount}},
		{"not a list", api("{}"), []string{"services.web.x-gpuworks.api " + CodeWrongType}},
		{"name", api("[{name: Runs, path: /a, " + title + "}]"), []string{"services.web.x-gpuworks.api[0].name " + CodeAPIName}},
		{"duplicate name", api("[{name: a, path: /a, " + title + "}, {name: a, path: /b, " + title + "}]"),
			[]string{"services.web.x-gpuworks.api[1].name " + CodeAPINameDuplicate}},
		{"relative path", api("[{name: a, path: api, " + title + "}]"), []string{"services.web.x-gpuworks.api[0].path " + CodeAPIPath}},
		{"dot dot", api("[{name: a, path: /api/../x, " + title + "}]"), []string{"services.web.x-gpuworks.api[0].path " + CodeAPIPath}},
		{"trailing slash", api("[{name: a, path: /api/, " + title + "}]"), []string{"services.web.x-gpuworks.api[0].path " + CodeAPIPath}},
		{"empty segment", api("[{name: a, path: /api//x, " + title + "}]"), []string{"services.web.x-gpuworks.api[0].path " + CodeAPIPath}},
		{"query", api("[{name: a, path: \"/api?x=1\", " + title + "}]"), []string{"services.web.x-gpuworks.api[0].path " + CodeAPIPath}},
		{"escape", api("[{name: a, path: /a%2Fb, " + title + "}]"), []string{"services.web.x-gpuworks.api[0].path " + CodeAPIPath}},
		{"same path", api("[{name: a, path: /api, " + title + "}, {name: b, path: /api, " + title + "}]"),
			[]string{"services.web.x-gpuworks.api[1].path " + CodeAPIPathOverlap}},
		{"nested path", api("[{name: a, path: /api, " + title + "}, {name: b, path: /api/v2, " + title + "}]"),
			[]string{"services.web.x-gpuworks.api[1].path " + CodeAPIPathOverlap}},
		{"root overlaps all", api("[{name: a, path: /api, " + title + "}, {name: b, path: /, " + title + "}]"),
			[]string{"services.web.x-gpuworks.api[1].path " + CodeAPIPathOverlap}},
		{"unknown method", api("[{name: a, path: /a, methods: [GET, FETCH], " + title + "}]"),
			[]string{"services.web.x-gpuworks.api[0].methods[1] " + CodeAPIMethod}},
		{"lower-case method", api("[{name: a, path: /a, methods: [get], " + title + "}]"),
			[]string{"services.web.x-gpuworks.api[0].methods[0] " + CodeAPIMethod}},
		{"repeated method", api("[{name: a, path: /a, methods: [GET, GET], " + title + "}]"),
			[]string{"services.web.x-gpuworks.api[0].methods[1] " + CodeAPIMethod}},
		{"no methods", api("[{name: a, path: /a, methods: [], " + title + "}]"),
			[]string{"services.web.x-gpuworks.api[0].methods " + CodeAPIMethod}},
		{"no title", api("[{name: a, path: /a}]"), []string{"services.web.x-gpuworks.api[0].title " + CodeFieldRequired}},
		{"unknown field", api("[{name: a, path: /a, " + title + ", auth: none}]"),
			[]string{"services.web.x-gpuworks.api[0].auth " + CodeExtensionKeyUnknown}},
		{"variable", api("[{name: a, path: \"${GPUWORKS_BASE_PATH:-/}\", " + title + "}]"),
			[]string{"services.web.x-gpuworks.api[0].path " + CodeVariableForbidden}},
		{"without web", doc("", webService("x-gpuworks: {api: [{name: a, path: /a, "+title+"}]}")),
			[]string{"services.web.x-gpuworks.api " + CodeAPIWithoutWeb}},
		{"too many", api("[" + strings.TrimSuffix(strings.Repeat("{name: a, path: /a, "+title+"}, ", 33), ", ") + "]"),
			append([]string{"services.web.x-gpuworks.api " + CodeAPICount}, repeat("services.web.x-gpuworks.api[%d].name "+CodeAPINameDuplicate, 1, 33)...)},
	})
}

// repeat formats pattern with each index from first to before end.
func repeat(pattern string, first, end int) []string {
	var out []string
	for i := first; i < end; i++ {
		out = append(out, strings.Replace(pattern, "%d", itoa(i), 1))
	}
	return out
}

func itoa(i int) string { return strconv.Itoa(i) }

func TestCapabilitiesOfTheResidentServiceOnly(t *testing.T) {
	title := "title: {en: T, zh: 标题}"
	job := jobBlock{svc: []string{}, job: nil}.yaml()
	// A job's x-gpuworks holds job; api and calls beside it are refused.
	job = strings.Replace(job, "x-gpuworks:\n      job:", "x-gpuworks:\n      calls: true\n      api: [{name: a, path: /a, "+title+"}]\n      job:", 1)
	runProblemCases(t, []problemCase{
		{"calls and api on a job", doc("", webService(), job), []string{
			"services.burn.x-gpuworks.calls " + CodeResidentOnly,
			"services.burn.x-gpuworks.api " + CodeResidentOnly,
		}},
		{"calls not a boolean", doc("", apiService("calls: yes")), []string{"services.web.x-gpuworks.calls " + CodeWrongType}},
		{"apps variables need calls", doc("", apiService()+"    environment: {U: \"${GPUWORKS_APPS_URL:-}\"}\n"),
			[]string{"services.web.environment.U " + CodeVariableNeedsCapability}},
	})
}

func TestPageProblems(t *testing.T) {
	pages := func(items string) string {
		return doc("", webService("x-gpuworks: {web: {pages: "+items+"}}"))
	}
	title := "title: {en: T, zh: 标题}"
	at := "services.web.x-gpuworks.web.pages"
	runProblemCases(t, []problemCase{
		{"empty", pages("[]"), []string{at + " " + CodePagesCount}},
		{"key", pages("[{key: Run, path: /r, " + title + "}]"), []string{at + "[0].key " + CodePageKey}},
		{"duplicate key", pages("[{key: r, path: /r, " + title + "}, {key: r, path: /s, " + title + "}]"),
			[]string{at + "[1].key " + CodePageKeyDuplicate}},
		{"path with a query", pages("[{key: r, path: \"/r?id=1\", " + title + "}]"), []string{at + "[0].path " + CodePagePath}},
		{"relative path", pages("[{key: r, path: r, " + title + "}]"), []string{at + "[0].path " + CodePagePath}},
		{"other host", pages("[{key: r, path: //evil/x, " + title + "}]"), []string{at + "[0].path " + CodePagePath}},
		{"no title", pages("[{key: r, path: /r}]"), []string{at + "[0].title " + CodeFieldRequired}},
		{"param name", pages("[{key: r, path: /r, " + title + ", params: [{name: ID, type: string}]}]"),
			[]string{at + "[0].params[0].name " + CodePageParamName}},
		{"param lang", pages("[{key: r, path: /r, " + title + ", params: [{name: lang, type: string}]}]"),
			[]string{at + "[0].params[0].name " + CodePageParamReserved}},
		{"param theme", pages("[{key: r, path: /r, " + title + ", params: [{name: theme, type: string}]}]"),
			[]string{at + "[0].params[0].name " + CodePageParamReserved}},
		{"param tz", pages("[{key: r, path: /r, " + title + ", params: [{name: tz, type: string}]}]"),
			[]string{at + "[0].params[0].name " + CodePageParamReserved}},
		{"param ticket", pages("[{key: r, path: /r, " + title + ", params: [{name: gpuworks_ticket, type: string}]}]"),
			[]string{at + "[0].params[0].name " + CodePageParamReserved}},
		{"param duplicate", pages("[{key: r, path: /r, " + title + ", params: [{name: id, type: string}, {name: id, type: int}]}]"),
			[]string{at + "[0].params[1].name " + CodeParamDuplicate}},
		{"param type", pages("[{key: r, path: /r, " + title + ", params: [{name: id, type: list}]}]"),
			[]string{at + "[0].params[0].type " + CodeParamType}},
		{"param default", pages("[{key: r, path: /r, " + title + ", params: [{name: n, type: int, default: x}]}]"),
			[]string{at + "[0].params[0].default " + CodeParamDefault}},
		{"unknown field", pages("[{key: r, path: /r, " + title + ", query: x}]"), []string{at + "[0].query " + CodeExtensionKeyUnknown}},
		{"too many params", pages("[{key: r, path: /r, " + title + ", params: [" +
			strings.TrimSuffix(strings.Repeat("{name: p, type: string}, ", 33), ", ") + "]}]"),
			append([]string{at + "[0].params " + CodePageParamsCount}, repeat(at+"[0].params[%d].name "+CodeParamDuplicate, 1, 33)...)},
	})
}

func TestPageQuery(t *testing.T) {
	spec := mustParse(t, []byte(doc("", webService(
		"x-gpuworks:",
		"  web:",
		"    pages:",
		"      - key: run",
		"        path: /run",
		"        title: {en: Run, zh: 运行}",
		"        params:",
		"          - {name: id, type: string, required: true}",
		"          - {name: n, type: int, min: 1, max: 9}",
		"          - {name: tab, type: enum, options: [log, gpus], default: gpus}",
		"          - {name: raw, type: bool}",
	))))
	page, _ := spec.Resident().Web.Page("run")
	query, problems := page.Query(map[string]string{"id": "a b&c", "n": "3"})
	if len(problems) > 0 || query != "id=a+b%26c&n=3&tab=gpus" {
		t.Fatalf("query %q, %v", query, problems)
	}
	for name, tc := range map[string]struct {
		given map[string]string
		want  []string
	}{
		"missing":   {map[string]string{}, []string{"params.id " + CodeParamRequired}},
		"empty":     {map[string]string{"id": ""}, []string{"params.id " + CodeParamRequired}},
		"unknown":   {map[string]string{"id": "1", "x": "1"}, []string{"params.x " + CodeParamUnknown}},
		"int":       {map[string]string{"id": "1", "n": "x"}, []string{"params.n " + CodeParamValue}},
		"range":     {map[string]string{"id": "1", "n": "10"}, []string{"params.n " + CodeParamValueRange}},
		"option":    {map[string]string{"id": "1", "tab": "all"}, []string{"params.tab " + CodeParamValueOption}},
		"bool":      {map[string]string{"id": "1", "raw": "yes"}, []string{"params.raw " + CodeParamValue}},
		"every one": {map[string]string{"x": "1", "n": "0"}, []string{"params.x " + CodeParamUnknown, "params.id " + CodeParamRequired, "params.n " + CodeParamValueRange}},
	} {
		query, problems := page.Query(tc.given)
		if got := keys(problems); query != "" || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: %q %v, want %v", name, query, got, tc.want)
		}
	}
	empty := Page{Key: "home", Path: "/"}
	if query, problems := empty.Query(nil); query != "" || problems != nil {
		t.Fatalf("a page without parameters: %q %v", query, problems)
	}
}
