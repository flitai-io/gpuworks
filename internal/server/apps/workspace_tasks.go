package apps

import (
	"context"
	"slices"
	"strings"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
	"gpuworks.ai/gpuworks/internal/server/tasks"
)

// Workspace snapshots in the task center (ADR 0148, ADR 0153): a snapshot
// takes minutes, so the task center lists each workspace's last snapshot
// as a platform operation. Workspaces are few per instance (capped), and
// only the last snapshot of each is kept on its row: the list reads the
// instances, then each instance's workspaces.

// snapshotStates are what a snapshot's states are to the task center.
var snapshotStates = tasks.StateWords{
	approw.SnapshotRunning:   tasks.Word(dto.TaskPhaseRunning, "", "Saving image", "保存镜像中"),
	approw.SnapshotSucceeded: tasks.Word(dto.TaskPhaseEnded, dto.TaskOutcomeSucceeded, "Saved", "已保存"),
	approw.SnapshotFailed:    tasks.Word(dto.TaskPhaseEnded, dto.TaskOutcomeFailed, "Failed", "失败"),
}

// WorkspacePath is a workspace's place in the console: its instance's
// page, on the workspaces tab.
func WorkspacePath(instanceID, id string) string {
	return InstancePath(instanceID) + "?tab=workspaces&workspace=" + id
}

// workspaceStates are what a workspace's states are to a node's occupants.
var workspaceStates = map[string]dto.LabelText{
	proto.WorkspaceWaiting:      tasks.Label("Waiting for GPUs", "等待 GPU"),
	proto.WorkspacePending:      tasks.Label("Pending", "等待中"),
	proto.WorkspacePulling:      tasks.Label("Pulling image", "拉取镜像中"),
	proto.WorkspaceStarting:     tasks.Label("Starting", "启动中"),
	proto.WorkspaceRunning:      tasks.Label("Running", "运行中"),
	proto.WorkspaceStopping:     tasks.Label("Stopping", "停止中"),
	proto.WorkspaceStopped:      tasks.Label("Stopped", "已停止"),
	proto.WorkspaceFailed:       tasks.Label("Failed", "失败"),
	proto.WorkspaceSnapshotting: tasks.Label("Saving image", "保存镜像中"),
	proto.WorkspaceDeleting:     tasks.Label("Deleting", "删除中"),
}

// WorkspaceOccupants lists the workspaces on a node, stopped ones too
// (their files and host ports are there), with the cards each holds now.
func (s *Service) WorkspaceOccupants() tasks.OccupantSource { return workspaceOccupants{s} }

type workspaceOccupants struct{ s *Service }

func (workspaceOccupants) OccupantKind() string        { return "workspace" }
func (workspaceOccupants) Visible(c tasks.Caller) bool { return c.Admin }
func (o workspaceOccupants) NodeOccupants(_ context.Context, nodeID uint) ([]dto.NodeOccupant, error) {
	wst, err := o.s.workspaceStore()
	if err != nil {
		return nil, nil
	}
	list, err := wst.AppWorkspacesForNode(nodeID)
	if err != nil {
		return nil, err
	}
	n := &names{store: o.s.store}
	out := make([]dto.NodeOccupant, 0, len(list))
	for _, ws := range list {
		inst, _ := n.instance(ws.InstanceID)
		label, ok := workspaceStates[ws.State]
		if !ok {
			label = tasks.Label(ws.State, ws.State)
		}
		item := dto.NodeOccupant{
			Kind: "workspace", ID: ws.ID, Name: ws.Name, Link: WorkspacePath(ws.InstanceID, ws.ID),
			Parent: &dto.TaskRef{Kind: "app_instance", ID: ws.InstanceID, Name: inst.Name},
			Cards:  []int{}, Ports: []int{}, State: ws.State, StateLabel: label, StartedAt: tasks.UTC(ws.StartedAt),
		}
		for _, c := range ws.Held {
			item.Cards = append(item.Cards, c.Index)
		}
		for _, p := range ws.Ports {
			item.Ports = append(item.Ports, p.HostPort)
		}
		out = append(out, item)
	}
	return out, nil
}

// WorkspaceSnapshotTasks is the task center's provider of workspace
// snapshots.
func (s *Service) WorkspaceSnapshotTasks() tasks.Provider { return snapshotTasks{s} }

type snapshotTasks struct{ s *Service }

func (snapshotTasks) Kind() string { return "workspace_snapshot" }
func (snapshotTasks) Label() dto.LabelText {
	return tasks.Label("Workspace snapshot", "工作空间快照")
}
func (snapshotTasks) Category() string            { return dto.TaskCategorySystem }
func (snapshotTasks) Visible(c tasks.Caller) bool { return c.Admin }

func (p snapshotTasks) List(ctx context.Context, q tasks.Query) ([]tasks.Row, error) {
	wst, err := p.s.workspaceStore()
	if err != nil {
		return nil, nil
	}
	insts, err := p.s.store.ListAppInstances()
	if err != nil {
		return nil, err
	}
	active, ended := snapshotStates.Split()
	w := q.Window(p.Kind(), active, ended, snapshotStates.PhaseOf)
	var rows []tasks.Row
	for _, inst := range insts {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		list, err := wst.AppWorkspacesForInstance(inst.ID)
		if err != nil {
			return nil, err
		}
		for _, ws := range list {
			sn := ws.Snapshot
			if sn.Seq == 0 || sn.StartedAt == nil || (q.NodeID != 0 && ws.NodeID != q.NodeID) {
				continue
			}
			at := sn.StartedAt.UTC()
			isEnded := snapshotStates.PhaseOf(sn.State) == dto.TaskPhaseEnded
			switch {
			case isEnded && (!slices.Contains(w.EndedStates, sn.State) || (sn.FinishedAt != nil && sn.FinishedAt.Before(w.Since))):
				continue
			case !isEnded && !slices.Contains(w.ActiveStates, sn.State):
				continue
			case !tasks.AfterCursor(w, at, ws.ID, false):
				continue
			}
			title := inst.Name + " / " + ws.Name + " → " + sn.Name
			if q.Text != "" && !strings.Contains(strings.ToLower(title), strings.ToLower(q.Text)) {
				continue
			}
			t := dto.Task{
				Kind: p.Kind(), KindLabel: p.Label(), ID: ws.ID, Title: title,
				Link: WorkspacePath(inst.ID, ws.ID), CreatedAt: at, StartedAt: tasks.UTC(sn.StartedAt),
			}
			t.Parent = &dto.TaskRef{Kind: "app_instance", ID: inst.ID, Name: inst.Name}
			snapshotStates.Apply(&t, sn.State, sn.FinishedAt)
			if sn.State == approw.SnapshotFailed {
				t.Failure = &dto.TaskFailure{Code: sn.Code, Params: map[string]string{}, Message: sn.Message}
			}
			t.Actions = []string{dto.TaskActionOpen}
			rows = append(rows, tasks.Row{Task: t, At: at, NodeID: ws.NodeID, UserID: ws.CreatedBy})
		}
	}
	return tasks.SortRows(rows, q.Limit, false), nil
}
