package appspec

import (
	"path"
	"sort"
	"strconv"
	"strings"
)

// PlatformWebHost is what ${GPUWORKS_WEB_HOST} resolves to on the platform:
// containers share the node's network there, and the platform's entry
// reaches the web interface on the loopback address only.
const PlatformWebHost = "127.0.0.1"

// Values are what the platform substitutes for its variables in one run of
// a service. A variable the service uses must have a value; the rest may be
// left zero.
type Values struct {
	WebPort      int
	BasePath     string
	GatewayURL   string
	GatewayKey   string
	GatewayPort  int
	AppData      string // the node's path of ${GPUWORKS_APP_DATA}
	InstanceData string // the node's path of ${GPUWORKS_INSTANCE_DATA}
	// IdentitySecret verifies the identity header the entry adds to every
	// request to the web interface.
	IdentitySecret string
	// AppsURL and AppsToken let the service call other apps.
	AppsURL   string
	AppsToken string
	// PlatformURL and PlatformToken let the service manage its own
	// instance's job runs.
	PlatformURL   string
	PlatformToken string
	// ConsoleURL is the console's external base URL ("" when unknown).
	ConsoleURL string
	// Models are the models a job's model parameters were given, by
	// parameter name: what NAME_PATH and NAME_NAME resolve to. A parameter
	// without a model resolves them to "".
	Models map[string]ModelValue
	// Rank holds the rank variables of one rank of a multi-node run. Nil
	// leaves every reference to one at its written default (a one-node run),
	// and a service that is not a multi-node job ignores it.
	Rank *RankValues
}

func (v Values) lookup(name string) string {
	port := func(p int) string {
		if p <= 0 {
			return ""
		}
		return strconv.Itoa(p)
	}
	switch name {
	case VarWebPort:
		return port(v.WebPort)
	case VarWebHost:
		return PlatformWebHost
	case VarBasePath:
		return v.BasePath
	case VarGatewayPort:
		return port(v.GatewayPort)
	case VarGatewayURL:
		return v.GatewayURL
	case VarGatewayKey:
		return v.GatewayKey
	case VarAppData:
		return v.AppData
	case VarInstanceData:
		return v.InstanceData
	case VarIdentitySecret:
		return v.IdentitySecret
	case VarAppsURL:
		return v.AppsURL
	case VarAppsToken:
		return v.AppsToken
	case VarPlatformURL:
		return v.PlatformURL
	case VarPlatformToken:
		return v.PlatformToken
	case VarConsoleURL:
		return v.ConsoleURL
	}
	return ""
}

// ModelValue is the model one model parameter of a run was given: the path
// its directory is mounted at in the container and its name.
type ModelValue struct {
	Path string
	Name string
}

// Resolved is a service with every template substituted: what a node runs.
type Resolved struct {
	Service    string
	Image      string
	Entrypoint []string
	Command    []string
	// Environment keeps the file's order.
	Environment []EnvVar
	// Binds are the service's volumes, parents before what they contain.
	Binds []Bind
	// ShmBytes is the service's shm_size, 0 for the runtime's default.
	ShmBytes int64
}

// Bind is one data directory bound into the container.
type Bind struct {
	Source   string
	Target   string
	ReadOnly bool
}

// Resolve substitutes the platform's values and a job's parameters into the
// service named service. params holds the values a user gave; a job
// parameter that is not given takes its declared default. Each value is
// checked against its declaration (type, range, options, required), and a
// parameter the job does not declare is refused; a resident service takes
// none. Every problem is reported; Resolved is valid only when there is
// none.
func (s *Spec) Resolve(service string, v Values, params map[string]string) (Resolved, []Problem) {
	var ps problems
	svc, ok := s.Service(service)
	if !ok {
		ps.add(nil, "", CodeServiceUnknown, "the app has no service "+strconv.Quote(service), "service", service)
		return Resolved{}, ps.items
	}
	values := map[string]string{}
	for _, name := range PlatformVariables {
		values[name] = v.lookup(name)
	}
	if v.Rank != nil && svc.Job != nil && svc.Job.MultiNode() {
		for _, name := range RankVariables {
			values[name] = v.Rank.lookup(name)
		}
	}
	jobParams := resolveParams(&ps, svc, params)
	for _, name := range svc.platformVariables() {
		if values[name] == "" && !optionalPlatformValue(name) {
			ps.add(nil, "", CodePlatformValueMissing, "the service uses ${"+name+"} but no value was given for it", "variable", name)
		}
	}
	if len(ps.items) > 0 {
		return Resolved{}, ps.items
	}
	for k, val := range jobParams {
		values[k] = val
	}
	if svc.Job != nil {
		for _, mp := range svc.Job.ModelParams() {
			m := v.Models[mp.Name]
			values[ModelPathVariable(mp.Name)], values[ModelNameVariable(mp.Name)] = m.Path, m.Name
		}
	}
	lookup := func(name string) (string, bool) {
		val, ok := values[name]
		return val, ok
	}
	out := Resolved{Service: svc.Name, Image: svc.Image, ShmBytes: svc.ShmBytes}
	for _, w := range svc.Entrypoint {
		out.Entrypoint = append(out.Entrypoint, interpolate(w, lookup))
	}
	for _, w := range svc.Command {
		out.Command = append(out.Command, interpolate(w, lookup))
	}
	for _, e := range svc.Environment {
		out.Environment = append(out.Environment, EnvVar{Name: e.Name, Value: interpolate(e.Value, lookup)})
	}
	for _, vol := range svc.Volumes {
		src := values[vol.Base]
		if vol.Sub != "" {
			src = path.Join(src, vol.Sub)
		}
		out.Binds = append(out.Binds, Bind{Source: src, Target: vol.Target, ReadOnly: vol.ReadOnly})
	}
	// Each later bind lands over its place inside an earlier one.
	sort.SliceStable(out.Binds, func(i, j int) bool {
		return strings.Count(out.Binds[i].Target, "/") < strings.Count(out.Binds[j].Target, "/")
	})
	return out, nil
}

// resolveParams checks the given parameters against the job's declaration
// and returns the value of every declared parameter.
func resolveParams(ps *problems, svc *Service, given map[string]string) map[string]string {
	for _, name := range sortedKeys(given) {
		if svc.Job == nil {
			ps.add(nil, "params."+name, CodeParamUnknown, "the resident service takes no parameters ("+name+" given)", "param", name)
			continue
		}
		if _, ok := svc.Job.Param(name); !ok {
			ps.add(nil, "params."+name, CodeParamUnknown, "the job has no parameter "+name, "param", name)
		}
	}
	if svc.Job == nil {
		return nil
	}
	return resolveDeclared(ps, svc.Job.Params, given)
}

// resolveDeclared checks the given values of declared parameters (a job's,
// a page's) and returns the value of each: the given one, else its
// default, else "". A required parameter without a value and a value that
// does not fit its declaration are problems at params.<name>.
func resolveDeclared(ps *problems, params []Param, given map[string]string) map[string]string {
	out := map[string]string{}
	for _, prm := range params {
		val, ok := given[prm.Name]
		if !ok && prm.Default != nil {
			val, ok = *prm.Default, true
		}
		if !ok || val == "" {
			if prm.Required {
				ps.add(nil, "params."+prm.Name, CodeParamRequired, "parameter "+prm.Name+" is required", "param", prm.Name)
			}
			out[prm.Name] = val
			continue
		}
		switch code, _ := checkValue(prm, val); code {
		case CodeParamValue:
			ps.add(nil, "params."+prm.Name, code, strconv.Quote(val)+" is not a valid "+string(prm.Type)+" for "+prm.Name,
				"param", prm.Name, "type", string(prm.Type), "value", val)
		case CodeParamValueRange:
			ps.add(nil, "params."+prm.Name, code, prm.Name+" = "+val+" is outside "+rangeText(prm),
				"param", prm.Name, "value", val, "min", boundText(prm.Min), "max", boundText(prm.Max))
		case CodeParamValueOption:
			ps.add(nil, "params."+prm.Name, code, strconv.Quote(val)+" is not one of the options of "+prm.Name+" ("+strings.Join(prm.Options, ", ")+")",
				"param", prm.Name, "value", val)
		}
		out[prm.Name] = val
	}
	return out
}

// sortedKeys are m's keys in order.
func sortedKeys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// platformVariables are the platform variables the service's templates use.
func (svc *Service) platformVariables() []string {
	seen := map[string]bool{}
	var out []string
	note := func(t string) {
		segs, _ := lexInterpolation(t)
		for _, seg := range segs {
			if isPlatformVariable(seg.name) && !seen[seg.name] {
				seen[seg.name] = true
				out = append(out, seg.name)
			}
		}
	}
	for _, w := range svc.Entrypoint {
		note(w)
	}
	for _, w := range svc.Command {
		note(w)
	}
	for _, e := range svc.Environment {
		note(e.Value)
	}
	for _, vol := range svc.Volumes {
		if !seen[vol.Base] {
			seen[vol.Base] = true
			out = append(out, vol.Base)
		}
	}
	return out
}
