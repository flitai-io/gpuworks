package suiteweb

import (
	"bytes"
	"html/template"
	"io/fs"
	"net/http"

	"gpuworks.ai/gpuworks/apps/acceptance/internal/kit"
	"gpuworks.ai/gpuworks/apps/acceptance/internal/suite"
)

// suiteData is the data of a suite's page and of its printable report.
type suiteData struct {
	kit.PageCommon
	Report  suite.Report
	Running bool
	// ConsoleLinks: runs link to the console's run page.
	ConsoleLinks bool
	// Generated is when the report was drawn (the printable one).
	Generated string
	// Style is the stylesheet inlined into the printable report.
	Style template.CSS
	// Nodes are the per-node drill-down of the printable report.
	Nodes []nodeSection
	// Printable is the self-contained report: no links to other pages.
	Printable bool
}

// nodeSection is one node's checks by GPU.
type nodeSection struct {
	Node suite.Target
	GPUs []suite.GPUChecks
}

func (h *Handler) suiteData(r *http.Request, st suite.State) suiteData {
	d := suiteData{PageCommon: h.common(r, st.Def.ID), Report: suite.BuildReport(st, h.titles(r.Context())),
		Running: st.FinishedAt == nil, ConsoleLinks: h.ConsoleLinks}
	return d
}

// suitePage is the declared page "suite" (?id=): the matrix, the failures
// and the suite's actions; it refreshes itself while the suite runs.
func (h *Handler) suitePage(w http.ResponseWriter, r *http.Request) {
	st, ok := h.load(w, r.URL.Query().Get("id"))
	if !ok {
		return
	}
	kit.Render(w, h.pages["suite"], h.suiteData(r, st))
}

// nodePage is one node of a suite: every check of every step, by GPU.
func (h *Handler) nodePage(w http.ResponseWriter, r *http.Request) {
	st, ok := h.load(w, r.PathValue("id"))
	if !ok {
		return
	}
	node, ok := st.Target(r.PathValue("node"))
	if !ok {
		http.Error(w, "node not in this suite", http.StatusNotFound)
		return
	}
	d := h.suiteData(r, st)
	page := struct {
		suiteData
		Node suite.Target
		GPUs []suite.GPUChecks
		Row  suite.Row
	}{suiteData: d, Node: node, GPUs: suite.NodeChecks(d.Report, node.UUID)}
	for _, row := range d.Report.Rows {
		if row.Node.UUID == node.UUID {
			page.Row = row
		}
	}
	kit.Render(w, h.pages["node"], page)
}

// reportCSP lets the printable report carry its stylesheet inline and
// nothing else: no script, no request of its own.
const reportCSP = "default-src 'none'; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'; frame-ancestors 'self'"

// exportHTML is the printable report: one self-contained page (styles
// inline, no script, no external request) with the matrix, the failures
// and every node's checks by GPU, as a download.
func (h *Handler) exportHTML(w http.ResponseWriter, r *http.Request) {
	st, ok := h.load(w, r.PathValue("id"))
	if !ok {
		return
	}
	d := h.suiteData(r, st)
	d.Printable = true
	d.Generated = d.When(h.now())
	css, err := fs.ReadFile(kit.StaticFS(), "style.css")
	if err == nil {
		d.Style = template.CSS(css)
	}
	for _, row := range d.Report.Rows {
		d.Nodes = append(d.Nodes, nodeSection{Node: row.Node, GPUs: suite.NodeChecks(d.Report, row.Node.UUID)})
	}
	var buf bytes.Buffer
	if err := h.pages["report"].ExecuteTemplate(&buf, "report", d); err != nil {
		http.Error(w, "cannot render the report", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Security-Policy", reportCSP)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.Query().Get("view") != "1" {
		w.Header().Set("Content-Disposition", `attachment; filename="`+st.Def.ID+`.html"`)
	}
	_, _ = w.Write(buf.Bytes())
}
