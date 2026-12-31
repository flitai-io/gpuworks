package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// standbyBlockedNodeRoutes are the non-management agent, enrollment, and
// install endpoints that must stay closed while a shadow cluster is in fenced
// standby mode so agents from the live source control plane never split across
// Blue and Green before activation.
var standbyBlockedNodeRoutes = map[string]bool{
	"GET /api/v1/agent/connect":    true,
	"GET /install.sh":              true,
	"GET /kube/manifest.yaml":      true,
	"GET /slurm/setup.sh":          true,
	"POST /api/v1/kube/enroll":     true,
	"POST /api/v1/kube/conflict":   true,
	"POST /api/v1/slurm/enroll":    true,
	"POST /api/v1/slurm/gpu-nodes": true,
}

func (a *apiHandlers) standbyFenced() bool {
	return a.d.Health.Standby != nil && a.d.Health.Standby.Fenced()
}

func writeStandbyFenced(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
	WriteError(w, http.StatusServiceUnavailable,
		messages.Retryable(messages.ErrorClusterStandbyFenced, proto.ConnectRetryAfterSeconds*time.Second, nil,
			"shadow cluster is in fenced standby mode until activated").
			Because(proto.RefusalStandbyFenced))
}

// standbyGuard blocks agent connections and node enrollment endpoints while a
// shadow cluster is in fenced standby mode. When not fenced it costs a single
// atomic load.
func (a *apiHandlers) standbyGuard(routes chi.Routes) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !a.standbyFenced() {
				next.ServeHTTP(w, r)
				return
			}
			path := r.URL.RawPath
			if path == "" {
				path = r.URL.Path
			}
			if path == "" {
				path = "/"
			}
			pattern := routes.Find(chi.NewRouteContext(), r.Method, path)
			if standbyBlockedNodeRoutes[r.Method+" "+pattern] {
				writeStandbyFenced(w)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func (a *apiHandlers) getClusterStandby(w http.ResponseWriter, _ *http.Request) {
	var status dto.StandbyFenceStatus
	if a.d.Health.Standby != nil {
		status = a.d.Health.Standby.StandbyStatus()
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, status)
}

func (a *apiHandlers) postClusterStandbyActivate(w http.ResponseWriter, r *http.Request) {
	by := a.audit(r)
	if a.d.Health.Standby != nil {
		status, err := a.d.Health.Standby.ActivateStandby(r.Context(), by.ActorName, a.d.Store.SettingRowWriter(by))
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, status)
		return
	}
	// Fallback for API-only test rigs built without app.
	status := dto.StandbyFenceStatus{
		Fenced:    false,
		UpdatedAt: a.clock().UTC().Format(time.RFC3339),
		UpdatedBy: strings.TrimSpace(by.ActorName),
	}
	raw, err := json.Marshal(status)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if err := a.d.Store.SettingRowWriter(by)(r.Context(), string(store.SettingStandbyFence), string(raw), nil); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, status)
}

func (a *apiHandlers) getMaintenanceWriteFreeze(w http.ResponseWriter, _ *http.Request) {
	var status dto.WriteFreezeStatus
	if a.d.Health.Standby != nil {
		status = a.d.Health.Standby.WriteFreezeStatus()
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, status)
}

func (a *apiHandlers) putMaintenanceWriteFreeze(w http.ResponseWriter, r *http.Request) {
	var req dto.WriteFreezeRequest
	if !decodeJSONBodyAs(w, r, &req, jsonBody{}) {
		return
	}
	by := a.audit(r)
	if a.d.Health.Standby != nil {
		status, err := a.d.Health.Standby.SetWriteFreeze(r.Context(), req.Frozen, req.Reason, by.ActorName, a.d.Store.SettingRowWriter(by))
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, status)
		return
	}
	// Fallback for API-only test rigs built without app.
	status := dto.WriteFreezeStatus{
		Frozen:    req.Frozen,
		Reason:    strings.TrimSpace(req.Reason),
		UpdatedAt: a.clock().UTC().Format(time.RFC3339),
		UpdatedBy: strings.TrimSpace(by.ActorName),
	}
	raw, err := json.Marshal(status)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if err := a.d.Store.SettingRowWriter(by)(r.Context(), string(store.SettingWriteFreeze), string(raw), nil); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, status)
}
