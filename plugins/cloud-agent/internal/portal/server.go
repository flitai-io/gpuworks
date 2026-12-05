package portal

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"gpuworks.ai/cloud-agent/internal/app"
	"gpuworks.ai/cloud-agent/internal/artifact"
	"gpuworks.ai/cloud-agent/internal/attachments"
	"gpuworks.ai/cloud-agent/internal/auth"
	"gpuworks.ai/cloud-agent/internal/cubesandbox"
	"gpuworks.ai/cloud-agent/internal/hermes"
	"gpuworks.ai/cloud-agent/internal/openclaw"
	"gpuworks.ai/cloud-agent/internal/store"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

type Server struct {
	Store              *store.Store
	Auth               *auth.Service
	Life               *app.Lifecycle
	Host               *app.Host
	Gateway            *openclaw.Client
	Hermes             *hermes.Client
	HermesSmallContext bool
	DefaultAgent       string
	Archives           *artifact.Manager
	Uploads            *attachments.Manager
	Shutdown           context.Context
	Runner             interface{ Notify() }
	EventKey           []byte
	Origin             string
	policyMu           sync.RWMutex
	taskMu             sync.Mutex
	taskIDs            map[string]struct{}
}

func jsonOut(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
func fail(w http.ResponseWriter, status int, e error) {
	jsonOut(w, status, struct {
		Error string `json:"error"`
	}{e.Error()})
}
func decode(w http.ResponseWriter, r *http.Request, v any) error {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	return d.Decode(v)
}
func (s *Server) Handler() http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, portalHTML)
	})
	m.HandleFunc("POST /api/v1/login", s.login)
	m.HandleFunc("POST /api/v1/logout", s.logout)
	m.HandleFunc("POST /api/v1/entry", s.authorize(s.entry))
	m.HandleFunc("GET /api/v1/me", s.authorize(s.me))
	m.HandleFunc("GET /api/v1/models", s.authorize(s.models))
	m.HandleFunc("GET /api/v1/workspaces", s.authorize(s.list))
	m.HandleFunc("POST /api/v1/workspaces", s.authorize(s.create))
	m.HandleFunc("GET /api/v1/workspaces/{id}", s.authorize(s.detail))
	m.HandleFunc("POST /api/v1/workspaces/{id}/wake", s.authorize(s.wake))
	m.HandleFunc("POST /api/v1/workspaces/{id}/chat", s.authorize(s.chat))
	m.HandleFunc("POST /api/v1/workspaces/{id}/runs", s.authorize(s.submitRun))
	m.HandleFunc("POST /api/v1/workspaces/{id}/attachments", s.authorize(s.uploadAttachment))
	m.HandleFunc("GET /api/v1/workspaces/{id}/attachments", s.authorize(s.listAttachments))
	m.HandleFunc("GET /api/v1/workspaces/{id}/attachments/{attachmentID}", s.authorize(s.downloadAttachment))
	m.HandleFunc("DELETE /api/v1/workspaces/{id}/attachments/{attachmentID}", s.authorize(s.deleteAttachment))
	m.HandleFunc("GET /api/v1/workspaces/{id}/events", s.authorize(s.events))
	m.HandleFunc("GET /api/v1/workspaces/{id}/events/stream", s.authorize(s.eventStream))
	m.HandleFunc("POST /api/v1/workspaces/{id}/reconcile", s.authorize(s.reconcileTasks))
	m.HandleFunc("POST /api/v1/workspaces/{id}/cancel", s.authorize(s.cancel))
	m.HandleFunc("GET /api/v1/workspaces/{id}/agent-history", s.authorize(s.agentHistory))
	m.HandleFunc("GET /api/v1/workspaces/{id}/export", s.authorize(s.export))
	m.HandleFunc("GET /api/v1/workspaces/{id}/artifacts", s.authorize(s.artifacts))
	m.HandleFunc("GET /api/v1/workspaces/{id}/artifacts/{task}/{file}", s.authorize(s.archivedFile))
	m.HandleFunc("GET /api/v1/workspaces/{id}/files", s.authorize(s.files))
	m.HandleFunc("GET /api/v1/workspaces/{id}/file", s.authorize(s.readFile))
	m.HandleFunc("PUT /api/v1/workspaces/{id}/file", s.authorize(s.writeFile))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; frame-ancestors 'none'")
		if r.Method != "GET" && r.Method != "HEAD" {
			origin := r.Header.Get("Origin")
			expected := s.portalOrigin()
			if expected == "" {
				scheme := "http"
				if r.TLS != nil {
					scheme = "https"
				}
				expected = scheme + "://" + r.Host
			}
			if origin != "" && origin != expected {
				fail(w, 403, errors.New("origin rejected"))
				return
			}
		}
		m.ServeHTTP(w, r)
	})
}

type handler func(http.ResponseWriter, *http.Request, store.User)

func (s *Server) authorize(next handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u, e := s.Auth.User(r)
		if e != nil {
			fail(w, 401, errors.New("sign in required"))
			return
		}
		next(w, r, u)
	}
}

type credentials struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

func (s *Server) register(w http.ResponseWriter, r *http.Request) {
	var c credentials
	if e := decode(w, r, &c); e != nil {
		fail(w, 400, e)
		return
	}
	if e := s.Auth.Register(r, c.Email, c.Password); e != nil {
		fail(w, 400, errors.New("registration failed; use a unique email and a password of 8 to 72 characters"))
		return
	}
	jsonOut(w, 201, struct {
		Registered bool `json:"registered"`
	}{true})
}
func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	var c credentials
	if e := decode(w, r, &c); e != nil {
		fail(w, 400, e)
		return
	}
	if e := s.Auth.Login(w, r, c.Email, c.Password); e != nil {
		fail(w, 401, e)
		return
	}
	jsonOut(w, 200, struct {
		Authenticated bool `json:"authenticated"`
	}{true})
}
func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if e := s.Auth.Logout(w, r); e != nil {
		fail(w, 500, e)
		return
	}
	jsonOut(w, 200, struct {
		Authenticated bool `json:"authenticated"`
	}{false})
}
func (s *Server) me(w http.ResponseWriter, r *http.Request, u store.User) {
	jsonOut(w, 200, struct {
		store.User
		DefaultAgent string `json:"default_agent"`
	}{u, s.defaultAgent()})
}
func (s *Server) models(w http.ResponseWriter, r *http.Request, _ store.User) {
	m, e := s.Host.Models(r.Context())
	if e != nil {
		fail(w, 503, e)
		return
	}
	jsonOut(w, 200, struct {
		Models       []app.Model `json:"models"`
		DefaultAgent string      `json:"default_agent"`
	}{s.availableModels(m), s.defaultAgent()})
}
func (s *Server) list(w http.ResponseWriter, r *http.Request, u store.User) {
	items, e := s.Store.Workspaces(r.Context(), u.ID)
	if e != nil {
		fail(w, 500, e)
		return
	}
	jsonOut(w, 200, items)
}
func (s *Server) create(w http.ResponseWriter, r *http.Request, u store.User) {
	kind := s.defaultAgent()
	var q struct {
		DeploymentID  string `json:"deployment_id"`
		InstanceID    string `json:"instance_id"`
		InstanceEpoch string `json:"instance_epoch"`
	}
	if e := decode(w, r, &q); e != nil {
		fail(w, 400, e)
		return
	}
	current, currentErr := s.Auth.User(r)
	if currentErr != nil || current.ID != u.ID {
		fail(w, 401, errors.New("session was revoked"))
		return
	}
	if (q.InstanceID == "") != (q.InstanceEpoch == "") {
		fail(w, 400, errors.New("instance_id and instance_epoch must be supplied together"))
		return
	}
	models, e := s.Host.Models(r.Context())
	if e != nil {
		fail(w, 409, e)
		return
	}
	model, e := s.workspaceModel(kind, models, q.DeploymentID, q.InstanceID, q.InstanceEpoch)
	if e != nil {
		fail(w, 409, e)
		return
	}
	ws := store.Workspace{AgentKind: kind, StorageKind: store.DefaultStorageKind(kind), ID: auth.ID(), UserID: u.ID, DeploymentID: q.DeploymentID, CreatedAt: time.Now().Unix(), Model: model}
	if e := s.Store.CreateWorkspace(r.Context(), ws); e != nil {
		fail(w, 500, e)
		return
	}
	jsonOut(w, 201, ws)
}
func (s *Server) owned(w http.ResponseWriter, r *http.Request, u store.User) (store.Workspace, bool) {
	ws, e := s.Store.Workspace(r.Context(), r.PathValue("id"), u.ID)
	if e != nil {
		fail(w, 404, errors.New("workspace not found"))
		return ws, false
	}
	return ws, true
}
func (s *Server) detail(w http.ResponseWriter, r *http.Request, u store.User) {
	ws, ok := s.owned(w, r, u)
	if !ok {
		return
	}
	messages := []store.Message{}
	var e error
	if r.URL.Query().Get("view") != "status" {
		messages, e = s.Store.Messages(r.Context(), ws.ID)
		if e != nil {
			fail(w, 500, e)
			return
		}
	}
	tasks, e := s.Store.Tasks(r.Context(), ws.ID)
	if e != nil {
		fail(w, 500, e)
		return
	}
	lease, leaseErr := s.Store.Lease(r.Context(), ws.ID)
	if leaseErr != nil && !errors.Is(leaseErr, sql.ErrNoRows) {
		fail(w, 500, leaseErr)
		return
	}
	active, e := s.Store.ActiveTasks(r.Context(), ws.ID)
	if e != nil {
		fail(w, 500, e)
		return
	}
	actions := workspaceActions{CanSubmit: true}
	if active {
		actions.CanSubmit = false
		actions.Reason = "已有任务执行中或等待终态确认。刷新页面不会重复提交，请查看任务进度。"
	}
	if lease.State == "unknown" {
		actions.CanSubmit = false
		actions.Reason = "工作空间状态正在确认，请稍后重试。"
	}
	if s.Life != nil && s.Life.IsDraining() {
		actions.CanSubmit = false
		actions.Reason = "插件正在保存，请稍后重试。"
	}
	jsonOut(w, 200, struct {
		Workspace store.Workspace  `json:"workspace"`
		Messages  []store.Message  `json:"messages"`
		Tasks     []store.Task     `json:"tasks"`
		Lease     store.Lease      `json:"lease"`
		Actions   workspaceActions `json:"actions"`
	}{ws, messages, tasks, lease, actions})
}
func (s *Server) wake(w http.ResponseWriter, r *http.Request, u store.User) {
	ws, ok := s.owned(w, r, u)
	if !ok {
		return
	}
	lease, e := s.Life.Wake(r.Context(), ws)
	if e != nil {
		fail(w, 503, e)
		return
	}
	jsonOut(w, 200, lease)
}
func (s *Server) access(w http.ResponseWriter, r *http.Request, u store.User) (store.Workspace, store.Lease, func(), bool) {
	if s.Auth == nil {
		fail(w, 401, errors.New("sign in required"))
		return store.Workspace{}, store.Lease{}, nil, false
	}
	current, e := s.Auth.User(r)
	if e != nil || current.ID != u.ID {
		fail(w, 401, errors.New("session was revoked"))
		return store.Workspace{}, store.Lease{}, nil, false
	}
	ws, ok := s.owned(w, r, u)
	if !ok {
		return ws, store.Lease{}, nil, false
	}
	lease, done, e := s.Life.Activity(r.Context(), ws)
	if e != nil {
		fail(w, 503, e)
		return ws, lease, nil, false
	}
	return ws, lease, done, true
}
func scope(ws store.Workspace) cubesandbox.Scope {
	return cubesandbox.Scope{WorkspaceID: ws.ID, OwnerID: ws.UserID}
}
func (s *Server) files(w http.ResponseWriter, r *http.Request, u store.User) {
	ws, l, done, ok := s.access(w, r, u)
	if !ok {
		return
	}
	defer done()
	files, e := s.Life.Runtime.Files(r.Context(), scope(ws), l.SandboxID, "/workspace")
	if e != nil {
		fail(w, 502, e)
		return
	}
	jsonOut(w, 200, files)
}
func filePath(r *http.Request) (string, error) {
	p := r.URL.Query().Get("path")
	if !strings.HasPrefix(p, "/workspace/") || strings.Contains(p, "..") || strings.ContainsRune(p, 0) {
		return "", errors.New("file must be inside /workspace")
	}
	return p, nil
}
func (s *Server) readFile(w http.ResponseWriter, r *http.Request, u store.User) {
	p, e := filePath(r)
	if e != nil {
		fail(w, 400, e)
		return
	}
	ws, l, done, ok := s.access(w, r, u)
	if !ok {
		return
	}
	defer done()
	data, e := s.Life.Runtime.ReadFile(r.Context(), scope(ws), l.SandboxID, p)
	if e != nil {
		fail(w, 502, e)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", "attachment; filename*=UTF-8''"+url.PathEscape(p[strings.LastIndex(p, "/")+1:]))
	_, _ = w.Write(data)
}
func (s *Server) writeFile(w http.ResponseWriter, r *http.Request, u store.User) {
	p, e := filePath(r)
	if e != nil {
		fail(w, 400, e)
		return
	}
	data, e := io.ReadAll(http.MaxBytesReader(w, r.Body, 4<<20))
	if e != nil {
		fail(w, 400, e)
		return
	}
	ws, l, done, ok := s.access(w, r, u)
	if !ok {
		return
	}
	defer done()
	if e = s.Life.Runtime.WriteFile(r.Context(), scope(ws), l.SandboxID, p, data); e != nil {
		fail(w, 502, e)
		return
	}
	jsonOut(w, 200, struct {
		Saved bool `json:"saved"`
	}{true})
}
func (s *Server) cancel(w http.ResponseWriter, r *http.Request, u store.User) {
	workspace, owned := s.owned(w, r, u)
	if !owned {
		return
	}
	current, authErr := s.Auth.User(r)
	if authErr != nil || current.ID != u.ID {
		fail(w, 401, errors.New("session was revoked"))
		return
	}
	queued, taskErr := s.Store.Tasks(r.Context(), workspace.ID)
	if taskErr != nil {
		fail(w, 500, taskErr)
		return
	}
	for _, task := range queued {
		if task.State != "queued" {
			continue
		}
		release, acquired := s.claimTask(task.ID)
		if !acquired {
			fail(w, 409, errors.New("task is preparing; retry cancellation after preparation"))
			return
		}
		// Shared ownership excludes a worker between preparation and dispatch.
		fresh, err := s.Store.TaskByID(r.Context(), task.ID)
		if err != nil {
			release()
			fail(w, 500, err)
			return
		}
		if fresh.State != "queued" {
			release()
			break
		}
		changed, err := s.Store.FinishRun(r.Context(), task.ID, "failed", "cancelled before native dispatch", "")
		release()
		if err != nil {
			fail(w, 500, err)
			return
		}
		jsonOut(w, 200, struct {
			Requested bool `json:"requested"`
			Confirmed bool `json:"confirmed"`
		}{true, changed})
		return
	}
	if workspace.AgentKind == "hermes" {
		s.cancelHermes(w, r, workspace)
		return
	}
	ws, l, done, ok := s.access(w, r, u)
	if !ok {
		return
	}
	defer done()
	params, _ := json.Marshal(struct {
		SessionKey string `json:"sessionKey"`
	}{"agent:main:" + ws.ID})
	command := fmt.Sprintf("openclaw gateway call chat.abort --json --timeout %d --params '%s'", openclaw.GatewayRPCTimeoutMS, string(params))
	result, e := s.Life.Runtime.Exec(r.Context(), scope(ws), l.SandboxID, cubesandbox.ExecRequest{Command: command, TimeoutSeconds: openclaw.GatewayCommandTimeoutSeconds})
	if e != nil {
		fail(w, 502, e)
		return
	}
	if result.ExitCode != 0 {
		fail(w, 502, errors.New("Gateway cancellation failed; task lease retained"))
		return
	}
	var resultPayload struct {
		Aborted *bool `json:"aborted"`
	}
	if e = json.Unmarshal([]byte(result.Stdout), &resultPayload); e != nil || resultPayload.Aborted == nil {
		fail(w, 502, errors.New("Gateway cancellation result could not be verified; task lease retained"))
		return
	}
	if !*resultPayload.Aborted {
		fail(w, 409, errors.New("Gateway reported no matching run; unresolved task lease retained"))
		return
	}
	tasks, e := s.Store.Tasks(r.Context(), ws.ID)
	if e != nil {
		fail(w, 500, e)
		return
	}
	for _, task := range tasks {
		if task.State == "running" || task.State == "unknown" {
			if e = s.Store.EndTask(r.Context(), task.ID, "unknown", "abort accepted; awaiting observed terminal confirmation"); e != nil {
				fail(w, 500, e)
				return
			}
		}
	}
	jsonOut(w, 202, struct {
		Requested bool `json:"requested"`
		Confirmed bool `json:"confirmed"`
	}{true, false})
}
func (s *Server) export(w http.ResponseWriter, r *http.Request, u store.User) {
	ws, ok := s.owned(w, r, u)
	if !ok {
		return
	}
	through, e := s.Store.LastMessageID(r.Context(), ws.ID)
	if e != nil {
		fail(w, 500, e)
		return
	}
	messages, e := s.Store.MessagePage(r.Context(), ws.ID, 0, through)
	if e != nil {
		fail(w, 500, e)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Disposition", "attachment; filename=conversation.json")
	if _, e = io.WriteString(w, "["); e != nil {
		return
	}
	first := true
	var after int64
	for {
		for _, message := range messages {
			if !first {
				if _, e = io.WriteString(w, ","); e != nil {
					return
				}
			}
			data, e := json.Marshal(message)
			if e != nil {
				return
			}
			if _, e = w.Write(data); e != nil {
				return
			}
			first = false
			after = message.ID
		}
		if len(messages) < store.ExportPageSize {
			break
		}
		messages, e = s.Store.MessagePage(r.Context(), ws.ID, after, through)
		if e != nil {
			return
		}
	}
	_, _ = io.WriteString(w, "]")
}

// Only call after Activity acquires task ownership; Access may resume through
// the upstream SDK and therefore must never be used by monitoring or reaping.
func (s *Server) gatewayAccess(ctx context.Context, scope cubesandbox.Scope, id string) (cubesandbox.Sandbox, error) {
	// Recovery and cancellation may hold RunningActivity without going through
	// Wake. Verify immutable storage before Access can hydrate credentials or
	// invoke SDK Connect (which would otherwise resume a paused resource).
	ws, err := s.Store.Workspace(ctx, scope.WorkspaceID, scope.OwnerID)
	if err != nil {
		return cubesandbox.Sandbox{}, err
	}
	observed, err := s.Life.Runtime.Observe(ctx, scope, id)
	if err != nil {
		return cubesandbox.Sandbox{}, err
	}
	if !observed.Known || !observed.Running || observed.ID != id {
		return cubesandbox.Sandbox{}, errors.New("Gateway requires the original already running sandbox")
	}
	if err = cubesandbox.ValidateStorageBinding(observed, ws.AgentKind, ws.StorageKind); err != nil {
		return cubesandbox.Sandbox{}, err
	}
	if provider, ok := s.Life.Runtime.(interface {
		Access(context.Context, cubesandbox.Scope, string) (cubesandbox.Sandbox, error)
	}); ok {
		actual, err := provider.Access(ctx, scope, id)
		if err != nil {
			return cubesandbox.Sandbox{}, err
		}
		if !actual.Known || !actual.Running || actual.ID != id {
			return cubesandbox.Sandbox{}, errors.New("Gateway identity changed during access")
		}
		if err = cubesandbox.ValidateStorageBinding(actual, ws.AgentKind, ws.StorageKind); err != nil {
			return cubesandbox.Sandbox{}, err
		}
		return actual, nil
	}
	return observed, nil
}

func (s *Server) SetOrigin(value string) {
	s.policyMu.Lock()
	defer s.policyMu.Unlock()
	s.Origin = value
}
func (s *Server) portalOrigin() string {
	s.policyMu.RLock()
	defer s.policyMu.RUnlock()
	return s.Origin
}

type workspaceActions struct {
	CanSubmit bool   `json:"can_submit"`
	Reason    string `json:"reason,omitempty"`
}
