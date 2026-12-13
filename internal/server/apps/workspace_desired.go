package apps

import (
	"errors"
	"fmt"
	"path"
	"strconv"
	"strings"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// What a node is told about its workspaces (proto.AppWorkspace), how a
// change reaches it, and the passes that move workspaces on their own: a
// wait claimed or timed out, a lifetime run out.

// workspaceKeyPrefix starts a workspace's bus key (approw.WorkspaceKey).
const workspaceKeyPrefix = "workspace:"

// lifetimePerPass bounds the workspaces one pass stops for their lifetime.
const lifetimePerPass = 100

// NodeWorkspaces is the AppWorkspaces of a node's full desired state: one
// read of the node's workspaces, each rendered. The caller sends them only
// to an agent that runs workspaces.
func (s *Service) NodeWorkspaces(nodeID uint) ([]proto.AppWorkspace, error) {
	wst, err := s.workspaceStore()
	if err != nil {
		return nil, nil
	}
	rows, err := wst.AppWorkspacesForNode(nodeID)
	if err != nil {
		return nil, err
	}
	out := make([]proto.AppWorkspace, 0, len(rows))
	for _, ws := range rows {
		if body, ok := s.desiredWorkspace(wst, ws); ok {
			out = append(out, body)
		}
	}
	return out, nil
}

// desiredWorkspace renders ws for its node; false for one no node holds
// yet (waiting for its cards before it was ever created).
func (s *Service) desiredWorkspace(wst WorkspaceStore, ws approw.Workspace) (proto.AppWorkspace, bool) {
	if ws.State == proto.WorkspaceWaiting && !ws.Created {
		return proto.AppWorkspace{}, false
	}
	out := proto.AppWorkspace{
		ID: ws.ID, Instance: ws.InstanceID, App: ws.App, Name: ws.Name, Desired: ws.Desired,
		Generation: ws.Generation, Binding: ws.Binding, Created: ws.Created, Start: ws.StartSeq,
		Image: ws.Image, Entrypoint: ws.Command, Command: ws.Args, ShmBytes: ws.ShmBytes, User: ws.User, WorkingDir: ws.WorkingDir,
	}
	if ws.State == proto.WorkspaceWaiting {
		// A created container waits stopped: it gets no cards until the
		// claim.
		out.Desired = proto.WorkspaceDesiredStopped
	}
	if len(ws.Env) > 0 {
		out.Env = make(map[string]string, len(ws.Env))
		for _, e := range ws.Env {
			out.Env[e.Name] = e.Value
		}
	}
	for _, p := range ws.Ports {
		out.Ports = append(out.Ports, proto.AppWorkspacePort{Name: p.Name, Port: p.Port, HostPort: p.HostPort})
	}
	identified := true
	for _, c := range ws.Held {
		out.GPUIndexes = append(out.GPUIndexes, c.Index)
		out.GPUIdents = append(out.GPUIdents, c.Ident)
		identified = identified && c.Ident != ""
	}
	if !identified {
		out.GPUIdents = nil
	}
	inst, err := s.store.AppInstanceByID(ws.InstanceID)
	if err != nil && out.Desired != proto.WorkspaceDesiredDeleted {
		// The instance is gone (it cannot be deleted while it has
		// workspaces); nothing is mounted, the container stays as it is.
		out.Desired = proto.WorkspaceDesiredStopped
	}
	if out.Desired == proto.WorkspaceDesiredRunning && ws.State == proto.WorkspacePending {
		// A start, also one that waited for its cards while the app's
		// grants changed: a storage mount no longer allowed fails it.
		var refused *messages.ProductError
		if err := s.checkStartMounts(wst, ws, false); errors.As(err, &refused) {
			s.failWorkspace(wst, ws.ID, refused.Code(), refused.Error())
			out.Desired = proto.WorkspaceDesiredStopped
		} else if err != nil {
			s.log.Warn("check a workspace's storage mounts", "workspace", ws.ID, "err", err)
		}
	}
	for i, m := range ws.Mounts {
		switch m.Kind {
		case approw.MountData:
			out.Mounts = append(out.Mounts, proto.AppMount{StorageID: inst.StorageID, Rel: path.Join(InstanceDataRel(ws.App, ws.InstanceID), m.SourcePath),
				Target: m.Target, ReadOnly: m.ReadOnly})
		case approw.MountStorage:
			out.Mounts = append(out.Mounts, proto.AppMount{StorageID: m.StorageID, Rel: m.SourcePath, Target: m.Target, ReadOnly: m.ReadOnly})
		case approw.MountModel:
			host := s.modelHostPath(m.ModelID, ws.NodeID)
			if host == "" && out.Desired == proto.WorkspaceDesiredRunning && ws.State == proto.WorkspacePending {
				// A start (the first one, or one of a container created
				// with the model bound) of a model that is not readable
				// there now; a running workspace is left as it is.
				s.failWorkspace(wst, ws.ID, proto.ErrorWorkspaceModelUnavailable,
					fmt.Sprintf("model %d is not readable on the workspace's node", m.ModelID))
				out.Desired = proto.WorkspaceDesiredStopped
			}
			out.ModelMounts = append(out.ModelMounts, proto.AppJobModelMount{Param: "model-" + strconv.Itoa(i), HostPath: host, Target: m.Target})
		}
	}
	if !ws.Created && s.plan != nil && out.Desired == proto.WorkspaceDesiredRunning {
		candidates, err := s.plan(ws.NodeID, ws.Image, s.store.ImageCopies(ws.Image, s.workspaceImageSources(inst, ws.Image)))
		if err != nil {
			s.failWorkspace(wst, ws.ID, proto.ErrorAppImagePull, err.Error())
			out.Desired = proto.WorkspaceDesiredStopped
		}
		out.ImagePullCandidates = candidates
	}
	if sn := ws.Snapshot; sn.State == approw.SnapshotRunning {
		out.Snapshot = &proto.AppWorkspaceSnapshot{Seq: sn.Seq, Ref: sn.Ref, MaxBytes: sn.MaxBytes, Exclude: sn.Exclude}
	}
	return out, true
}

// workspaceImageSources are the image_sources of the app version instance
// inst runs that name image (appspec.Spec.ImageSourcesFor): an app lists
// there the copies of the images it creates workspaces with, a template's
// image for one. None when the instance or its file cannot be read: the
// node then pulls the image and the catalog's copies only.
func (s *Service) workspaceImageSources(inst approw.Instance, image string) []string {
	if inst.ID == "" {
		return nil
	}
	_, spec, err := s.ofInstance(inst)
	if err != nil {
		return nil
	}
	return spec.ImageSourcesFor(image)
}

// modelHostPath is where model id's files are on node, "" when they are
// not readable there.
func (s *Service) modelHostPath(id, nodeID uint) string {
	js, err := s.jobStore()
	if err != nil {
		return ""
	}
	p, err := js.AppModelOn(id, nodeID)
	if err != nil || !p.Ready {
		return ""
	}
	return p.HostPath
}

func (s *Service) failWorkspace(wst WorkspaceStore, id, code, message string) {
	if _, err := wst.SetAppWorkspaceState(id, proto.WorkspaceFailed, code, message); err != nil {
		s.log.Warn("fail a workspace", "workspace", id, "err", err)
		return
	}
	// A failed workspace is asked to stay stopped (its cards go): its node
	// waits for a body that differs, and a start asks it to run again.
	if _, err := wst.StopAppWorkspace(id, code, message); err != nil {
		s.log.Warn("stop a failed workspace", "workspace", id, "err", err)
	}
}

// pushWorkspace sends one workspace to its node. A node offline now, or one
// whose agent runs no workspaces, gets it with its next full desired state.
func (s *Service) pushWorkspace(id string) error {
	wst, err := s.workspaceStore()
	if err != nil {
		return nil
	}
	ws, err := wst.AppWorkspaceByID(id)
	if errors.Is(err, approw.ErrNotFound) {
		s.forgetWorkspace(id)
		return nil
	}
	if err != nil {
		return err
	}
	node, err := s.store.AppNodeByID(ws.NodeID)
	if errors.Is(err, approw.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if !s.nodes.Online(node.UUID) || !hasCap(s.nodes.NodeCaps(node.UUID), proto.CapAppWorkspaces) {
		return nil
	}
	body, ok := s.desiredWorkspace(wst, ws)
	if !ok {
		return nil
	}
	return s.nodes.PushToNode(node.UUID, proto.StateUpdate{AppWorkspaces: []proto.AppWorkspace{body}})
}

// workspaceEvent acts on one workspace change: a change of what its node
// runs is sent; a deletion forgets it.
func (s *Service) workspaceEvent(key, reason string, failed map[string]bool) {
	id := strings.TrimPrefix(key, workspaceKeyPrefix)
	switch reason {
	case approw.ChangeWorkspace:
		if err := s.pushWorkspace(id); err != nil {
			s.log.Warn("send workspace to its node", "workspace", id, "err", err)
			failed[key] = true
		}
	case approw.ChangeWorkspaceDeleted:
		delete(failed, key)
		s.forgetWorkspace(id)
	}
}

// workspaceFreesCards reports whether a workspace change may have freed
// cards: its status (a stop, a failure) or its deletion.
func workspaceFreesCards(key, reason string) bool {
	return strings.HasPrefix(key, workspaceKeyPrefix) &&
		(reason == approw.ChangeWorkspaceStatus || reason == approw.ChangeWorkspaceDeleted || reason == approw.ChangeWorkspace)
}

// passWorkspaces claims for the waiting workspaces, oldest wait first (a
// wait past its deadline stops again with WORKSPACE_WAIT_TIMEOUT), deletes
// the records of workspaces lost with their node past NodeLostRetention,
// and stops the running workspaces past their max lifetime
// (WORKSPACE_LIFETIME_EXCEEDED). It runs in the job runs' wait pass, after
// the runs: the order among waiting runs and workspaces is the store's.
func (s *Service) passWorkspaces(now time.Time) {
	wst, err := s.workspaceStore()
	if err != nil {
		return
	}
	waiting, err := wst.WaitingAppWorkspaces(approw.MaxWaitingRuns)
	if err != nil {
		s.log.Warn("read waiting workspaces", "err", err)
	}
	attempts := 0
	limits := s.workspaceLimits()
	for _, ws := range waiting {
		if ws.WaitDeadline != nil && !now.Before(*ws.WaitDeadline) {
			waited := 0
			if ws.WaitSince != nil {
				waited = int(ws.WaitDeadline.Sub(*ws.WaitSince).Round(time.Second).Seconds())
			}
			if _, err := wst.StopAppWorkspace(ws.ID, proto.ErrorWorkspaceWaitTimeout,
				fmt.Sprintf("the start waited %d seconds for its cards and never got them", waited)); err != nil {
				s.log.Warn("stop a workspace whose wait ran out", "workspace", ws.ID, "err", err)
			}
			continue
		}
		if attempts >= waitClaimsPerPass {
			continue
		}
		attempts++
		_, err := wst.ClaimWaitingAppWorkspace(approw.WorkspaceStart{ID: ws.ID, Cards: ws.Cards, MaxCardsPerInstance: limits.CardsPerInstance})
		switch {
		case err == nil, errors.Is(err, approw.ErrNotWaiting), waitableClaim(err):
		default:
			s.log.Warn("claim for a waiting workspace", "workspace", ws.ID, "err", err)
		}
	}
	if ids, err := wst.DeleteLostAppWorkspaces(now.Add(-NodeLostRetention), lifetimePerPass); err != nil {
		s.log.Warn("delete the records of workspaces lost with their node", "err", err)
	} else {
		for _, id := range ids {
			s.forgetWorkspace(id)
		}
	}
	expired, err := wst.AppWorkspacesPastLifetime(now, lifetimePerPass)
	if err != nil {
		s.log.Warn("read workspaces past their lifetime", "err", err)
		return
	}
	for _, ws := range expired {
		if _, err := wst.StopAppWorkspace(ws.ID, proto.ErrorWorkspaceLifetime,
			fmt.Sprintf("the workspace ran past its max lifetime of %d seconds", ws.MaxLifetimeSeconds)); err != nil {
			s.log.Warn("stop a workspace past its lifetime", "workspace", ws.ID, "err", err)
		}
	}
}
