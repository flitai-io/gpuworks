package appspec

import (
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// fieldKind is where a variable reference is written.
type fieldKind int

const (
	fieldCommand fieldKind = iota
	fieldEntrypoint
	fieldEnvironment
	fieldVolume
	fieldPorts
)

// reference is one ${NAME} or ${NAME:-default} in a service.
type reference struct {
	seg   segment
	path  string
	node  *yaml.Node
	field fieldKind
	// stringForm is set for a command or entrypoint written as one string,
	// which compose splits after substituting.
	stringForm bool
}

// checkReferences checks every variable a service uses. A platform variable
// must carry a default (that is what plain compose substitutes) and the
// capability it belongs to; a resident service uses no other variable; a
// job uses only its own parameters, each at least once, with the default it
// declares.
func (p *parser) checkReferences(d *serviceDraft) {
	used := map[string]bool{}
	for _, r := range d.refs {
		name := r.seg.name
		if isRankVariable(name) {
			p.checkRankReference(d, r)
			continue
		}
		if strings.HasPrefix(name, PlatformPrefix) {
			p.checkPlatformReference(d, r)
			continue
		}
		switch {
		case !d.job:
			p.add(r.node, r.path, CodeVariableInResident,
				"${"+name+"}: the resident service takes no variables but the platform's; use a literal or a GPUWORKS_* variable",
				"variable", name, "service", d.svc.Name)
		case !d.params:
			// The job's declaration did not read; its parameters are unknown.
		default:
			prm, ok := d.svc.Job.Param(name)
			if model, derived := modelParamOf(d.svc.Job, name); !ok && derived {
				// NAME_PATH or NAME_NAME of a model parameter: the platform
				// always gives it a value, so any default is the file's own
				// choice for plain compose.
				used[model] = true
				if r.stringForm {
					p.add(r.node, r.path, CodeCommandParam,
						"${"+name+"}: write the command as a list to use a model parameter's variable", "variable", name)
				}
				continue
			}
			if !ok {
				p.add(r.node, r.path, CodeVariableUndeclared,
					"${"+name+"} is not a parameter of this job; declare it in x-gpuworks.job.params",
					"variable", name, "service", d.svc.Name)
				continue
			}
			used[name] = true
			p.checkParamReference(*prm, r)
		}
	}
	if !d.params {
		return
	}
	for _, prm := range d.svc.Job.Params {
		if !used[prm.Name] {
			at := d.paramAt[prm.Name]
			p.add(at.node, at.path, CodeParamUnreferenced,
				"parameter "+prm.Name+" is never used; reference ${"+prm.Name+"} in the environment, command or entrypoint",
				"param", prm.Name, "service", d.svc.Name)
		}
	}
}

// modelParamOf is the model parameter whose derived variable name is
// (NAME_PATH, NAME_NAME), if any.
func modelParamOf(j *Job, name string) (string, bool) {
	for _, mp := range j.ModelParams() {
		if name == ModelPathVariable(mp.Name) || name == ModelNameVariable(mp.Name) {
			return mp.Name, true
		}
	}
	return "", false
}

func (p *parser) checkParamReference(prm Param, r reference) {
	name := prm.Name
	if r.stringForm {
		p.add(r.node, r.path, CodeCommandParam,
			"${"+name+"}: write the command as a list to use a parameter; compose would split a value with blanks into several words",
			"variable", name)
	}
	switch {
	case prm.Type == ParamModel:
		// A model parameter declares no default (a model's ID is this
		// platform's own); the file's default is for plain compose only.
	case prm.Default != nil && !r.seg.hasDefault:
		p.add(r.node, r.path, CodeParamRefNoDefault,
			"${"+name+"} must carry the declared default: write ${"+name+":-"+*prm.Default+"} so plain compose runs with it",
			"param", name, "declared", *prm.Default)
	case r.seg.hasDefault && (prm.Default == nil || *prm.Default != r.seg.def):
		declared := ""
		if prm.Default != nil {
			declared = *prm.Default
		}
		p.add(r.node, r.path, CodeParamDefaultDiffers,
			"${"+name+"} defaults to "+strconv.Quote(r.seg.def)+" here but the parameter declares "+strconv.Quote(declared)+"; plain compose and the platform would run with different values",
			"param", name, "declared", declared, "written", r.seg.def)
	}
}

func (p *parser) checkPlatformReference(d *serviceDraft, r reference) {
	name := r.seg.name
	if !isPlatformVariable(name) {
		p.add(r.node, r.path, CodePlatformVariableUnknown,
			"${"+name+"} is not a platform variable ("+strings.Join(PlatformVariables, ", ")+")", "variable", name)
		return
	}
	if r.field == fieldVolume && name != VarAppData && name != VarInstanceData {
		return // the volume's source is refused as a whole
	}
	if !r.seg.hasDefault {
		p.add(r.node, r.path, CodePlatformDefaultMissing,
			"${"+name+"} needs a default, as in ${"+name+":-...}, so plain `docker compose up` runs the file", "variable", name)
	}
	if r.stringForm && strings.ContainsAny(r.seg.def, " \t\n\r'\"\\") {
		p.add(r.node, r.path, CodeCommandDefault,
			"${"+name+"}: a default with blanks, quotes or backslashes splits differently under compose; write the command as a list",
			"variable", name)
	}
	need := ""
	switch name {
	case VarAppData, VarInstanceData:
		if r.field != fieldVolume {
			p.add(r.node, r.path, CodeDataVariablePlacement,
				"${"+name+"} names a storage directory: use it only as a volume source, and the container path here", "variable", name)
		}
	case VarWebPort, VarWebHost, VarIdentitySecret:
		if d.svc.Web == nil {
			need = "web"
		}
	case VarBasePath:
		if d.svc.Web == nil || !d.svc.Web.BasePath {
			need = "web.base_path"
		}
	case VarGatewayPort, VarGatewayURL, VarGatewayKey:
		if !d.svc.Gateway {
			need = "gateway"
		}
	case VarAppsURL, VarAppsToken:
		if !d.svc.Calls {
			need = "calls"
		}
	case VarPlatformURL, VarPlatformToken:
		if len(d.svc.Platform) == 0 {
			need = "platform"
		}
	}
	if need != "" {
		p.add(r.node, r.path, CodeVariableNeedsCapability,
			"${"+name+"} needs x-gpuworks."+need+" on this service", "variable", name, "capability", need)
	}
}
