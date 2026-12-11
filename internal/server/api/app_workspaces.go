package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// Workspaces (ADR 0150, docs/reference/app-platform-api.md "Workspaces"):
// apps create them through the platform API; an administrator sees and
// acts on them here without opening the app. Package apps does the work
// (scope "" here: any instance's), the app entry opens the ports; this
// file decodes, calls and maps the codes to statuses.

// AppWorkspacesService is workspaces as the management API sees them.
type AppWorkspacesService interface {
	Workspaces(ctx context.Context, instanceID string) ([]dto.AppWorkspace, error)
	Workspace(ctx context.Context, scope, id string) (dto.AppWorkspace, error)
	StopWorkspace(ctx context.Context, scope, id string) (dto.AppWorkspace, error)
	StartWorkspace(ctx context.Context, scope, id string, req dto.AppWorkspaceStartRequest) (dto.AppWorkspace, error)
	RestartWorkspace(ctx context.Context, scope, id string) (dto.AppWorkspace, error)
	DeleteWorkspace(ctx context.Context, scope, id string) error
	PatchWorkspace(ctx context.Context, scope, id string, req dto.AppWorkspacePatchRequest) (dto.AppWorkspace, error)
	SnapshotWorkspace(ctx context.Context, scope, id string, req dto.AppWorkspaceSnapshotRequest) (dto.AppWorkspace, error)
	WorkspaceStats(ctx context.Context, scope, id string) (dto.AppWorkspaceStats, error)
	WorkspaceNode(ctx context.Context, scope, id string) (string, error)
	WorkspaceTerminalTarget(scope, id string) (nodeUUID, container string, err error)
	// SetStorageMountGrants replaces the storage paths an app's workspaces
	// may mount.
	SetStorageMountGrants(ctx context.Context, app string, grants []dto.AppStorageMountGrant) ([]dto.AppStorageMountGrant, error)
	// RefuseNodeWithWorkspaces refuses deleting a node that holds
	// workspaces (NODE_HAS_WORKSPACES); a forced delete skips it.
	RefuseNodeWithWorkspaces(ctx context.Context, nodeUUID string) error
	// NodeWorkspacesLost records, once a forced delete removed the node,
	// that its workspaces were lost with it (WORKSPACE_NODE_LOST).
	NodeWorkspacesLost(ctx context.Context, nodeID uint, node string) error
	// WorkspacePortTicket signs the one-time URL opening an http port, for
	// the session sessionHash of user userID at consoleOrigin.
	WorkspacePortTicket(ctx context.Context, id, port, consoleOrigin, sessionHash string, userID uint) (dto.AppWorkspacePortOpen, error)
	// ServeWorkspaceTunnel carries a tcp port over a WebSocket; a refusal
	// before the upgrade is returned.
	ServeWorkspaceTunnel(w http.ResponseWriter, r *http.Request, user auth.Claims, id, port string) error
}

// workspaceRoutes registers the workspace routes (inside appRoutes:
// administrators only).
func (a *apiHandlers) workspaceRoutes(r chi.Router) {
	r.Get("/app-instances/{id}/workspaces", a.listAppWorkspaces)
	r.Get("/app-workspaces/{id}", a.workspaceCall(func(s AppWorkspacesService, r *http.Request, id string) (any, error) {
		return s.Workspace(r.Context(), "", id)
	}))
	r.Patch("/app-workspaces/{id}", workspaceBodyCall(a, http.StatusOK, false, func(s AppWorkspacesService, ctx context.Context, id string, req dto.AppWorkspacePatchRequest) (any, error) {
		return s.PatchWorkspace(ctx, "", id, req)
	}))
	r.Delete("/app-workspaces/{id}", a.deleteAppWorkspace)
	r.Post("/app-workspaces/{id}/stop", a.workspaceCall(func(s AppWorkspacesService, r *http.Request, id string) (any, error) {
		return s.StopWorkspace(r.Context(), "", id)
	}))
	r.Post("/app-workspaces/{id}/start", workspaceBodyCall(a, http.StatusOK, true, func(s AppWorkspacesService, ctx context.Context, id string, req dto.AppWorkspaceStartRequest) (any, error) {
		return s.StartWorkspace(ctx, "", id, req)
	}))
	r.Post("/app-workspaces/{id}/restart", a.workspaceCall(func(s AppWorkspacesService, r *http.Request, id string) (any, error) {
		return s.RestartWorkspace(r.Context(), "", id)
	}))
	r.Post("/app-workspaces/{id}/snapshot", workspaceBodyCall(a, http.StatusAccepted, false, func(s AppWorkspacesService, ctx context.Context, id string, req dto.AppWorkspaceSnapshotRequest) (any, error) {
		return s.SnapshotWorkspace(ctx, "", id, req)
	}))
	r.Get("/app-workspaces/{id}/stats", a.workspaceCall(func(s AppWorkspacesService, r *http.Request, id string) (any, error) {
		return s.WorkspaceStats(r.Context(), "", id)
	}))
	r.Get("/app-workspaces/{id}/logs", a.appWorkspaceLogs) // SSE
	r.With(sessionOnly).Post("/app-workspaces/{id}/ports/{name}/open", a.openAppWorkspacePort)
	r.Get("/app-workspaces/{id}/terminal", a.appWorkspaceTerminal)
	r.Get("/app-workspaces/{id}/tunnel/{name}", a.appWorkspaceTunnel)
}

// workspaces is the workspace service, or false (answered 503).
func (a *apiHandlers) workspaces(w http.ResponseWriter) (AppWorkspacesService, bool) {
	if !a.appsReady(w) {
		return nil, false
	}
	s, ok := a.d.Apps.(AppWorkspacesService)
	if !ok {
		writeProductError(w, http.StatusServiceUnavailable, ErrorAppsNotConfigured, "workspaces are not available on this server", nil)
		return nil, false
	}
	return s, true
}

// workspaceBodyLimit bounds a workspace request body.
const workspaceBodyLimit = 256 << 10

// workspaceBodyCall decodes the request body into a T (optional: an empty
// body is the zero T) and calls fn with it.
func workspaceBodyCall[T any](a *apiHandlers, status int, optional bool,
	fn func(s AppWorkspacesService, ctx context.Context, id string, req T) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s, ok := a.workspaces(w)
		if !ok {
			return
		}
		var req T
		if !decodeJSONBodyAs(w, r, &req, jsonBody{Limit: workspaceBodyLimit, Optional: optional}) {
			return
		}
		out, err := fn(s, r.Context(), chi.URLParam(r, "id"), req)
		if err != nil {
			writeWorkspaceErr(w, err)
			return
		}
		writeJSON(w, status, out)
	}
}

type workspaceFn func(s AppWorkspacesService, r *http.Request, id string) (any, error)

func (a *apiHandlers) workspaceCall(fn workspaceFn) http.HandlerFunc {
	return a.workspaceCallStatus(http.StatusOK, fn)
}

func (a *apiHandlers) workspaceCallStatus(status int, fn workspaceFn) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s, ok := a.workspaces(w)
		if !ok {
			return
		}
		out, err := fn(s, r, chi.URLParam(r, "id"))
		if err != nil {
			writeWorkspaceErr(w, err)
			return
		}
		writeJSON(w, status, out)
	}
}

// writeWorkspaceErr answers a workspace refusal with its status.
func writeWorkspaceErr(w http.ResponseWriter, err error) {
	var product *messages.ProductError
	switch {
	case errors.As(err, &product):
		if status, ok := messages.WorkspaceHTTPStatus[product.Code()]; ok {
			writeErr(w, status, err)
			return
		}
		writeAppErr(w, err)
	default:
		writeAppErr(w, err)
	}
}

func (a *apiHandlers) listAppWorkspaces(w http.ResponseWriter, r *http.Request) {
	s, ok := a.workspaces(w)
	if !ok {
		return
	}
	out, err := s.Workspaces(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeWorkspaceErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, dto.NewList(out))
}

func (a *apiHandlers) deleteAppWorkspace(w http.ResponseWriter, r *http.Request) {
	s, ok := a.workspaces(w)
	if !ok {
		return
	}
	if err := s.DeleteWorkspace(r.Context(), "", chi.URLParam(r, "id")); err != nil {
		writeWorkspaceErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// openAppWorkspacePort answers the one-time URL opening an http port of a
// workspace on its entry port, for the signed-in session (like an
// instance's ticket).
func (a *apiHandlers) openAppWorkspacePort(w http.ResponseWriter, r *http.Request) {
	s, ok := a.workspaces(w)
	if !ok {
		return
	}
	claims, ok := a.claimsFromRequest(r)
	if !ok || claims.SessionID == "" {
		writeProductError(w, http.StatusUnauthorized, ErrorAuthenticationRequired, "authentication required", nil)
		return
	}
	out, err := s.WorkspacePortTicket(r.Context(), chi.URLParam(r, "id"), chi.URLParam(r, "name"), a.managementRequestOrigin(r),
		claims.SessionID, claims.UserID)
	if err != nil {
		writeWorkspaceErr(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, out)
}

// appWorkspaceTerminal opens a terminal into a running workspace's
// container: the container is the workspace's own, resolved here, never
// one the request names.
func (a *apiHandlers) appWorkspaceTerminal(w http.ResponseWriter, r *http.Request) {
	s, ok := a.workspaces(w)
	if !ok {
		return
	}
	if refuseReadToken(w, r) {
		return
	}
	nodeUUID, container, err := s.WorkspaceTerminalTarget("", chi.URLParam(r, "id"))
	if err != nil {
		writeWorkspaceErr(w, err)
		return
	}
	a.serveTerminal(w, r, nodeUUID, proto.TermTargetContainer, container)
}

// appWorkspaceTunnel carries a tcp port of a workspace over a WebSocket,
// for an administrator (a session, or an administrator's read-write
// platform API token: the `gpuworks workspace proxy` command).
func (a *apiHandlers) appWorkspaceTunnel(w http.ResponseWriter, r *http.Request) {
	s, ok := a.workspaces(w)
	if !ok {
		return
	}
	id, err := a.authenticateIdentity(r)
	if err != nil {
		a.writeManagementAuthError(w, err)
		return
	}
	if !tokenAllows(id.token, effectIrreversible) {
		writeProductError(w, http.StatusForbidden, ErrorPlatformTokenReadOnly, "a read token cannot open a workspace's tunnel", map[string]any{"scope": id.token.Scope})
		return
	}
	if err := s.ServeWorkspaceTunnel(w, r, id.claims, chi.URLParam(r, "id"), chi.URLParam(r, "name")); err != nil {
		writeWorkspaceErr(w, err)
	}
}

// refuseReadToken refuses a read-only platform token on a GET that acts
// inside a workspace (a terminal): it answers 403 PLATFORM_TOKEN_READ_ONLY
// and reports true.
func refuseReadToken(w http.ResponseWriter, r *http.Request) bool {
	t := requestToken(r)
	if tokenAllows(t, effectIrreversible) {
		return false
	}
	writeProductError(w, http.StatusForbidden, ErrorPlatformTokenReadOnly, "a read token cannot open a workspace's terminal", map[string]any{"scope": t.Scope})
	return true
}

// appWorkspaceLogs streams a workspace container's logs over SSE, as an
// instance's are: the last 200 lines, then what follows.
func (a *apiHandlers) appWorkspaceLogs(w http.ResponseWriter, r *http.Request) {
	s, ok := a.workspaces(w)
	if !ok {
		return
	}
	id := chi.URLParam(r, "id")
	nodeUUID, err := s.WorkspaceNode(r.Context(), "", id)
	if err != nil {
		writeWorkspaceErr(w, err)
		return
	}
	params := map[string]any{"id": id}
	a.streamAppLogs(w, r, nodeUUID, id, func(answer proto.AppLogsAnswer) {
		if answer.Code == proto.ErrorAppJobLogsNone {
			writeProductError(w, http.StatusNotFound, proto.ErrorAppJobLogsNone,
				"workspace "+id+" has no logs: its container does not exist on its node", params)
			return
		}
		writeProductError(w, http.StatusServiceUnavailable, proto.ErrorAppJobLogsUnavailable,
			"the node could not read the logs of workspace "+id+": "+answer.Message, params)
	})
}
