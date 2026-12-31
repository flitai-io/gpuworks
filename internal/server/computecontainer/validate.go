package computecontainer

import (
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"gpuworks.ai/gpuworks/internal/accelerator"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// Checking a request. But for "privileged" (mayPrivilege), a request has no field
// for the host's namespaces, devices or a host path; what a node is told comes from the
// values these checks return.

// Bounds of a request.
const (
	maxArgs   = 64
	maxEnv    = 128
	maxMounts = 32
	maxCards  = 64
	maxLabel  = 64

	maxArgBytes      = 4096
	maxEnvValueBytes = 8192
)

// Reasons of COMPUTE_CONTAINER_REQUEST_INVALID.
const (
	ReasonFormat    = "format"
	ReasonTooMany   = "too_many"
	ReasonTooLong   = "too_long"
	ReasonReserved  = "reserved"
	ReasonDuplicate = "duplicate"
	ReasonRange     = "range"
	ReasonConflict  = "conflict"
	ReasonShrinks   = "shrinks"
)

var (
	nameRE    = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	envRE     = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)
	imageRE   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/:@-]{0,510}$`)
	sshUserRE = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)
)

// DefaultSSHUser is who a compute container's ssh command logs in as.
const DefaultSSHUser = "root"

func invalid(field, reason string) error {
	return messages.NewProductError(messages.ErrorComputeContainerRequestInvalid, field+" is not valid ("+reason+")",
		map[string]any{"field": field, "reason": reason})
}

// checkName also makes the name fit to be a host name.
func checkName(field, name string) error {
	if !nameRE.MatchString(name) {
		return invalid(field, ReasonFormat)
	}
	return nil
}

// image is ref as a node pulls it, ":latest" added to one without a tag.
func image(ref string) (string, error) {
	ref = strings.TrimSpace(ref)
	// An ID names whatever a node holds, someone's saved image included.
	if !imageRE.MatchString(ref) || strings.HasPrefix(ref, "sha256:") || strings.Contains(ref, "//") || strings.HasSuffix(ref, ":") || strings.HasSuffix(ref, "/") {
		return "", invalid("image", ReasonFormat)
	}
	if last := ref[strings.LastIndex(ref, "/")+1:]; !strings.ContainsAny(last, ":@") {
		ref += ":latest"
	}
	return ref, nil
}

func arguments(field string, list []string) ([]string, error) {
	if len(list) > maxArgs {
		return nil, invalid(field, ReasonTooMany)
	}
	for _, a := range list {
		if len(a) > maxArgBytes {
			return nil, invalid(field, ReasonTooLong)
		}
		if strings.ContainsRune(a, 0) {
			return nil, invalid(field, ReasonFormat)
		}
	}
	return slices.Clone(list), nil
}

// handsOutDevices reports a variable by which a vendor's container runtime
// gives a container cards or other devices of the node: which ones it gets is
// the platform's to say.
func handsOutDevices(name string) bool {
	env, ok := accelerator.RuntimeEnvOf(name)
	return ok && env.Class != accelerator.RuntimeEnvRuntimeOption
}

// environment is sorted by name, so that the same request makes the same rows.
func environment(env map[string]string) ([]ccrow.Env, error) {
	if len(env) > maxEnv {
		return nil, invalid("env", ReasonTooMany)
	}
	out := make([]ccrow.Env, 0, len(env))
	for name, value := range env {
		switch {
		case !envRE.MatchString(name), strings.ContainsRune(value, 0):
			return nil, invalid("env."+name, ReasonFormat)
		case strings.HasPrefix(strings.ToUpper(name), "GPUWORKS_"), handsOutDevices(name):
			return nil, invalid("env."+name, ReasonReserved)
		case len(value) > maxEnvValueBytes:
			return nil, invalid("env."+name, ReasonTooLong)
		}
		out = append(out, ccrow.Env{Name: name, Value: value})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// isLabel reports whether s can name something for people only, in any
// language: it never becomes part of an address, a path or a command.
func isLabel(s string) bool {
	return utf8.ValidString(s) && strings.IndexFunc(s, func(r rune) bool { return !unicode.IsPrint(r) }) < 0
}

// Port checks one declared port. Port 22 is the SSH gateway's: declaring it
// would open the login to everyone.
func Port(p dto.ComputeContainerPortRequest) (ccrow.Port, error) {
	out := ccrow.Port{Port: p.Port, Name: strings.TrimSpace(p.Name), Protocol: p.Protocol, Visibility: p.Visibility}
	if out.Protocol == "" {
		out.Protocol = ccrow.PortHTTP
	}
	if out.Visibility == "" {
		out.Visibility = ccrow.VisibilityPublic
	}
	if out.Name == "" {
		out.Name = "port-" + strconv.Itoa(p.Port)
	}
	switch {
	case p.Port < 1 || p.Port > 65535:
		return out, invalid("ports.port", ReasonRange)
	case p.Port == 22:
		return out, invalid("ports.port", ReasonReserved)
	case utf8.RuneCountInString(out.Name) > maxLabel:
		return out, invalid("ports.name", ReasonTooLong)
	case !isLabel(out.Name):
		return out, invalid("ports.name", ReasonFormat)
	case out.Protocol != ccrow.PortHTTP && out.Protocol != ccrow.PortTCP:
		return out, invalid("ports.protocol", ReasonFormat)
	case !slices.Contains([]string{ccrow.VisibilityPublic, ccrow.VisibilityPrivate, ccrow.VisibilityPassword}, out.Visibility):
		return out, invalid("ports.visibility", ReasonFormat)
	case out.Protocol == ccrow.PortTCP && out.Visibility != ccrow.VisibilityPublic:
		// Nothing in a TCP connection says who opened it.
		return out, invalid("ports.visibility", ReasonConflict)
	case (out.Visibility == ccrow.VisibilityPassword) != (p.Password != ""):
		return out, invalid("ports.password", ReasonConflict)
	}
	var err error
	out.PasswordHash, err = passwordHash("ports.password", p.Password)
	return out, err
}

func ports(list []dto.ComputeContainerPortRequest) ([]ccrow.Port, error) {
	if len(list) > ccrow.MaxPorts {
		return nil, invalid("ports", ReasonTooMany)
	}
	out := make([]ccrow.Port, 0, len(list))
	for _, r := range list {
		p, err := Port(r)
		if err != nil {
			return nil, err
		}
		if slices.ContainsFunc(out, func(o ccrow.Port) bool { return o.Port == p.Port || o.Name == p.Name }) {
			return nil, invalid("ports", ReasonDuplicate)
		}
		out = append(out, p)
	}
	return out, nil
}

// want reads a card request; the node is resolved by the caller.
func want(g dto.ComputeContainerGPURequest) (ccrow.Want, error) {
	out := ccrow.Want{Vendor: strings.TrimSpace(g.Vendor), Model: strings.TrimSpace(g.Model), Count: g.Count, Indexes: slices.Clone(g.GPUIndexes)}
	if len(out.Indexes) > 0 {
		sort.Ints(out.Indexes)
		switch {
		case g.NodeUUID == "":
			return out, invalid("gpu.gpu_indexes", ReasonConflict)
		case out.Indexes[0] < 0:
			return out, invalid("gpu.gpu_indexes", ReasonRange)
		case len(slices.Compact(slices.Clone(out.Indexes))) != len(out.Indexes):
			return out, invalid("gpu.gpu_indexes", ReasonDuplicate)
		case out.Count != 0 && out.Count != len(out.Indexes):
			return out, invalid("gpu.count", ReasonConflict)
		}
		out.Count = len(out.Indexes)
	}
	if out.Count < 0 || out.Count > maxCards {
		return out, invalid("gpu.count", ReasonRange)
	}
	if out.Count == 0 {
		out.Vendor, out.Model = "", ""
	} else if out.Model == "" && len(out.Indexes) == 0 {
		// Cards of different models are not interchangeable: a count
		// without a model would mix them.
		return out, invalid("gpu.model", ReasonFormat)
	}
	return out, nil
}

// wantMachine is want for a whole machine, whose cards are not counted or picked.
func wantMachine(g dto.ComputeContainerGPURequest) (ccrow.Want, error) {
	out := ccrow.Want{Vendor: strings.TrimSpace(g.Vendor), Model: strings.TrimSpace(g.Model)}
	switch {
	case g.Count != 0:
		return out, invalid("gpu.count", ReasonConflict)
	case len(g.GPUIndexes) > 0:
		return out, invalid("gpu.gpu_indexes", ReasonConflict)
	}
	return out, nil
}

func mounts(list []dto.ComputeContainerMountRequest) ([]ccrow.Mount, error) {
	if len(list) > maxMounts {
		return nil, invalid("mounts", ReasonTooMany)
	}
	out := make([]ccrow.Mount, 0, len(list))
	for _, m := range list {
		if (m.Kind != ccrow.MountModel && m.Kind != ccrow.MountShared) || m.ID == 0 {
			return nil, invalid("mounts", ReasonFormat)
		}
		if slices.ContainsFunc(out, func(o ccrow.Mount) bool { return o.Kind == m.Kind && o.RefID == m.ID }) {
			return nil, invalid("mounts", ReasonDuplicate)
		}
		out = append(out, ccrow.Mount{Kind: m.Kind, RefID: m.ID})
	}
	return out, nil
}

func sshUser(name string) (string, error) {
	if name == "" {
		return DefaultSSHUser, nil
	}
	if !sshUserRE.MatchString(name) {
		return "", invalid("ssh_user", ReasonFormat)
	}
	return name, nil
}

const (
	minPassword = 8
	maxPassword = 128
)

// passwordHash is what is kept of a password that opens a container's web
// interface (proto.ComputeContainerAccess.WebPasswordHash) or a port, empty for
// none. field names it in a refusal.
func passwordHash(field, password string) (string, error) {
	switch {
	case password == "":
		return "", nil
	case len(password) < minPassword:
		return "", invalid(field, ReasonRange)
	case len(password) > maxPassword:
		return "", invalid(field, ReasonTooLong)
	}
	return auth.HashPassword(password)
}
