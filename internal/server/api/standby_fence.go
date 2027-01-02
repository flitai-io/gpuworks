package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/inferenceapi"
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
	"GET /kube/check.sh":           true,
	"GET /slurm/setup.sh":          true,
	"GET /slurm/check.sh":          true,
	"GET /slurm/token-status":      true,
	"POST /api/v1/kube/enroll":     true,
	"POST /api/v1/kube/conflict":   true,
	"POST /api/v1/slurm/enroll":    true,
	"POST /api/v1/slurm/gpu-nodes": true,
}

// standbyAuthRoutes are the non-read authentication routes permitted while a
// control plane is standby-fenced or maintenance write-frozen so an operator
// can sign in to inspect state and activate/unfreeze.
var standbyAuthRoutes = map[string]bool{
	"POST /api/v1/auth/login":                     true,
	"POST /api/v1/auth/login/mfa":                 true,
	"POST /api/v1/auth/login/mfa/totp/enrollment": true,
	"POST /api/v1/auth/login/mfa/totp":            true,
	"POST /api/v1/auth/logout":                    true,
	"POST /api/v1/auth/activity":                  true,
	"POST /api/v1/auth/step-up":                   true,
}

func (a *apiHandlers) standbyFenced() bool {
	return a.d.Health.Standby != nil && a.d.Health.Standby.Fenced()
}

func (a *apiHandlers) writeFrozen() bool {
	return a.d.Health.Standby != nil && a.d.Health.Standby.Frozen()
}

// standbyAllows enforces a strict allowlist during fenced standby mode: only
// non-mutating reads (excluding changing reads and node check scripts), auth
// sign-in/session routes, and POST /api/v1/cluster/standby/activate pass.
func standbyAllows(method, pattern string, signIn bool) bool {
	key := method + " " + pattern
	if key == "POST /api/v1/cluster/standby/activate" || signIn || standbyAuthRoutes[key] {
		return true
	}
	if standbyBlockedNodeRoutes[key] || platformChangingReads[key] {
		return false
	}
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return pattern != "/v1/*" && pattern != "/serve/*" && pattern != "/api/v1/playground/v1/*"
	}
	return false
}

// writeFreezeAllows enforces a strict allowlist during maintenance write-freeze:
// data-plane inference (/v1, /serve, /playground/v1 — excluding /v1/files and
// /v1/batches mutations that write to gpuworks.db and batch-files/), existing
// agent sessions, health/readiness probes, non-mutating reads, auth sign-in
// routes, and PUT /api/v1/maintenance/write-freeze remain open; every other
// write (including upkeep, reducing, recovery mutations, enrollment, and
// notices/read) is blocked.
func writeFreezeAllows(method, pattern, decodedPath, escapedPath string, class platformClass, signIn bool) bool {
	key := method + " " + pattern
	if key == "PUT /api/v1/maintenance/write-freeze" || signIn || standbyAuthRoutes[key] {
		return true
	}
	if class == platformServe {
		if method != http.MethodGet && method != http.MethodHead && method != http.MethodOptions {
			target := decodedPath
			if _, rest, _, ok := inferenceapi.SplitServePath(escapedPath); ok {
				target = rest
			}
			if target == "/v1/files" || strings.HasPrefix(target, "/v1/files/") || target == "/v1/batches" || strings.HasPrefix(target, "/v1/batches/") {
				return false
			}
		}
		return true
	}
	if key == "GET /api/v1/agent/connect" || key == "GET /healthz" || key == "GET /api/v1/healthz" || key == "GET /api/v1/readyz" || key == "GET /api/v1/entry-proof" {
		return true
	}
	if platformChangingReads[key] {
		return false
	}
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return true
	}
	return false
}

// WriteStandbyFenced writes the standard 503 CLUSTER_STANDBY_FENCED refusal
// used by both api handlers and the dqlite member ingress layer.
func WriteStandbyFenced(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
	WriteError(w, http.StatusServiceUnavailable,
		messages.Retryable(messages.ErrorClusterStandbyFenced, proto.ConnectRetryAfterSeconds*time.Second, nil,
			"shadow cluster is in fenced standby mode until activated").
			Because(proto.RefusalStandbyFenced))
}

func writeStandbyFenced(w http.ResponseWriter) { WriteStandbyFenced(w) }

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

const maxWriteFreezeReasonRunes = 512

func (a *apiHandlers) settingRowWriterWithRetry(by store.Audit) func(ctx context.Context, key, raw string, committed func()) error {
	return func(ctx context.Context, key, raw string, committed func()) error {
		return setSettingWithWriteRetry(ctx, a.d.Store.RuntimeBackend(), by, func(callCtx context.Context, audit store.Audit) error {
			return a.d.Store.SettingRowWriterIfChanged(audit)(callCtx, key, raw, committed)
		}, settingsWriteRetryBudget)
	}
}

func (a *apiHandlers) postClusterStandbyActivate(w http.ResponseWriter, r *http.Request) {
	by := a.audit(r)
	baseWriter := a.settingRowWriterWithRetry(by)
	if a.d.Health.Standby != nil {
		wrote := false
		writer := func(ctx context.Context, key, raw string, committed func()) error {
			wrote = true
			return baseWriter(ctx, key, raw, committed)
		}
		status, err := a.d.Health.Standby.ActivateStandby(r.Context(), by.ActorName, writer)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		if !wrote {
			by.Mark.NoteUnchanged()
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
	if err := baseWriter(r.Context(), string(store.SettingStandbyFence), string(raw), nil); err != nil {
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
	if req.Frozen == nil {
		writeProductError(w, http.StatusBadRequest, ErrorFieldInvalid, "frozen is required", map[string]any{"field": "frozen"})
		return
	}
	reason := strings.TrimSpace(req.Reason)
	if len([]rune(reason)) > maxWriteFreezeReasonRunes {
		writeProductError(w, http.StatusBadRequest, ErrorFieldInvalid, "reason is too long", map[string]any{"field": "reason", "detail": "max 512 characters"})
		return
	}
	by := a.audit(r)
	baseWriter := a.settingRowWriterWithRetry(by)
	if a.d.Health.Standby != nil {
		wrote := false
		writer := func(ctx context.Context, key, raw string, committed func()) error {
			wrote = true
			return baseWriter(ctx, key, raw, committed)
		}
		status, err := a.d.Health.Standby.SetWriteFreeze(r.Context(), *req.Frozen, reason, by.ActorName, writer)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		if !wrote {
			by.Mark.NoteUnchanged()
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, status)
		return
	}
	// Fallback for API-only test rigs built without app.
	status := dto.WriteFreezeStatus{
		Frozen:    *req.Frozen,
		Reason:    reason,
		UpdatedAt: a.clock().UTC().Format(time.RFC3339),
		UpdatedBy: strings.TrimSpace(by.ActorName),
	}
	raw, err := json.Marshal(status)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if err := baseWriter(r.Context(), string(store.SettingWriteFreeze), string(raw), nil); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, status)
}
