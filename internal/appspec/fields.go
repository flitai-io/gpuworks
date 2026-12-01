package appspec

import (
	"path"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// reservedEnv are set by the server or the agent for every app.
var reservedEnv = []string{
	"OPENAI_BASE_URL", "OPENAI_API_KEY", "DOCKER_HOST",
	"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "http_proxy", "https_proxy", "no_proxy",
}

// template lexes one interpolated value, reporting what does not lex, and
// records its variable references.
func (p *parser) template(d *serviceDraft, n *yaml.Node, at, raw string, field fieldKind, stringForm bool) ([]segment, bool) {
	segs, lerr := lexInterpolation(raw)
	if lerr != nil {
		p.lexProblem(n, at, lerr)
		return nil, false
	}
	for _, seg := range segs {
		if seg.name != "" {
			d.refs = append(d.refs, reference{seg: seg, path: at, node: n, field: field, stringForm: stringForm})
		}
	}
	return segs, true
}

// parseArgv reads command or entrypoint in either compose form: a list of
// words, or one string split as compose splits it (no shell runs it).
func (p *parser) parseArgv(d *serviceDraft, f keyValue) []string {
	field := fieldCommand
	if f.key == "entrypoint" {
		field = fieldEntrypoint
	}
	if f.value.Kind == yaml.ScalarNode && !isNull(f.value) {
		segs, ok := p.template(d, f.value, f.path, f.value.Value, field, true)
		if !ok {
			return nil
		}
		words, werr := splitTemplate(segs)
		if werr != nil {
			switch werr.code {
			case CodeCommandShellOperator:
				p.add(f.value, f.path, werr.code, "unquoted "+strconv.Quote(werr.operator)+
					`: the command is not run by a shell; quote it, or run ["sh", "-c", "..."] explicitly`, "field", f.key, "operator", werr.operator)
			case CodeCommandQuote:
				p.add(f.value, f.path, werr.code, f.key+": unterminated quote", "field", f.key)
			default:
				p.add(f.value, f.path, werr.code, f.key+": trailing backslash", "field", f.key)
			}
			return nil
		}
		if len(words) == 0 {
			p.add(f.value, f.path, CodeCommandEmpty, f.key+" is empty", "field", f.key)
		}
		return words
	}
	items, ok := p.list(f.value, f.path)
	if !ok {
		return nil
	}
	if len(items) == 0 {
		p.add(f.value, f.path, CodeCommandEmpty, f.key+" is empty", "field", f.key)
		return nil
	}
	words := make([]string, 0, len(items))
	for i, item := range items {
		at := index(f.path, i)
		raw, ok := p.rawScalar(item, at)
		if !ok {
			continue
		}
		if _, ok := p.template(d, item, at, raw, field, false); ok {
			words = append(words, raw)
		}
	}
	return words
}

func (p *parser) parseEnvironment(d *serviceDraft, f keyValue) {
	seen := map[string]bool{}
	add := func(n *yaml.Node, at, name string, value *string) {
		switch {
		case !envNameRE.MatchString(name):
			p.add(n, at, CodeEnvNameInvalid, strconv.Quote(name)+" is not a valid variable name", "name", name)
			return
		case isReservedEnv(name):
			p.add(n, at, CodeEnvReserved, name+" is set by the platform", "name", name)
			return
		case seen[name]:
			p.add(n, at, CodeEnvDuplicate, name+" is set twice", "name", name)
			return
		case value == nil:
			p.add(n, at, CodeEnvValueMissing, name+" needs a value (the platform passes no host environment)", "name", name)
			return
		}
		seen[name] = true
		if _, ok := p.template(d, n, at, *value, fieldEnvironment, false); ok {
			d.svc.Environment = append(d.svc.Environment, EnvVar{Name: name, Value: *value})
		}
	}
	switch f.value.Kind {
	case yaml.MappingNode:
		kvs, ok := p.mapping(f.value, f.path)
		if !ok {
			return
		}
		for _, kv := range kvs {
			var value *string
			if !isNull(kv.value) {
				v, ok := p.rawScalar(kv.value, kv.path)
				if !ok {
					continue
				}
				value = &v
			}
			add(kv.value, kv.path, kv.key, value)
		}
	case yaml.SequenceNode:
		items, ok := p.list(f.value, f.path)
		if !ok {
			return
		}
		for i, item := range items {
			at := index(f.path, i)
			raw, ok := p.rawScalar(item, at)
			if !ok {
				continue
			}
			name, value, hasValue := strings.Cut(raw, "=")
			var v *string
			if hasValue {
				v = &value
			}
			add(item, at, name, v)
		}
	default:
		p.add(f.value, f.path, CodeWrongType, "environment must be a mapping or a list of NAME=value", "want", "mapping")
	}
}

func isReservedEnv(name string) bool {
	for _, r := range reservedEnv {
		if r == name {
			return true
		}
	}
	return false
}

func (p *parser) parseVolumes(d *serviceDraft, f keyValue) {
	items, ok := p.list(f.value, f.path)
	if !ok {
		return
	}
	p.volumes = p.volumes || len(items) > 0
	targets := map[string]bool{}
	for i, item := range items {
		at := index(f.path, i)
		if item.Kind != yaml.ScalarNode || isNull(item) {
			p.add(item, at, CodeVolumeSyntax, `only the short syntax "source:target[:ro]" is supported`)
			continue
		}
		v, ok := p.parseVolume(d, item, at)
		if !ok {
			continue
		}
		if targets[v.Target] {
			p.add(item, at, CodeVolumeDuplicate, v.Target+" is bound twice", "target", v.Target)
			continue
		}
		targets[v.Target] = true
		d.svc.Volumes = append(d.svc.Volumes, v)
	}
}

// parseVolume reads "source:target[:ro]". The source is a platform data
// directory with its default, optionally followed by a clean path below it:
// ${GPUWORKS_APP_DATA:-./data}/datasets. No host path is allowed.
func (p *parser) parseVolume(d *serviceDraft, n *yaml.Node, at string) (Volume, bool) {
	item := n.Value
	parts := splitOutsideBraces(item, ':')
	if len(parts) < 2 || len(parts) > 3 {
		p.add(n, at, CodeVolumeSyntax, `write "source:target" or "source:target:ro"`)
		return Volume{}, false
	}
	segs, ok := p.template(d, n, at, parts[0], fieldVolume, false)
	if !ok {
		return Volume{}, false
	}
	bad := func(why string) (Volume, bool) {
		p.add(n, at, CodeVolumeSource, "source "+strconv.Quote(parts[0])+" "+why, "source", parts[0])
		return Volume{}, false
	}
	if len(segs) == 0 || len(segs) > 2 || (segs[0].name != VarAppData && segs[0].name != VarInstanceData) {
		return bad("must be ${" + VarAppData + ":-default} or ${" + VarInstanceData + ":-default}, optionally followed by /<path below it>")
	}
	v := Volume{Base: segs[0].name, Default: segs[0].def}
	if segs[0].hasDefault && segs[0].def == "" {
		return bad("needs a default that names a directory (plain compose binds it)")
	}
	if len(segs) == 2 {
		rest, ok := strings.CutPrefix(segs[1].text, "/")
		if segs[1].name != "" || !ok || rest == "" {
			return bad("must be ${" + VarAppData + ":-default} or ${" + VarInstanceData + ":-default}, optionally followed by /<path below it>")
		}
		if path.Clean(rest) != rest || rest == "." || rest == ".." || strings.HasPrefix(rest, "../") {
			return bad("must stay inside the data directory with a clean path")
		}
		v.Sub = rest
	}
	target, ok := p.literal(n, at, parts[1])
	if !ok {
		return Volume{}, false
	}
	if !path.IsAbs(target) || path.Clean(target) != target || target == "/" {
		p.add(n, at, CodeVolumeTarget, "target "+strconv.Quote(target)+" must be a clean absolute path below /", "target", target)
		return Volume{}, false
	}
	v.Target = target
	if len(parts) == 3 {
		if parts[2] != "ro" {
			p.add(n, at, CodeVolumeMode, "mode "+strconv.Quote(parts[2])+`: only "ro" is supported (read-write is the default)`, "mode", parts[2])
			return Volume{}, false
		}
		v.ReadOnly = true
	}
	return v, true
}

// splitOutsideBraces splits s at sep where sep is not inside ${...}, so a
// default such as ${GPUWORKS_APP_DATA:-./data} stays whole.
func splitOutsideBraces(s string, sep byte) []string {
	var out []string
	depth, start := 0, 0
	for i := 0; i < len(s); i++ {
		switch {
		case s[i] == '$' && i+1 < len(s) && s[i+1] == '$':
			i++
		case s[i] == '$' && i+1 < len(s) && s[i+1] == '{':
			depth++
			i++
		case s[i] == '}' && depth > 0:
			depth--
		case s[i] == sep && depth == 0:
			out = append(out, s[start:i])
			start = i + 1
		}
	}
	return append(out, s[start:])
}
