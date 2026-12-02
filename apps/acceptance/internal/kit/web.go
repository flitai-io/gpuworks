package kit

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

//go:embed web
var webFS embed.FS

// Summary is what the run list shows of a kind's record beside the shared
// columns.
type Summary struct {
	GPUs     int
	Failures int
	// Label tells runs apart that the shared columns do not, such as the
	// rank of one process of a multi-node run ("rank 1 / 2").
	Label string
	// Headline is the run's main figure ("172.5 GB/s"); empty for none.
	Headline string
}

// Viewer serves the run records of every kind in Store: one HTML list of
// all runs (filtered to one kind with ?kind=<job>), each run's page drawn
// by its kind's template, and the same data as JSON, all below BasePath.
type Viewer struct {
	Store    Store
	BasePath string
	Title    Text
	// Messages are strings of the list page beyond the shared ones.
	Messages map[string]Text
	// Home, when set, serves the entry's root; the run list is then only
	// at runs. Routes registers further pages on the same mux, each
	// pattern under base.
	Home   http.Handler
	Routes func(mux *http.ServeMux, base string)
	// Nav are the links of the page header after the app's title.
	Nav []NavLink
}

// NavLink is one link of the page header: a path below the base and its
// text.
type NavLink struct {
	Path  string
	Title Text
}

// Log tail shown on a detail page.
const (
	tailBytes = 64 << 10
	tailLines = 200
)

// ListPage is the data of the run list.
type ListPage struct {
	pageCommon
	// Kinds are the filter links; Filter is the selected kind, "" for all.
	Kinds  []KindLink
	Filter string
	Runs   []ListRow
}

// KindLink is one kind in the list's filter.
type KindLink struct {
	Job      string
	Title    string
	Selected bool
}

// ListRow is one run in the list.
type ListRow struct {
	ID        string
	Kind      string
	KindTitle string
	Header    *Header
	Summary   Summary
	Finished  bool
}

// DetailPage is the data of a run's page, given to its kind's template.
// Result is the kind's record type.
type DetailPage struct {
	pageCommon
	ID        string
	Kind      string
	KindTitle string
	Header    *Header
	Result    any
	Summary   Summary
	Finished  bool
	Log       []string
}

type pageCommon struct {
	Base      string
	Lang      string
	T         map[string]string
	AppTitle  string
	PageTitle string
	Hints     Hints
	Nav       []NavItem
}

// NavItem is a header link in the page's language.
type NavItem struct {
	Href  string
	Title string
}

// Href is path below the base with the page's hints.
func (p pageCommon) Href(path string) string { return p.Hints.Link(p.Base, path) }

// When is t in the page's time zone.
func (p pageCommon) When(t time.Time) string { return p.Hints.Time(t) }

// PageCommon is the shared part of every page's data, for the pages of
// other packages drawn in the shared layout.
type PageCommon = pageCommon

// Handler builds the HTTP handler. It fails when BasePath is not a clean
// absolute path, a kind is incomplete or a template does not parse.
func (v *Viewer) Handler() (http.Handler, error) {
	base, err := NormalizeBasePath(v.BasePath)
	if err != nil {
		return nil, err
	}
	if len(v.Store.Kinds) == 0 {
		return nil, errors.New("viewer has no kind of run to show")
	}
	layout, err := template.New("layout").Funcs(templateFuncs()).ParseFS(webFS, "web/layout.html")
	if err != nil {
		return nil, err
	}
	list, err := template.Must(layout.Clone()).ParseFS(webFS, "web/list.html")
	if err != nil {
		return nil, err
	}
	details := map[string]*template.Template{}
	for _, k := range v.Store.Kinds {
		if k.decode == nil || !ValidKind(k.Job) || details[k.Job] != nil {
			return nil, fmt.Errorf("kind %q: build each kind once with NewKind and a job name of lower-case words", k.Job)
		}
		funcs := templateFuncs()
		maps.Copy(funcs, k.Funcs)
		t, err := template.Must(layout.Clone()).Funcs(funcs).ParseFS(k.Detail, k.DetailFile)
		if err != nil {
			return nil, fmt.Errorf("kind %s: %w", k.Job, err)
		}
		details[k.Job] = t
	}
	static, err := fs.Sub(webFS, "web/static")
	if err != nil {
		return nil, err
	}
	h := &viewerHandler{v: v, base: base, list: list, details: details}

	mux := http.NewServeMux()
	if v.Home != nil {
		mux.Handle("GET "+base+"{$}", v.Home)
	} else {
		mux.HandleFunc("GET "+base+"{$}", h.listHTML)
	}
	mux.HandleFunc("GET "+base+"runs", h.listHTML)
	mux.HandleFunc("GET "+base+"runs/{id}", h.detailHTML)
	mux.HandleFunc("GET "+base+"run", h.runByQuery)
	mux.HandleFunc("GET "+base+"api/runs", h.listJSON)
	mux.HandleFunc("GET "+base+"api/runs/{id}", h.detailJSON)
	mux.HandleFunc("GET "+base+"healthz", healthz)
	mux.Handle("GET "+base+"static/", http.StripPrefix(base+"static/", http.FileServerFS(static)))
	if v.Routes != nil {
		v.Routes(mux, base)
	}
	if base != "/" {
		// The entry may be opened without its trailing slash; relative to
		// that URL the page's links would resolve one level up.
		mux.Handle("GET "+strings.TrimSuffix(base, "/"), http.RedirectHandler(base, http.StatusMovedPermanently))
		// A health probe that does not know the base path still finds it.
		mux.HandleFunc("GET /healthz", healthz)
	}
	return SecurityHeaders(mux), nil
}

var basePathPattern = regexp.MustCompile(`^/([A-Za-z0-9._~-]+/)*$`)

// NormalizeBasePath turns GPUWORKS_BASE_PATH into the prefix every route and
// link starts with: "" and "/" are the root; any other value gets a trailing
// slash and must be plain path segments (no "..", no empty segment, no
// characters a route pattern or a URL would treat specially).
func NormalizeBasePath(p string) (string, error) {
	if p == "" {
		return "/", nil
	}
	if !strings.HasSuffix(p, "/") {
		p += "/"
	}
	if !basePathPattern.MatchString(p) {
		return "", fmt.Errorf("base path %q: want an absolute path of plain segments, like /apps/acceptance/", p)
	}
	for _, seg := range strings.Split(strings.Trim(p, "/"), "/") {
		if seg == "." || seg == ".." {
			return "", fmt.Errorf("base path %q: no . or .. segments", p)
		}
	}
	return p, nil
}

// ContentSecurityPolicy keeps the viewer to its own origin: no scripts at
// all, styles and images from itself, and framing only by the same origin
// (the console that embeds it is served from that origin).
const ContentSecurityPolicy = "default-src 'self'; script-src 'none'; object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'self'"

// SecurityHeaders sets the headers every response carries, errors and
// redirects included.
func SecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", ContentSecurityPolicy)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "SAMEORIGIN")
		h.Set("Referrer-Policy", "same-origin")
		next.ServeHTTP(w, r)
	})
}

func healthz(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte("ok\n"))
}

type viewerHandler struct {
	v       *Viewer
	base    string
	list    *template.Template
	details map[string]*template.Template
}

func (h *viewerHandler) common(r *http.Request, pageTitle string, more ...map[string]Text) pageCommon {
	hints := ReadHints(r)
	lang := hints.Language(r)
	t := messages(lang, append([]map[string]Text{h.v.Messages}, more...)...)
	title := h.v.Title.In(lang)
	if pageTitle == "" {
		pageTitle = title
	}
	p := pageCommon{Base: h.base, Lang: lang, T: t, AppTitle: title, PageTitle: pageTitle, Hints: hints}
	for _, n := range h.v.Nav {
		p.Nav = append(p.Nav, NavItem{Href: p.Href(n.Path), Title: n.Title.In(lang)})
	}
	return p
}

// Common is the shared part of a page drawn by another package for r: the
// base, the hints, the language, the header links and the strings (the
// shared ones, then the viewer's, then more).
func (v *Viewer) Common(r *http.Request, pageTitle string, more ...map[string]Text) PageCommon {
	base, _ := NormalizeBasePath(v.BasePath)
	return (&viewerHandler{v: v, base: base}).common(r, pageTitle, more...)
}

// Render draws a page of another package: t is parsed over
// LayoutTemplate and data embeds PageCommon.
func Render(w http.ResponseWriter, t *template.Template, data any) { render(w, t, data) }

// LayoutTemplate is the shared layout with the shared template functions
// and funcs, for another package to parse its pages over.
func LayoutTemplate(funcs template.FuncMap) (*template.Template, error) {
	all := templateFuncs()
	maps.Copy(all, funcs)
	return template.New("layout").Funcs(all).ParseFS(webFS, "web/layout.html")
}

func summarize(e Entry) Summary {
	if e.Result == nil || e.Kind == nil {
		return Summary{}
	}
	return e.Kind.summarize(e.Result)
}

// filter is the kind the request asks for: "" for all, or a known job.
func (h *viewerHandler) filter(r *http.Request) (string, bool) {
	job := r.URL.Query().Get("kind")
	if job == "" {
		return "", true
	}
	_, ok := h.v.Store.Kind(job)
	return job, ok
}

func (h *viewerHandler) listHTML(w http.ResponseWriter, r *http.Request) {
	job, ok := h.filter(r)
	if !ok {
		http.Error(w, "unknown kind of run", http.StatusBadRequest)
		return
	}
	entries, err := h.v.Store.List(job)
	if err != nil {
		http.Error(w, "cannot read the runs", http.StatusInternalServerError)
		return
	}
	page := ListPage{pageCommon: h.common(r, ""), Filter: job}
	lang := page.Lang
	for _, k := range h.v.Store.Kinds {
		page.Kinds = append(page.Kinds, KindLink{Job: k.Job, Title: k.Title.In(lang), Selected: k.Job == job})
	}
	for _, e := range entries {
		page.Runs = append(page.Runs, ListRow{ID: e.ID, Kind: e.Kind.Job, KindTitle: e.Kind.Title.In(lang),
			Header: e.Header, Summary: summarize(e), Finished: e.Finished()})
	}
	render(w, h.list, page)
}

func (h *viewerHandler) detailHTML(w http.ResponseWriter, r *http.Request) {
	e, ok := h.get(w, r, false)
	if !ok {
		return
	}
	lines, _ := h.v.Store.LogTail(e.Kind.Job, e.ID, tailBytes, tailLines)
	common := h.common(r, e.ID, e.Kind.Messages)
	page := DetailPage{
		pageCommon: common,
		ID:         e.ID, Kind: e.Kind.Job, KindTitle: e.Kind.Title.In(common.Lang),
		Header: e.Header, Result: e.Result,
		Summary: summarize(e), Finished: e.Finished(), Log: lines,
	}
	render(w, h.details[e.Kind.Job], page)
}

// runByQuery is the run page as the platform opens it, the run named by
// the id query parameter (the app's declared page "run"): it redirects to
// the run's own page, keeping the console's lang.
func (h *viewerHandler) runByQuery(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("id")
	if !ValidRunID(id) {
		http.Error(w, "run not found", http.StatusNotFound)
		return
	}
	http.Redirect(w, r, ReadHints(r).Link(h.base, "runs/"+url.PathEscape(id)), http.StatusFound)
}

// get loads the run named in the path; it answers 404 itself for an id that
// is malformed or names no run.
func (h *viewerHandler) get(w http.ResponseWriter, r *http.Request, asJSON bool) (Entry, bool) {
	e, err := h.v.Store.Get(r.PathValue("id"))
	if err == nil {
		return e, true
	}
	status, msg := http.StatusInternalServerError, "cannot read the run"
	if errors.Is(err, ErrRunNotFound) {
		status, msg = http.StatusNotFound, "run not found"
	}
	if asJSON {
		writeJSON(w, status, map[string]string{"error": msg})
	} else {
		http.Error(w, msg, status)
	}
	return e, false
}

// RunJSON is one run in the JSON API: its kind (the job that wrote it) and
// its record as result.json holds it, or null while the run has not
// finished.
type RunJSON struct {
	ID       string   `json:"id"`
	Kind     string   `json:"kind"`
	Finished bool     `json:"finished"`
	Result   any      `json:"result"`
	LogTail  []string `json:"log_tail,omitempty"`
}

func (h *viewerHandler) listJSON(w http.ResponseWriter, r *http.Request) {
	job, ok := h.filter(r)
	if !ok {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unknown kind of run"})
		return
	}
	entries, err := h.v.Store.List(job)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "cannot read the runs"})
		return
	}
	runs := make([]RunJSON, 0, len(entries))
	for _, e := range entries {
		runs = append(runs, RunJSON{ID: e.ID, Kind: e.Kind.Job, Finished: e.Finished(), Result: e.Result})
	}
	writeJSON(w, http.StatusOK, map[string]any{"runs": runs})
}

func (h *viewerHandler) detailJSON(w http.ResponseWriter, r *http.Request) {
	e, ok := h.get(w, r, true)
	if !ok {
		return
	}
	lines, _ := h.v.Store.LogTail(e.Kind.Job, e.ID, tailBytes, tailLines)
	writeJSON(w, http.StatusOK, RunJSON{ID: e.ID, Kind: e.Kind.Job, Finished: e.Finished(), Result: e.Result, LogTail: lines})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

func render(w http.ResponseWriter, t *template.Template, data any) {
	var buf strings.Builder
	if err := t.ExecuteTemplate(&buf, "layout", data); err != nil {
		http.Error(w, "cannot render the page", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(buf.String()))
}

// StaticFS is the shared stylesheet and other static files.
func StaticFS() fs.FS {
	sub, err := fs.Sub(webFS, "web/static")
	if err != nil {
		panic(err)
	}
	return sub
}

// TemplateFuncs are the shared template functions.
func TemplateFuncs() template.FuncMap { return templateFuncs() }
