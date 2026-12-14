package apps

import (
	"errors"
	"time"

	"gpuworks.ai/gpuworks/internal/server/apps/approw"
)

// WorkspaceStore is what workspaces read and write (ADR 0154).
// *store.Store satisfies it; the service reaches it through its Store
// (workspaceStore), so a store without workspaces serves apps without
// them. Every method that claims or releases cards does so in its own
// transaction on the card-claim table job runs use (holder
// approw.HolderWorkspace), under the job runs' rules: the cards a claim
// takes are idle as read inside the transaction, an earlier waiting job
// run or workspace that wants a card makes it busy to later claims
// (approw.CardBusyQueued), and the partial unique index on held cards
// refuses a second holder.
type WorkspaceStore interface {
	// CreateAppWorkspace stores a workspace, allocates its ports' host
	// ports, and claims its cards (in.Cards; none when in.Cards is none)
	// or makes it wait (in.WaitDeadline set and the cards busy): one
	// transaction. Refusals: approw.ErrWorkspaceNameTaken,
	// approw.ErrWorkspaceLimit, approw.ErrWorkspaceCardLimit,
	// approw.ErrWorkspacePortsExhausted, the claim's errors
	// (*approw.CardClaimError, *approw.CardsShortError,
	// *approw.WaitLimitError), approw.ErrNotFound (no instance).
	CreateAppWorkspace(in approw.NewWorkspace) (approw.Workspace, error)
	AppWorkspaceByID(id string) (approw.Workspace, error)
	// AppWorkspacesForInstance are an instance's workspaces, oldest first.
	AppWorkspacesForInstance(instanceID string) ([]approw.Workspace, error)
	// AppWorkspacesForNode are the workspaces placed on a node (what its
	// desired state carries).
	AppWorkspacesForNode(nodeID uint) ([]approw.Workspace, error)
	// AppWorkspaceCountForNode counts a node's workspaces (a node delete
	// refuses a node that has any).
	AppWorkspaceCountForNode(nodeID uint) (int, error)

	// StartAppWorkspace claims in.Cards for a stopped or failed workspace
	// and sets it to run, or makes it wait; Binding is bumped when the
	// cards differ from the ones its container was created with.
	// approw.ErrWorkspaceState when it is not stopped or failed.
	StartAppWorkspace(in approw.WorkspaceStart) (approw.Workspace, error)
	// StopAppWorkspace sets a workspace to stop and releases its cards and
	// its ports' entry ports in the same transaction (a waiting one stops
	// waiting); code and message say why ("" for a request).
	StopAppWorkspace(id, code, message string) (approw.Workspace, error)
	// RecreateAppWorkspace replaces what needs a new container of a
	// stopped or failed workspace and bumps its generation.
	RecreateAppWorkspace(in approw.WorkspaceRecreate) (approw.Workspace, error)
	// UpdateAppWorkspaceMeta changes the description (when non-nil) and
	// the labels (when non-nil, replaced whole).
	UpdateAppWorkspaceMeta(id string, description *string, labels []approw.WorkspaceLabel) (approw.Workspace, error)
	// DeleteAppWorkspace sets a workspace to be deleted (its node removes
	// the container) and releases its cards and entry ports; with
	// immediately (no node to confirm: the node is gone) it deletes the
	// rows at once.
	DeleteAppWorkspace(id string, immediately bool) (approw.Workspace, error)
	// RequestAppWorkspaceSnapshot records snapshot snap (Seq is the next
	// one) of a running or stopped workspace; approw.ErrWorkspaceState
	// while one is being taken.
	RequestAppWorkspaceSnapshot(id string, snap approw.WorkspaceSnapshot) (approw.Workspace, error)
	// ApplyAppWorkspaceStatuses applies node reports in one transaction: a
	// report lands only for a workspace on the reporting node; a failed
	// state releases the cards; Removed of a deleting workspace deletes its
	// rows; a snapshot that succeeded registers its image in the catalog
	// (source snapshot, present on that node).
	ApplyAppWorkspaceStatuses(reports []approw.WorkspaceReport) error
	// SetAppWorkspaceState sets a state the server decides (a wait that
	// timed out, a node lost), releasing the cards for failed or stopped.
	SetAppWorkspaceState(id, state, code, message string) (approw.Workspace, error)

	// WaitingAppWorkspaces are the waiting workspaces, oldest wait first.
	WaitingAppWorkspaces(limit int) ([]approw.Workspace, error)
	// ClaimWaitingAppWorkspace claims for waiting workspace in.ID as a
	// start would, treating cards earlier waiting job runs and workspaces
	// want as busy. approw.ErrNotWaiting when it no longer waits.
	ClaimWaitingAppWorkspace(in approw.WorkspaceStart) (approw.Workspace, error)
	// AppWorkspaceWaitBlocker is why a waiting workspace cannot claim
	// now, read only (nil: it could).
	AppWorkspaceWaitBlocker(in approw.WorkspaceStart, since time.Time) error

	// LoseNodeAppWorkspaces fails node nodeID's workspaces with
	// WORKSPACE_NODE_LOST once the node was deleted, releasing what they
	// hold and moving them to no node; their IDs.
	LoseNodeAppWorkspaces(nodeID uint, message string) ([]string, error)
	// DeleteLostAppWorkspaces deletes at most limit records of workspaces
	// whose node was deleted that last changed before before; their IDs.
	DeleteLostAppWorkspaces(before time.Time, limit int) ([]string, error)

	// AppWorkspacesPastLifetime are running workspaces whose last start is
	// more than their max lifetime ago, at most limit.
	AppWorkspacesPastLifetime(now time.Time, limit int) ([]approw.Workspace, error)
	// TouchAppWorkspace records a use (kind terminal, tunnel or http) at at.
	TouchAppWorkspace(id, kind string, at time.Time) error

	// AssignAppWorkspaceEntryPort gives port name of workspace id the first
	// port of pool no instance and no other workspace port holds, unless
	// it holds one of pool; 0 when every one is taken.
	AssignAppWorkspaceEntryPort(id, name string, pool []int) (int, error)
	// AppWorkspaceByEntryPort is the workspace and its port an entry port
	// serves (approw.ErrNotFound for none).
	AppWorkspaceByEntryPort(port int) (approw.Workspace, approw.WorkspacePort, error)

	// AppStorageMountGrants are the storage paths app's workspaces may
	// mount; SetAppStorageMountGrants replaces them.
	AppStorageMountGrants(app string) ([]approw.StorageMountGrant, error)
	SetAppStorageMountGrants(app string, grants []approw.StorageMountGrant) error
	// AppStorageModelDirs are the model directories on a storage, relative
	// to its root, as node nodeID sees them (0: the shared storage's own
	// only): no storage mount may bind one or a directory holding one.
	AppStorageModelDirs(storageID, nodeID uint) ([]string, error)
	// RegisterWorkspaceImage lists image in the image catalog as one of
	// app's workspace images (purpose workspace) with sources as its
	// further copies, unless the catalog already lists it; a row it
	// registered for app before gets the sources given, when any.
	RegisterWorkspaceImage(app, image string, sources []string) error
}

// Activity kinds (WorkspaceStore.TouchAppWorkspace).
const (
	ActivityTerminal = "terminal"
	ActivityTunnel   = "tunnel"
	ActivityHTTP     = "http"
)

// errNoWorkspaceStore: the service's store keeps no workspaces.
var errNoWorkspaceStore = errors.New("workspaces are not available on this server")

func (s *Service) workspaceStore() (WorkspaceStore, error) {
	ws, ok := s.optionalWorkspaceStore()
	if !ok {
		return nil, errNoWorkspaceStore
	}
	return ws, nil
}

// optionalWorkspaceStore is the service's store as a WorkspaceStore, and whether it
// keeps workspaces at all: a path with nothing to do without them asks
// this.
func (s *Service) optionalWorkspaceStore() (WorkspaceStore, bool) {
	ws, ok := s.store.(WorkspaceStore)
	return ws, ok
}
