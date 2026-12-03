package appspec

import (
	"math"
	"regexp"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

var paramNameRE = regexp.MustCompile(`^[A-Z][A-Z0-9_]*$`)

func (p *parser) parseJob(d *serviceDraft, f keyValue) *Job {
	kvs, ok := p.mapping(f.value, f.path)
	if !ok {
		return nil
	}
	j := &Job{GPUs: GPURequest{Min: 1, Exclusive: true}, Nodes: NodeRange{Min: 1, Max: 1}, CancelGraceSeconds: DefaultCancelGrace}
	hasTitle := false
	var nodes *keyValue
	for _, kv := range kvs {
		switch kv.key {
		case "title":
			hasTitle = true
			j.Title, _ = p.text(kv.value, kv.path)
		case "description":
			j.Description, _ = p.text(kv.value, kv.path)
		case "gpus":
			p.parseGPUs(j, kv)
		case "network":
			if v, ok := p.scalar(kv.value, kv.path); ok {
				if v != NetworkHost {
					p.add(kv.value, kv.path, CodeNetworkUnsupported, "network "+strconv.Quote(v)+" is not supported (only host)", "network", v)
				}
				j.Network = v
			}
		case "nodes":
			kv := kv
			nodes = &kv
			p.parseNodes(d, j, kv)
		case "params":
			j.Params = p.parseParams(d, kv)
		case "result_page":
			if v, ok := p.scalar(kv.value, kv.path); ok {
				j.ResultPage = v
				p.resultPages = append(p.resultPages, resultPageRef{node: kv.value, path: kv.path, job: d.svc.Name, page: v})
			}
		case "cancel_grace_seconds":
			if v, ok := p.integer(kv.value, kv.path); ok {
				if v < 1 || v > MaxCancelGrace {
					p.add(kv.value, kv.path, CodeCancelGraceRange,
						"cancel_grace_seconds must be from 1 to "+strconv.Itoa(MaxCancelGrace)+", not "+strconv.Itoa(v),
						"value", strconv.Itoa(v), "min", "1", "max", strconv.Itoa(MaxCancelGrace))
				}
				j.CancelGraceSeconds = v
			}
		case "rdma":
			j.RDMA, _ = p.boolean(kv.value, kv.path)
		default:
			p.unknownKey(kv, "title, description, gpus, network, nodes, params, result_page, cancel_grace_seconds, rdma")
		}
	}
	p.checkModelParams(d, j)
	if nodes != nil && !d.nodesBad && j.MultiNode() && j.Network == "" {
		p.add(nodes.knode, nodes.path, CodeNodesNeedHostNetwork,
			"a job that may span several nodes needs network: host, so that its ranks reach each other")
	}
	if !hasTitle {
		p.required(f.value, f.path, "title")
	}
	return j
}

func (p *parser) parseGPUs(j *Job, f keyValue) {
	kvs, ok := p.mapping(f.value, f.path)
	if !ok {
		return
	}
	for _, kv := range kvs {
		switch kv.key {
		case "min":
			if v, ok := p.integer(kv.value, kv.path); ok {
				if v < 0 {
					p.add(kv.value, kv.path, CodeGPUsMin, "min must be 0 (a CPU-only job) or more", "min", strconv.Itoa(v))
				}
				j.GPUs.Min = v
			}
		case "exclusive":
			if v, ok := p.boolean(kv.value, kv.path); ok && !v {
				p.add(kv.value, kv.path, CodeGPUsShared, "shared GPUs are not supported; a job holds its GPUs exclusively (leave exclusive out or write true)")
			}
		case "vendors":
			j.GPUs.Vendors = p.parseVendors(kv)
		case "min_memory_gib":
			if v, ok := p.integer(kv.value, kv.path); ok {
				if v < 0 {
					p.add(kv.value, kv.path, CodeGPUsMemory, "min_memory_gib must be 0 (no minimum) or more", "value", strconv.Itoa(v))
				}
				j.GPUs.MinMemoryGiB = v
			}
		default:
			p.unknownKey(kv, "min, exclusive, vendors, min_memory_gib")
		}
	}
}

var vendorNameRE = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)

// parseVendors reads gpus.vendors: accelerator vendors the job runs on,
// each named once, in their canonical lowercase spelling. Which names are
// vendors is not this package's to know (internal/accelerator is the one
// place vendors are defined): Lint checks the names against the list its
// caller gives, so each is remembered with where it is written.
func (p *parser) parseVendors(f keyValue) []string {
	items, ok := p.stringList(f.value, f.path)
	if !ok {
		return nil
	}
	if len(items) == 0 {
		p.add(f.value, f.path, CodeGPUsVendor, "vendors names no vendor; leave it out to run on every vendor's cards", "vendor", "", "reason", "empty")
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for i, v := range items {
		n, at := f.value.Content[i], index(f.path, i)
		switch {
		case !vendorNameRE.MatchString(v):
			p.add(n, at, CodeGPUsVendor, strconv.Quote(v)+" is not a vendor name (lowercase, as the platform spells vendors)", "vendor", v, "reason", "unknown")
		case seen[v]:
			p.add(n, at, CodeGPUsVendor, strconv.Quote(v)+" is listed twice", "vendor", v, "reason", "duplicate")
		default:
			out = append(out, v)
			p.vendors = append(p.vendors, vendorRef{node: n, path: at, vendor: v})
		}
		seen[v] = true
	}
	return out
}

func (p *parser) parseParams(d *serviceDraft, f keyValue) []Param {
	items, ok := p.list(f.value, f.path)
	if !ok {
		return nil
	}
	seen := map[string]bool{}
	var out []Param
	for i, item := range items {
		path := index(f.path, i)
		prm, nameNode, ok := p.parseParam(item, path, jobParamName)
		if !ok {
			continue
		}
		if seen[prm.Name] {
			p.add(nameNode, child(path, "name"), CodeParamDuplicate, "parameter "+prm.Name+" is declared twice", "param", prm.Name)
			continue
		}
		seen[prm.Name] = true
		d.paramAt[prm.Name] = position{node: item, path: path}
		out = append(out, prm)
	}
	return out
}

// checkModelParams refuses a parameter named like a variable a model
// parameter derives (NAME_PATH, NAME_NAME): the job would see two values
// under one name.
func (p *parser) checkModelParams(d *serviceDraft, j *Job) {
	for _, mp := range j.ModelParams() {
		for _, derived := range []string{ModelPathVariable(mp.Name), ModelNameVariable(mp.Name)} {
			if _, taken := j.Param(derived); !taken {
				continue
			}
			at := d.paramAt[derived]
			p.add(at.node, at.path, CodeParamModelVariable,
				"parameter "+derived+" takes the name model parameter "+mp.Name+" derives; rename it",
				"param", mp.Name, "variable", derived)
		}
	}
}

// paramNameCheck checks a parameter's name where it is declared (a job's
// environment variable, a page's query parameter), reporting what is wrong.
type paramNameCheck func(p *parser, n *yaml.Node, path, name string) bool

// jobParamName checks a job parameter's name: an environment variable the
// platform does not set itself.
func jobParamName(p *parser, n *yaml.Node, path, name string) bool {
	switch {
	case strings.HasPrefix(name, PlatformPrefix):
		p.add(n, path, CodeParamNameReserved, name+": names starting with GPUWORKS_ belong to the platform", "param", name)
	case isRankVariable(name):
		p.add(n, path, CodeParamNameRank, name+": the platform sets this name in a job that spans several nodes", "param", name)
	case !paramNameRE.MatchString(name):
		p.add(n, path, CodeParamName, strconv.Quote(name)+" must be an environment variable name matching [A-Z][A-Z0-9_]*", "param", name)
	default:
		return true
	}
	return false
}

// parseParam reads one parameter, its name checked by checkName; ok is
// false when its name is unusable, so the caller does not count it.
func (p *parser) parseParam(n *yaml.Node, path string, checkName paramNameCheck) (Param, *yaml.Node, bool) {
	kvs, ok := p.mapping(n, path)
	if !ok {
		return Param{}, nil, false
	}
	var prm Param
	fields := map[string]keyValue{}
	for _, kv := range kvs {
		switch kv.key {
		case "name", "type", "default", "title", "description", "required", "min", "max", "options":
			fields[kv.key] = kv
		default:
			p.unknownKey(kv, "name, type, default, title, description, required, min, max, options")
		}
	}
	name, hasName := fields["name"]
	if !hasName {
		p.required(n, path, "name")
		return Param{}, nil, false
	}
	var nameOK bool
	if prm.Name, nameOK = p.scalar(name.value, name.path); !nameOK {
		return Param{}, nil, false
	}
	nameOK = checkName(p, name.value, name.path, prm.Name)
	typeOK := false
	if kv, ok := fields["type"]; !ok {
		p.required(n, path, "type")
	} else if v, ok := p.scalar(kv.value, kv.path); ok {
		prm.Type = ParamType(v)
		switch prm.Type {
		case ParamString, ParamInt, ParamNumber, ParamBool, ParamEnum, ParamModel:
			typeOK = true
		default:
			p.add(kv.value, kv.path, CodeParamType, "type "+strconv.Quote(v)+" must be string, int, number, bool, enum or model", "param", prm.Name, "type", v)
		}
	}
	if kv, ok := fields["default"]; ok && prm.Type == ParamModel {
		// A model's ID is this platform's own: no file can name one.
		p.add(kv.knode, kv.path, CodeParamModelField, "a model parameter takes no default; the run form picks a model",
			"param", prm.Name, "field", "default")
		delete(fields, "default")
	}
	if kv, ok := fields["title"]; ok {
		prm.Title, _ = p.text(kv.value, kv.path)
	}
	if kv, ok := fields["description"]; ok {
		prm.Description, _ = p.text(kv.value, kv.path)
	}
	if kv, ok := fields["required"]; ok {
		prm.Required, _ = p.boolean(kv.value, kv.path)
	}
	numeric := prm.Type == ParamInt || prm.Type == ParamNumber
	for _, bound := range []struct {
		key string
		dst **float64
	}{{"min", &prm.Min}, {"max", &prm.Max}} {
		kv, ok := fields[bound.key]
		if !ok {
			continue
		}
		if typeOK && !numeric {
			p.add(kv.knode, kv.path, CodeParamRangeType, bound.key+" applies to int and number parameters only", "param", prm.Name, "type", string(prm.Type))
			continue
		}
		if v, ok := p.number(kv.value, kv.path); ok {
			*bound.dst = &v
		}
	}
	if prm.Min != nil && prm.Max != nil && *prm.Min > *prm.Max {
		p.add(fields["max"].value, fields["max"].path, CodeParamRangeInvalid, "min is above max",
			"param", prm.Name, "min", formatNumber(*prm.Min), "max", formatNumber(*prm.Max))
	}
	if kv, ok := fields["options"]; ok {
		p.parseOptions(&prm, kv, typeOK)
	} else if prm.Type == ParamEnum {
		p.add(n, child(path, "options"), CodeParamOptionsMissing, "an enum parameter needs options", "param", prm.Name)
	}
	if kv, ok := fields["default"]; ok {
		if v, ok := p.paramDefault(kv); ok {
			prm.Default = &v
			if typeOK {
				p.checkDefault(prm, kv)
			}
		}
	}
	return prm, name.value, nameOK
}

func (p *parser) parseOptions(prm *Param, kv keyValue, typeOK bool) {
	if typeOK && prm.Type != ParamEnum {
		p.add(kv.knode, kv.path, CodeParamOptionsType, "options apply to enum parameters only", "param", prm.Name, "type", string(prm.Type))
		return
	}
	opts, ok := p.stringList(kv.value, kv.path)
	if !ok {
		return
	}
	if len(opts) == 0 {
		p.add(kv.value, kv.path, CodeParamOptionsMissing, "an enum parameter needs options", "param", prm.Name)
		return
	}
	seen := map[string]bool{}
	for i, o := range opts {
		if seen[o] {
			p.add(kv.value.Content[i], index(kv.path, i), CodeParamOptionDup, "option "+strconv.Quote(o)+" appears twice", "param", prm.Name, "option", o)
		}
		seen[o] = true
	}
	prm.Options = opts
}

// paramDefault reads a default as text: whatever YAML type it was written
// as, a parameter reaches the job as an environment variable.
func (p *parser) paramDefault(kv keyValue) (string, bool) {
	return p.scalar(kv.value, kv.path)
}

func (p *parser) checkDefault(prm Param, kv keyValue) {
	switch code, _ := checkValue(prm, *prm.Default); code {
	case "":
	case CodeParamValue:
		p.add(kv.value, kv.path, CodeParamDefault, "default "+strconv.Quote(*prm.Default)+" is not a valid "+string(prm.Type),
			"param", prm.Name, "type", string(prm.Type), "value", *prm.Default)
	case CodeParamValueRange:
		p.add(kv.value, kv.path, CodeParamDefaultRange, "default "+*prm.Default+" is outside "+rangeText(prm),
			"param", prm.Name, "value", *prm.Default, "min", boundText(prm.Min), "max", boundText(prm.Max))
	case CodeParamValueOption:
		if len(prm.Options) > 0 {
			p.add(kv.value, kv.path, CodeParamDefaultOption, "default "+strconv.Quote(*prm.Default)+" is not one of the options",
				"param", prm.Name, "value", *prm.Default)
		}
	}
}

// checkValue checks a parameter value against its declaration and returns
// the Resolve code of what is wrong ("" when nothing is) and the parsed
// number for a numeric type.
func checkValue(prm Param, v string) (string, float64) {
	switch prm.Type {
	case ParamInt:
		i, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return CodeParamValue, 0
		}
		return checkRange(prm, float64(i))
	case ParamNumber:
		f, ok := parseNumber(v)
		if !ok {
			return CodeParamValue, 0
		}
		return checkRange(prm, f)
	case ParamBool:
		if v != "true" && v != "false" {
			return CodeParamValue, 0
		}
	case ParamModel:
		// A platform model's ID; whether such a model exists, and where its
		// files are, is the server's to check.
		if id, err := strconv.ParseUint(v, 10, 32); err != nil || id == 0 || strconv.FormatUint(id, 10) != v {
			return CodeParamValue, 0
		}
	case ParamEnum:
		for _, o := range prm.Options {
			if o == v {
				return "", 0
			}
		}
		return CodeParamValueOption, 0
	}
	return "", 0
}

func checkRange(prm Param, f float64) (string, float64) {
	if (prm.Min != nil && f < *prm.Min) || (prm.Max != nil && f > *prm.Max) {
		return CodeParamValueRange, f
	}
	return "", f
}

// parseNumber reads a finite decimal number.
func parseNumber(s string) (float64, bool) {
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, false
	}
	return f, true
}

func formatNumber(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }

func boundText(b *float64) string {
	if b == nil {
		return ""
	}
	return formatNumber(*b)
}

func rangeText(prm Param) string {
	lo, hi := "-inf", "+inf"
	if prm.Min != nil {
		lo = formatNumber(*prm.Min)
	}
	if prm.Max != nil {
		hi = formatNumber(*prm.Max)
	}
	return "[" + lo + ", " + hi + "]"
}
