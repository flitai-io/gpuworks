package appspec

import (
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// What an app offers other apps through the platform: HTTP APIs below
// declared path prefixes (x-gpuworks.api) and pages the console opens with
// parameters (x-gpuworks.web.pages). Both belong to the resident service
// and need its web interface: the platform forwards a call, or opens a
// page, at the instance's web port.

// Limits of x-gpuworks.api and x-gpuworks.web.pages.
const (
	maxAPIs       = 32
	maxPages      = 32
	maxPageParams = 32
)

// APIMethods are the methods an API may declare; an API without methods
// takes every one of them.
var APIMethods = []string{"GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"}

// pageParamNameRE is a page parameter's name: a query parameter.
var pageParamNameRE = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)

// Query parameter names a page parameter may not take: the console adds
// lang, theme and tz when it opens a page, and gpuworks_ names belong to
// the platform's entries.
var pageParamsConsole = []string{"lang", "theme", "tz"}

const pageParamPlatformStart = "gpuworks_"

// API is one HTTP API the resident service offers other apps: every request
// whose path is Path or below it (segment by segment: /api covers /api/x,
// not /apix), with one of Methods (empty: any of APIMethods).
type API struct {
	Name        string
	Path        string
	Methods     []string
	Title       Text
	Description Text
}

// Page is one page of the web interface the console opens with parameters:
// Path below the entry, the parameters as its query.
type Page struct {
	Key         string
	Path        string
	Title       Text
	Description Text
	Params      []Param
}

// Allows reports whether the API takes method.
func (a API) Allows(method string) bool {
	if len(a.Methods) == 0 {
		for _, m := range APIMethods {
			if m == method {
				return true
			}
		}
		return false
	}
	for _, m := range a.Methods {
		if m == method {
			return true
		}
	}
	return false
}

// AllowedMethods are the methods the API takes, in a stable order.
func (a API) AllowedMethods() []string {
	if len(a.Methods) == 0 {
		return append([]string(nil), APIMethods...)
	}
	return append([]string(nil), a.Methods...)
}

// pathCovers reports whether path is prefix or below it, segment by segment.
func pathCovers(prefix, path string) bool {
	if prefix == "/" {
		return strings.HasPrefix(path, "/")
	}
	return path == prefix || strings.HasPrefix(path, prefix+"/")
}

// APIFor is the declared API covering path (a clean, decoded absolute
// path), if any. Declared paths never overlap, so there is at most one.
func (s *Service) APIFor(path string) (*API, bool) {
	for i := range s.APIs {
		if pathCovers(s.APIs[i].Path, path) {
			return &s.APIs[i], true
		}
	}
	return nil, false
}

// RunParam is the name of the page's one parameter when the page can show
// one job run (a job's result_page): it takes exactly one parameter, a
// required string, which the platform fills with the run's ID.
func (pg *Page) RunParam() (string, bool) {
	if pg == nil || len(pg.Params) != 1 {
		return "", false
	}
	prm := pg.Params[0]
	if prm.Type != ParamString || !prm.Required {
		return "", false
	}
	return prm.Name, true
}

// Page returns the page of the web interface keyed key.
func (w *Web) Page(key string) (*Page, bool) {
	if w == nil {
		return nil, false
	}
	for i := range w.Pages {
		if w.Pages[i].Key == key {
			return &w.Pages[i], true
		}
	}
	return nil, false
}

// Query checks the values given for the page's parameters against their
// declarations, as Resolve checks a job's, and returns the page's query:
// each parameter that has a value (given, else its default) in declaration
// order, encoded. Every problem is reported (APP_PARAM_UNKNOWN,
// APP_PARAM_REQUIRED, APP_PARAM_VALUE*, with path params.<name>); the
// query is valid only when there is none.
func (pg *Page) Query(given map[string]string) (string, []Problem) {
	var ps problems
	for _, name := range sortedKeys(given) {
		if _, ok := pg.param(name); !ok {
			ps.add(nil, "params."+name, CodeParamUnknown, "the page has no parameter "+name, "param", name)
		}
	}
	values := resolveDeclared(&ps, pg.Params, given)
	if len(ps.items) > 0 {
		return "", ps.items
	}
	var parts []string
	for _, prm := range pg.Params {
		if v := values[prm.Name]; v != "" {
			parts = append(parts, url.QueryEscape(prm.Name)+"="+url.QueryEscape(v))
		}
	}
	return strings.Join(parts, "&"), nil
}

func (pg *Page) param(name string) (*Param, bool) {
	for i := range pg.Params {
		if pg.Params[i].Name == name {
			return &pg.Params[i], true
		}
	}
	return nil, false
}

// parseAPIs reads x-gpuworks.api: 1 to maxAPIs APIs whose names are unique
// and whose paths do not overlap.
func (p *parser) parseAPIs(f keyValue) []API {
	items, ok := p.list(f.value, f.path)
	if !ok {
		return nil
	}
	if len(items) == 0 || len(items) > maxAPIs {
		p.add(f.value, f.path, CodeAPICount, "api needs 1 to "+strconv.Itoa(maxAPIs)+" APIs, not "+strconv.Itoa(len(items)),
			"count", strconv.Itoa(len(items)), "max", strconv.Itoa(maxAPIs))
	}
	var out []API
	names := map[string]bool{}
	for i, item := range items {
		path := index(f.path, i)
		a, ok := p.parseAPI(item, path)
		if !ok {
			continue
		}
		if names[a.Name] {
			p.add(item, child(path, "name"), CodeAPINameDuplicate, "API name "+strconv.Quote(a.Name)+" appears twice", "name", a.Name)
			continue
		}
		names[a.Name] = true
		clash := false
		for _, other := range out {
			if pathCovers(other.Path, a.Path) || pathCovers(a.Path, other.Path) {
				p.add(item, child(path, "path"), CodeAPIPathOverlap,
					"API path "+a.Path+" overlaps "+other.Path+" of API "+other.Name+"; a request must name one API",
					"path", a.Path, "other", other.Path)
				clash = true
				break
			}
		}
		if !clash {
			out = append(out, a)
		}
	}
	return out
}

func (p *parser) parseAPI(n *yaml.Node, path string) (API, bool) {
	kvs, ok := p.mapping(n, path)
	if !ok {
		return API{}, false
	}
	var a API
	good := true
	has := map[string]bool{}
	for _, kv := range kvs {
		has[kv.key] = true
		switch kv.key {
		case "name":
			a.Name, ok = p.scalar(kv.value, kv.path)
			if ok && !viewKeyRE.MatchString(a.Name) {
				p.add(kv.value, kv.path, CodeAPIName, "API name "+strconv.Quote(a.Name)+" must match "+viewKeyRE.String(), "name", a.Name)
				ok = false
			}
		case "path":
			a.Path, ok = p.scalar(kv.value, kv.path)
			if ok {
				reason := viewPathProblem(a.Path)
				if reason == "" && a.Path != "/" && strings.HasSuffix(a.Path, "/") {
					reason = "must not end with / (it is a prefix: /api covers /api/...)"
				}
				if reason == "" && strings.Contains(a.Path, "//") {
					reason = "must not contain an empty segment"
				}
				if reason != "" {
					p.add(kv.value, kv.path, CodeAPIPath, "API path "+strconv.Quote(a.Path)+" "+reason, "path", a.Path, "reason", reason)
					ok = false
				}
			}
		case "methods":
			a.Methods, ok = p.parseMethods(kv)
		case "title":
			a.Title, ok = p.text(kv.value, kv.path)
		case "description":
			a.Description, ok = p.text(kv.value, kv.path)
		default:
			p.unknownKey(kv, "name, path, methods, title, description")
			ok = false
		}
		good = good && ok
	}
	for _, field := range []string{"name", "path", "title"} {
		if !has[field] {
			p.required(n, path, field)
			good = false
		}
	}
	return a, good
}

// parseMethods reads an API's methods: a non-empty list of distinct
// methods from APIMethods, written in upper case.
func (p *parser) parseMethods(kv keyValue) ([]string, bool) {
	methods, ok := p.stringList(kv.value, kv.path)
	if !ok {
		return nil, false
	}
	if len(methods) == 0 {
		p.add(kv.value, kv.path, CodeAPIMethod, "methods is empty; leave it out to take every method", "method", "")
		return nil, false
	}
	seen := map[string]bool{}
	good := true
	for i, m := range methods {
		known := false
		for _, k := range APIMethods {
			known = known || k == m
		}
		switch {
		case !known:
			p.add(kv.value.Content[i], index(kv.path, i), CodeAPIMethod,
				"method "+strconv.Quote(m)+" is not one of "+strings.Join(APIMethods, ", "), "method", m)
			good = false
		case seen[m]:
			p.add(kv.value.Content[i], index(kv.path, i), CodeAPIMethod, "method "+m+" appears twice", "method", m)
			good = false
		}
		seen[m] = true
	}
	return methods, good
}

// parsePages reads web.pages: 1 to maxPages pages with distinct keys.
func (p *parser) parsePages(f keyValue) []Page {
	items, ok := p.list(f.value, f.path)
	if !ok {
		return nil
	}
	if len(items) == 0 || len(items) > maxPages {
		p.add(f.value, f.path, CodePagesCount, "pages needs 1 to "+strconv.Itoa(maxPages)+" pages, not "+strconv.Itoa(len(items)),
			"count", strconv.Itoa(len(items)), "max", strconv.Itoa(maxPages))
	}
	var out []Page
	keys := map[string]bool{}
	for i, item := range items {
		path := index(f.path, i)
		pg, ok := p.parsePage(item, path)
		if !ok {
			continue
		}
		if keys[pg.Key] {
			p.add(item, child(path, "key"), CodePageKeyDuplicate, "page key "+strconv.Quote(pg.Key)+" appears twice", "key", pg.Key)
			continue
		}
		keys[pg.Key] = true
		out = append(out, pg)
	}
	return out
}

func (p *parser) parsePage(n *yaml.Node, path string) (Page, bool) {
	kvs, ok := p.mapping(n, path)
	if !ok {
		return Page{}, false
	}
	var pg Page
	good := true
	has := map[string]bool{}
	for _, kv := range kvs {
		has[kv.key] = true
		switch kv.key {
		case "key":
			pg.Key, ok = p.scalar(kv.value, kv.path)
			if ok && !viewKeyRE.MatchString(pg.Key) {
				p.add(kv.value, kv.path, CodePageKey, "page key "+strconv.Quote(pg.Key)+" must match "+viewKeyRE.String(), "key", pg.Key)
				ok = false
			}
		case "path":
			pg.Path, ok = p.scalar(kv.value, kv.path)
			if ok {
				if reason := viewPathProblem(pg.Path); reason != "" {
					p.add(kv.value, kv.path, CodePagePath, "page path "+strconv.Quote(pg.Path)+" "+reason, "path", pg.Path, "reason", reason)
					ok = false
				}
			}
		case "title":
			pg.Title, ok = p.text(kv.value, kv.path)
		case "description":
			pg.Description, ok = p.text(kv.value, kv.path)
		case "params":
			pg.Params, ok = p.parsePageParams(kv)
		default:
			p.unknownKey(kv, "key, path, title, description, params")
			ok = false
		}
		good = good && ok
	}
	for _, field := range []string{"key", "path", "title"} {
		if !has[field] {
			p.required(n, path, field)
			good = false
		}
	}
	return pg, good
}

// parsePageParams reads a page's parameters with the job parameter's
// declaration (type, default, required, range, options) under a query
// parameter's name.
func (p *parser) parsePageParams(f keyValue) ([]Param, bool) {
	items, ok := p.list(f.value, f.path)
	if !ok {
		return nil, false
	}
	if len(items) > maxPageParams {
		p.add(f.value, f.path, CodePageParamsCount, "a page takes at most "+strconv.Itoa(maxPageParams)+" parameters, not "+strconv.Itoa(len(items)),
			"count", strconv.Itoa(len(items)), "max", strconv.Itoa(maxPageParams))
	}
	seen := map[string]bool{}
	var out []Param
	good := true
	for i, item := range items {
		path := index(f.path, i)
		prm, nameNode, ok := p.parseParam(item, path, pageParamName)
		if !ok {
			good = false
			continue
		}
		if prm.Type == ParamModel {
			p.add(nameNode, child(path, "type"), CodeParamModelPage, "a page's parameter cannot take a model; only a job's can", "param", prm.Name)
			good = false
			continue
		}
		if seen[prm.Name] {
			p.add(nameNode, child(path, "name"), CodeParamDuplicate, "parameter "+prm.Name+" is declared twice", "param", prm.Name)
			good = false
			continue
		}
		seen[prm.Name] = true
		out = append(out, prm)
	}
	return out, good
}

// pageParamName checks a page parameter's name: a query parameter name the
// console and the entries do not use themselves.
func pageParamName(p *parser, n *yaml.Node, path, name string) bool {
	switch {
	case slices.Contains(pageParamsConsole, name) || strings.HasPrefix(name, pageParamPlatformStart):
		p.add(n, path, CodePageParamReserved, name+": the console sets this query parameter itself", "param", name)
		return false
	case !pageParamNameRE.MatchString(name):
		p.add(n, path, CodePageParamName, strconv.Quote(name)+" must be a query parameter name matching "+pageParamNameRE.String(), "param", name)
		return false
	}
	return true
}
