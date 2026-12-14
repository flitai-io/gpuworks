package apps

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// Workspaces (ADR 0154, docs/reference/app-platform-api.md "Workspaces"):
// long-lived containers an app instance creates through the platform API,
// each pinned to one node, holding whole cards while they run. One set of
// methods serves the platform API and the console: scope is the calling
// instance's ID on the platform API (a workspace of any other instance is
// not found) and "" for an administrator in the console.

// WorkspaceLimits are the caps on workspaces: per instance, how many and
// how many cards they hold at once, and the size of a snapshot image.
type WorkspaceLimits struct {
	PerInstance      int
	CardsPerInstance int
	SnapshotMaxBytes int64
}

// DefaultWorkspaceLimits are the caps without a setting.
var DefaultWorkspaceLimits = WorkspaceLimits{
	PerInstance:      approw.DefaultMaxWorkspacesPerInstance,
	CardsPerInstance: approw.DefaultMaxWorkspaceCardsPerInstance,
	SnapshotMaxBytes: approw.DefaultSnapshotMaxBytes,
}

func (s *Service) workspaceLimits() WorkspaceLimits {
	l := DefaultWorkspaceLimits
	if s.wsLimits != nil {
		got := s.wsLimits()
		if got.PerInstance > 0 {
			l.PerInstance = got.PerInstance
		}
		if got.CardsPerInstance > 0 {
			l.CardsPerInstance = got.CardsPerInstance
		}
		if got.SnapshotMaxBytes > 0 {
			l.SnapshotMaxBytes = got.SnapshotMaxBytes
		}
	}
	return l
}

func newWorkspaceID() (string, error) {
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return "ws-" + hex.EncodeToString(b[:]), nil
}

func workspaceNotFound(id string) error {
	return messages.NewProductError(messages.ErrorWorkspaceNotFound, "no workspace "+id, map[string]any{"id": id})
}

func workspaceStateConflict(ws approw.Workspace, action string) error {
	return messages.NewProductError(messages.ErrorWorkspaceStateConflict,
		"workspace "+ws.ID+" is "+ws.State+", which does not allow "+action,
		map[string]any{"id": ws.ID, "state": ws.State, "action": action})
}

// workspace loads workspace id within scope: an instance's ID (the
// platform API) or "" (an administrator). A workspace outside the scope
// is not found.
func (s *Service) workspace(scope, id string) (WorkspaceStore, approw.Workspace, error) {
	wst, err := s.workspaceStore()
	if err != nil {
		return nil, approw.Workspace{}, err
	}
	if !proto.ValidAppWorkspaceID(id) {
		return nil, approw.Workspace{}, workspaceNotFound(id)
	}
	ws, err := wst.AppWorkspaceByID(id)
	if errors.Is(err, approw.ErrNotFound) || (err == nil && scope != "" && ws.InstanceID != scope) {
		return nil, approw.Workspace{}, workspaceNotFound(id)
	}
	if err != nil {
		return nil, approw.Workspace{}, err
	}
	return wst, ws, nil
}

// CreateWorkspace creates a workspace for instance instanceID, as the app
// asks through the platform API, for account userID (0: none known).
func (s *Service) CreateWorkspace(ctx context.Context, instanceID string, req dto.AppWorkspaceCreateRequest, userID uint) (dto.AppWorkspace, error) {
	wst, err := s.workspaceStore()
	if err != nil {
		return dto.AppWorkspace{}, err
	}
	inst, err := s.instance(instanceID)
	if err != nil {
		return dto.AppWorkspace{}, err
	}
	app, spec, err := s.ofInstance(inst)
	if err != nil {
		return dto.AppWorkspace{}, err
	}
	if !ValidWorkspaceName(req.Name) {
		return dto.AppWorkspace{}, messages.NewProductError(messages.ErrorWorkspaceNameInvalid,
			fmt.Sprintf("%q is not a workspace name", req.Name), map[string]any{"name": req.Name})
	}
	if len(req.Description) > workspaceDescriptionMax {
		return dto.AppWorkspace{}, requestInvalid("description", "too_long")
	}
	if req.MaxLifetimeSeconds < 0 || req.MaxLifetimeSeconds > MaxWorkspaceLifetimeSeconds {
		return dto.AppWorkspace{}, requestInvalid("max_lifetime_seconds", "range")
	}
	sshUser, err := workspaceSSHUser(req.SSHUser)
	if err != nil {
		return dto.AppWorkspace{}, err
	}
	grants, err := wst.AppStorageMountGrants(app.Name)
	if err != nil {
		return dto.AppWorkspace{}, err
	}
	scope := mountScope{hasData: spec.Data != nil && inst.StorageID != 0, grants: grants}
	body, err := workspaceBody(req.Image, req.Command, req.Args, req.Env, req.Mounts, req.Ports, req.ShmSize, req.User, req.WorkingDir, scope)
	if err != nil {
		return dto.AppWorkspace{}, err
	}
	labels, err := workspaceLabels(req.Labels)
	if err != nil {
		return dto.AppWorkspace{}, err
	}
	cards, err := workspaceCards(req.GPUs)
	if err != nil {
		return dto.AppWorkspace{}, err
	}
	now := time.Now().UTC()
	deadline, err := waitDeadline(req.Wait, now)
	if err != nil {
		return dto.AppWorkspace{}, err
	}
	node, err := s.workspaceNode(inst, req.NodeUUID, body.Mounts)
	if err != nil {
		return dto.AppWorkspace{}, err
	}
	id, err := newWorkspaceID()
	if err != nil {
		return dto.AppWorkspace{}, err
	}
	limits := s.workspaceLimits()
	via := approw.CreatedViaApp
	in := approw.NewWorkspace{
		Workspace: approw.Workspace{
			ID: id, InstanceID: inst.ID, App: app.Name, Name: req.Name, Description: req.Description, NodeID: node.ID,
			Desired: proto.WorkspaceDesiredRunning, State: proto.WorkspacePending,
			Image: body.Image, Command: body.Command, Args: body.Args, Env: body.Env, Labels: labels, Mounts: body.Mounts,
			Ports: body.Ports, ShmBytes: body.ShmBytes, User: body.User, WorkingDir: body.WorkingDir, SSHUser: sshUser,
			Cards: cards, WaitDeadline: deadline, MaxLifetimeSeconds: req.MaxLifetimeSeconds,
			CreatedVia: via, CreatedBy: userID, CreatedAt: now, UpdatedAt: now,
		},
		PortStart: s.ports.Start, PortEnd: s.ports.End,
		MaxPerInstance: limits.PerInstance, MaxCardsPerInstance: limits.CardsPerInstance,
	}
	if labels == nil {
		in.Labels = []approw.WorkspaceLabel{}
	}
	s.placeMu.Lock()
	ws, err := wst.CreateAppWorkspace(in)
	s.placeMu.Unlock()
	if err != nil {
		return dto.AppWorkspace{}, s.workspaceError(err, errCtx{inst: inst.Name, node: node, name: req.Name})
	}
	if err := wst.RegisterWorkspaceImage(app.Name, ws.Image, spec.ImageSourcesFor(ws.Image)); err != nil {
		s.log.Warn("register a workspace image in the catalog", "workspace", ws.ID, "image", ws.Image, "err", err)
	}
	return s.workspaceDTO(ws, &names{store: s.store}), nil
}

// Workspaces are instance instanceID's workspaces, oldest first.
func (s *Service) Workspaces(ctx context.Context, instanceID string) ([]dto.AppWorkspace, error) {
	wst, err := s.workspaceStore()
	if err != nil {
		return nil, err
	}
	if _, err := s.instance(instanceID); err != nil {
		return nil, err
	}
	rows, err := wst.AppWorkspacesForInstance(instanceID)
	if err != nil {
		return nil, err
	}
	n := &names{store: s.store}
	out := make([]dto.AppWorkspace, 0, len(rows))
	for _, ws := range rows {
		out = append(out, s.workspaceDTO(ws, n))
	}
	return out, nil
}

// Workspace is one workspace within scope.
func (s *Service) Workspace(ctx context.Context, scope, id string) (dto.AppWorkspace, error) {
	_, ws, err := s.workspace(scope, id)
	if err != nil {
		return dto.AppWorkspace{}, err
	}
	return s.workspaceDTO(ws, &names{store: s.store}), nil
}

// StopWorkspace stops a workspace: the container stops and keeps its
// writable layer, its cards go at once, its host ports stay reserved and its
// entry ports are released. Stopping a stopped one is a no-op; a waiting
// one stops waiting.
func (s *Service) StopWorkspace(ctx context.Context, scope, id string) (dto.AppWorkspace, error) {
	wst, ws, err := s.workspace(scope, id)
	if err != nil {
		return dto.AppWorkspace{}, err
	}
	switch {
	case ws.Desired == proto.WorkspaceDesiredDeleted:
		return dto.AppWorkspace{}, workspaceStateConflict(ws, "stop")
	case ws.Desired == proto.WorkspaceDesiredStopped && ws.State != proto.WorkspaceWaiting:
		return s.workspaceDTO(ws, &names{store: s.store}), nil
	}
	ws, err = wst.StopAppWorkspace(id, "", "")
	if err != nil {
		return dto.AppWorkspace{}, s.workspaceError(err, errCtx{ws: ws, action: "stop"})
	}
	return s.workspaceDTO(ws, &names{store: s.store}), nil
}

// StartWorkspace starts a workspace asked to stop (stopped, or still
// stopping: the start takes over and its node gets there) or failed; a
// storage mount the app's grants no longer allow refuses it
// (WORKSPACE_MOUNT_REVOKED, kept as its failure). It starts with
// the cards req asks for: the ones it asked for last when req names none
// (preferring the very cards it held last), none with without_gpus. Busy
// cards refuse it (WORKSPACE_CARDS_BUSY) unless it may wait. Every start
// reaches the node, even one the bus merges with the stop before it
// (proto.AppWorkspace.Start).
func (s *Service) StartWorkspace(ctx context.Context, scope, id string, req dto.AppWorkspaceStartRequest) (dto.AppWorkspace, error) {
	wst, ws, err := s.workspace(scope, id)
	if err != nil {
		return dto.AppWorkspace{}, err
	}
	if ws.Snapshot.State == approw.SnapshotRunning {
		return dto.AppWorkspace{}, snapshotRunning(id)
	}
	if (ws.Desired == proto.WorkspaceDesiredRunning && ws.State != proto.WorkspaceFailed) || ws.Desired == proto.WorkspaceDesiredDeleted ||
		workspaceLost(ws) {
		return dto.AppWorkspace{}, workspaceStateConflict(ws, "start")
	}
	cards := ws.Cards
	if req.GPUs != nil {
		if cards, err = workspaceCards(req.GPUs); err != nil {
			return dto.AppWorkspace{}, err
		}
	}
	if req.WithoutGPUs {
		if req.GPUs != nil {
			return dto.AppWorkspace{}, requestInvalid("gpus", "without_gpus")
		}
		cards = approw.WorkspaceCards{}
	}
	deadline, err := waitDeadline(req.Wait, time.Now())
	if err != nil {
		return dto.AppWorkspace{}, err
	}
	node, err := s.store.AppNodeByID(ws.NodeID)
	if err != nil {
		return dto.AppWorkspace{}, err
	}
	if reason := s.workspaceNodeReason(node); reason != "" {
		return dto.AppWorkspace{}, workspaceNodeIneligible(node.Name, reason)
	}
	if err := s.checkStartMounts(wst, ws, true); err != nil {
		return dto.AppWorkspace{}, err
	}
	ws, err = wst.StartAppWorkspace(approw.WorkspaceStart{ID: id, Cards: cards, WaitDeadline: deadline,
		MaxCardsPerInstance: s.workspaceLimits().CardsPerInstance})
	if err != nil {
		return dto.AppWorkspace{}, s.workspaceError(err, errCtx{node: node, ws: ws, action: "start"})
	}
	return s.workspaceDTO(ws, &names{store: s.store}), nil
}

// RestartWorkspace stops a running workspace and starts it again on the
// cards it holds: the container restarts, its files stay.
func (s *Service) RestartWorkspace(ctx context.Context, scope, id string) (dto.AppWorkspace, error) {
	wst, ws, err := s.workspace(scope, id)
	if err != nil {
		return dto.AppWorkspace{}, err
	}
	if ws.Desired != proto.WorkspaceDesiredRunning || ws.State != proto.WorkspaceRunning {
		return dto.AppWorkspace{}, workspaceStateConflict(ws, "restart")
	}
	// A restart is a start: a mount no longer allowed refuses it, and the
	// workspace runs on as it is.
	if err := s.checkStartMounts(wst, ws, false); err != nil {
		return dto.AppWorkspace{}, err
	}
	held := make([]int, 0, len(ws.Held))
	for _, c := range ws.Held {
		held = append(held, c.Index)
	}
	sort.Ints(held)
	if _, err := wst.StopAppWorkspace(id, "", ""); err != nil {
		return dto.AppWorkspace{}, s.workspaceError(err, errCtx{ws: ws, action: "restart"})
	}
	// The same cards: they were released a moment ago in the stop's
	// transaction, and a claim in between takes them from it only by
	// winning the same race any start would.
	ws, err = wst.StartAppWorkspace(approw.WorkspaceStart{ID: id, Cards: approw.WorkspaceCards{Indexes: held},
		MaxCardsPerInstance: s.workspaceLimits().CardsPerInstance})
	if err != nil {
		return dto.AppWorkspace{}, s.workspaceError(err, errCtx{ws: ws, action: "restart"})
	}
	return s.workspaceDTO(ws, &names{store: s.store}), nil
}

// DeleteWorkspace removes a workspace: its node removes the container and
// its writable layer (data on mounts stays), its cards and ports go. A
// workspace whose node no longer exists goes at once.
func (s *Service) DeleteWorkspace(ctx context.Context, scope, id string) error {
	wst, ws, err := s.workspace(scope, id)
	if err != nil {
		return err
	}
	_, nodeErr := s.store.AppNodeByID(ws.NodeID)
	immediately := errors.Is(nodeErr, approw.ErrNotFound)
	if _, err := wst.DeleteAppWorkspace(id, immediately); err != nil {
		return s.workspaceError(err, errCtx{ws: ws, action: "delete"})
	}
	if immediately {
		s.forgetWorkspace(id)
	}
	return nil
}

// PatchWorkspace changes what needs no new container: the description and
// the labels.
func (s *Service) PatchWorkspace(ctx context.Context, scope, id string, req dto.AppWorkspacePatchRequest) (dto.AppWorkspace, error) {
	wst, _, err := s.workspace(scope, id)
	if err != nil {
		return dto.AppWorkspace{}, err
	}
	if req.Description != nil && len(*req.Description) > workspaceDescriptionMax {
		return dto.AppWorkspace{}, requestInvalid("description", "too_long")
	}
	labels, err := workspaceLabels(req.Labels)
	if err != nil {
		return dto.AppWorkspace{}, err
	}
	ws, err := wst.UpdateAppWorkspaceMeta(id, req.Description, labels)
	if err != nil {
		return dto.AppWorkspace{}, s.workspaceError(err, errCtx{action: "patch"})
	}
	return s.workspaceDTO(ws, &names{store: s.store}), nil
}

// RecreateWorkspace replaces what needs a new container of a workspace
// asked to stop (stopped, or still stopping: its node discards the old
// container once it has stopped it) or failed; the old container and its
// writable layer are discarded, which the request must acknowledge
// (discard_changes).
func (s *Service) RecreateWorkspace(ctx context.Context, scope, id string, req dto.AppWorkspaceRecreateRequest) (dto.AppWorkspace, error) {
	wst, ws, err := s.workspace(scope, id)
	if err != nil {
		return dto.AppWorkspace{}, err
	}
	if !req.DiscardChanges {
		return dto.AppWorkspace{}, messages.NewProductError(messages.ErrorWorkspaceDiscardRequired,
			"a recreate discards every file written outside the mounts; say discard_changes: true", map[string]any{"id": id})
	}
	if ws.Snapshot.State == approw.SnapshotRunning {
		return dto.AppWorkspace{}, snapshotRunning(id)
	}
	if (ws.Desired != proto.WorkspaceDesiredStopped && ws.State != proto.WorkspaceFailed) || ws.Desired == proto.WorkspaceDesiredDeleted ||
		workspaceLost(ws) {
		return dto.AppWorkspace{}, workspaceStateConflict(ws, "recreate")
	}
	inst, err := s.instance(ws.InstanceID)
	if err != nil {
		return dto.AppWorkspace{}, err
	}
	app, spec, err := s.ofInstance(inst)
	if err != nil {
		return dto.AppWorkspace{}, err
	}
	if req.Mounts == nil {
		// The mounts it keeps are checked as a start checks them.
		if err := s.checkStartMounts(wst, ws, true); err != nil {
			return dto.AppWorkspace{}, err
		}
	}
	grants, err := wst.AppStorageMountGrants(app.Name)
	if err != nil {
		return dto.AppWorkspace{}, err
	}
	cur := currentRequest(ws)
	pick := func(given *string, current string) string {
		if given != nil {
			return *given
		}
		return current
	}
	image, shm, user, workdir := pick(req.Image, ws.Image), pick(req.ShmSize, cur.ShmSize), pick(req.User, ws.User), pick(req.WorkingDir, ws.WorkingDir)
	command, args, env, mounts, ports := cur.Command, cur.Args, cur.Env, cur.Mounts, cur.Ports
	if req.Command != nil {
		command = req.Command
	}
	if req.Args != nil {
		args = req.Args
	}
	if req.Env != nil {
		env = req.Env
	}
	if req.Mounts != nil {
		mounts = req.Mounts
	}
	if req.Ports != nil {
		ports = req.Ports
	}
	scope2 := mountScope{hasData: spec.Data != nil && inst.StorageID != 0, grants: grants}
	body, err := workspaceBody(image, command, args, env, mounts, ports, shm, user, workdir, scope2)
	if err != nil {
		return dto.AppWorkspace{}, err
	}
	node, err := s.store.AppNodeByID(ws.NodeID)
	if err != nil {
		return dto.AppWorkspace{}, err
	}
	if err := s.checkMountsOn(inst, node, body.Mounts); err != nil {
		return dto.AppWorkspace{}, err
	}
	s.placeMu.Lock()
	ws, err = wst.RecreateAppWorkspace(approw.WorkspaceRecreate{ID: id, Image: body.Image, Command: body.Command, Args: body.Args,
		Env: body.Env, Mounts: body.Mounts, Ports: body.Ports, ShmBytes: body.ShmBytes, User: body.User, WorkingDir: body.WorkingDir,
		PortStart: s.ports.Start, PortEnd: s.ports.End})
	s.placeMu.Unlock()
	if err != nil {
		return dto.AppWorkspace{}, s.workspaceError(err, errCtx{inst: inst.Name, node: node, ws: ws, action: "recreate"})
	}
	if err := wst.RegisterWorkspaceImage(app.Name, ws.Image, spec.ImageSourcesFor(ws.Image)); err != nil {
		s.log.Warn("register a workspace image in the catalog", "workspace", ws.ID, "image", ws.Image, "err", err)
	}
	return s.workspaceDTO(ws, &names{store: s.store}), nil
}

// SnapshotWorkspace asks the workspace's node to commit its container to
// an image (a running or stopped one); the outcome comes later in the
// workspace's snapshot.
func (s *Service) SnapshotWorkspace(ctx context.Context, scope, id string, req dto.AppWorkspaceSnapshotRequest) (dto.AppWorkspace, error) {
	wst, ws, err := s.workspace(scope, id)
	if err != nil {
		return dto.AppWorkspace{}, err
	}
	if !ValidWorkspaceName(req.Name) {
		return dto.AppWorkspace{}, requestInvalid("name", "name")
	}
	if len(req.Description) > workspaceDescriptionMax {
		return dto.AppWorkspace{}, requestInvalid("description", "too_long")
	}
	if len(req.Exclude) > approw.MaxSnapshotExcludes {
		return dto.AppWorkspace{}, requestInvalid("exclude", "too_many")
	}
	exclude := make([]string, 0, len(req.Exclude))
	for _, p := range req.Exclude {
		clean, err := mountTarget(p)
		if err != nil {
			return dto.AppWorkspace{}, requestInvalid("exclude", "path")
		}
		exclude = append(exclude, clean)
	}
	if ws.Snapshot.State == approw.SnapshotRunning {
		return dto.AppWorkspace{}, snapshotRunning(id)
	}
	if ws.Desired == proto.WorkspaceDesiredDeleted || !ws.Created ||
		(ws.State != proto.WorkspaceRunning && ws.State != proto.WorkspaceStopped) {
		return dto.AppWorkspace{}, workspaceStateConflict(ws, "snapshot")
	}
	node, err := s.store.AppNodeByID(ws.NodeID)
	if err != nil {
		return dto.AppWorkspace{}, err
	}
	if !s.nodes.Online(node.UUID) {
		return dto.AppWorkspace{}, workspaceNodeOffline(ws.ID, node.Name)
	}
	if !hasCap(s.nodes.NodeCaps(node.UUID), proto.CapAppWorkspaceSnapshots) {
		return dto.AppWorkspace{}, messages.NewProductError(proto.ErrorWorkspaceSnapshotUnsupported,
			"the runtime of node "+node.Name+" cannot commit a container to an image", map[string]any{"node": node.Name})
	}
	seq := ws.Snapshot.Seq + 1
	now := time.Now().UTC()
	snap := approw.WorkspaceSnapshot{Seq: seq, Name: req.Name, Description: req.Description, Ref: proto.WorkspaceSnapshotRef(id, seq),
		Exclude: exclude, MaxBytes: s.workspaceLimits().SnapshotMaxBytes, State: approw.SnapshotRunning, StartedAt: &now}
	ws, err = wst.RequestAppWorkspaceSnapshot(id, snap)
	if err != nil {
		if errors.Is(err, approw.ErrWorkspaceState) {
			return dto.AppWorkspace{}, messages.NewProductError(messages.ErrorWorkspaceSnapshotRunning,
				"a snapshot of workspace "+id+" is still being taken", map[string]any{"id": id})
		}
		return dto.AppWorkspace{}, s.workspaceError(err, errCtx{node: node, ws: ws, action: "snapshot"})
	}
	return s.workspaceDTO(ws, &names{store: s.store}), nil
}

// WorkspaceNode is the node of a workspace within scope, for its logs.
func (s *Service) WorkspaceNode(ctx context.Context, scope, id string) (string, error) {
	_, ws, err := s.workspace(scope, id)
	if err != nil {
		return "", err
	}
	node, err := s.store.AppNodeByID(ws.NodeID)
	if err != nil {
		return "", err
	}
	return node.UUID, nil
}

func snapshotRunning(id string) error {
	return messages.NewProductError(messages.ErrorWorkspaceSnapshotRunning,
		"a snapshot of workspace "+id+" is still being taken", map[string]any{"id": id})
}

func workspaceNodeOffline(id, node string) error {
	return messages.NewProductError(messages.ErrorWorkspaceNodeOffline, "node "+node+" of workspace "+id+" is not connected",
		map[string]any{"id": id, "node": node})
}

func workspaceNodeIneligible(node, reason string) error {
	return messages.NewProductError(messages.ErrorWorkspaceNodeIneligible, "node "+node+" cannot hold the workspace ("+reason+")",
		map[string]any{"node": node, "reason": reason})
}

// errCtx is what a refusal names: the instance, the node, the workspace
// and the action asked for, and the name a create asked for.
type errCtx struct {
	inst   string
	node   approw.Node
	ws     approw.Workspace
	action string
	name   string
}

// workspaceError answers a store refusal as a product error.
func (s *Service) workspaceError(err error, c errCtx) error {
	instName, node := c.inst, c.node
	var busy *approw.CardClaimError
	var short *approw.CardsShortError
	var limit *approw.WaitLimitError
	l := s.workspaceLimits()
	switch {
	case errors.As(err, &busy):
		return messages.NewProductError(messages.ErrorWorkspaceCardsBusy,
			fmt.Sprintf("card %d of node %s is not free (%s)", busy.Index, node.Name, busy.Reason),
			map[string]any{"node": node.Name, "gpu_index": busy.Index, "reason": busy.Reason})
	case errors.As(err, &short):
		return messages.NewProductError(messages.ErrorWorkspaceCardsBusy,
			fmt.Sprintf("node %s has %d free cards; %d are asked for", node.Name, short.Idle, short.Want),
			map[string]any{"node": node.Name, "reason": "short", "want": short.Want, "idle": short.Idle})
	case errors.As(err, &limit):
		return messages.NewProductError(messages.ErrorAppJobWaitLimit,
			fmt.Sprintf("%d starts already wait for cards (%s)", limit.Limit, limit.Scope),
			map[string]any{"scope": limit.Scope, "limit": limit.Limit})
	case errors.Is(err, approw.ErrWorkspaceNameTaken):
		return messages.NewProductError(messages.ErrorWorkspaceNameTaken, "the instance already has a workspace named "+c.name,
			map[string]any{"name": c.name})
	case errors.Is(err, approw.ErrWorkspaceLimit):
		return messages.NewProductError(messages.ErrorWorkspaceLimit,
			fmt.Sprintf("instance %s already has %d workspaces", instName, l.PerInstance), map[string]any{"name": instName, "limit": l.PerInstance})
	case errors.Is(err, approw.ErrWorkspaceCardLimit):
		return messages.NewProductError(messages.ErrorWorkspaceCardLimit,
			fmt.Sprintf("the instance's workspaces would hold more than %d cards", l.CardsPerInstance),
			map[string]any{"name": instName, "limit": l.CardsPerInstance})
	case errors.Is(err, approw.ErrWorkspacePortsExhausted):
		return messages.NewProductError(messages.ErrorWorkspacePortsExhausted,
			fmt.Sprintf("node %s has no free host port in %d-%d", node.Name, s.ports.Start, s.ports.End),
			map[string]any{"node": node.Name, "start": s.ports.Start, "end": s.ports.End})
	case errors.Is(err, approw.ErrWorkspaceState):
		return workspaceStateConflict(c.ws, c.action)
	case errors.Is(err, approw.ErrNotFound):
		return workspaceNotFound(c.ws.ID)
	}
	return err
}
