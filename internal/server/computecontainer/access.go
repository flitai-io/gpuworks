package computecontainer

import (
	"cmp"
	"slices"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
)

// Caller is who asks, and the writes of the request. What a request changes
// goes through them alone, so none is left out of the audit.
type Caller struct {
	TenantID uint
	UserID   uint
	// TenantAdmin administers the caller's tenant, PlatformAdmin the site.
	TenantAdmin   bool
	PlatformAdmin bool

	Writes func(tenantID uint) TenantWrites
	Site   SiteWrites
}

// CallerOf is the account claims name, with no writes: enough to see and to
// connect. Every way in asks here what a role may do.
func CallerOf(claims auth.Claims) Caller {
	return Caller{TenantID: cmp.Or(claims.TenantID, auth.DefaultTenantID), UserID: claims.UserID,
		TenantAdmin: claims.May(auth.ActionComputeContainersManageAll), PlatformAdmin: claims.May(auth.ActionComputeContainersConfigure)}
}

func (c Caller) administers(tenantID uint) bool {
	return c.PlatformAdmin || (c.TenantAdmin && c.TenantID == tenantID)
}

// Action is something a caller does to a compute container. The console shows a
// button exactly when Actions offers it.
type Action string

// The actions.
const (
	ActionStart   Action = "start"
	ActionMove    Action = "move"
	ActionStop    Action = "stop"
	ActionRestart Action = "restart"
	ActionDelete  Action = "delete"
	ActionSave    Action = "save_image"
	ActionPorts   Action = "edit_ports"
	ActionKeys    Action = "edit_ssh_keys"
	ActionKeep    Action = "keep"
	// ActionNetwork is the site's administrators' alone: it can open what the
	// site's policy closes.
	ActionNetwork  Action = "edit_network"
	ActionConnect  Action = "connect"
	ActionLogs     Action = "logs"
	ActionOpenPort Action = "open_port"
)

// allowed are the actions cc's state allows. The store checks again in the
// transaction that changes it.
func allowed(cc ccrow.ComputeContainer) []Action {
	if cc.Desired == proto.ComputeContainerDesiredDeleted {
		return nil
	}
	saving := cc.Snapshot.State == proto.ComputeContainerSnapshotRunning
	lost := cc.Code == proto.ErrorComputeContainerLost || cc.Code == proto.ErrorComputeContainerNodeLost
	out := []Action{ActionDelete, ActionPorts, ActionKeys}
	if cc.Created && !lost {
		out = append(out, ActionLogs)
	}
	if cc.MovingTo != "" {
		return out[1:] // it stays as it is, stopped, until its files are copied
	}
	switch cc.State {
	case proto.ComputeContainerStopped, proto.ComputeContainerFailed:
		if !lost && !saving {
			out = append(out, ActionStart)
		}
	case proto.ComputeContainerWaiting, proto.ComputeContainerPending, proto.ComputeContainerPulling, proto.ComputeContainerStarting, proto.ComputeContainerSnapshotting:
		out = append(out, ActionStop)
	case proto.ComputeContainerRunning:
		out = append(out, ActionStop, ActionConnect, ActionOpenPort)
		if !saving {
			out = append(out, ActionRestart)
		}
		if cc.IdleSince != nil {
			out = append(out, ActionKeep)
		}
	}
	if cc.Created && !lost && !saving && (cc.State == proto.ComputeContainerRunning || cc.State == proto.ComputeContainerStopped) {
		out = append(out, ActionSave)
		if cc.State == proto.ComputeContainerStopped {
			out = append(out, ActionMove)
		}
	}
	return out
}

// owns reports whether cc is c's own.
func (c Caller) owns(cc ccrow.ComputeContainer) bool {
	return c.UserID == cc.UserID && c.TenantID == cc.TenantID
}

// Reaches reports whether c may see and use a compute container: its owner, and the
// administrators of its tenant and of the site, who may do everything its
// owner may. The SSH gateway, the terminal and private ports ask the same.
func (c Caller) Reaches(cc ccrow.ComputeContainer) bool {
	return c.owns(cc) || c.administers(cc.TenantID)
}

// actions are Actions without those cc's set leaves to its module.
func (s *Service) actions(c Caller, cc ccrow.ComputeContainer) []Action {
	out := Actions(c, cc)
	if cc.Set == nil {
		return out
	}
	present := s.sets.has(cc.Set.Module)
	return slices.DeleteFunc(out, func(a Action) bool {
		switch a {
		case ActionStart, ActionMove, ActionKeep:
			return true // they take all members
		case ActionStop, ActionRestart, ActionDelete:
			return present // else nobody could end it
		}
		return false
	})
}

// Actions are what c may do to cc now.
func Actions(c Caller, cc ccrow.ComputeContainer) []Action {
	if !c.Reaches(cc) {
		return nil
	}
	out := allowed(cc)
	if cc.Privileged && !c.PlatformAdmin {
		// Its owner is no administrator any more, or the tenant's: neither is to
		// be root on the node.
		return slices.DeleteFunc(out, func(a Action) bool { return a != ActionStop && a != ActionDelete })
	}
	if c.PlatformAdmin && len(out) > 0 {
		out = append(out, ActionNetwork)
	}
	return out
}
