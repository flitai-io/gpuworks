package runkit

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

//go:embed web
var webFS embed.FS

// Summary is what the run list shows of an app's record beside the shared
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

// Viewer serves an app's run records: an HTML list and detail page and the
// same data as JSON, all below BasePath.
type Viewer[R any] struct {
	Store    Store[R]
	BasePath string
	Title    Text
	// Summarize gives the list columns of a finished run.
	Summarize func(*R) Summary
	// Detail holds the app's detail template: a file defining "content",
	// rendered inside the shared layout with a DetailPage.
	Detail     fs.FS
	DetailFile string
	// Messages are the app's own strings, merged over the shared ones.
	Messages map[string]Text
	// Funcs are extra template functions for the detail template.
	Funcs template.FuncMap
}

// Log tail shown on a detail page.
const (
	tailBytes = 64 << 10
	tailLines = 200
)

// ListPage is the data of the run list.
type ListPage struct {
	pageCommon
	Runs []ListRow
}

// ListRow is one run in the list.
type ListRow struct {
	ID       string
	Header   *Header
	Summary  Summary
	Finished bool
}

// DetailPage is the data of a run's page, given to the app's template.
type DetailPage[R any] struct {
	pageCommon
	ID       string
	Header   *Header
	Result   *R
	Summary  Summary
	Finished bool
	Log      []string
}

type pageCommon struct {
	Base      string
	Lang      string
	T         map[string]string
	AppTitle  string
	PageTitle string
}

// Handler builds the HTTP handler. It fails when BasePath is not a clean
// absolute path or a template does not parse.
func (v *Viewer[R]) Handler() (http.Handler, error) {
	base, err := NormalizeBasePath(v.BasePath)
	if err != nil {
		return nil, err
	}
	funcs := templateFuncs()
	for k, f := range v.Funcs {
		funcs[k] = f
	}
	layout, err := template.New("layout").Funcs(funcs).ParseFS(webFS, "web/layout.html")
	if err != nil {
		return nil, err
	}
	list, err := template.Must(layout.Clone()).ParseFS(webFS, "web/list.html")
	if err != nil {
		return nil, err
	}
	detail, err := template.Must(layout.Clone()).ParseFS(v.Detail, v.DetailFile)
	if err != nil {
		return nil, err
	}
	static, err := fs.Sub(webFS, "web/static")
	if err != nil {
		return nil, err
	}
	h := &viewerHandler[R]{v: v, base: base, list: list, detail: detail}

	mux := http.NewServeMux()
	mux.HandleFunc("GET "+base+"{$}", h.listHTML)
	mux.HandleFunc("GET "+base+"runs/{id}", h.detailHTML)
	mux.HandleFunc("GET "+base+"run", h.runByQuery)
	mux.HandleFunc("GET "+base+"api/runs", h.listJSON)
	mux.HandleFunc("GET "+base+"api/runs/{id}", h.detailJSON)
	mux.HandleFunc("GET "+base+"healthz", healthz)
	mux.Handle("GET "+base+"static/", http.StripPrefix(base+"static/", http.FileServerFS(static)))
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
		return "", fmt.Errorf("base path %q: want an absolute path of plain segments, like /apps/gpu-burn/", p)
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

type viewerHandler[R any] struct {
	v      *Viewer[R]
	base   string
	list   *template.Template
	detail *template.Template
}

func (h *viewerHandler[R]) common(r *http.Request, pageTitle string) pageCommon {
	lang := PickLanguage(r.Header.Get("Accept-Language"))
	t := messages(lang, h.v.Messages)
	title := h.v.Title.In(lang)
	if pageTitle == "" {
		pageTitle = title
	}
	return pageCommon{Base: h.base, Lang: lang, T: t, AppTitle: title, PageTitle: pageTitle}
}

func (h *viewerHandler[R]) summarize(e Entry[R]) Summary {
	if e.Result == nil || h.v.Summarize == nil {
		return Summary{}
	}
	return h.v.Summarize(e.Result)
}

func (h *viewerHandler[R]) listHTML(w http.ResponseWriter, r *http.Request) {
	entries, err := h.v.Store.List()
	if err != nil {
		http.Error(w, "cannot read the runs", http.StatusInternalServerError)
		return
	}
	page := ListPage{pageCommon: h.common(r, "")}
	for _, e := range entries {
		page.Runs = append(page.Runs, ListRow{ID: e.ID, Header: e.Header, Summary: h.summarize(e), Finished: e.Finished()})
	}
	render(w, h.list, page)
}

func (h *viewerHandler[R]) detailHTML(w http.ResponseWriter, r *http.Request) {
	e, ok := h.get(w, r, false)
	if !ok {
		return
	}
	lines, _ := h.v.Store.LogTail(e.ID, tailBytes, tailLines)
	page := DetailPage[R]{
		pageCommon: h.common(r, e.ID),
		ID:         e.ID, Header: e.Header, Result: e.Result,
		Summary: h.summarize(e), Finished: e.Finished(), Log: lines,
	}
	render(w, h.detail, page)
}

// runByQuery is the run page as the platform opens it, the run named by
// the id query parameter (the app's declared page "run"): it redirects to
// the run's own page, keeping the console's lang.
func (h *viewerHandler[R]) runByQuery(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("id")
	if !ValidRunID(id) {
		http.Error(w, "run not found", http.StatusNotFound)
		return
	}
	target := h.base + "runs/" + url.PathEscape(id)
	if lang := r.URL.Query().Get("lang"); lang == "en" || lang == "zh" {
		target += "?lang=" + lang
	}
	http.Redirect(w, r, target, http.StatusFound)
}

// get loads the run named in the path; it answers 404 itself for an id that
// is malformed or names no run.
func (h *viewerHandler[R]) get(w http.ResponseWriter, r *http.Request, asJSON bool) (Entry[R], bool) {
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

// RunJSON is one run in the JSON API: the app's record as result.json holds
// it, or null while the run has not finished.
type RunJSON[R any] struct {
	ID       string   `json:"id"`
	Finished bool     `json:"finished"`
	Result   *R       `json:"result"`
	LogTail  []string `json:"log_tail,omitempty"`
}

func (h *viewerHandler[R]) listJSON(w http.ResponseWriter, _ *http.Request) {
	entries, err := h.v.Store.List()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "cannot read the runs"})
		return
	}
	runs := make([]RunJSON[R], 0, len(entries))
	for _, e := range entries {
		runs = append(runs, RunJSON[R]{ID: e.ID, Finished: e.Finished(), Result: e.Result})
	}
	writeJSON(w, http.StatusOK, map[string]any{"runs": runs})
}

func (h *viewerHandler[R]) detailJSON(w http.ResponseWriter, r *http.Request) {
	e, ok := h.get(w, r, true)
	if !ok {
		return
	}
	lines, _ := h.v.Store.LogTail(e.ID, tailBytes, tailLines)
	writeJSON(w, http.StatusOK, RunJSON[R]{ID: e.ID, Finished: e.Finished(), Result: e.Result, LogTail: lines})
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
