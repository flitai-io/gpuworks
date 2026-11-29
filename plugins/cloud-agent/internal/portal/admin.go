package portal

import (
	"crypto/hmac"
	"errors"
	"gpuworks.ai/cloud-agent/internal/cubesandbox"
	"gpuworks.ai/cloud-agent/internal/store"
	"net/http"
	"time"
)

type Instance struct {
	Workspace    *store.Workspace     `json:"workspace,omitempty"`
	Lease        store.Lease          `json:"lease"`
	Metrics      *cubesandbox.Metrics `json:"metrics,omitempty"`
	MetricsError string               `json:"metrics_error,omitempty"`
}

func (s *Server) Admin() http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("POST /v1/admin/accounts", s.register)
	m.HandleFunc("POST /v1/lifecycle/drain", func(w http.ResponseWriter, r *http.Request) {
		if !hmac.Equal([]byte(r.Header.Get("X-Gpuworks-Plugin-Token")), []byte(s.Host.Token)) || s.Host.Token == "" {
			fail(w, 401, errors.New("invalid plugin token"))
			return
		}
		if e := s.Life.Drain(r.Context()); e != nil {
			fail(w, 409, e)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	m.HandleFunc("GET /v1/health", func(w http.ResponseWriter, r *http.Request) {
		jsonOut(w, 200, struct {
			Protocol string `json:"protocol"`
			ID       string `json:"id"`
			Version  string `json:"version"`
			Ready    bool   `json:"ready"`
		}{"gpuworks.plugin/v1", "cloud-agent", "0.3.2", true})
	})
	m.HandleFunc("GET /v1/admin/ui", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(adminHTML))
	})
	m.HandleFunc("GET /v1/admin/overview", func(w http.ResponseWriter, r *http.Request) {
		users, e := s.Store.Users(r.Context())
		if e != nil {
			fail(w, 500, e)
			return
		}
		leases, e := s.Store.Leases(r.Context())
		if e != nil {
			fail(w, 500, e)
			return
		}
		runs, e := s.Store.RunCounts(r.Context())
		if e != nil {
			fail(w, 500, errors.New("could not read task counts"))
			return
		}
		models, modelErr := s.Host.Models(r.Context())
		instances := []Instance{}
		for _, l := range leases {
			item := Instance{Lease: l}
			ws, e := s.Store.WorkspaceByID(r.Context(), l.WorkspaceID)
			if e == nil {
				item.Workspace = &ws
			}
			if e == nil && l.State == "running" {
				metrics, e := s.Life.Runtime.Metrics(r.Context(), scope(ws), l.SandboxID)
				if e == nil {
					item.Metrics = &metrics
				} else {
					item.MetricsError = e.Error()
				}
			}
			instances = append(instances, item)
		}
		modelError := ""
		if modelErr != nil {
			modelError = modelErr.Error()
		}
		jsonOut(w, 200, struct {
			Users       []store.User    `json:"users"`
			Runs        store.RunCounts `json:"runs"`
			Instances   []Instance      `json:"instances"`
			Models      any             `json:"models"`
			ModelError  string          `json:"model_error,omitempty"`
			IdleSeconds int64           `json:"idle_seconds"`
			ObservedAt  int64           `json:"observed_at"`
			ReadOnly    bool            `json:"read_only"`
		}{users, runs, instances, s.availableModels(models), modelError, int64(s.Life.IdleDuration().Seconds()), time.Now().Unix(), true})
	})
	return m
}
