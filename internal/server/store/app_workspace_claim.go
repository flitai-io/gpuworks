package store

import (
	"errors"
	"slices"
	"sort"
	"time"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
)

// Workspaces claim their cards (ADR 0154) through the job runs' claim:
// rankCards reads the node's cards, instances, held cards and the queue
// inside the transaction, and the partial unique index on held cards
// refuses a second holder of either kind.

// workspaceRank is the claim a workspace's start asks for, as a job run's
// rank: its node, named cards or a rule, the vendors and memory it may use.
func workspaceRank(nodeID uint, cards approw.WorkspaceCards, vendors []string, minMemory int64) approw.NewJobRank {
	r := approw.NewJobRank{NodeID: nodeID, Vendors: vendors, MinMemoryBytes: minMemory}
	switch cards.Rule {
	case approw.CardRuleCount:
		r.Rule = &approw.CardRule{Kind: approw.CardRuleCount, Count: cards.RuleCount, Min: cards.RuleCount}
	case approw.CardRuleAllIdle:
		r.Rule = &approw.CardRule{Kind: approw.CardRuleAllIdle, Min: 1}
	}
	for _, index := range cards.Indexes {
		r.Cards = append(r.Cards, approw.JobCard{Index: index})
	}
	return r
}

// claimWorkspaceCards resolves the cards a start of workspace id takes, as
// read inside tx: none when it asks for none; a count rule prefers the
// cards its container is bound to (last) when they are idle, so a stop
// and a start keep the container's devices when they can.
func claimWorkspaceCards(tx *gorm.DB, nodeID uint, cards approw.WorkspaceCards, last []int, vendors []string, minMemory int64, order *runOrder) ([]approw.NodeCard, error) {
	if cards.None() {
		return nil, nil
	}
	if cards.Rule == approw.CardRuleCount && cards.RuleCount > 0 && len(last) >= cards.RuleCount {
		named := approw.WorkspaceCards{Indexes: last[:cards.RuleCount]}
		if picked, err := rankCards(tx, 0, workspaceRank(nodeID, named, vendors, minMemory), order); err == nil {
			return picked, nil
		}
	}
	return rankCards(tx, 0, workspaceRank(nodeID, cards, vendors, minMemory), order)
}

// workspaceBound are the cards workspace id's container is bound to.
func workspaceBound(tx *gorm.DB, id string) ([]int, error) {
	var out []int
	err := tx.Model(&AppJobRunCard{}).Where("run_id = ? AND node_rank = ? AND holder = ?", id, workspaceBoundRank, approw.HolderWorkspace).
		Order("gpu_index").Pluck("gpu_index", &out).Error
	return out, err
}

// setWorkspaceClaim replaces workspace id's claim rows: held rows of
// picked (and the bound rows, which then name picked too), or, for a
// wait, the not-held rows of the cards it names. It returns whether the
// bound cards changed (a rebind of an existing container).
func setWorkspaceClaim(tx *gorm.DB, id string, nodeID uint, picked []approw.NodeCard, asked []int, waiting bool) (bool, error) {
	if err := tx.Where("run_id = ? AND node_rank = ? AND holder = ?", id, workspaceClaimRank, approw.HolderWorkspace).Delete(&AppJobRunCard{}).Error; err != nil {
		return false, err
	}
	if waiting {
		for _, index := range asked {
			row := AppJobRunCard{RunID: id, NodeRank: workspaceClaimRank, GPUIndex: index, NodeID: nodeID, Holder: approw.HolderWorkspace}
			if err := tx.Create(&row).Error; err != nil {
				return false, err
			}
		}
		return false, nil
	}
	bound, err := workspaceBound(tx, id)
	if err != nil {
		return false, err
	}
	next := make([]int, 0, len(picked))
	for _, c := range picked {
		row := AppJobRunCard{RunID: id, NodeRank: workspaceClaimRank, GPUIndex: c.Index, NodeID: nodeID, Ident: c.Ident, Held: true, Holder: approw.HolderWorkspace}
		if err := tx.Create(&row).Error; err != nil {
			return false, err
		}
		next = append(next, c.Index)
	}
	sort.Ints(next)
	if slices.Equal(bound, next) {
		return false, nil
	}
	if err := tx.Where("run_id = ? AND node_rank = ? AND holder = ?", id, workspaceBoundRank, approw.HolderWorkspace).Delete(&AppJobRunCard{}).Error; err != nil {
		return false, err
	}
	for _, c := range picked {
		row := AppJobRunCard{RunID: id, NodeRank: workspaceBoundRank, GPUIndex: c.Index, NodeID: nodeID, Ident: c.Ident, Holder: approw.HolderWorkspace}
		if err := tx.Create(&row).Error; err != nil {
			return false, err
		}
	}
	return true, nil
}

// releaseWorkspaceCards drops workspace id's claim rows (held or asked
// for) and the entry ports of its ports; its bound rows stay.
func releaseWorkspaceCards(tx *gorm.DB, id string) error {
	if err := tx.Where("run_id = ? AND node_rank = ? AND holder = ?", id, workspaceClaimRank, approw.HolderWorkspace).Delete(&AppJobRunCard{}).Error; err != nil {
		return err
	}
	return tx.Model(&AppWorkspacePort{}).Where("workspace_id = ? AND entry_port > 0", id).Update("entry_port", 0).Error
}

// checkWorkspaceCardLimit refuses claiming adding more cards for an
// instance whose workspaces would then hold more than max (0: no cap).
func checkWorkspaceCardLimit(tx *gorm.DB, instanceID string, adding, max int) error {
	if max <= 0 || adding == 0 {
		return nil
	}
	var held int64
	err := tx.Table("app_job_run_cards AS c").Joins("JOIN app_workspaces AS w ON w.id = c.run_id").
		Where("c.held AND c.holder = ? AND w.instance_id = ?", approw.HolderWorkspace, instanceID).Count(&held).Error
	if err != nil {
		return err
	}
	if int(held)+adding > max {
		return approw.ErrWorkspaceCardLimit
	}
	return nil
}

// checkWorkspaceWaitLimits refuses one more waiting workspace past the
// job runs' caps, counted among the waiting workspaces (their partial
// index, at most MaxWaitingRuns rows).
func checkWorkspaceWaitLimits(tx *gorm.DB, instanceID string) error {
	var instances []string
	if err := tx.Table(workspacesWaiting).Where(workspaceWaitingState).Limit(approw.MaxWaitingRuns).Pluck("instance_id", &instances).Error; err != nil {
		return err
	}
	if len(instances) >= approw.MaxWaitingRuns {
		return &approw.WaitLimitError{Scope: approw.WaitScopePlatform, Limit: approw.MaxWaitingRuns}
	}
	own := 0
	for _, id := range instances {
		if id == instanceID {
			own++
		}
	}
	if own >= approw.MaxWaitingRunsPerInstance {
		return &approw.WaitLimitError{Scope: approw.WaitScopeInstance, Limit: approw.MaxWaitingRunsPerInstance}
	}
	return nil
}

// allocateHostPorts gives each port without a host port the first free
// port of start..end on node: clear of the node's app instance ports, its
// runs' ports and its workspaces' host ports (keep are this workspace's
// own, which it keeps).
func allocateHostPorts(tx *gorm.DB, nodeID uint, ports []approw.WorkspacePort, start, end int) ([]approw.WorkspacePort, error) {
	used, err := jobMasterPorts(tx, nodeID)
	if err != nil {
		return nil, err
	}
	var insts []AppInstance
	if err := tx.Select("WebPort", "GatewayPort").Where("node_id = ?", nodeID).Find(&insts).Error; err != nil {
		return nil, err
	}
	for _, in := range insts {
		used[in.WebPort], used[in.GatewayPort] = true, true
	}
	for _, p := range ports {
		if p.HostPort > 0 {
			used[p.HostPort] = true
		}
	}
	out := slices.Clone(ports)
	next := start
	for i := range out {
		if out[i].HostPort > 0 {
			continue
		}
		for next <= end && (next <= 0 || used[next]) {
			next++
		}
		if next > end {
			return nil, approw.ErrWorkspacePortsExhausted
		}
		out[i].HostPort = next
		used[next] = true
	}
	return out, nil
}

// writeWorkspaceRows replaces the argument, environment, mount and port
// rows of workspace w (its labels when labels is set).
func writeWorkspaceRows(tx *gorm.DB, w approw.Workspace, nodeID uint, labels bool) error {
	for _, model := range []any{&AppWorkspaceEnv{}, &AppWorkspaceMount{}, &AppWorkspacePort{}} {
		if err := tx.Where("workspace_id = ?", w.ID).Delete(model).Error; err != nil {
			return err
		}
	}
	if err := tx.Where("workspace_id = ? AND list IN ?", w.ID, []string{workspaceArgCommand, workspaceArgArgs}).Delete(&AppWorkspaceArg{}).Error; err != nil {
		return err
	}
	var rows []any
	for list, values := range map[string][]string{workspaceArgCommand: w.Command, workspaceArgArgs: w.Args} {
		for pos, v := range values {
			rows = append(rows, &AppWorkspaceArg{WorkspaceID: w.ID, List: list, Pos: pos, Value: truncate(v, 1024)})
		}
	}
	for _, e := range w.Env {
		rows = append(rows, &AppWorkspaceEnv{WorkspaceID: w.ID, Name: e.Name, Value: truncate(e.Value, 4096)})
	}
	for pos, m := range w.Mounts {
		rows = append(rows, &AppWorkspaceMount{WorkspaceID: w.ID, Pos: pos, Kind: m.Kind, SourcePath: m.SourcePath, StorageID: m.StorageID,
			ModelID: m.ModelID, Target: m.Target, ReadOnly: m.ReadOnly})
	}
	for pos, p := range w.Ports {
		rows = append(rows, &AppWorkspacePort{WorkspaceID: w.ID, Name: p.Name, Pos: pos, Port: p.Port, Protocol: p.Protocol, NodeID: nodeID,
			HostPort: p.HostPort, EntryPort: p.EntryPort})
	}
	if labels {
		if err := writeWorkspaceLabels(tx, w.ID, w.Labels); err != nil {
			return err
		}
	}
	for _, row := range rows {
		if err := tx.Create(row).Error; err != nil {
			return err
		}
	}
	return nil
}

func writeWorkspaceLabels(tx *gorm.DB, id string, labels []approw.WorkspaceLabel) error {
	if err := tx.Where("workspace_id = ?", id).Delete(&AppWorkspaceLabel{}).Error; err != nil {
		return err
	}
	for _, l := range labels {
		row := AppWorkspaceLabel{WorkspaceID: id, Key: l.Key, Value: truncate(l.Value, 255)}
		if err := tx.Create(&row).Error; err != nil {
			return err
		}
	}
	return nil
}

// CreateAppWorkspace stores a workspace with its rows, allocates its
// ports' host ports and claims its cards, or makes it wait, in one
// transaction (apps.WorkspaceStore).
func (s *Store) CreateAppWorkspace(in approw.NewWorkspace) (approw.Workspace, error) {
	now := time.Now().UTC()
	w := in.Workspace
	via := w.CreatedVia
	if via == "" {
		via = approw.CreatedViaApp
	}
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var n int64
		if err := tx.Model(&AppInstance{}).Where("id = ?", w.InstanceID).Count(&n).Error; err != nil {
			return err
		}
		if n == 0 {
			return errAppRowNotFound
		}
		var names []string
		if err := tx.Model(&AppWorkspace{}).Where("instance_id = ?", w.InstanceID).Pluck("name", &names).Error; err != nil {
			return err
		}
		if slices.Contains(names, w.Name) {
			return approw.ErrWorkspaceNameTaken
		}
		if in.MaxPerInstance > 0 && len(names) >= in.MaxPerInstance {
			return approw.ErrWorkspaceLimit
		}
		ports, err := allocateHostPorts(tx, w.NodeID, w.Ports, in.PortStart, in.PortEnd)
		if err != nil {
			return err
		}
		w.Ports = ports
		state := proto.WorkspacePending
		picked, err := claimWorkspaceCards(tx, w.NodeID, w.Cards, nil, in.Vendors, in.MinMemoryBytes, nil)
		if err != nil {
			if w.WaitDeadline == nil || !waitable(err) {
				return err
			}
			if err := checkWorkspaceWaitLimits(tx, w.InstanceID); err != nil {
				return err
			}
			state = proto.WorkspaceWaiting
		} else if err := checkWorkspaceCardLimit(tx, w.InstanceID, len(picked), in.MaxCardsPerInstance); err != nil {
			return err
		}
		row := AppWorkspace{
			ID: w.ID, InstanceID: w.InstanceID, App: w.App, Name: w.Name, Description: truncate(w.Description, 512), NodeID: w.NodeID,
			Desired: proto.WorkspaceDesiredRunning, State: state, Generation: 1, Binding: 1,
			Image: truncate(w.Image, 512), ShmBytes: w.ShmBytes, User: w.User, WorkingDir: w.WorkingDir, SSHUser: w.SSHUser,
			GPURule: w.Cards.Rule, GPURuleCount: w.Cards.RuleCount, MaxLifetimeSeconds: w.MaxLifetimeSeconds,
			CreatedVia: via, CreatedBy: w.CreatedBy, CreatedAt: now, UpdatedAt: now,
		}
		if state == proto.WorkspaceWaiting {
			row.WaitDeadline, row.WaitSince = utcTime(w.WaitDeadline), &now
		}
		if err := tx.Create(&row).Error; err != nil {
			return err
		}
		if err := writeWorkspaceRows(tx, w, w.NodeID, true); err != nil {
			return err
		}
		_, err = setWorkspaceClaim(tx, w.ID, w.NodeID, picked, w.Cards.Indexes, state == proto.WorkspaceWaiting)
		return err
	})
	if err != nil {
		return approw.Workspace{}, err
	}
	s.publishApp(approw.WorkspaceKey(w.ID), approw.ChangeWorkspace)
	return s.AppWorkspaceByID(w.ID)
}

// startable reports whether a workspace may be started: the last thing
// asked of it was a stop (its node may still be stopping it: the start
// takes over and the node gets there), or it failed for a reason a start
// can mend (a lost container cannot be started again; a recreate makes a
// new one). A snapshot being taken is not interrupted.
func startable(row AppWorkspace) bool {
	switch {
	case row.Desired == proto.WorkspaceDesiredDeleted, row.SnapshotState == approw.SnapshotRunning:
		return false
	case row.State == proto.WorkspaceFailed:
		return row.Code != proto.ErrorWorkspaceContainerLost
	}
	return row.Desired == proto.WorkspaceDesiredStopped && row.State != proto.WorkspaceWaiting
}

// StartAppWorkspace claims in.Cards for a stopped or failed workspace and
// sets it to run, or makes it wait (apps.WorkspaceStore).
func (s *Store) StartAppWorkspace(in approw.WorkspaceStart) (approw.Workspace, error) {
	return s.claimWorkspace(in, false)
}

// ClaimWaitingAppWorkspace claims for waiting workspace in.ID, in its place
// in the queue (apps.WorkspaceStore).
func (s *Store) ClaimWaitingAppWorkspace(in approw.WorkspaceStart) (approw.Workspace, error) {
	return s.claimWorkspace(in, true)
}

func (s *Store) claimWorkspace(in approw.WorkspaceStart, queued bool) (approw.Workspace, error) {
	now := time.Now().UTC()
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var row AppWorkspace
		if err := tx.Where("id = ?", in.ID).First(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return errAppRowNotFound
			}
			return err
		}
		var order *runOrder
		switch {
		case queued && row.State != proto.WorkspaceWaiting:
			return approw.ErrNotWaiting
		case queued:
			order = &runOrder{createdAt: row.CreatedAt, id: row.ID}
			if row.WaitSince != nil {
				order.createdAt = *row.WaitSince
			}
		case !startable(row):
			return approw.ErrWorkspaceState
		}
		bound, err := workspaceBound(tx, row.ID)
		if err != nil {
			return err
		}
		updates := map[string]any{"desired": proto.WorkspaceDesiredRunning, "code": "", "message": "", "updated_at": now,
			"gpu_rule": in.Cards.Rule, "gpu_rule_count": in.Cards.RuleCount}
		if !queued {
			// A new start: its node's body changes even when nothing else
			// does (proto.AppWorkspace.Start).
			updates["start_seq"] = row.StartSeq + 1
		}
		picked, err := claimWorkspaceCards(tx, row.NodeID, in.Cards, bound, in.Vendors, in.MinMemoryBytes, order)
		if err != nil {
			if queued || in.WaitDeadline == nil || !waitable(err) {
				return err
			}
			if err := checkWorkspaceWaitLimits(tx, row.InstanceID); err != nil {
				return err
			}
			updates["state"], updates["wait_deadline"], updates["wait_since"] = proto.WorkspaceWaiting, in.WaitDeadline.UTC(), now
			if _, err := setWorkspaceClaim(tx, row.ID, row.NodeID, nil, in.Cards.Indexes, true); err != nil {
				return err
			}
			return tx.Model(&AppWorkspace{}).Where("id = ?", row.ID).Updates(updates).Error
		}
		if err := checkWorkspaceCardLimit(tx, row.InstanceID, len(picked), in.MaxCardsPerInstance); err != nil {
			return err
		}
		rebound, err := setWorkspaceClaim(tx, row.ID, row.NodeID, picked, nil, false)
		if err != nil {
			return err
		}
		updates["state"], updates["wait_deadline"], updates["wait_since"] = proto.WorkspacePending, nil, nil
		if rebound {
			updates["binding"] = row.Binding + 1
		}
		return tx.Model(&AppWorkspace{}).Where("id = ?", row.ID).Updates(updates).Error
	})
	if err != nil {
		return approw.Workspace{}, err
	}
	s.publishApp(approw.WorkspaceKey(in.ID), approw.ChangeWorkspace)
	return s.AppWorkspaceByID(in.ID)
}

// AppWorkspaceWaitBlocker says why waiting workspace in.ID cannot claim
// its cards now, with reads alone (nil: it could).
func (s *Store) AppWorkspaceWaitBlocker(in approw.WorkspaceStart, since time.Time) error {
	db := s.reader()
	bound, err := workspaceBound(db, in.ID)
	if err != nil {
		return err
	}
	var row AppWorkspace
	if err := db.Select("node_id").Where("id = ?", in.ID).First(&row).Error; err != nil {
		return appNotFound(err)
	}
	_, err = claimWorkspaceCards(db, row.NodeID, in.Cards, bound, in.Vendors, in.MinMemoryBytes, &runOrder{createdAt: since, id: in.ID})
	return err
}

// AssignAppWorkspaceEntryPort gives port name of workspace id the first
// port of pool that no instance and no other workspace port holds, in one
// transaction, unless it holds one of pool; 0 when every one is taken.
func (s *Store) AssignAppWorkspaceEntryPort(id, name string, pool []int) (int, error) {
	var port int
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var row AppWorkspacePort
		if err := tx.Where("workspace_id = ? AND name = ?", id, name).First(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return errAppRowNotFound
			}
			return err
		}
		if slices.Contains(pool, row.EntryPort) {
			port = row.EntryPort
			return nil
		}
		used, err := entryPortsInUse(tx)
		if err != nil {
			return err
		}
		port = 0
		for _, p := range pool {
			if p > 0 && !used[p] {
				port = p
				break
			}
		}
		return tx.Model(&AppWorkspacePort{}).Where("workspace_id = ? AND name = ?", id, name).Update("entry_port", port).Error
	})
	if err != nil {
		return 0, err
	}
	s.publishApp(approw.WorkspaceKey(id), approw.ChangeEntry)
	return port, nil
}

// entryPortsInUse are the entry ports instances and workspace ports hold:
// one read of each one's partial index.
func entryPortsInUse(tx *gorm.DB) (map[int]bool, error) {
	var used []int
	if err := tx.Model(&AppInstance{}).Where("entry_port > 0").Pluck("entry_port", &used).Error; err != nil {
		return nil, err
	}
	ws, err := workspaceEntryPorts(tx)
	if err != nil {
		return nil, err
	}
	out := make(map[int]bool, len(used)+len(ws))
	for _, p := range append(used, ws...) {
		out[p] = true
	}
	return out, nil
}
