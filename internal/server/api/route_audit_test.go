package api

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"gpuworks.ai/gpuworks/internal/server/auth"
)

// auditLines are the JSON log lines written to buf that carry audit=true.
func auditLines(t *testing.T, buf *bytes.Buffer) []map[string]any {
	t.Helper()
	var lines []map[string]any
	for _, raw := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		if raw == "" {
			continue
		}
		var line map[string]any
		if err := json.Unmarshal([]byte(raw), &line); err != nil {
			t.Fatalf("log line %q: %v", raw, err)
		}
		if line["audit"] == true {
			lines = append(lines, line)
		}
	}
	return lines
}

// auditRouter is a core router with the routes of the audited actions and
// one route of an action that is not audited, each answering status; the
// caller is given as managementAuth would give it.
func auditRouter(log *slog.Logger, claims auth.Claims, status int) http.Handler {
	r := chi.NewRouter()
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			next.ServeHTTP(w, req.WithContext(context.WithValue(req.Context(), identityKey{}, identity{claims: claims})))
		})
	})
	answer := func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) }
	r.Route("/api/v1", func(sub chi.Router) {
		core := coreRoutes{Router: sub, prefix: "/api/v1", log: log}
		core.Post("/images/{id}/nodes/{uuid}/sync", answer)
		core.Post("/models/register-url", answer)
		core.Post("/models/{id}/download", answer)
		core.Get("/models/{id}", answer)
		core.Post("/images/nodes/{uuid}/runtime-images/inspect", answer)
	})
	return r
}

// A write of an audited action logs one audit line after the handler: the
// action, the route and its targets, who made it and the status it ended
// with, failures included. Reads, writes of other actions and writes the
// action check refuses log none.
func TestAuditedActionWritesLogWhoWhatAndHowItEnded(t *testing.T) {
	member := auth.Claims{UserID: 7, Username: "ops", Role: "user", TenantID: auth.DefaultTenantID}
	for _, tc := range []struct {
		name   string
		method string
		path   string
		status int
		want   map[string]any
	}{
		{"image distributed to a node", http.MethodPost, "/api/v1/images/12/nodes/node-a/sync", http.StatusAccepted,
			map[string]any{"action": "images.distribute", "route": "/api/v1/images/{id}/nodes/{uuid}/sync", "id": "12", "uuid": "node-a", "status": float64(http.StatusAccepted)}},
		{"model registered", http.MethodPost, "/api/v1/models/register-url", http.StatusCreated,
			map[string]any{"action": "models.create", "route": "/api/v1/models/register-url", "status": float64(http.StatusCreated)}},
		{"model download that failed", http.MethodPost, "/api/v1/models/3/download", http.StatusConflict,
			map[string]any{"action": "models.distribute", "route": "/api/v1/models/{id}/download", "id": "3", "status": float64(http.StatusConflict)}},
	} {
		var buf bytes.Buffer
		router := auditRouter(slog.New(slog.NewJSONHandler(&buf, nil)), member, tc.status)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, nil))
		if rec.Code != tc.status {
			t.Fatalf("%s: %d, want %d", tc.name, rec.Code, tc.status)
		}
		lines := auditLines(t, &buf)
		if len(lines) != 1 {
			t.Fatalf("%s: %d audit lines, want 1: %s", tc.name, len(lines), buf.String())
		}
		line := lines[0]
		for key, want := range tc.want {
			if line[key] != want {
				t.Errorf("%s: %s = %v, want %v", tc.name, key, line[key], want)
			}
		}
		if line["user"] != "ops" || line["user_id"] != float64(7) || line["method"] != tc.method {
			t.Errorf("%s: caller %v/%v method %v, want ops/7 %s", tc.name, line["user"], line["user_id"], line["method"], tc.method)
		}
		if _, ok := line["uuid"]; ok && tc.want["uuid"] == nil {
			t.Errorf("%s: names a node the route has not: %v", tc.name, line)
		}
	}

	for _, tc := range []struct {
		name   string
		claims auth.Claims
		method string
		path   string
		status int
	}{
		{"a read of an audited resource", member, http.MethodGet, "/api/v1/models/3", http.StatusOK},
		{"a write of an action that is not audited", member, http.MethodPost, "/api/v1/images/nodes/node-a/runtime-images/inspect", http.StatusOK},
		{"a write the action check refuses", auth.Claims{Role: "user", TenantID: 2}, http.MethodPost, "/api/v1/images/12/nodes/node-a/sync", http.StatusOK},
		{"a write the handler refuses for permission", member, http.MethodPost, "/api/v1/images/12/nodes/node-a/sync", http.StatusForbidden},
	} {
		var buf bytes.Buffer
		router := auditRouter(slog.New(slog.NewJSONHandler(&buf, nil)), tc.claims, tc.status)
		router.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(tc.method, tc.path, nil))
		if lines := auditLines(t, &buf); len(lines) != 0 {
			t.Errorf("%s: logged %v, want nothing", tc.name, lines)
		}
	}
}

// Without a logger the audited routes are served as they are.
func TestAuditedWriteWithoutLoggerServes(t *testing.T) {
	member := auth.Claims{Role: "user", TenantID: auth.DefaultTenantID}
	rec := httptest.NewRecorder()
	auditRouter(nil, member, http.StatusAccepted).ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/models/3/download", nil))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("%d, want %d", rec.Code, http.StatusAccepted)
	}
}
