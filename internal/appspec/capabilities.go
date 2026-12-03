package appspec

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"gopkg.in/yaml.v3"
)

// Limits of x-gpuworks.web.views.
const (
	minWebViews = 2
	maxWebViews = 8
	maxViewPath = 256
)

var viewKeyRE = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

// capabilities is a service's x-gpuworks as read; volume_labels and job are
// handed back to be read once the volumes and the service's kind are known.
type capabilities struct {
	web     *Web
	webKV   *keyValue
	gateway bool
	sandbox *keyValue
	labels  *keyValue
	job     *keyValue
	apis    []API
	apiKV   *keyValue
	calls   bool
	callsKV *keyValue
	// platform is x-gpuworks.platform as read.
	platform   []string
	platformKV *keyValue
}

func (p *parser) parseCapabilities(f keyValue) capabilities {
	var c capabilities
	kvs, ok := p.mapping(f.value, f.path)
	if !ok {
		return c
	}
	for i, kv := range kvs {
		switch kv.key {
		case "web":
			c.webKV = &kvs[i]
			c.web = p.parseWeb(kv)
		case "gateway":
			c.gateway, _ = p.boolean(kv.value, kv.path)
		case "sandbox":
			c.sandbox = &kvs[i]
		case "volume_labels":
			c.labels = &kvs[i]
		case "job":
			c.job = &kvs[i]
		case "api":
			c.apiKV = &kvs[i]
			c.apis = p.parseAPIs(kv)
		case "calls":
			c.callsKV = &kvs[i]
			c.calls, _ = p.boolean(kv.value, kv.path)
		case "platform":
			c.platformKV = &kvs[i]
			c.platform = p.parsePlatform(kv)
		default:
			p.unknownKey(kv, "web, gateway, sandbox, volume_labels, job, api, calls, platform")
		}
	}
	return c
}

// applyCapabilities sets what the service declared; web, sandbox and api
// belong to the resident service only, and api needs web. gateway, calls
// and platform are any service's: a job's run reaches them through an
// endpoint of its own.
func (d *serviceDraft) applyCapabilities(p *parser) {
	d.svc.Gateway, d.svc.Calls, d.svc.Platform = d.caps.gateway, d.caps.calls, d.caps.platform
	if d.job {
		for _, kv := range []*keyValue{d.caps.webKV, d.caps.sandbox, d.caps.apiKV} {
			if kv != nil {
				p.add(kv.knode, kv.path, CodeResidentOnly, kv.key+" is a capability of the resident service; a job has none", "field", kv.key)
			}
		}
		return
	}
	d.svc.Web = d.caps.web
	d.svc.APIs = d.caps.apis
	if kv := d.caps.apiKV; kv != nil && d.caps.webKV == nil {
		p.add(kv.knode, kv.path, CodeAPIWithoutWeb, "api needs x-gpuworks.web: the platform forwards calls to the service's web port", "service", d.svc.Name)
	}
	if kv := d.caps.sandbox; kv != nil {
		if v, ok := p.scalar(kv.value, kv.path); ok {
			if v != SandboxDocker {
				p.add(kv.value, kv.path, CodeSandboxUnsupported, "sandbox "+strconv.Quote(v)+" is not supported (only docker)", "sandbox", v)
			}
			d.svc.Sandbox = v
		}
	}
}

// parsePlatform reads x-gpuworks.platform: the platform APIs the service
// uses (PlatformMembers), each named once.
func (p *parser) parsePlatform(f keyValue) []string {
	items, ok := p.stringList(f.value, f.path)
	if !ok {
		return nil
	}
	if len(items) == 0 {
		p.add(f.value, f.path, CodePlatformEmpty, "platform lists no platform API; leave it out")
		return nil
	}
	seen := map[string]bool{}
	var out []string
	allowed := strings.Join(PlatformMembers, ", ")
	for i, v := range items {
		switch {
		case !slices.Contains(PlatformMembers, v):
			p.add(f.value.Content[i], index(f.path, i), CodePlatformMemberUnknown,
				"platform API "+strconv.Quote(v)+" is not one the platform offers ("+allowed+")", "member", v, "allowed", allowed)
		case seen[v]:
			p.add(f.value.Content[i], index(f.path, i), CodePlatformMemberDuplicate, "platform API "+strconv.Quote(v)+" is listed twice", "member", v)
		default:
			out = append(out, v)
		}
		seen[v] = true
	}
	return out
}

func (p *parser) parseWeb(f keyValue) *Web {
	kvs, ok := p.mapping(f.value, f.path)
	if !ok {
		return nil
	}
	w := &Web{}
	for _, kv := range kvs {
		switch kv.key {
		case "health_path":
			if v, ok := p.scalar(kv.value, kv.path); ok {
				if !strings.HasPrefix(v, "/") {
					p.add(kv.value, kv.path, CodeHealthPath, "health_path "+strconv.Quote(v)+" must start with /", "path", v)
				}
				w.HealthPath = v
			}
		case "views":
			w.Views = p.parseWebViews(kv)
		case "base_path":
			w.BasePath, _ = p.boolean(kv.value, kv.path)
		case "pages":
			w.Pages = p.parsePages(kv)
		default:
			p.unknownKey(kv, "health_path, views, base_path, pages")
		}
	}
	return w
}

// parseWebViews reads web.views: a list of {key, path, label}, the first the
// default. One view is no choice, so at least two are required.
func (p *parser) parseWebViews(f keyValue) []WebView {
	items, ok := p.list(f.value, f.path)
	if !ok {
		return nil
	}
	if len(items) < minWebViews || len(items) > maxWebViews {
		p.add(f.value, f.path, CodeViewsCount,
			"views needs "+strconv.Itoa(minWebViews)+" to "+strconv.Itoa(maxWebViews)+" views (one view is no choice), not "+strconv.Itoa(len(items)),
			"count", strconv.Itoa(len(items)), "min", strconv.Itoa(minWebViews), "max", strconv.Itoa(maxWebViews))
	}
	seen := map[string]bool{}
	out := make([]WebView, 0, len(items))
	for i, item := range items {
		path := index(f.path, i)
		v, ok := p.parseWebView(item, path)
		if !ok {
			continue
		}
		if seen[v.Key] {
			p.add(item, child(path, "key"), CodeViewKeyDuplicate, "view key "+strconv.Quote(v.Key)+" appears twice", "key", v.Key)
		}
		seen[v.Key] = true
		out = append(out, v)
	}
	return out
}

func (p *parser) parseWebView(n *yaml.Node, path string) (WebView, bool) {
	kvs, ok := p.mapping(n, path)
	if !ok {
		return WebView{}, false
	}
	var v WebView
	good := true
	has := map[string]bool{}
	for _, kv := range kvs {
		has[kv.key] = true
		switch kv.key {
		case "key":
			v.Key, ok = p.scalar(kv.value, kv.path)
			if ok && !viewKeyRE.MatchString(v.Key) {
				p.add(kv.value, kv.path, CodeViewKey, "view key "+strconv.Quote(v.Key)+" must match "+viewKeyRE.String(), "key", v.Key)
				ok = false
			}
		case "path":
			v.Path, ok = p.scalar(kv.value, kv.path)
			if ok {
				if reason := viewPathProblem(v.Path); reason != "" {
					p.add(kv.value, kv.path, CodeViewPath, "view path "+strconv.Quote(v.Path)+" "+reason, "path", v.Path, "reason", reason)
					ok = false
				}
			}
		case "label":
			v.Label, ok = p.text(kv.value, kv.path)
		default:
			p.unknownKey(kv, "key, path, label")
			ok = false
		}
		good = good && ok
	}
	for _, field := range []string{"key", "path", "label"} {
		if !has[field] {
			p.required(n, path, field)
			good = false
		}
	}
	return v, good
}

// viewPathProblem accepts only a same-origin absolute path the console can
// put into the entry URL: one leading "/", no scheme, authority, query,
// fragment, backslash, percent escape, whitespace or control character, and
// no "." or ".." segment. It returns why a path is refused, or "".
func viewPathProblem(v string) string {
	switch {
	case len(v) > maxViewPath:
		return "is longer than " + strconv.Itoa(maxViewPath) + " bytes"
	case !strings.HasPrefix(v, "/"):
		return "must start with /"
	case strings.HasPrefix(v, "//"):
		return "must not start with // (that names another host)"
	}
	for _, r := range v {
		switch {
		case r == '\\':
			return "must not contain a backslash"
		case r == '?' || r == '#':
			return "must not contain " + strconv.QuoteRune(r) + " (a path only)"
		case r == '%':
			return "must not contain % escapes"
		case unicode.IsSpace(r) || unicode.IsControl(r):
			return "must not contain whitespace or control characters"
		}
	}
	for _, seg := range strings.Split(v, "/") {
		if seg == "." || seg == ".." {
			return "must not contain a " + strconv.Quote(seg) + " segment"
		}
	}
	return ""
}

// parseVolumeLabels reads volume_labels: a map from a volume's container
// path to what the directory is for. Every key must be the target of a
// volume of this service, so a label cannot outlive a renamed volume
// unnoticed.
func (p *parser) parseVolumeLabels(d *serviceDraft, f keyValue) {
	kvs, ok := p.mapping(f.value, f.path)
	if !ok {
		return
	}
	if len(kvs) == 0 {
		p.add(f.value, f.path, CodeVolumeLabelsEmpty, "volume_labels is empty; leave it out")
		return
	}
	byTarget := map[string]int{}
	for i, v := range d.svc.Volumes {
		byTarget[v.Target] = i
	}
	for _, kv := range kvs {
		target, ok := p.literal(kv.knode, kv.path, kv.key)
		if !ok {
			continue
		}
		i, ok := byTarget[target]
		if !ok {
			p.add(kv.knode, kv.path, CodeVolumeLabelTarget, target+" is not the target of a volume of this service", "target", target)
			continue
		}
		if label, ok := p.text(kv.value, kv.path); ok {
			d.svc.Volumes[i].Label = &label
		}
	}
}
