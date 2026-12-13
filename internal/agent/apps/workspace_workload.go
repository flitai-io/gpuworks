package apps

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/internal/agent/storagefiles"
	"gpuworks.ai/gpuworks/internal/proto"
)

// workload is the container of a workspace, launched from image: the
// body's command, environment, mounts and published ports on the runtime's
// bridge network (never the host's), its cards granted through the node's
// device injection, and the platform's variables. staleGrant are the
// environment keys the previous container's grant set; the ones this grant
// does not set are blanked, since an image a rebind committed carries them.
func (w *workspaceWorker) workload(spec proto.AppWorkspace, image string, driver runtime.Driver, staleGrant []string) (runtime.WorkloadSpec, error) {
	mounts, err := w.m.workspaceMounts(spec, driver)
	var failure *workspaceFailure
	if errors.As(err, &failure) {
		return runtime.WorkloadSpec{}, failure
	}
	if err != nil {
		return runtime.WorkloadSpec{}, &workspaceFailure{proto.ErrorAppMount, err.Error()}
	}
	env := proxyEnv(w.m.cfg.Network())
	if tz := w.m.cfg.Timezone(); tz != "" {
		env["TZ"] = tz
	}
	for k, v := range spec.Env {
		env[k] = v
	}
	for _, key := range []string{"NO_PROXY", "no_proxy"} {
		env[key] = withLoopback(env[key])
	}
	indexes := make([]string, 0, len(spec.GPUIndexes))
	for _, i := range spec.GPUIndexes {
		indexes = append(indexes, strconv.Itoa(i))
	}
	env[proto.EnvWorkspaceID] = spec.ID
	env[proto.EnvWorkspaceName] = spec.Name
	env[proto.EnvWorkspaceGPUIndexes] = strings.Join(indexes, ",")
	bindings := make([]runtime.PortBinding, 0, len(spec.Ports))
	for _, p := range spec.Ports {
		if p.Port < 1 || p.Port > 65535 || p.HostPort < 1 || p.HostPort > 65535 {
			return runtime.WorkloadSpec{}, &workspaceFailure{proto.ErrorWorkspaceStart, fmt.Sprintf("port %s is not a valid port pair", p.Name)}
		}
		env[proto.WorkspacePortEnv(p.Name)] = strconv.Itoa(p.HostPort)
		bindings = append(bindings, runtime.PortBinding{HostPort: p.HostPort, Port: p.Port})
	}
	labels := map[string]string{
		LabelWorkspace:           spec.ID,
		LabelWorkspaceGeneration: strconv.FormatInt(spec.Generation, 10),
		LabelWorkspaceBinding:    strconv.FormatInt(spec.Binding, 10),
		LabelWorkspaceInstance:   spec.Instance,
		LabelApp:                 spec.App,
	}
	w.m.ownerLabel(labels)
	ws := runtime.WorkloadSpec{
		Name:         WorkspaceContainerName(spec.ID),
		Image:        image,
		Env:          env,
		Mounts:       mounts,
		ShmBytes:     spec.ShmBytes,
		Labels:       labels,
		Entrypoint:   append([]string(nil), spec.Entrypoint...),
		Cmd:          append([]string(nil), spec.Command...),
		PortBindings: bindings,
		User:         spec.User,
		WorkingDir:   spec.WorkingDir,
	}
	if len(spec.GPUIndexes) > 0 {
		if w.m.cfg.GrantDevices == nil {
			return runtime.WorkloadSpec{}, &workspaceFailure{proto.ErrorWorkspaceDevices, "this agent cannot grant cards to a workspace"}
		}
		if err := w.m.cfg.GrantDevices(&ws, spec.GPUIndexes); err != nil {
			return runtime.WorkloadSpec{}, &workspaceFailure{proto.ErrorWorkspaceDevices, err.Error()}
		}
	}
	for _, key := range staleGrant {
		if _, set := ws.Env[key]; !set {
			ws.Env[key] = ""
		}
	}
	return ws, nil
}

// grantEnvKeys are the environment keys the device grant added to ws (the
// ones neither the body nor the platform set), sorted.
func grantEnvKeys(ws runtime.WorkloadSpec, spec proto.AppWorkspace) []string {
	var out []string
	for key, value := range ws.Env {
		if _, own := spec.Env[key]; own || value == "" || strings.HasPrefix(key, "GPUWORKS_") {
			continue
		}
		switch key {
		case "TZ", "NO_PROXY", "no_proxy", "HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy", "ALL_PROXY", "all_proxy":
			continue
		}
		out = append(out, key)
	}
	sort.Strings(out)
	return out
}

// workspaceMounts turns the body's mounts into bind mounts. A directory of
// the app's data (proto.AppDataRel) is resolved as an instance's are
// (created when missing, never outside the app's data); any other storage
// directory is one the administrator granted: not the storage root nor a
// path the platform keeps (proto.StorageRelReserved), it must exist, be a
// directory, and its path below the storage root must not pass through a
// symbolic link (".." is refused before), so the directory bound is the
// one the server checked against the grant. Models are bound read-only, as for job runs.
func (m *Manager) workspaceMounts(spec proto.AppWorkspace, driver runtime.Driver) ([]runtime.Mount, error) {
	var data, granted []proto.AppMount
	for _, mount := range spec.Mounts {
		if insideAppData(spec.App, mount.Rel) == nil {
			data = append(data, mount)
		} else {
			granted = append(granted, mount)
		}
	}
	out, err := m.resolveMounts(spec.App, data, driver)
	if err != nil {
		return nil, err
	}
	for _, mount := range granted {
		source, err := m.grantedDir(mount)
		if err != nil {
			return nil, err
		}
		out = append(out, runtime.Mount{Source: source, Target: mount.Target, ReadOnly: mount.ReadOnly})
	}
	if err := modelsReadable(spec); err != nil {
		return nil, err
	}
	for _, model := range spec.ModelMounts {
		out = append(out, runtime.Mount{Source: model.HostPath, Target: model.Target, ReadOnly: true})
	}
	return out, nil
}

// modelsReadable checks that every model the workspace mounts is a
// directory on this node, before a container binds it (a create, a rebind)
// or starts with it bound: a missing one fails with
// proto.ErrorWorkspaceModelUnavailable rather than a runtime's mount error.
func modelsReadable(spec proto.AppWorkspace) error {
	for _, model := range spec.ModelMounts {
		if model.HostPath == "" {
			return &workspaceFailure{proto.ErrorWorkspaceModelUnavailable, fmt.Sprintf("model %s is not readable on this node", model.Param)}
		}
		if !filepath.IsAbs(model.HostPath) || !path.IsAbs(model.Target) {
			return &workspaceFailure{proto.ErrorWorkspaceModelUnavailable, fmt.Sprintf("model %s: not an absolute path", model.Param)}
		}
		info, err := os.Stat(model.HostPath)
		if err != nil || !info.IsDir() {
			return &workspaceFailure{proto.ErrorWorkspaceModelUnavailable,
				fmt.Sprintf("model %s: %s is not a directory on this node", model.Param, model.HostPath)}
		}
	}
	return nil
}

// grantedDir resolves a granted storage directory (workspaceMounts).
func (m *Manager) grantedDir(mount proto.AppMount) (string, error) {
	if !path.IsAbs(mount.Target) || path.Clean(mount.Target) != mount.Target || mount.Target == "/" {
		return "", fmt.Errorf("mount target %q is not a clean absolute path", mount.Target)
	}
	clean, err := proto.CleanStorageRel(mount.Rel)
	if err != nil {
		return "", err
	}
	if proto.StorageRelReserved(clean) {
		// The storage root, the platform's metadata directory (other apps'
		// data among it) and the names it works in beside model
		// directories: the server never grants them, and the node does not
		// bind them whatever it is told.
		return "", fmt.Errorf("storage %d path %q is kept by the platform and is not mounted", mount.StorageID, mount.Rel)
	}
	if m.cfg.StorageRoot == nil {
		return "", errors.New("storages are not available on this agent")
	}
	root, err := m.cfg.StorageRoot(mount.StorageID)
	if err != nil {
		return "", err
	}
	if !root.Ready || strings.TrimSpace(root.Dir) == "" {
		return "", fmt.Errorf("storage %d is not ready on this node", mount.StorageID)
	}
	if !mount.ReadOnly && !root.Writable {
		return "", fmt.Errorf("storage %d is read-only on this node", mount.StorageID)
	}
	var source string
	err = m.storageDo(mount.StorageID, "apps.workspace_mount", func() error {
		var err error
		source, err = noLinkDir(root, clean)
		return err
	})
	if err != nil {
		return "", fmt.Errorf("storage %d directory %q: %w", mount.StorageID, mount.Rel, err)
	}
	return source, nil
}

// noLinkDir is rel below root, which must be an existing directory reached
// without passing through a symbolic link (the root itself may be one).
func noLinkDir(root storagefiles.Root, rel string) (string, error) {
	realRoot, err := filepath.EvalSymlinks(root.Dir)
	if err != nil {
		return "", err
	}
	cur := realRoot
	if rel != "" {
		for _, part := range strings.Split(rel, "/") {
			cur = filepath.Join(cur, part)
			info, err := os.Lstat(cur)
			if err != nil {
				return "", err
			}
			if info.Mode()&os.ModeSymlink != 0 {
				return "", fmt.Errorf("%q passes through a symbolic link", rel)
			}
		}
	}
	info, err := os.Stat(cur)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("%q is not a directory", rel)
	}
	return cur, nil
}
