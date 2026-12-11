package appplatform

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/appentry"
	"gpuworks.ai/gpuworks/internal/server/apps"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// The workspaces member (x-gpuworks.platform: [workspaces], ADR 0150): an
// instance creates and manages long-lived containers of its own, each
// scoped to it (another instance's workspace is not found). The handlers
// call the apps.Service methods the console's routes call.

// workspacesPrefix starts the routes of the workspaces member.
const workspacesPrefix = apps.PlatformPathPrefix + "/v1/workspaces"

// Workspaces are the workspace methods an app reaches, each within the
// scope of its own instance (apps.Service).
type Workspaces interface {
	CreateWorkspace(ctx context.Context, instanceID string, req dto.AppWorkspaceCreateRequest, userID uint) (dto.AppWorkspace, error)
	Workspaces(ctx context.Context, instanceID string) ([]dto.AppWorkspace, error)
	Workspace(ctx context.Context, scope, id string) (dto.AppWorkspace, error)
	StopWorkspace(ctx context.Context, scope, id string) (dto.AppWorkspace, error)
	StartWorkspace(ctx context.Context, scope, id string, req dto.AppWorkspaceStartRequest) (dto.AppWorkspace, error)
	RestartWorkspace(ctx context.Context, scope, id string) (dto.AppWorkspace, error)
	DeleteWorkspace(ctx context.Context, scope, id string) error
	PatchWorkspace(ctx context.Context, scope, id string, req dto.AppWorkspacePatchRequest) (dto.AppWorkspace, error)
	RecreateWorkspace(ctx context.Context, scope, id string, req dto.AppWorkspaceRecreateRequest) (dto.AppWorkspace, error)
	SnapshotWorkspace(ctx context.Context, scope, id string, req dto.AppWorkspaceSnapshotRequest) (dto.AppWorkspace, error)
	WorkspaceStats(ctx context.Context, scope, id string) (dto.AppWorkspaceStats, error)
	WorkspaceNode(ctx context.Context, scope, id string) (string, error)
	WorkspaceOrigin(scope, id string) (string, error)
	WorkspaceOptions(ctx context.Context, instanceID string, models []uint) (dto.AppWorkspaceOptions, error)
}

// WorkspaceEntry opens a workspace's ports (appentry.Service).
type WorkspaceEntry interface {
	PlatformWorkspaceTicket(ctx context.Context, instanceID, id, name, origin string, userID uint) (dto.AppWorkspacePortOpen, error)
	ServeWorkspaceTunnel(w http.ResponseWriter, r *http.Request, scope, id, name, who string) error
}

func (h *Handler) workspaceRoutes(mux *http.ServeMux) {
	p := prefix + "workspaces"
	mux.HandleFunc("POST "+p, h.createWorkspace)
	mux.HandleFunc("GET "+p, h.listWorkspaces)
	mux.HandleFunc("GET "+p+"/options", h.workspaceOptions)
	mux.HandleFunc("GET "+p+"/{id}", h.workspaceCall(func(ctx context.Context, scope, id string, _ *http.Request) (any, error) {
		return h.ws.Workspace(ctx, scope, id)
	}))
	mux.HandleFunc("PATCH "+p+"/{id}", h.workspaceBody(func(ctx context.Context, scope, id string, r *http.Request) (any, error) {
		var req dto.AppWorkspacePatchRequest
		if err := decodeStrict(r, &req); err != nil {
			return nil, err
		}
		return h.ws.PatchWorkspace(ctx, scope, id, req)
	}, http.StatusOK))
	mux.HandleFunc("DELETE "+p+"/{id}", h.deleteWorkspace)
	mux.HandleFunc("POST "+p+"/{id}/stop", h.workspaceCall(func(ctx context.Context, scope, id string, _ *http.Request) (any, error) {
		return h.ws.StopWorkspace(ctx, scope, id)
	}))
	mux.HandleFunc("POST "+p+"/{id}/start", h.workspaceBody(func(ctx context.Context, scope, id string, r *http.Request) (any, error) {
		var req dto.AppWorkspaceStartRequest
		if err := decodeOptional(r, &req); err != nil {
			return nil, err
		}
		return h.ws.StartWorkspace(ctx, scope, id, req)
	}, http.StatusOK))
	mux.HandleFunc("POST "+p+"/{id}/restart", h.workspaceCall(func(ctx context.Context, scope, id string, _ *http.Request) (any, error) {
		return h.ws.RestartWorkspace(ctx, scope, id)
	}))
	mux.HandleFunc("POST "+p+"/{id}/recreate", h.workspaceBody(func(ctx context.Context, scope, id string, r *http.Request) (any, error) {
		var req dto.AppWorkspaceRecreateRequest
		if err := decodeStrict(r, &req); err != nil {
			return nil, err
		}
		return h.ws.RecreateWorkspace(ctx, scope, id, req)
	}, http.StatusOK))
	mux.HandleFunc("POST "+p+"/{id}/snapshot", h.workspaceBody(func(ctx context.Context, scope, id string, r *http.Request) (any, error) {
		var req dto.AppWorkspaceSnapshotRequest
		if err := decodeStrict(r, &req); err != nil {
			return nil, err
		}
		return h.ws.SnapshotWorkspace(ctx, scope, id, req)
	}, http.StatusAccepted))
	mux.HandleFunc("GET "+p+"/{id}/stats", h.workspaceCall(func(ctx context.Context, scope, id string, _ *http.Request) (any, error) {
		return h.ws.WorkspaceStats(ctx, scope, id)
	}))
	mux.HandleFunc("GET "+p+"/{id}/logs", h.workspaceLogs)
	mux.HandleFunc("POST "+p+"/{id}/ports/{name}/open", h.openWorkspacePort)
	mux.HandleFunc("GET "+p+"/{id}/ports/{name}/tunnel", h.workspaceTunnel)
}

// errBody is a body that is not the request it should be (400), or too
// large (413).
type errBody struct{ tooLarge bool }

func (e *errBody) Error() string { return "the request body is not valid" }

func decodeStrict(r *http.Request, v any) error {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		var tooLarge *http.MaxBytesError
		return &errBody{tooLarge: errors.As(err, &tooLarge)}
	}
	return nil
}

// decodeOptional reads a body that may be absent.
func decodeOptional(r *http.Request, v any) error {
	if r.Body == nil || r.Body == http.NoBody || r.ContentLength == 0 {
		return nil
	}
	return decodeStrict(r, v)
}

func (h *Handler) workspacesReady(w http.ResponseWriter) bool {
	if h.ws == nil {
		writeError(w, http.StatusNotFound, messages.ErrorNotFound, "workspaces are not served here", nil)
		return false
	}
	return true
}

type workspaceFn func(ctx context.Context, scope, id string, r *http.Request) (any, error)

func (h *Handler) workspaceCall(fn workspaceFn) http.HandlerFunc {
	return h.workspaceBody(fn, http.StatusOK)
}

func (h *Handler) workspaceBody(fn workspaceFn, status int) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !h.workspacesReady(w) {
			return
		}
		out, err := fn(r.Context(), callerOf(r).ID, r.PathValue("id"), r)
		if ws, ok := out.(dto.AppWorkspace); ok {
			out = forApp(ws)
		}
		h.answerWorkspace(w, status, out, err)
	}
}

// answerWorkspace writes v, or err as the console's routes would.
func (h *Handler) answerWorkspace(w http.ResponseWriter, status int, v any, err error) {
	var body *errBody
	switch {
	case errors.As(err, &body) && body.tooLarge:
		writeError(w, http.StatusRequestEntityTooLarge, messages.ErrorRequestTooLarge, "the request body is too large",
			map[string]any{"limit": requestBodyLimit})
	case errors.As(err, &body):
		writeError(w, http.StatusBadRequest, messages.ErrorBadRequest, "the request body is not a workspace request", nil)
	default:
		h.answer(w, status, v, err)
	}
}

// createWorkspace creates a workspace of the calling instance, recorded as
// created by the app and, when the request forwards a valid identity of an
// account (appentry.OnBehalfOfHeader), for that account.
func (h *Handler) createWorkspace(w http.ResponseWriter, r *http.Request) {
	if !h.workspacesReady(w) {
		return
	}
	party := callerOf(r)
	var req dto.AppWorkspaceCreateRequest
	if err := decodeStrict(r, &req); err != nil {
		h.answerWorkspace(w, 0, nil, err)
		return
	}
	userID, ok := h.forwardedAccount(w, r, party, false)
	if !ok {
		return
	}
	out, err := h.ws.CreateWorkspace(r.Context(), party.ID, req, userID)
	h.answerWorkspace(w, http.StatusCreated, forApp(out), err)
}

// forApp is a workspace as an app sees it: without the actions the
// platform API offers no route for (the web terminal is the console's,
// GET /api/v1/app-workspaces/{id}/terminal).
func forApp(ws dto.AppWorkspace) dto.AppWorkspace {
	if slices.Contains(ws.Actions, apps.WorkspaceActionTerminal) {
		ws.Actions = slices.DeleteFunc(slices.Clone(ws.Actions), func(a string) bool { return a == apps.WorkspaceActionTerminal })
	}
	return ws
}

// forwardedAccount is the account the request forwards the identity of
// (0 for none), answering an invalid one 400; required refuses none.
func (h *Handler) forwardedAccount(w http.ResponseWriter, r *http.Request, party apps.CallParty, required bool) (uint, bool) {
	forwarded := strings.TrimSpace(r.Header.Get(appentry.OnBehalfOfHeader))
	if forwarded == "" && !required {
		return 0, true
	}
	reason := "missing"
	var id uint
	if forwarded != "" {
		id, reason = h.onBehalfOf(party, forwarded)
	}
	if reason != "" {
		writeError(w, http.StatusBadRequest, messages.ErrorAppOnBehalfOfInvalid,
			"the forwarded identity is not valid for this instance ("+reason+")",
			map[string]any{"reason": reason, "minutes": int(appentry.OnBehalfOfValidity / time.Minute)})
		return 0, false
	}
	return id, true
}

func (h *Handler) listWorkspaces(w http.ResponseWriter, r *http.Request) {
	if !h.workspacesReady(w) {
		return
	}
	out, err := h.ws.Workspaces(r.Context(), callerOf(r).ID)
	if out == nil {
		out = []dto.AppWorkspace{}
	}
	for i := range out {
		out[i] = forApp(out[i])
	}
	h.answer(w, http.StatusOK, dto.NewList(out), err)
}

// workspaceOptions answers what a form creating a workspace needs: nodes
// and their cards, models (?model=<ID>, repeated or comma-separated, marks
// the nodes that cannot read them), the storage mount grants and the
// bounds.
func (h *Handler) workspaceOptions(w http.ResponseWriter, r *http.Request) {
	if !h.workspacesReady(w) {
		return
	}
	var models []uint
	for _, raw := range r.URL.Query()["model"] {
		for _, v := range strings.Split(raw, ",") {
			n, err := strconv.ParseUint(strings.TrimSpace(v), 10, 32)
			if err != nil || n == 0 {
				writeFieldInvalid(w, "model", "must be a model ID")
				return
			}
			if !slices.Contains(models, uint(n)) {
				models = append(models, uint(n))
			}
		}
	}
	if len(models) > maxOptionModels {
		writeFieldInvalid(w, "model", "names more than "+strconv.Itoa(maxOptionModels)+" models")
		return
	}
	out, err := h.ws.WorkspaceOptions(r.Context(), callerOf(r).ID, models)
	h.answer(w, http.StatusOK, out, err)
}

// maxOptionModels bounds the models one options query checks on every node.
const maxOptionModels = 8

func (h *Handler) deleteWorkspace(w http.ResponseWriter, r *http.Request) {
	if !h.workspacesReady(w) {
		return
	}
	if err := h.ws.DeleteWorkspace(r.Context(), callerOf(r).ID, r.PathValue("id")); err != nil {
		h.answer(w, 0, nil, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// openWorkspacePort answers the one-time URL opening an http port, for the
// account whose identity the request forwards (required: the entry checks
// that account on every request).
func (h *Handler) openWorkspacePort(w http.ResponseWriter, r *http.Request) {
	if !h.workspacesReady(w) || h.entry == nil {
		writeError(w, http.StatusNotFound, messages.ErrorNotFound, "workspace ports are not served here", nil)
		return
	}
	party := callerOf(r)
	userID, ok := h.forwardedAccount(w, r, party, true)
	if !ok {
		return
	}
	id := r.PathValue("id")
	origin, err := h.ws.WorkspaceOrigin(party.ID, id)
	if err != nil {
		h.answer(w, 0, nil, err)
		return
	}
	if origin == "" {
		writeError(w, http.StatusConflict, messages.ErrorAppEntryNotConfigured,
			"the workspace's node recorded no server address to open its port at", nil)
		return
	}
	out, err := h.entry.PlatformWorkspaceTicket(r.Context(), party.ID, id, r.PathValue("name"), origin, userID)
	h.answer(w, http.StatusOK, out, err)
}

// workspaceTunnel carries a tcp port over a WebSocket.
func (h *Handler) workspaceTunnel(w http.ResponseWriter, r *http.Request) {
	if !h.workspacesReady(w) || h.entry == nil {
		writeError(w, http.StatusNotFound, messages.ErrorNotFound, "workspace ports are not served here", nil)
		return
	}
	party := callerOf(r)
	if err := h.entry.ServeWorkspaceTunnel(w, r, party.ID, r.PathValue("id"), r.PathValue("name"), "instance:"+party.Name); err != nil {
		h.answer(w, 0, nil, err)
	}
}

// readWorkspaceLogs reads the last tail lines of workspace id's container
// on its node; on failure the code says why (APP_JOB_LOGS_NONE: there is
// no container; APP_JOB_LOGS_UNAVAILABLE otherwise).
func readWorkspaceLogs(ctx context.Context, logs Logs, nodeUUID, id string, tail int) ([]string, string, error) {
	if logs == nil {
		return nil, proto.ErrorAppJobLogsUnavailable, errors.New("logs are not available on this server")
	}
	ctx, cancel := context.WithTimeout(ctx, logWait)
	defer cancel()
	answer, conn, err := logs.OpenAppJobLogs(ctx, nodeUUID, id)
	if err != nil {
		return nil, proto.ErrorAppJobLogsUnavailable, err
	}
	if answer.Code != "" {
		code := proto.ErrorAppJobLogsUnavailable
		if answer.Code == proto.ErrorAppJobLogsNone {
			code = proto.ErrorAppJobLogsNone
		}
		return nil, code, errors.New(answer.Code)
	}
	return readTail(ctx, conn, tail), "", nil
}

// workspaceLogs answers the last lines (?tail=, 1-200, default 200) of a
// workspace's container logs as plain text.
func (h *Handler) workspaceLogs(w http.ResponseWriter, r *http.Request) {
	if !h.workspacesReady(w) {
		return
	}
	tail := defaultLogTail
	if raw := r.URL.Query().Get("tail"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > maxLogTail {
			writeFieldInvalid(w, "tail", "must be an integer from 1 to "+strconv.Itoa(maxLogTail))
			return
		}
		tail = n
	}
	id := r.PathValue("id")
	nodeUUID, err := h.ws.WorkspaceNode(r.Context(), callerOf(r).ID, id)
	if err != nil {
		h.answer(w, 0, nil, err)
		return
	}
	lines, code, err := readWorkspaceLogs(r.Context(), h.logs, nodeUUID, id, tail)
	if err != nil {
		status := http.StatusServiceUnavailable
		if code == proto.ErrorAppJobLogsNone {
			status = http.StatusNotFound
		}
		writeError(w, status, code, "the logs of workspace "+id+" cannot be read", map[string]any{"id": id})
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	for _, line := range lines {
		_, _ = w.Write([]byte(line + "\n"))
	}
}
