package suiteweb

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"gpuworks.ai/gpuworks/apps/acceptance/internal/kit"
	"gpuworks.ai/gpuworks/apps/acceptance/internal/platformapi"
	"gpuworks.ai/gpuworks/apps/acceptance/internal/suite"
)

// presetCustom is the form's custom selection: every test, none ticked.
const presetCustom = "custom"

// formData is the data of the new-suite form.
type formData struct {
	kit.PageCommon
	OnPlatform bool
	Error      string
	Problem    string
	PresetsErr string
	Presets    []suite.Preset
	Preset     string
	Nodes      []formNode
	Steps      []formStep
	BusyWait   int
}

type formNode struct {
	platformapi.Node
	Idle    int
	Checked bool
}

type formStep struct {
	Index    int
	Step     suite.Step
	Title    platformapi.Text
	Included bool
	Params   []formParam
}

type formParam struct {
	platformapi.JobParam
	Value string
}

// plan is the steps of preset name over the catalog, all included, or
// for the custom selection every test with its defaults, none included.
func plan(name string, presets suite.Presets, cat suite.Catalog) ([]suite.Step, []bool, int, error) {
	if name == presetCustom {
		var steps []suite.Step
		var inc []bool
		for _, t := range cat.Tests {
			steps = append(steps, suite.StepFor(t, t.Name, map[string]string{}, nil, t.Name == "burn"))
			inc = append(inc, false)
		}
		return steps, inc, 30, nil
	}
	pr, ok := presets.Preset(name)
	if !ok {
		return nil, nil, 0, fmt.Errorf("no preset %q", name)
	}
	steps, err := pr.SuiteSteps(cat)
	if err != nil {
		return nil, nil, 0, err
	}
	inc := make([]bool, len(steps))
	for i := range inc {
		inc[i] = true
	}
	return steps, inc, pr.BusyWaitMinutes, nil
}

// fill builds the form over steps and nodes; values are what each step's
// parameters show (the step's own, else the default).
func fill(d *formData, steps []suite.Step, inc []bool, cat suite.Catalog) {
	for i, st := range steps {
		t, _ := cat.Test(st.Test)
		fs := formStep{Index: i, Step: st, Title: t.Title, Included: inc[i]}
		for _, p := range t.Params {
			v := ""
			if p.Default != nil {
				v = *p.Default
			}
			if given, ok := st.Params[p.Name]; ok {
				v = given
			}
			fs.Params = append(fs.Params, formParam{JobParam: p, Value: v})
		}
		d.Steps = append(d.Steps, fs)
	}
}

func (h *Handler) formBase(ctx context.Context, r *http.Request) (formData, suite.Catalog, suite.Presets, error) {
	d := formData{PageCommon: h.common(r, ""), OnPlatform: h.Manager != nil}
	presets, perr := suite.LoadPresets(h.DataDir)
	if perr != nil {
		d.PresetsErr = perr.Error()
	}
	d.Presets = presets.Presets
	if h.Manager == nil {
		return d, suite.Catalog{}, presets, nil
	}
	cat, err := h.Catalog.Catalog(ctx)
	if err != nil {
		return d, cat, presets, err
	}
	nodes, err := h.Platform.Nodes(ctx)
	if err != nil {
		return d, cat, presets, err
	}
	for _, n := range nodes {
		d.Nodes = append(d.Nodes, formNode{Node: n, Idle: len(n.IdleGPUs()), Checked: n.Online})
	}
	return d, cat, presets, nil
}

// newForm draws the form for ?preset= (quick by default).
func (h *Handler) newForm(w http.ResponseWriter, r *http.Request) {
	d, cat, presets, err := h.formBase(r.Context(), r)
	if err != nil {
		d.Error = err.Error()
		kit.Render(w, h.pages["new"], d)
		return
	}
	d.Preset = r.URL.Query().Get("preset")
	if d.Preset == "" && len(presets.Presets) > 0 {
		d.Preset = presets.Presets[0].Name
	}
	if d.OnPlatform {
		steps, inc, wait, err := plan(d.Preset, presets, cat)
		if err != nil {
			d.Problem = err.Error()
		}
		d.BusyWait = wait
		fill(&d, steps, inc, cat)
	}
	kit.Render(w, h.pages["new"], d)
}

// create starts a suite from the posted form: the preset's steps (or the
// custom list) the form ticked, with its parameter values, over the nodes
// it ticked. A refused form is drawn again with why.
func (h *Handler) create(w http.ResponseWriter, r *http.Request) {
	if !sameOrigin(r) {
		http.Error(w, "cross-site request refused", http.StatusForbidden)
		return
	}
	if h.Manager == nil {
		http.Error(w, "suites need the platform", http.StatusConflict)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 256<<10)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	d, cat, presets, err := h.formBase(r.Context(), r)
	if err != nil {
		d.Error = err.Error()
		w.WriteHeader(http.StatusBadGateway)
		kit.Render(w, h.pages["new"], d)
		return
	}
	d.Preset = r.PostForm.Get("preset")
	steps, _, _, err := plan(d.Preset, presets, cat)
	if err != nil {
		d.Problem = err.Error()
		w.WriteHeader(http.StatusUnprocessableEntity)
		kit.Render(w, h.pages["new"], d)
		return
	}
	def, inc := h.definition(r.PostForm, steps, d.Nodes)
	d.BusyWait = def.BusyWaitSeconds / 60
	id, identity, ok := h.identity(r)
	if ok {
		def.CreatedBy = id.Username
	}
	if err := suite.Validate(def, cat); err != nil {
		d.Problem = kit.ErrorText(err)
		for i := range d.Nodes {
			d.Nodes[i].Checked = slices.ContainsFunc(def.Nodes, func(t suite.Target) bool { return t.UUID == d.Nodes[i].NodeUUID })
		}
		fill(&d, steps, inc, cat)
		w.WriteHeader(http.StatusUnprocessableEntity)
		kit.Render(w, h.pages["new"], d)
		return
	}
	issued := h.now()
	if ok {
		issued = time.Unix(id.IssuedAt, 0)
	}
	st, err := h.Manager.Create(def, identity, issued)
	if err != nil {
		http.Error(w, "cannot start the suite: "+err.Error(), http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, kit.ReadHints(r).Link(h.base, "suite?id="+url.QueryEscape(st.Def.ID)), http.StatusSeeOther)
}

// definition reads the form into a suite: the ticked steps (field step,
// their indexes) with their parameters (p.<index>.<NAME>; empty takes the
// default) and stop flags (stop.<index>), needs kept only on ticked steps,
// the ticked nodes (node) of those the platform lists, the busy wait in
// minutes (busy_wait). inc says which steps were ticked.
func (h *Handler) definition(form url.Values, steps []suite.Step, nodes []formNode) (suite.Definition, []bool) {
	inc := make([]bool, len(steps))
	for _, raw := range form["step"] {
		if i, err := strconv.Atoi(raw); err == nil && i >= 0 && i < len(steps) {
			inc[i] = true
		}
	}
	kept := map[string]bool{}
	for i, st := range steps {
		if inc[i] {
			kept[st.ID] = true
		}
	}
	id, _ := suite.NewIDNow(h.now())
	def := suite.Definition{ID: id, Preset: form.Get("preset"), CreatedAt: h.now().UTC()}
	for i, st := range steps {
		prefix := "p." + strconv.Itoa(i) + "."
		params := map[string]string{}
		for k, vs := range form {
			if name, ok := strings.CutPrefix(k, prefix); ok && len(vs) > 0 && strings.TrimSpace(vs[0]) != "" {
				params[name] = strings.TrimSpace(vs[0])
			}
		}
		st.Params = params
		st.StopNodeOnFail = form.Get("stop."+strconv.Itoa(i)) == "on"
		var needs []string
		for _, n := range st.Needs {
			if kept[n] {
				needs = append(needs, n)
			}
		}
		st.Needs = needs
		steps[i] = st
		if inc[i] {
			def.Steps = append(def.Steps, st)
		}
	}
	chosen := map[string]bool{}
	for _, u := range form["node"] {
		chosen[u] = true
	}
	for _, n := range nodes {
		if chosen[n.NodeUUID] {
			def.Nodes = append(def.Nodes, suite.Target{UUID: n.NodeUUID, Name: n.NodeName, Vendor: n.AcceleratorVendor})
		}
	}
	minutes, err := strconv.Atoi(strings.TrimSpace(form.Get("busy_wait")))
	if err != nil {
		minutes = 0
	}
	def.BusyWaitSeconds = min(max(minutes, 0), 7*24*60) * 60
	return def, inc
}
