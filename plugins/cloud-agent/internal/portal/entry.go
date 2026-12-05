package portal

import (
	"database/sql"
	"errors"
	"gpuworks.ai/cloud-agent/internal/auth"
	"gpuworks.ai/cloud-agent/internal/store"
	"net/http"
	"time"
)

func (s *Server) entry(w http.ResponseWriter, r *http.Request, u store.User) {
	kind := s.defaultAgent()
	ws, e := s.Store.RecentAgentStorageWorkspace(r.Context(), u.ID, kind, store.DefaultStorageKind(kind))
	if errors.Is(e, sql.ErrNoRows) {
		models, err := s.Host.Models(r.Context())
		if err != nil {
			fail(w, 503, err)
			return
		}
		var selected *store.ModelSnapshot
		for i := range models {
			if ready, _ := s.agentModelAvailability(kind, models[i]); ready {
				selected = &models[i]
				break
			}
		}
		if selected == nil {
			fail(w, 409, errors.New("no ready GPUWorks model deployment is available; administrator action required"))
			return
		}
		ws, e = s.Store.EnsureWorkspace(r.Context(), store.Workspace{AgentKind: kind, StorageKind: store.DefaultStorageKind(kind), ID: auth.ID(), UserID: u.ID, DeploymentID: selected.DeploymentID, CreatedAt: time.Now().Unix(), Model: *selected})
	}
	if e != nil {
		fail(w, 500, e)
		return
	}
	if r.URL.Query().Get("prepare") == "1" {
		jsonOut(w, 200, struct {
			Workspace store.Workspace `json:"workspace"`
		}{ws})
		return
	}
	if e = s.ReconcileWorkspace(r.Context(), ws); e != nil {
		fail(w, 503, e)
		return
	}
	lease, e := s.Life.Wake(r.Context(), ws)
	if e != nil {
		fail(w, 503, e)
		return
	}
	jsonOut(w, 200, struct {
		Workspace store.Workspace `json:"workspace"`
		Lease     store.Lease     `json:"lease"`
	}{ws, lease})
}
