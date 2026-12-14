package messages

import (
	"net/http"

	"gpuworks.ai/gpuworks/internal/proto"
)

// WorkspaceHTTPStatus is the HTTP status of each workspace code, as the
// console's routes and the platform API answer it; a code it does not
// list is a conflict with the platform's state.
var WorkspaceHTTPStatus = map[string]int{
	ErrorWorkspaceNotFound:                  http.StatusNotFound,
	ErrorWorkspaceNameInvalid:               http.StatusBadRequest,
	ErrorWorkspaceNameTaken:                 http.StatusConflict,
	ErrorWorkspaceStateConflict:             http.StatusConflict,
	ErrorWorkspaceDiscardRequired:           http.StatusBadRequest,
	ErrorWorkspaceLimit:                     http.StatusConflict,
	ErrorWorkspaceCardLimit:                 http.StatusConflict,
	ErrorWorkspaceNodeIneligible:            http.StatusConflict,
	ErrorWorkspaceCardsBusy:                 http.StatusConflict,
	ErrorWorkspaceMountInvalid:              http.StatusBadRequest,
	ErrorWorkspaceMountRevoked:              http.StatusConflict,
	ErrorWorkspacePortInvalid:               http.StatusBadRequest,
	ErrorWorkspacePortNotFound:              http.StatusNotFound,
	ErrorWorkspacePortProtocol:              http.StatusBadRequest,
	ErrorWorkspacePortsExhausted:            http.StatusConflict,
	ErrorWorkspaceNotRunning:                http.StatusConflict,
	ErrorWorkspaceNodeOffline:               http.StatusServiceUnavailable,
	ErrorWorkspaceTunnelLimit:               http.StatusTooManyRequests,
	ErrorWorkspaceSnapshotRunning:           http.StatusConflict,
	ErrorWorkspaceImageInvalid:              http.StatusBadRequest,
	ErrorWorkspaceRequestInvalid:            http.StatusBadRequest,
	ErrorWorkspaceSSHUserInvalid:            http.StatusBadRequest,
	ErrorAppPlatformWorkspacesNotPermitted:  http.StatusForbidden,
	ErrorAppStorageGrantInvalid:             http.StatusBadRequest,
	ErrorAppInstanceHasWorkspaces:           http.StatusConflict,
	ErrorNodeHasWorkspaces:                  http.StatusConflict,
	ErrorAppEntryNotConfigured:              http.StatusConflict,
	ErrorAppEntryPortsExhausted:             http.StatusServiceUnavailable,
	ErrorAppEntryBusy:                       http.StatusServiceUnavailable,
	ErrorAppJobWaitInvalid:                  http.StatusBadRequest,
	ErrorAppJobWaitLimit:                    http.StatusConflict,
	ErrorAppInstanceNotFound:                http.StatusNotFound,
	ErrorFieldInvalid:                       http.StatusBadRequest,
	proto.ErrorWorkspaceSnapshotUnsupported: http.StatusConflict,
}

// Codes of workspaces (docs/reference/app-platform-api.md "Workspaces",
// ADR 0154), raised by package apps, the platform API and the app entry,
// answered with the management API's error body. The codes the node
// reports are in proto (proto.ErrorWorkspace*).
const (
	// ErrorWorkspaceNotFound: no workspace {id} (of the calling instance,
	// on the platform API).
	ErrorWorkspaceNotFound = "WORKSPACE_NOT_FOUND"
	// ErrorWorkspaceNameInvalid: {name} is not a workspace name (a slug of
	// lower-case letters, digits and '-', 1-63 long).
	ErrorWorkspaceNameInvalid = "WORKSPACE_NAME_INVALID"
	// ErrorWorkspaceNameTaken: the instance already has a workspace named
	// {name}.
	ErrorWorkspaceNameTaken = "WORKSPACE_NAME_TAKEN"
	// ErrorWorkspaceStateConflict: workspace {id} is {state}, which does
	// not allow {action}.
	ErrorWorkspaceStateConflict = "WORKSPACE_STATE_CONFLICT"
	// ErrorWorkspaceDiscardRequired: a recreate discards the container's
	// writable layer; the request must say discard_changes: true.
	ErrorWorkspaceDiscardRequired = "WORKSPACE_DISCARD_REQUIRED"
	// ErrorWorkspaceLimit: instance {name} already has {limit} workspaces.
	ErrorWorkspaceLimit = "WORKSPACE_LIMIT"
	// ErrorWorkspaceCardLimit: instance {name}'s workspaces would hold more
	// than {limit} cards.
	ErrorWorkspaceCardLimit = "WORKSPACE_CARD_LIMIT"
	// ErrorWorkspaceNodeIneligible: node {node} cannot hold the workspace
	// ({reason}: missing, offline, agent - its agent runs no workspaces,
	// storage - a mount's storage is not ready there, local - the
	// instance's data is on another node's local storage).
	ErrorWorkspaceNodeIneligible = "WORKSPACE_NODE_INELIGIBLE"
	// ErrorWorkspaceCardsBusy: the cards asked for are not free on node
	// {node} ({reason}; {gpu_index} for a named card, {want} and {idle}
	// for a rule). Start without GPUs, wait, or choose other cards.
	ErrorWorkspaceCardsBusy = "WORKSPACE_CARDS_BUSY"
	// ErrorWorkspaceMountInvalid: mount {target} cannot be made
	// ({reason}: kind, target, duplicate, path, outside, not_granted,
	// read_only, path_reserved, storage, model).
	ErrorWorkspaceMountInvalid = "WORKSPACE_MOUNT_INVALID"
	// ErrorWorkspaceMountRevoked: storage mount {target} (storage
	// {storage_id}, {path}) of a workspace is no longer allowed, so it does
	// not start ({reason}: not_granted - no grant of the app covers it any
	// more; read_only - the grant is read-only now and the mount writes;
	// path_reserved - it binds a path the platform keeps or a model
	// directory). Kept as the workspace's failure; recreate it without the
	// mount, or grant it again.
	ErrorWorkspaceMountRevoked = "WORKSPACE_MOUNT_REVOKED"
	// ErrorWorkspacePortInvalid: port {name} cannot be declared ({reason}:
	// name, port, protocol, duplicate, limit).
	ErrorWorkspacePortInvalid = "WORKSPACE_PORT_INVALID"
	// ErrorWorkspacePortNotFound: the workspace has no port {name}.
	ErrorWorkspacePortNotFound = "WORKSPACE_PORT_NOT_FOUND"
	// ErrorWorkspacePortProtocol: port {name} is {protocol}; {want} is
	// what the operation needs.
	ErrorWorkspacePortProtocol = "WORKSPACE_PORT_PROTOCOL"
	// ErrorWorkspacePortsExhausted: node {node} has no free host port in
	// {start}-{end} for the workspace's ports.
	ErrorWorkspacePortsExhausted = "WORKSPACE_PORTS_EXHAUSTED"
	// ErrorWorkspaceNotRunning: workspace {id} is {state}; it must run.
	ErrorWorkspaceNotRunning = "WORKSPACE_NOT_RUNNING"
	// ErrorWorkspaceNodeOffline: node {node} of workspace {id} is not
	// connected.
	ErrorWorkspaceNodeOffline = "WORKSPACE_NODE_OFFLINE"
	// ErrorWorkspaceTunnelLimit: workspace {id} already carries {limit}
	// tunnel connections.
	ErrorWorkspaceTunnelLimit = "WORKSPACE_TUNNEL_LIMIT"
	// ErrorWorkspaceSnapshotRunning: a snapshot of workspace {id} is
	// still being taken.
	ErrorWorkspaceSnapshotRunning = "WORKSPACE_SNAPSHOT_RUNNING"
	// ErrorWorkspaceImageInvalid: {image} is not an image reference.
	ErrorWorkspaceImageInvalid = "WORKSPACE_IMAGE_INVALID"
	// ErrorWorkspaceRequestInvalid: {field} is not valid ({reason}).
	ErrorWorkspaceRequestInvalid = "WORKSPACE_REQUEST_INVALID"
	// ErrorWorkspaceSSHUserInvalid: {ssh_user} is not a user name to log
	// in with over SSH (POSIX: letters, digits, '.', '_' and '-', not
	// starting with '-', not all digits, 1-32 long).
	ErrorWorkspaceSSHUserInvalid = "WORKSPACE_SSH_USER_INVALID"
	// ErrorAppPlatformWorkspacesNotPermitted: instance {name} does not
	// declare x-gpuworks.platform: [workspaces].
	ErrorAppPlatformWorkspacesNotPermitted = "APP_PLATFORM_WORKSPACES_NOT_PERMITTED"
	// ErrorAppStorageGrantInvalid: storage mount {row} (1-based) cannot be
	// given: its {field} (storage_id or path_prefix) is refused for
	// {reason}: required - no storage chosen; unknown_storage - storage
	// {storage_id} does not exist; path_absolute - the prefix starts with
	// /; path_outside - it climbs out of the storage (..); path_too_long -
	// longer than {max} bytes; path_invalid - it holds a NUL;
	// path_reserved - it lies in a path the platform keeps for itself (its
	// metadata directory, a model directory). The response
	// lists every field at fault under "problems". Reason capability (with
	// {app}, no row) is an app that does not declare platform.workspaces.
	ErrorAppStorageGrantInvalid = "APP_STORAGE_GRANT_INVALID"
	// ErrorAppInstanceHasWorkspaces: instance {id} has {count} workspaces;
	// delete them before the instance (their files would go with them).
	ErrorAppInstanceHasWorkspaces = "APP_INSTANCE_HAS_WORKSPACES"
	// ErrorNodeHasWorkspaces: node {node} holds {count} workspaces; delete
	// them first, or delete the node with force (they fail).
	ErrorNodeHasWorkspaces = "NODE_HAS_WORKSPACES"
)
