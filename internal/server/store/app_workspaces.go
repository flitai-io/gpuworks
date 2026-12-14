package store

import (
	"errors"
	"sort"
	"time"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
)

// Workspaces (ADR 0154, apps.WorkspaceStore): the reads. A workspace is
// read with its rows (arguments, environment, labels, mounts, ports and
// cards) by ID; lists read the workspaces through their indexes and the
// rows of all of them by ID in one read per table.

// waitingWorkspaces selects the waiting workspaces through their partial
// indexes (their WHERE is the literal state below).
const (
	workspaceWaitingState = "state = '" + proto.WorkspaceWaiting + "'"
	workspacesWaiting     = "app_workspaces INDEXED BY idx_app_workspaces_waiting"
	workspacesWaitingNode = "app_workspaces INDEXED BY idx_app_workspaces_waiting_node"
)

func workspaceFromRow(r AppWorkspace) approw.Workspace {
	return approw.Workspace{
		ID: r.ID, InstanceID: r.InstanceID, App: r.App, Name: r.Name, Description: r.Description, NodeID: r.NodeID,
		Desired: r.Desired, State: r.State, Code: r.Code, Message: r.Message,
		Generation: r.Generation, Binding: r.Binding, Created: r.Created, StartSeq: r.StartSeq,
		Image: r.Image, ShmBytes: r.ShmBytes, User: r.User, WorkingDir: r.WorkingDir, SSHUser: r.SSHUser,
		Cards:        approw.WorkspaceCards{Rule: r.GPURule, RuleCount: r.GPURuleCount},
		WaitDeadline: utcTime(r.WaitDeadline), WaitSince: utcTime(r.WaitSince),
		MaxLifetimeSeconds: r.MaxLifetimeSeconds, CreatedVia: r.CreatedVia, CreatedBy: r.CreatedBy,
		CreatedAt: r.CreatedAt.UTC(), UpdatedAt: r.UpdatedAt.UTC(), StartedAt: utcTime(r.StartedAt), StoppedAt: utcTime(r.StoppedAt),
		LastTerminalAt: utcTime(r.LastTerminalAt), LastTunnelAt: utcTime(r.LastTunnelAt), LastHTTPAt: utcTime(r.LastHTTPAt),
		Snapshot: approw.WorkspaceSnapshot{
			Seq: r.SnapshotSeq, Name: r.SnapshotName, Description: r.SnapshotDescription, Ref: r.SnapshotRef,
			MaxBytes: r.SnapshotMaxBytes, State: r.SnapshotState, Code: r.SnapshotCode, Message: r.SnapshotMessage,
			SizeBytes: r.SnapshotSizeBytes, ImageID: r.SnapshotImageID,
			StartedAt: utcTime(r.SnapshotStartedAt), FinishedAt: utcTime(r.SnapshotFinishedAt),
		},
	}
}

// fillWorkspaces reads the rows of the workspaces rows, one read per table.
func fillWorkspaces(db *gorm.DB, rows []AppWorkspace) ([]approw.Workspace, error) {
	out := make([]approw.Workspace, 0, len(rows))
	if len(rows) == 0 {
		return out, nil
	}
	ids := make([]string, 0, len(rows))
	at := make(map[string]int, len(rows))
	for i, r := range rows {
		ids = append(ids, r.ID)
		at[r.ID] = i
		out = append(out, workspaceFromRow(r))
	}
	var args []AppWorkspaceArg
	if err := db.Where("workspace_id IN ?", ids).Order("workspace_id, list, pos").Find(&args).Error; err != nil {
		return nil, err
	}
	for _, a := range args {
		w := &out[at[a.WorkspaceID]]
		switch a.List {
		case workspaceArgCommand:
			w.Command = append(w.Command, a.Value)
		case workspaceArgArgs:
			w.Args = append(w.Args, a.Value)
		case workspaceArgExclude:
			w.Snapshot.Exclude = append(w.Snapshot.Exclude, a.Value)
		}
	}
	var env []AppWorkspaceEnv
	if err := db.Where("workspace_id IN ?", ids).Order("workspace_id, name").Find(&env).Error; err != nil {
		return nil, err
	}
	for _, e := range env {
		w := &out[at[e.WorkspaceID]]
		w.Env = append(w.Env, approw.WorkspaceEnv{Name: e.Name, Value: e.Value})
	}
	var labels []AppWorkspaceLabel
	if err := db.Where("workspace_id IN ?", ids).Order("workspace_id, key").Find(&labels).Error; err != nil {
		return nil, err
	}
	for _, l := range labels {
		w := &out[at[l.WorkspaceID]]
		w.Labels = append(w.Labels, approw.WorkspaceLabel{Key: l.Key, Value: l.Value})
	}
	var mounts []AppWorkspaceMount
	if err := db.Where("workspace_id IN ?", ids).Order("workspace_id, pos").Find(&mounts).Error; err != nil {
		return nil, err
	}
	for _, m := range mounts {
		w := &out[at[m.WorkspaceID]]
		w.Mounts = append(w.Mounts, approw.WorkspaceMount{Kind: m.Kind, SourcePath: m.SourcePath, StorageID: m.StorageID,
			ModelID: m.ModelID, Target: m.Target, ReadOnly: m.ReadOnly})
	}
	var ports []AppWorkspacePort
	if err := db.Where("workspace_id IN ?", ids).Order("workspace_id, pos, name").Find(&ports).Error; err != nil {
		return nil, err
	}
	for _, p := range ports {
		w := &out[at[p.WorkspaceID]]
		w.Ports = append(w.Ports, approw.WorkspacePort{Name: p.Name, Port: p.Port, Protocol: p.Protocol, HostPort: p.HostPort, EntryPort: p.EntryPort})
	}
	var cards []AppJobRunCard
	if err := db.Where("run_id IN ? AND holder = ?", ids, approw.HolderWorkspace).Order("run_id, node_rank, gpu_index").Find(&cards).Error; err != nil {
		return nil, err
	}
	for _, c := range cards {
		w := &out[at[c.RunID]]
		switch {
		case c.NodeRank == workspaceBoundRank:
			w.LastCards = append(w.LastCards, c.GPUIndex)
		case c.Held:
			w.Held = append(w.Held, approw.JobCard{Index: c.GPUIndex, Ident: c.Ident})
		default:
			// A start waiting for named cards: the cards it asks for.
			w.Cards.Indexes = append(w.Cards.Indexes, c.GPUIndex)
		}
	}
	for i := range out {
		if w := &out[i]; w.Cards.Rule == "" && w.State != proto.WorkspaceWaiting {
			// A start that named cards holds them, and they are the ones
			// its container is bound to.
			w.Cards.Indexes = append([]int{}, w.LastCards...)
		}
	}
	return out, nil
}

// A workspace's claim rows (app_job_run_cards, holder workspace) come in two
// sets, told apart by node_rank: workspaceClaimRank rows are its claim (held
// while it runs) or, while it waits for named cards, the cards it asks for
// (not held); workspaceBoundRank rows are the cards its container was last
// bound to (never held): the cards a start prefers, and what a start's new
// cards are compared with to tell a rebind (approw.Workspace.Binding).
const (
	workspaceClaimRank = 0
	workspaceBoundRank = 1
)

func workspaceByID(db *gorm.DB, id string) (approw.Workspace, error) {
	var row AppWorkspace
	if err := db.Where("id = ?", id).First(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return approw.Workspace{}, errAppRowNotFound
		}
		return approw.Workspace{}, err
	}
	out, err := fillWorkspaces(db, []AppWorkspace{row})
	if err != nil {
		return approw.Workspace{}, err
	}
	return out[0], nil
}

// AppWorkspaceByID returns one workspace with its rows, or ErrNotFound.
func (s *Store) AppWorkspaceByID(id string) (approw.Workspace, error) {
	return workspaceByID(s.reader(), id)
}

// AppWorkspacesForInstance are an instance's workspaces, oldest first: one
// walk of idx_app_workspaces_instance_name, sorted in memory (an instance
// has at most a few dozen).
func (s *Store) AppWorkspacesForInstance(instanceID string) ([]approw.Workspace, error) {
	var rows []AppWorkspace
	if err := s.reader().Where("instance_id = ?", instanceID).Find(&rows).Error; err != nil {
		return nil, err
	}
	sort.Slice(rows, func(i, j int) bool {
		if !rows[i].CreatedAt.Equal(rows[j].CreatedAt) {
			return rows[i].CreatedAt.Before(rows[j].CreatedAt)
		}
		return rows[i].ID < rows[j].ID
	})
	return fillWorkspaces(s.reader(), rows)
}

// AppWorkspacesForNode are the workspaces placed on a node, by ID (one walk
// of idx_app_workspaces_node).
func (s *Store) AppWorkspacesForNode(nodeID uint) ([]approw.Workspace, error) {
	var rows []AppWorkspace
	if err := s.reader().Where("node_id = ?", nodeID).Order("id").Find(&rows).Error; err != nil {
		return nil, err
	}
	return fillWorkspaces(s.reader(), rows)
}

// AppWorkspaceCountForNode counts a node's workspaces.
func (s *Store) AppWorkspaceCountForNode(nodeID uint) (int, error) {
	var n int64
	err := s.reader().Model(&AppWorkspace{}).Where("node_id = ?", nodeID).Count(&n).Error
	return int(n), err
}

// WaitingAppWorkspaces are the waiting workspaces, oldest wait first, at
// most limit: one walk of the partial index idx_app_workspaces_waiting.
func (s *Store) WaitingAppWorkspaces(limit int) ([]approw.Workspace, error) {
	var rows []AppWorkspace
	if err := s.db.Table(workspacesWaiting).Where(workspaceWaitingState).Order("wait_since, id").Limit(limit).Find(&rows).Error; err != nil {
		return nil, err
	}
	return fillWorkspaces(s.db, rows)
}

// AppWorkspacesPastLifetime are the running workspaces whose last start is
// more than their max lifetime before now, at most limit: one walk of the
// partial index idx_app_workspaces_lifetime, oldest start first.
func (s *Store) AppWorkspacesPastLifetime(now time.Time, limit int) ([]approw.Workspace, error) {
	var rows []AppWorkspace
	err := s.reader().Table("app_workspaces INDEXED BY idx_app_workspaces_lifetime").
		Where("state = '" + proto.WorkspaceRunning + "' AND max_lifetime_seconds > 0 AND started_at IS NOT NULL").
		Order("started_at").Find(&rows).Error
	if err != nil {
		return nil, err
	}
	var past []AppWorkspace
	for _, r := range rows {
		if r.StartedAt.Add(time.Duration(r.MaxLifetimeSeconds) * time.Second).Before(now) {
			past = append(past, r)
			if limit > 0 && len(past) >= limit {
				break
			}
		}
	}
	return fillWorkspaces(s.reader(), past)
}

// TouchAppWorkspace records a use of workspace id through the platform
// (kind terminal, tunnel or http) at at. The caller throttles.
func (s *Store) TouchAppWorkspace(id, kind string, at time.Time) error {
	column := map[string]string{"terminal": "last_terminal_at", "tunnel": "last_tunnel_at", "http": "last_http_at"}[kind]
	if column == "" {
		return errors.New("unknown workspace activity " + kind)
	}
	return s.db.Model(&AppWorkspace{}).Where("id = ?", id).UpdateColumn(column, at.UTC()).Error
}

// AppWorkspaceByEntryPort is the workspace and its port an entry port
// serves: one read of idx_app_workspace_ports_entry, then the workspace.
func (s *Store) AppWorkspaceByEntryPort(port int) (approw.Workspace, approw.WorkspacePort, error) {
	if port <= 0 {
		return approw.Workspace{}, approw.WorkspacePort{}, errAppRowNotFound
	}
	var row AppWorkspacePort
	if err := s.reader().Where("entry_port > 0 AND entry_port = ?", port).First(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return approw.Workspace{}, approw.WorkspacePort{}, errAppRowNotFound
		}
		return approw.Workspace{}, approw.WorkspacePort{}, err
	}
	w, err := workspaceByID(s.reader(), row.WorkspaceID)
	if err != nil {
		return approw.Workspace{}, approw.WorkspacePort{}, err
	}
	return w, approw.WorkspacePort{Name: row.Name, Port: row.Port, Protocol: row.Protocol, HostPort: row.HostPort, EntryPort: row.EntryPort}, nil
}

// workspaceHostPorts are the host ports a node's workspaces hold (one read
// of idx_app_workspace_ports_host).
func workspaceHostPorts(db *gorm.DB, nodeID uint) ([]int, error) {
	var out []int
	err := db.Model(&AppWorkspacePort{}).Where("node_id = ? AND host_port > 0", nodeID).Pluck("host_port", &out).Error
	return out, err
}

// workspaceEntryPorts are the entry ports workspace ports hold (one read of
// idx_app_workspace_ports_entry).
func workspaceEntryPorts(db *gorm.DB) ([]int, error) {
	var out []int
	err := db.Model(&AppWorkspacePort{}).Where("entry_port > 0").Pluck("entry_port", &out).Error
	return out, err
}

// queuedWorkspaceCards are the cards of a node the waiting workspaces
// before order want: all of them when one of those picks by rule, else the
// ones they name (their claim rows that are not held). A workspace's place
// is when it began to wait.
func queuedWorkspaceCards(tx *gorm.DB, nodeID uint, order *runOrder) (bool, map[int]bool, error) {
	named := map[int]bool{}
	var rows []AppWorkspace
	if err := tx.Table(workspacesWaitingNode).Select("id", "wait_since", "gpu_rule").Where("node_id = ? AND "+workspaceWaitingState, nodeID).Find(&rows).Error; err != nil {
		return false, nil, err
	}
	var namedIDs []string
	for _, r := range rows {
		since := r.CreatedAt
		if r.WaitSince != nil {
			since = *r.WaitSince
		}
		if order != nil && (r.ID == order.id || !order.after(since, r.ID)) {
			continue
		}
		if r.GPURule != "" {
			return true, nil, nil
		}
		namedIDs = append(namedIDs, r.ID)
	}
	if len(namedIDs) == 0 {
		return false, named, nil
	}
	var indexes []int
	if err := tx.Model(&AppJobRunCard{}).Where("run_id IN ? AND node_id = ? AND node_rank = ? AND NOT held", namedIDs, nodeID, workspaceClaimRank).Pluck("gpu_index", &indexes).Error; err != nil {
		return false, nil, err
	}
	for _, i := range indexes {
		named[i] = true
	}
	return false, named, nil
}

// AppStorageMountGrants are the storage paths app's workspaces may mount,
// by storage and prefix.
func (s *Store) AppStorageMountGrants(app string) ([]approw.StorageMountGrant, error) {
	var rows []AppStorageMountGrant
	if err := s.reader().Where("app = ?", app).Order("storage_id, path_prefix").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]approw.StorageMountGrant, 0, len(rows))
	for _, r := range rows {
		out = append(out, approw.StorageMountGrant{StorageID: r.StorageID, PathPrefix: r.PathPrefix, ReadOnly: r.ReadOnly})
	}
	return out, nil
}

// SetAppStorageMountGrants replaces the storage paths app's workspaces may
// mount, in one transaction. Mounts already made keep their paths while
// they run; the grants are checked when a workspace is created or
// recreated, and again at every start.
func (s *Store) SetAppStorageMountGrants(app string, grants []approw.StorageMountGrant) error {
	return s.db.Transaction(func(tx *gorm.DB) error {
		return replaceAppStorageMountGrants(tx, app, grants)
	})
}

// replaceAppStorageMountGrants makes app's storage mount grants exactly
// grants (a repeated storage and path once) within tx.
func replaceAppStorageMountGrants(tx *gorm.DB, app string, grants []approw.StorageMountGrant) error {
	if err := tx.Where("app = ?", app).Delete(&AppStorageMountGrant{}).Error; err != nil {
		return err
	}
	seen := map[[2]any]bool{}
	for _, g := range grants {
		key := [2]any{g.StorageID, g.PathPrefix}
		if seen[key] {
			continue
		}
		seen[key] = true
		row := AppStorageMountGrant{App: app, StorageID: g.StorageID, PathPrefix: g.PathPrefix, ReadOnly: g.ReadOnly}
		if err := tx.Create(&row).Error; err != nil {
			return err
		}
	}
	return nil
}
