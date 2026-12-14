package apps

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// NodeLostRetention is how long a workspace whose node was deleted with
// force stays listed (failed, WORKSPACE_NODE_LOST) for its app to learn the
// outcome, unless the app deletes it first.
const NodeLostRetention = 7 * 24 * time.Hour

// RefuseNodeWithWorkspaces refuses deleting node nodeUUID while it holds
// workspaces (NODE_HAS_WORKSPACES): their files are on it. A forced delete
// skips it and reports the loss afterwards (NodeWorkspacesLost).
func (s *Service) RefuseNodeWithWorkspaces(ctx context.Context, nodeUUID string) error {
	wst, ok := s.optionalWorkspaceStore()
	if !ok {
		return nil
	}
	node, err := s.store.AppNodeByUUID(nodeUUID)
	if errors.Is(err, approw.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	rows, err := wst.AppWorkspacesForNode(node.ID)
	if err != nil || len(rows) == 0 {
		return err
	}
	return messages.NewProductError(messages.ErrorNodeHasWorkspaces,
		"node "+node.Name+" holds "+strconv.Itoa(len(rows))+" workspaces; delete them first, or delete the node with force",
		map[string]any{"node": node.Name, "count": len(rows)})
}

// NodeWorkspacesLost records what a forced delete of node nodeID (named
// node) did to its workspaces, once the node is gone: each one fails with
// WORKSPACE_NODE_LOST, holding nothing, and stays listed for its app to
// learn the outcome for NodeLostRetention (or until the app deletes it).
func (s *Service) NodeWorkspacesLost(ctx context.Context, nodeID uint, node string) error {
	wst, ok := s.optionalWorkspaceStore()
	if !ok {
		return nil
	}
	ids, err := wst.LoseNodeAppWorkspaces(nodeID, "node "+node+" was deleted with force; the workspace's container and its files went with it")
	for _, id := range ids {
		s.log.Warn("workspace lost with its node", "workspace", id, "node", node, "code", proto.ErrorWorkspaceNodeLost)
		s.forgetWorkspace(id)
	}
	return err
}

// workspaceLost reports whether a workspace's node was deleted under it.
func workspaceLost(ws approw.Workspace) bool {
	return ws.NodeID == 0 && ws.Code == proto.ErrorWorkspaceNodeLost
}

// What a workspace runs, checked, and where it may run.

// workspaceSpec is a checked request's container: everything but the
// name, the cards and the labels.
type workspaceSpec struct {
	Image      string
	Command    []string
	Args       []string
	Env        []approw.WorkspaceEnv
	Mounts     []approw.WorkspaceMount
	Ports      []approw.WorkspacePort
	ShmBytes   int64
	User       string
	WorkingDir string
}

// workspaceBody checks what a create or a recreate asks the container to be.
func workspaceBody(image string, command, args []string, env map[string]string, mounts []dto.AppWorkspaceMount,
	ports []dto.AppWorkspacePortRequest, shm, user, workdir string, scope mountScope) (workspaceSpec, error) {
	var out workspaceSpec
	var err error
	if out.Image, err = workspaceImage(image); err != nil {
		return out, err
	}
	if out.Command, err = workspaceStrings("command", command); err != nil {
		return out, err
	}
	if out.Args, err = workspaceStrings("args", args); err != nil {
		return out, err
	}
	if out.Env, err = workspaceEnv(env); err != nil {
		return out, err
	}
	if out.Mounts, err = workspaceMounts(mounts, scope); err != nil {
		return out, err
	}
	if out.Ports, err = workspacePorts(ports); err != nil {
		return out, err
	}
	if out.ShmBytes, err = workspaceShm(shm); err != nil {
		return out, err
	}
	if err = workspaceUser(user, workdir); err != nil {
		return out, err
	}
	out.User, out.WorkingDir = user, workdir
	return out, nil
}

// requestOf is a workspace as a request would give it: what a recreate
// keeps of the fields it does not give.
type requestOf struct {
	Command, Args []string
	Env           map[string]string
	Mounts        []dto.AppWorkspaceMount
	Ports         []dto.AppWorkspacePortRequest
	ShmSize       string
}

func currentRequest(ws approw.Workspace) requestOf {
	out := requestOf{Command: ws.Command, Args: ws.Args, Env: map[string]string{}}
	for _, e := range ws.Env {
		out.Env[e.Name] = e.Value
	}
	out.Mounts = mountsDTO(ws.Mounts)
	for _, p := range ws.Ports {
		out.Ports = append(out.Ports, dto.AppWorkspacePortRequest{Name: p.Name, Port: p.Port, Protocol: p.Protocol})
	}
	if ws.ShmBytes > 0 {
		out.ShmSize = strconv.FormatInt(ws.ShmBytes, 10)
	}
	return out
}

func mountsDTO(mounts []approw.WorkspaceMount) []dto.AppWorkspaceMount {
	out := make([]dto.AppWorkspaceMount, 0, len(mounts))
	for _, m := range mounts {
		out = append(out, dto.AppWorkspaceMount{Kind: m.Kind, SourcePath: m.SourcePath, StorageID: m.StorageID, ModelID: m.ModelID,
			Target: m.Target, ReadOnly: m.ReadOnly})
	}
	return out
}

// Why a node cannot hold a workspace (WORKSPACE_NODE_INELIGIBLE reason).
const (
	wsNodeMissing = "missing"
	wsNodeOffline = "offline"
	wsNodeAgent   = "agent"
	wsNodeStorage = "storage"
	wsNodeModel   = "model"
)

// workspaceNodeReason is why node cannot hold a workspace now ("" when it
// can): it must be connected and its agent run workspaces.
func (s *Service) workspaceNodeReason(node approw.Node) string {
	switch {
	case !s.nodes.Online(node.UUID):
		return wsNodeOffline
	case !hasCap(s.nodes.NodeCaps(node.UUID), proto.CapAppWorkspaces):
		return wsNodeAgent
	}
	return ""
}

// workspaceNode is the node a new workspace runs on: the one named, or the
// instance's own; it must be able to hold it now, with every mount
// readable there.
func (s *Service) workspaceNode(inst approw.Instance, nodeUUID string, mounts []approw.WorkspaceMount) (approw.Node, error) {
	var node approw.Node
	var err error
	if nodeUUID == "" {
		node, err = s.store.AppNodeByID(inst.NodeID)
	} else {
		node, err = s.store.AppNodeByUUID(nodeUUID)
	}
	if errors.Is(err, approw.ErrNotFound) {
		return approw.Node{}, workspaceNodeIneligible(nodeUUID, wsNodeMissing)
	}
	if err != nil {
		return approw.Node{}, err
	}
	if reason := s.workspaceNodeReason(node); reason != "" {
		return approw.Node{}, workspaceNodeIneligible(node.Name, reason)
	}
	if err := s.checkMountsOn(inst, node, mounts); err != nil {
		return approw.Node{}, err
	}
	return node, nil
}

// checkMountsOn refuses a node where a mount's storage is not ready or a
// model's files are not readable, and a storage mount that binds a model
// directory there or a directory holding one (WORKSPACE_MOUNT_INVALID,
// path_reserved). The instance's data is on its storage;
// a granted path on its own.
func (s *Service) checkMountsOn(inst approw.Instance, node approw.Node, mounts []approw.WorkspaceMount) error {
	ready := map[uint]bool{}
	storageReady := func(id uint) (bool, error) {
		if got, ok := ready[id]; ok {
			return got, nil
		}
		nodes, err := s.store.AppStorageNodes(id)
		if err != nil {
			return false, err
		}
		ok := slices.ContainsFunc(nodes, func(n approw.Node) bool { return n.ID == node.ID })
		ready[id] = ok
		return ok, nil
	}
	var rules *mountRules
	for _, m := range mounts {
		if m.Kind == approw.MountStorage {
			if rules == nil {
				wst, err := s.workspaceStore()
				if err != nil {
					return err
				}
				rules = newMountRules(wst, nil)
			}
			dirs, err := rules.modelDirs(m.StorageID, node.ID)
			if err != nil {
				return err
			}
			if reservedMount(m.SourcePath, dirs) {
				return mountInvalid(m.Target, mountReserved)
			}
		}
		switch m.Kind {
		case approw.MountData, approw.MountStorage:
			id := m.StorageID
			if m.Kind == approw.MountData {
				id = inst.StorageID
			}
			ok, err := storageReady(id)
			if err != nil {
				return err
			}
			if !ok {
				return workspaceNodeIneligible(node.Name, wsNodeStorage)
			}
		case approw.MountModel:
			js, err := s.jobStore()
			if err != nil {
				return err
			}
			presence, err := js.AppModelOn(m.ModelID, node.ID)
			if errors.Is(err, approw.ErrNotFound) {
				return mountInvalid(m.Target, "model")
			}
			if err != nil {
				return err
			}
			if !presence.Ready {
				return workspaceNodeIneligible(node.Name, wsNodeModel)
			}
		}
	}
	return nil
}
