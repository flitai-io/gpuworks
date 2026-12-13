package apps

import (
	"strconv"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// What a workspace's storage mount may bind, checked when it is asked for
// and again at every start (docs/how-to/run-apps.md "Workspaces"): a path
// within one of the app's storage mount grants (written only under a
// writable one), never a path the platform keeps for itself - the storage
// root, its metadata directory (other apps' data, staging, trash) and the
// hidden names beside model directories (proto.StorageRelReserved) - nor a
// model directory or a directory that holds one: models are mounted as
// models, read-only.

// Why a storage mount is not allowed (the reason of WORKSPACE_MOUNT_INVALID
// and WORKSPACE_MOUNT_REVOKED; path_reserved is also a reason of
// APP_STORAGE_GRANT_INVALID).
const (
	mountNotGranted = "not_granted"
	mountReadOnly   = "read_only"
	mountReserved   = "path_reserved"
)

// reservedMount reports whether a storage mount of rel would bind a path
// the platform keeps (proto.StorageRelReserved), a model directory of
// modelDirs or a directory holding one.
func reservedMount(rel string, modelDirs []string) bool {
	if proto.StorageRelReserved(rel) {
		return true
	}
	for _, d := range modelDirs {
		if within(rel, d) || within(d, rel) {
			return true
		}
	}
	return false
}

// reservedPrefix reports whether a grant's prefix lies in a reserved path
// (proto.StorageRelReserved) or a model directory of modelDirs. The empty
// prefix is the storage less what is reserved; a prefix above a model
// directory grants what is beside it.
func reservedPrefix(prefix string, modelDirs []string) bool {
	if prefix == "" {
		return false
	}
	if proto.StorageRelReserved(prefix) {
		return true
	}
	for _, d := range modelDirs {
		if within(prefix, d) {
			return true
		}
	}
	return false
}

// mountRules checks storage mounts against the app's grants as they are
// now and the reserved paths, reading each storage's model directories on
// a node once.
type mountRules struct {
	wst    WorkspaceStore
	grants []approw.StorageMountGrant
	dirs   map[[2]uint][]string
}

func newMountRules(wst WorkspaceStore, grants []approw.StorageMountGrant) *mountRules {
	return &mountRules{wst: wst, grants: grants, dirs: map[[2]uint][]string{}}
}

// modelDirs are storage's model directories as node sees them.
func (r *mountRules) modelDirs(storage, node uint) ([]string, error) {
	key := [2]uint{storage, node}
	if d, ok := r.dirs[key]; ok {
		return d, nil
	}
	d, err := r.wst.AppStorageModelDirs(storage, node)
	if err != nil {
		return nil, err
	}
	r.dirs[key] = d
	return d, nil
}

// refused is the first storage mount of mounts not allowed on node now,
// and why ("" when every one is).
func (r *mountRules) refused(node uint, mounts []approw.WorkspaceMount) (approw.WorkspaceMount, string, error) {
	for _, m := range mounts {
		if m.Kind != approw.MountStorage {
			continue
		}
		dirs, err := r.modelDirs(m.StorageID, node)
		if err != nil {
			return approw.WorkspaceMount{}, "", err
		}
		if reservedMount(m.SourcePath, dirs) {
			return m, mountReserved, nil
		}
		grant, ok := grantFor(r.grants, m.StorageID, m.SourcePath)
		switch {
		case !ok:
			return m, mountNotGranted, nil
		case grant.ReadOnly && !m.ReadOnly:
			return m, mountReadOnly, nil
		}
	}
	return approw.WorkspaceMount{}, "", nil
}

// mountRevoked refuses starting a workspace whose storage mount m the
// app's grants or the reserved paths no longer allow (reason).
func mountRevoked(m approw.WorkspaceMount, reason string) *messages.ProductError {
	why := map[string]string{
		mountNotGranted: "no storage mount grant of the app covers it any more",
		mountReadOnly:   "the app's grant of it is read-only now and the mount writes",
		mountReserved:   "it binds a path the platform keeps for itself or a model directory",
	}[reason]
	return messages.NewProductError(messages.ErrorWorkspaceMountRevoked,
		"storage mount "+m.Target+" (storage "+strconv.FormatUint(uint64(m.StorageID), 10)+", path "+strconv.Quote(m.SourcePath)+
			") is no longer allowed: "+why+"; recreate the workspace without it, or have an administrator grant it again",
		map[string]any{"target": m.Target, "storage_id": m.StorageID, "path": m.SourcePath, "reason": reason})
}

// checkStartMounts refuses a start of ws (a start, a restart, a recreate
// that keeps its mounts) when a storage mount is not allowed now, with
// WORKSPACE_MOUNT_REVOKED. With record the workspace keeps the refusal as
// its failure (its state stays), so its app sees why it did not start.
func (s *Service) checkStartMounts(wst WorkspaceStore, ws approw.Workspace, record bool) error {
	if !hasStorageMount(ws.Mounts) {
		return nil
	}
	grants, err := wst.AppStorageMountGrants(ws.App)
	if err != nil {
		return err
	}
	m, reason, err := newMountRules(wst, grants).refused(ws.NodeID, ws.Mounts)
	if err != nil || reason == "" {
		return err
	}
	refusal := mountRevoked(m, reason)
	if record {
		if _, err := wst.SetAppWorkspaceState(ws.ID, ws.State, refusal.Code(), refusal.Error()); err != nil {
			s.log.Warn("record a refused start", "workspace", ws.ID, "err", err)
		}
	}
	return refusal
}

func hasStorageMount(mounts []approw.WorkspaceMount) bool {
	for _, m := range mounts {
		if m.Kind == approw.MountStorage {
			return true
		}
	}
	return false
}
