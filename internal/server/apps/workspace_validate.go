package apps

import (
	"path"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"gpuworks.ai/gpuworks/internal/appspec"
	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// Checking a workspace request (ADR 0153): everything a node is told comes
// from these checks; nothing in the request reaches the container's
// options as written. There is no field for privilege, the host's network,
// PID or IPC namespace, devices or a host path: a mount is a directory of
// the instance's data, of a storage an administrator granted the app, or
// a platform model.

var (
	// workspaceNameRE is a workspace's (and a port's) name: a slug.
	workspaceNameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)
	// workspaceEnvRE is an environment variable's name.
	workspaceEnvRE = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)
	// workspaceUserRE is a container user: uid or uid:gid.
	workspaceUserRE = regexp.MustCompile(`^[0-9]{1,10}(:[0-9]{1,10})?$`)
	// workspaceImageRE is an image reference without a digest.
	workspaceImageRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/:-]{0,510}$`)
	// workspaceSSHUserRE is a user name to log in with: the POSIX portable
	// user name (letters, digits, '.', '_', '-', not starting with '-'),
	// 1-32 long as useradd takes it.
	workspaceSSHUserRE = regexp.MustCompile(`^[A-Za-z0-9._][A-Za-z0-9._-]{0,31}$`)
	// workspaceUIDRE is a name of digits only, which reads as a uid.
	workspaceUIDRE = regexp.MustCompile(`^[0-9]+$`)
	// workspaceLabelRE is a label's key.
	workspaceLabelRE = regexp.MustCompile(`^[a-z0-9]([a-z0-9._/-]{0,61}[a-z0-9])?$`)
)

// Bounds of a workspace request's strings.
const (
	workspaceDescriptionMax = 512
	workspaceArgMax         = 1024
	workspaceEnvValueMax    = 4096
	workspaceLabelValueMax  = 255
	workspacePathMax        = 512
	// MaxWorkspaceLifetimeSeconds bounds max_lifetime_seconds (30 days).
	MaxWorkspaceLifetimeSeconds = 30 * 24 * 3600
)

// forbiddenTargets are container paths a mount may not cover.
var forbiddenTargets = []string{"/proc", "/sys", "/dev", "/run/gpuworks-result"}

// DefaultWorkspaceSSHUser is the user a workspace's ssh command logs in as
// when its create request names none.
const DefaultWorkspaceSSHUser = "root"

// workspaceSSHUser is the user a create request's ssh command logs in as:
// DefaultWorkspaceSSHUser when it names none, the name when it is a POSIX
// user name that does not read as a uid (and is not "." or "..").
func workspaceSSHUser(name string) (string, error) {
	if name == "" {
		return DefaultWorkspaceSSHUser, nil
	}
	if !workspaceSSHUserRE.MatchString(name) || workspaceUIDRE.MatchString(name) || name == "." || name == ".." {
		return "", messages.NewProductError(messages.ErrorWorkspaceSSHUserInvalid,
			strconv.Quote(name)+" is not a user name to log in with over SSH", map[string]any{"ssh_user": name})
	}
	return name, nil
}

func requestInvalid(field, reason string) error {
	return messages.NewProductError(messages.ErrorWorkspaceRequestInvalid, field+" is not valid ("+reason+")",
		map[string]any{"field": field, "reason": reason})
}

func mountInvalid(target, reason string) error {
	return messages.NewProductError(messages.ErrorWorkspaceMountInvalid, "mount "+target+" cannot be made ("+reason+")",
		map[string]any{"target": target, "reason": reason})
}

func portInvalid(name, reason string) error {
	return messages.NewProductError(messages.ErrorWorkspacePortInvalid, "port "+name+" cannot be declared ("+reason+")",
		map[string]any{"name": name, "reason": reason})
}

// ValidWorkspaceName reports whether name is a workspace or port name.
func ValidWorkspaceName(name string) bool { return workspaceNameRE.MatchString(name) }

// workspaceImage is image as the workspace keeps it: a reference with a
// tag (":latest" added to one without), or WORKSPACE_IMAGE_INVALID.
func workspaceImage(image string) (string, error) {
	image = strings.TrimSpace(image)
	if !workspaceImageRE.MatchString(image) || strings.Contains(image, "//") || strings.HasSuffix(image, ":") {
		return "", messages.NewProductError(messages.ErrorWorkspaceImageInvalid, "image "+strconv.Quote(image)+" is not an image reference",
			map[string]any{"image": image})
	}
	if name := image[strings.LastIndex(image, "/")+1:]; !strings.Contains(name, ":") {
		image += ":latest"
	}
	return image, nil
}

// workspaceStrings checks a command or args list.
func workspaceStrings(field string, list []string) ([]string, error) {
	if len(list) > approw.MaxWorkspaceArgs {
		return nil, requestInvalid(field, "too_many")
	}
	for _, a := range list {
		if len(a) > workspaceArgMax || strings.ContainsRune(a, 0) {
			return nil, requestInvalid(field, "too_long")
		}
	}
	return slices.Clone(list), nil
}

// workspaceEnv checks the environment: names a variable may have, none of
// the platform's own (GPUWORKS_*), values bounded. Sorted by name.
func workspaceEnv(env map[string]string) ([]approw.WorkspaceEnv, error) {
	if len(env) > approw.MaxWorkspaceEnv {
		return nil, requestInvalid("env", "too_many")
	}
	out := make([]approw.WorkspaceEnv, 0, len(env))
	for name, value := range env {
		switch {
		case !workspaceEnvRE.MatchString(name):
			return nil, requestInvalid("env."+name, "name")
		case strings.HasPrefix(strings.ToUpper(name), "GPUWORKS_"):
			return nil, requestInvalid("env."+name, "reserved")
		case len(value) > workspaceEnvValueMax || strings.ContainsRune(value, 0):
			return nil, requestInvalid("env."+name, "too_long")
		}
		out = append(out, approw.WorkspaceEnv{Name: name, Value: value})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// workspaceLabels checks labels, sorted by key; nil for nil.
func workspaceLabels(labels map[string]string) ([]approw.WorkspaceLabel, error) {
	if labels == nil {
		return nil, nil
	}
	if len(labels) > approw.MaxWorkspaceLabels {
		return nil, requestInvalid("labels", "too_many")
	}
	out := make([]approw.WorkspaceLabel, 0, len(labels))
	for k, v := range labels {
		if !workspaceLabelRE.MatchString(k) {
			return nil, requestInvalid("labels."+k, "key")
		}
		if len(v) > workspaceLabelValueMax {
			return nil, requestInvalid("labels."+k, "too_long")
		}
		out = append(out, approw.WorkspaceLabel{Key: k, Value: v})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out, nil
}

// workspacePorts checks the declared ports.
func workspacePorts(ports []dto.AppWorkspacePortRequest) ([]approw.WorkspacePort, error) {
	if len(ports) > approw.MaxWorkspacePorts {
		return nil, portInvalid("", "limit")
	}
	out := make([]approw.WorkspacePort, 0, len(ports))
	names, numbers := map[string]bool{}, map[int]bool{}
	for _, p := range ports {
		switch {
		case !ValidWorkspaceName(p.Name):
			return nil, portInvalid(p.Name, "name")
		case p.Port < 1 || p.Port > 65535:
			return nil, portInvalid(p.Name, "port")
		case p.Protocol != approw.PortHTTP && p.Protocol != approw.PortTCP:
			return nil, portInvalid(p.Name, "protocol")
		case names[p.Name] || numbers[p.Port]:
			return nil, portInvalid(p.Name, "duplicate")
		}
		names[p.Name], numbers[p.Port] = true, true
		out = append(out, approw.WorkspacePort{Name: p.Name, Port: p.Port, Protocol: p.Protocol})
	}
	return out, nil
}

// cleanRel is a clean relative path ("" for the root itself), false when
// raw climbs out (..), is absolute, is too long or holds a NUL.
func cleanRel(raw string) (string, bool) {
	clean, reason := relPath(raw)
	return clean, reason == ""
}

// Why a path is not a clean relative one (relPath).
const (
	relAbsolute = "path_absolute"
	relOutside  = "path_outside"
	relTooLong  = "path_too_long"
	relInvalid  = "path_invalid"
)

// relPath is raw as a clean relative path ("" for the root itself), or why
// it is not one: absolute, climbing out (..), longer than workspacePathMax
// or holding a NUL.
func relPath(raw string) (string, string) {
	raw = strings.TrimSpace(raw)
	switch {
	case strings.ContainsRune(raw, 0):
		return "", relInvalid
	case len(raw) > workspacePathMax:
		return "", relTooLong
	case strings.HasPrefix(raw, "/"):
		return "", relAbsolute
	case raw == "" || raw == ".":
		return "", ""
	}
	clean := path.Clean(raw)
	if clean == ".." || strings.HasPrefix(clean, "../") {
		return "", relOutside
	}
	return clean, ""
}

// within reports whether rel is prefix or below it ("" covers all).
func within(rel, prefix string) bool {
	return prefix == "" || rel == prefix || strings.HasPrefix(rel, prefix+"/")
}

// mountTarget checks a container path a mount binds.
func mountTarget(target string) (string, error) {
	if !strings.HasPrefix(target, "/") || strings.ContainsRune(target, 0) || len(target) > workspacePathMax {
		return "", mountInvalid(target, "target")
	}
	clean := path.Clean(target)
	if clean == "/" {
		return "", mountInvalid(target, "target")
	}
	for _, f := range forbiddenTargets {
		if within(strings.TrimPrefix(clean, "/"), strings.TrimPrefix(f, "/")) {
			return "", mountInvalid(target, "target")
		}
	}
	return clean, nil
}

// mountScope is what a request's mounts may reach: whether the instance
// has data, and the storage paths the app was granted.
type mountScope struct {
	hasData bool
	grants  []approw.StorageMountGrant
}

// workspaceMounts checks the mounts against what the caller may reach. A
// model mount is read-only whatever the request says, and so is a storage
// mount under a read-only grant only; a storage mount never binds a path
// the platform keeps (workspace_mount_rules.go). Where each is readable on
// the node, and the node's model directories, are checked when the node is
// known (checkMountsOn).
func workspaceMounts(mounts []dto.AppWorkspaceMount, scope mountScope) ([]approw.WorkspaceMount, error) {
	if len(mounts) > approw.MaxWorkspaceMounts {
		return nil, mountInvalid("", "limit")
	}
	out := make([]approw.WorkspaceMount, 0, len(mounts))
	targets := map[string]bool{}
	for _, m := range mounts {
		target, err := mountTarget(m.Target)
		if err != nil {
			return nil, err
		}
		if targets[target] {
			return nil, mountInvalid(m.Target, "duplicate")
		}
		targets[target] = true
		row := approw.WorkspaceMount{Kind: m.Kind, Target: target, ReadOnly: m.ReadOnly}
		switch m.Kind {
		case approw.MountData:
			rel, ok := cleanRel(m.SourcePath)
			switch {
			case !ok:
				return nil, mountInvalid(m.Target, "path")
			case !scope.hasData:
				return nil, mountInvalid(m.Target, "storage")
			case m.StorageID != 0 || m.ModelID != 0:
				return nil, mountInvalid(m.Target, "kind")
			}
			row.SourcePath = rel
		case approw.MountModel:
			if m.ModelID == 0 || m.SourcePath != "" || m.StorageID != 0 {
				return nil, mountInvalid(m.Target, "model")
			}
			row.ModelID, row.ReadOnly = m.ModelID, true
		case approw.MountStorage:
			rel, ok := cleanRel(m.SourcePath)
			if !ok {
				return nil, mountInvalid(m.Target, "path")
			}
			if m.StorageID == 0 || m.ModelID != 0 {
				return nil, mountInvalid(m.Target, "kind")
			}
			if proto.StorageRelReserved(rel) {
				// Whatever the grant: the model directories are checked
				// where the node is known (checkMountsOn).
				return nil, mountInvalid(m.Target, mountReserved)
			}
			grant, ok := grantFor(scope.grants, m.StorageID, rel)
			if !ok {
				return nil, mountInvalid(m.Target, mountNotGranted)
			}
			if grant.ReadOnly && !m.ReadOnly {
				return nil, mountInvalid(m.Target, mountReadOnly)
			}
			row.StorageID, row.SourcePath = m.StorageID, rel
		default:
			return nil, mountInvalid(m.Target, "kind")
		}
		out = append(out, row)
	}
	return out, nil
}

// grantFor is the grant that covers rel of storage id: a writable one
// before a read-only one, so a request for writing finds the grant that
// allows it.
func grantFor(grants []approw.StorageMountGrant, id uint, rel string) (approw.StorageMountGrant, bool) {
	var found *approw.StorageMountGrant
	for i := range grants {
		g := grants[i]
		if g.StorageID != id || !within(rel, g.PathPrefix) {
			continue
		}
		if found == nil || (found.ReadOnly && !g.ReadOnly) {
			found = &grants[i]
		}
	}
	if found == nil {
		return approw.StorageMountGrant{}, false
	}
	return *found, true
}

// workspaceCards reads a card request: named indexes, or a rule. nil asks
// for none.
func workspaceCards(g *dto.AppWorkspaceGPUs) (approw.WorkspaceCards, error) {
	if g == nil {
		return approw.WorkspaceCards{}, nil
	}
	if len(g.Indexes) > 0 && g.Rule != "" {
		return approw.WorkspaceCards{}, requestInvalid("gpus", "both_forms")
	}
	seen := map[int]bool{}
	for _, i := range g.Indexes {
		if i < 0 || seen[i] {
			return approw.WorkspaceCards{}, requestInvalid("gpus.indexes", "index")
		}
		seen[i] = true
	}
	out := approw.WorkspaceCards{Indexes: slices.Clone(g.Indexes)}
	sort.Ints(out.Indexes)
	switch g.Rule {
	case "":
		if g.Count != 0 {
			return approw.WorkspaceCards{}, requestInvalid("gpus.count", "rule")
		}
	case approw.CardRuleCount:
		if g.Count < 1 || g.Count > 64 {
			return approw.WorkspaceCards{}, requestInvalid("gpus.count", "count")
		}
		out.Rule, out.RuleCount = approw.CardRuleCount, g.Count
	case approw.CardRuleAllIdle:
		if g.Count != 0 {
			return approw.WorkspaceCards{}, requestInvalid("gpus.count", "count")
		}
		out.Rule = approw.CardRuleAllIdle
	default:
		return approw.WorkspaceCards{}, requestInvalid("gpus.rule", "rule")
	}
	return out, nil
}

// workspaceShm reads shm_size ("" for the runtime's default).
func workspaceShm(raw string) (int64, error) {
	if strings.TrimSpace(raw) == "" {
		return 0, nil
	}
	n, ok := appspec.ParseShmSize(raw)
	if !ok {
		return 0, requestInvalid("shm_size", "size")
	}
	return n, nil
}

// workspaceUser checks user and working_dir.
func workspaceUser(user, workdir string) error {
	if user != "" && !workspaceUserRE.MatchString(user) {
		return requestInvalid("user", "uid")
	}
	if workdir != "" && (!strings.HasPrefix(workdir, "/") || len(workdir) > workspacePathMax || strings.ContainsRune(workdir, 0)) {
		return requestInvalid("working_dir", "path")
	}
	return nil
}
