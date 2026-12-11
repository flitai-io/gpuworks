package api

import (
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"gpuworks.ai/gpuworks/internal/server/auth"
)

// auditedActions are the core actions whose writes the server logs as
// audit lines: putting images and models on nodes and storages, and
// registering models. Each line is one write that passed its action check:
// who made it, which route and target, and the status it ended with.
// A write refused for permission (by the action check, or 401/403 from the
// handler) is not logged.
var auditedActions = map[auth.Action]bool{
	auth.ActionImagesDistribute: true,
	auth.ActionModelsCreate:     true,
	auth.ActionModelsDistribute: true,
}

// auditedWrite logs the writes of act on route method pattern after the
// handler answered. Reads (GET, HEAD, OPTIONS) pass unlogged; so does every
// request when log is nil.
func auditedWrite(log *slog.Logger, act auth.Action, method, pattern string, next http.Handler) http.Handler {
	if log == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isReadMethod(r.Method) {
			next.ServeHTTP(w, r)
			return
		}
		start := time.Now().UTC()
		ww := middleware.NewWrapResponseWriter(w, r.ProtoMajor)
		next.ServeHTTP(ww, r)
		status := ww.Status()
		if status == 0 {
			status = http.StatusOK
		}
		// A write refused for the caller's permission did nothing, as one
		// the action check refuses.
		if status == http.StatusUnauthorized || status == http.StatusForbidden {
			return
		}
		attrs := []any{"audit", true, "action", act.Name(), "method", r.Method, "route", pattern}
		for _, param := range []string{"id", "uuid"} {
			if v := chi.URLParam(r, param); v != "" {
				attrs = append(attrs, param, v)
			}
		}
		if id, ok := r.Context().Value(identityKey{}).(identity); ok {
			attrs = append(attrs, "user", id.claims.Username, "user_id", id.claims.UserID, "credential", id.credentialRef())
		}
		attrs = append(attrs, "status", status, "request_id", middleware.GetReqID(r.Context()), "ms", time.Since(start).Milliseconds())
		log.Info("core route write", attrs...)
	})
}
