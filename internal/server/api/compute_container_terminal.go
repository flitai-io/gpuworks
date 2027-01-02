package api

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/computecontainer"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/server/webterm"
)

// computeContainerTerminalCheck is how often an open terminal's caller is checked
// again. There may be one per container, so it is not as often as a node's.
const computeContainerTerminalCheck = 5 * time.Second

// computeContainerTerminal serves GET /api/v1/compute-containers/{id}/terminal,
// a WebSocket like a node's terminal: a shell in the container for everyone who
// may connect to it. A plain GET opens nothing and answers 204, or why a
// terminal would be refused: a browser cannot read that off a failed handshake.
func (a *apiHandlers) computeContainerTerminal(w http.ResponseWriter, r *http.Request) {
	id, ok := a.requestIdentity(w, r)
	if !ok || !a.terminalsOn(w) {
		return
	}
	if maxMode := a.serverSettings().WebTermMaxMode(); !webTermModeAllows(maxMode, proto.TermTargetContainer) {
		writeWebTermRestrictedByServerConfig(w, proto.TermTargetContainer, maxMode)
		return
	}
	cc, err := a.d.ComputeContainers.Allow(a.computeContainerCaller(r), chi.URLParam(r, "id"), computecontainer.ActionConnect)
	if err != nil {
		WriteComputeContainerError(w, r, err)
		return
	}
	node, err := a.d.Store.NodeByID(cc.NodeID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if !a.terminalNodeOnline(w, node.UUID) {
		return
	}
	if !a.checkWebTermGuardAdmission(w, r, id.claims, node.UUID, proto.TermTargetContainer) {
		return
	}
	object := store.ComputeContainerAuditObject(cc)
	req := webterm.Request{
		UserID: id.claims.UserID, Username: id.claims.Username,
		NodeUUID: node.UUID, Target: proto.TermTargetContainer, Ref: cc.ID, ComputeContainer: true,
		BindSessions: store.BindWebTermAudit(r.Context(), a.audit(r), &object),
	}
	if r.Header.Get("Upgrade") == "" {
		if err := a.d.Terminal.Sessions.Admits(req); err != nil {
			writeErr(w, terminalStatus(err), err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	a.serveTerminal(w, r, req, terminalAccess{
		every: computeContainerTerminalCheck,
		check: func(ctx context.Context) streamAccess {
			return a.streamAccessOf(r.WithContext(ctx), func(claims auth.Claims) streamAccess {
				return a.mayConnect(claims, cc.ID)
			})
		},
		policy: func() bool {
			return a.d.Store.TerminalSettings().Enabled &&
				webTermModeAllows(a.serverSettings().WebTermMaxMode(), proto.TermTargetContainer)
		},
	})
}

// mayConnect reports whether claims may still connect to compute container id.
func (a *apiHandlers) mayConnect(claims auth.Claims, id string) streamAccess {
	if !claims.May(auth.ActionComputeContainersConnect) {
		return streamRefused
	}
	_, err := a.d.ComputeContainers.Allow(computecontainer.CallerOf(claims), id, computecontainer.ActionConnect)
	var refused *messages.ProductError
	switch {
	case err == nil:
		return streamAllowed
	case errors.As(err, &refused):
		return streamRefused
	}
	return streamUnchecked
}

// openComputeContainerPort serves POST
// /api/v1/compute-containers/{id}/ports/{port}/open.
func (a *apiHandlers) openComputeContainerPort(w http.ResponseWriter, r *http.Request) {
	id, ok := a.requestIdentity(w, r)
	if !ok {
		return
	}
	cc, open, err := a.d.ComputeContainers.OpenPort(a.computeContainerCaller(r), id.claims.SessionID, chi.URLParam(r, "id"), pathPort(r))
	if err != nil {
		WriteComputeContainerError(w, r, err)
		return
	}
	// The way in is handed out only once that is recorded.
	if err := a.d.Store.AppendAudit(r.Context(), a.audit(r), store.ComputeContainerAuditObject(cc), store.AuditResultOK, ""); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, open)
}
