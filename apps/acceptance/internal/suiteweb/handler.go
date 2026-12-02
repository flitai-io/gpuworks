// Package suiteweb is the acceptance app's suite pages and API: the list
// of suites, the form that starts one (a preset or a custom selection,
// over chosen nodes), a suite's report (the node by test matrix, the
// failures, a drill-down per node by GPU), its exports (JSON and a
// self-contained printable page) and the JSON API other apps read. The
// pages carry no script; forms post back to the app, which drives the
// suite through the platform API.
package suiteweb

import (
	"context"
	"embed"
	"encoding/json"
	"html/template"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"gpuworks.ai/gpuworks/apps/acceptance/internal/kit"
	"gpuworks.ai/gpuworks/apps/acceptance/internal/platformapi"
	"gpuworks.ai/gpuworks/apps/acceptance/internal/suite"
	"gpuworks.ai/gpuworks/apps/internal/runkit"
)

//go:embed templates
var templateFS embed.FS

// Handler serves the suite pages. Manager, Platform and Catalog are nil
// off the platform: the pages then say suites need it.
type Handler struct {
	Viewer   *kit.Viewer
	Manager  *suite.Manager
	Platform interface {
		Nodes(ctx context.Context) ([]platformapi.Node, error)
	}
	Catalog *suite.CatalogSource
	// DataDir holds the editable presets.json.
	DataDir string
	// Secret verifies the identity header (who starts a suite).
	Secret string
	// ConsoleLinks links runs to the console's run page; set when the app
	// is served on the console's origin (a base path below /app/).
	ConsoleLinks bool
	Now          func() time.Time

	pages map[string]*template.Template
	base  string
}

func (h *Handler) now() time.Time {
	if h.Now != nil {
		return h.Now()
	}
	return time.Now()
}

// Register parses the templates and adds the routes under base.
func (h *Handler) Register(mux *http.ServeMux, base string) error {
	h.base = base
	h.pages = map[string]*template.Template{}
	for _, name := range []string{"home", "new", "suite", "node"} {
		layout, err := kit.LayoutTemplate(h.funcs())
		if err != nil {
			return err
		}
		t, err := layout.ParseFS(templateFS, "templates/"+name+".html", "templates/parts.html")
		if err != nil {
			return err
		}
		h.pages[name] = t
	}
	report, err := template.New("report").Funcs(kit.TemplateFuncs()).Funcs(h.funcs()).ParseFS(templateFS, "templates/report.html", "templates/parts.html")
	if err != nil {
		return err
	}
	h.pages["report"] = report

	mux.HandleFunc("GET "+base+"new", h.newForm)
	mux.HandleFunc("POST "+base+"suites", h.create)
	mux.HandleFunc("GET "+base+"suite", h.suitePage)
	mux.HandleFunc("GET "+base+"suites/{id}/nodes/{node}", h.nodePage)
	mux.HandleFunc("POST "+base+"suites/{id}/cancel", h.cancel)
	mux.HandleFunc("GET "+base+"suites/{id}/export.json", h.exportJSON)
	mux.HandleFunc("GET "+base+"suites/{id}/report.html", h.exportHTML)
	mux.HandleFunc("GET "+base+"api/suites", h.apiList)
	mux.HandleFunc("GET "+base+"api/suites/{id}", h.apiGet)
	return nil
}

func (h *Handler) funcs() template.FuncMap {
	return template.FuncMap{
		"reason": reasonText,
		"statusText": func(t map[string]string, s string) string {
			if v, ok := t["st_"+s]; ok {
				return v
			}
			return s
		},
		"suiteStatus": func(t map[string]string, s string) string {
			if v, ok := t["status_"+s]; ok {
				return v
			}
			return s
		},
		"title": func(lang string, t platformapi.Text) string {
			if lang == "zh" && t.ZH != "" {
				return t.ZH
			}
			return t.EN
		},
		"gpus": func(idx []int) string {
			var s []string
			for _, i := range idx {
				s = append(s, strconv.Itoa(i))
			}
			return strings.Join(s, ",")
		},
		"deref": func(p *int) int {
			if p == nil {
				return -1
			}
			return *p
		},
		"pathEscape": url.PathEscape,
		"gpuView": func(t map[string]string, lang string, gpus []suite.GPUChecks) gpuView {
			return gpuView{T: t, Lang: lang, GPUs: gpus}
		},
	}
}

// common is the page's shared part with the suite strings.
func (h *Handler) common(r *http.Request, title string) kit.PageCommon {
	return h.Viewer.Common(r, title, messages)
}

// Home serves the entry's root: the suites, newest first.
func (h *Handler) Home() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		page := struct {
			kit.PageCommon
			OnPlatform bool
			Suites     []suite.Summary
		}{PageCommon: h.common(r, ""), OnPlatform: h.Manager != nil}
		page.PageTitle = page.T["suites"]
		if h.Manager != nil {
			for _, s := range h.Manager.List() {
				page.Suites = append(page.Suites, suite.Summarize(s))
			}
		}
		kit.Render(w, h.pages["home"], page)
	})
}

// identity is who the request is for: the verified identity, and the
// header value to forward on the suite's runs. Off the platform there is
// none.
func (h *Handler) identity(r *http.Request) (runkit.Identity, string, bool) {
	if h.Secret == "" {
		return runkit.Identity{}, "", false
	}
	id, err := runkit.RequestIdentity(r, h.Secret)
	if err != nil || id.IsApp() {
		return runkit.Identity{}, "", false
	}
	return id, r.Header.Get(runkit.IdentityHeader), true
}

// sameOrigin refuses a state-changing request a browser made from another
// site: the page's own forms post from its origin.
func sameOrigin(r *http.Request) bool {
	switch r.Header.Get("Sec-Fetch-Site") {
	case "", "same-origin", "none":
	default:
		return false
	}
	if o := r.Header.Get("Origin"); o != "" && o != "null" {
		u, err := url.Parse(o)
		if err != nil || u.Host != r.Host {
			return false
		}
	}
	return true
}

func (h *Handler) load(w http.ResponseWriter, id string) (suite.State, bool) {
	if h.Manager == nil {
		http.Error(w, "suites need the platform", http.StatusNotFound)
		return suite.State{}, false
	}
	st, ok := h.Manager.Get(id)
	if !ok {
		http.Error(w, "suite not found", http.StatusNotFound)
		return suite.State{}, false
	}
	return st, true
}

// titles are the catalog's test titles, when the catalog has been read.
func (h *Handler) titles(ctx context.Context) map[string]platformapi.Text {
	out := map[string]platformapi.Text{}
	if h.Catalog == nil {
		return out
	}
	cat, err := h.Catalog.Catalog(ctx)
	if err != nil {
		return out
	}
	for _, t := range cat.Tests {
		out[t.Name] = t.Title
	}
	return out
}

func (h *Handler) cancel(w http.ResponseWriter, r *http.Request) {
	if !sameOrigin(r) {
		http.Error(w, "cross-site request refused", http.StatusForbidden)
		return
	}
	if h.Manager == nil {
		http.Error(w, "suites need the platform", http.StatusConflict)
		return
	}
	id := r.PathValue("id")
	if _, err := h.Manager.Cancel(id); err != nil {
		http.Error(w, "suite not found", http.StatusNotFound)
		return
	}
	http.Redirect(w, r, kit.ReadHints(r).Link(h.base, "suite?id="+url.QueryEscape(id)), http.StatusSeeOther)
}

func (h *Handler) exportJSON(w http.ResponseWriter, r *http.Request) {
	st, ok := h.load(w, r.PathValue("id"))
	if !ok {
		return
	}
	w.Header().Set("Content-Disposition", `attachment; filename="`+st.Def.ID+`.json"`)
	writeJSON(w, http.StatusOK, suite.BuildReport(st, h.titles(r.Context())))
}

func (h *Handler) apiList(w http.ResponseWriter, r *http.Request) {
	out := []suite.Summary{}
	if h.Manager != nil {
		for _, s := range h.Manager.List() {
			out = append(out, suite.Summarize(s))
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"suites": out, "platform": h.Manager != nil})
}

func (h *Handler) apiGet(w http.ResponseWriter, r *http.Request) {
	if h.Manager == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "suite not found"})
		return
	}
	st, ok := h.Manager.Get(r.PathValue("id"))
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "suite not found"})
		return
	}
	writeJSON(w, http.StatusOK, suite.BuildReport(st, h.titles(r.Context())))
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

// gpuView is what the "gpuchecks" template draws: a node's checks by GPU.
type gpuView struct {
	T    map[string]string
	Lang string
	GPUs []suite.GPUChecks
}
