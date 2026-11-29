package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	sdk "github.com/tencentcloud/CubeSandbox/sdk/go"
	"gpuworks.ai/cloud-agent/internal/app"
	"gpuworks.ai/cloud-agent/internal/artifact"
	"gpuworks.ai/cloud-agent/internal/attachments"
	"gpuworks.ai/cloud-agent/internal/auth"
	"gpuworks.ai/cloud-agent/internal/cubesandbox"
	"gpuworks.ai/cloud-agent/internal/harness"
	"gpuworks.ai/cloud-agent/internal/hermes"
	"gpuworks.ai/cloud-agent/internal/modelbudget"
	"gpuworks.ai/cloud-agent/internal/openclaw"
	"gpuworks.ai/cloud-agent/internal/portal"
	"gpuworks.ai/cloud-agent/internal/store"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type config struct {
	HermesCompatibilitySHA string     `json:"hermes_compatibility_sha256"`
	DefaultAgent           string     `json:"default_agent"`
	HermesTemplateID       string     `json:"hermes_template_id"`
	BrokerBaseURL          string     `json:"broker_base_url"`
	Origin                 string     `json:"origin"`
	SecureCookie           bool       `json:"secure_cookie"`
	BufferToolResponses    bool       `json:"buffer_tool_responses"`
	IdleSeconds            int        `json:"idle_seconds"`
	NodeID                 string     `json:"node_id"`
	NodeName               string     `json:"node_name"`
	CapacityCPU            int        `json:"capacity_cpu"`
	CapacityMemoryMiB      int        `json:"capacity_memory_mib"`
	Cube                   sdk.Config `json:"cube"`
}
type activeService struct {
	service *portal.Server
	broker  *portal.Broker
	runtime *cubesandbox.Client
	runner  *harness.Runner
}
type manager struct {
	state, key    string
	db            *store.Store
	uploads       *attachments.Manager
	host          *app.Host
	mu            sync.Mutex
	setupError    string
	cfg           config
	admission     sync.RWMutex
	maintenance   atomic.Bool
	shutdown      context.Context
	recoveryAfter string
	active        atomic.Pointer[activeService]
}

func validURL(raw string) bool {
	u, e := url.Parse(raw)
	return e == nil && u.Host != "" && (u.Scheme == "http" || u.Scheme == "https") && u.User == nil && u.RawQuery == "" && u.Fragment == ""
}
func validOrigin(raw string) bool {
	u, e := url.Parse(raw)
	if e != nil || !validURL(raw) || u.Path != "" || u.Opaque != "" || strings.ToLower(u.Host) != u.Host {
		return false
	}
	if (u.Scheme == "http" && u.Port() == "80") || (u.Scheme == "https" && u.Port() == "443") {
		return false
	}
	return u.Scheme+"://"+u.Host == raw
}
func (m *manager) activate(ctx context.Context, cfg config, persist bool) error {
	return m.configure(ctx, cfg, persist, func(start func()) { start() })
}

func (m *manager) configure(ctx context.Context, cfg config, persist bool, dispatch func(func())) error {
	if e := ctx.Err(); e != nil {
		return e
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.maintenance.Load() {
		return errMaintenance
	}
	if cfg.DefaultAgent == "" {
		cfg.DefaultAgent = "openclaw"
	} // Legacy configurations retain their native template.
	if cfg.HermesCompatibilitySHA != "" {
		digest, err := hex.DecodeString(cfg.HermesCompatibilitySHA)
		if err != nil || len(digest) != 32 || strings.ToLower(cfg.HermesCompatibilitySHA) != cfg.HermesCompatibilitySHA || cfg.HermesTemplateID == "" {
			return errors.New("Hermes compatibility requires an exact template and lowercase SHA-256 digest")
		}
	}
	if cfg.DefaultAgent != "openclaw" && cfg.DefaultAgent != "hermes" {
		return errors.New("unsupported default Agent")
	}
	if cfg.DefaultAgent == "hermes" && (cfg.HermesTemplateID == "" || cfg.HermesCompatibilitySHA == "") {
		return errors.New("Hermes requires its registered CubeSandbox template and compatibility manifest SHA-256")
	}
	if cfg.Cube.APIKey == "" && m.cfg.Cube.APIKey != "" {
		cfg.Cube.APIKey = m.cfg.Cube.APIKey
	}
	if cfg.Origin != "" && !validOrigin(cfg.Origin) {
		return errors.New("origin must be a canonical http(s) origin with no path, query, credentials or default port")
	}
	if cfg.IdleSeconds < 60 || !validURL(cfg.BrokerBaseURL) || !validURL(cfg.Cube.APIURL) || (cfg.DefaultAgent == "openclaw" && cfg.Cube.TemplateID == "") || cfg.NodeID == "" || cfg.NodeName == "" || cfg.CapacityCPU < 2 || cfg.CapacityMemoryMiB < 2048 {
		return errors.New("provide valid Cube and broker HTTP URLs, template, node identity, capacity >= 2 CPU / 2048 MiB, idle >= 60 seconds")
	}
	if m.active.Load() != nil {
		if reflect.DeepEqual(cfg, m.cfg) {
			return nil
		}
		if reflect.DeepEqual(cfg.Cube, m.cfg.Cube) && cfg.NodeID == m.cfg.NodeID && cfg.BrokerBaseURL == m.cfg.BrokerBaseURL && cfg.HermesTemplateID == m.cfg.HermesTemplateID && cfg.HermesCompatibilitySHA == m.cfg.HermesCompatibilitySHA {
			if persist {
				if e := m.saveConfig(ctx, cfg); e != nil {
					return e
				}
			}
			active := m.active.Load()
			active.service.Life.SetPolicy(time.Duration(cfg.IdleSeconds)*time.Second, min(cfg.CapacityCPU/2, cfg.CapacityMemoryMiB/2048))
			active.service.SetOrigin(cfg.Origin)
			active.service.SetDefaultAgent(cfg.DefaultAgent)
			active.service.Auth.SetSecure(cfg.SecureCookie)
			if active.broker != nil {
				active.broker.SetBufferToolResponses(cfg.BufferToolResponses)
			}
			m.cfg = cfg
			return nil
		}
		leases, e := m.db.Leases(ctx)
		if e != nil {
			return e
		}
		if len(leases) > 0 {
			templatesOnly, templateErr := templateConfigurationChange(ctx, m.db, m.cfg, cfg, leases)
			if templateErr != nil {
				return templateErr
			}
			if !credentialOnlyChange(m.cfg, cfg) && !templatesOnly {
				return errors.New("existing workspace leases retain their execution node; configuration replacement requires explicit workspace migration")
			}
			if e = rotationQuiescent(ctx, m.db, leases); e != nil {
				return e
			}
		}
	}
	previous := m.active.Load()
	swapped := false
	if previous != nil {
		if e := previous.service.Life.Drain(ctx); e != nil {
			return e
		}
		defer func() {
			if !swapped {
				previous.service.Life.ResumeAfterRejectedConfiguration()
			}
		}()
	}
	compatibility := map[string]string{}
	if cfg.HermesCompatibilitySHA != "" {
		compatibility[cfg.HermesTemplateID] = cfg.HermesCompatibilitySHA
	}
	runtime, e := cubesandbox.New(cubesandbox.Config{SDK: cfg.Cube, Secret: m.key, HermesCompatibilityTemplates: compatibility})
	if e != nil {
		return e
	}
	ok := false
	defer func() {
		if !ok {
			runtime.Close()
		}
	}()
	if previous != nil && credentialOnlyChange(m.cfg, cfg) {
		if e = verifyCredentialRotation(ctx, m.db, runtime); e != nil {
			return e
		}
	}
	if persist {
		probeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		if _, e = runtime.Reconcile(probeCtx, cubesandbox.Scope{WorkspaceID: "configuration-probe", OwnerID: "configuration-probe"}, "configuration-probe"); e != nil {
			return fmt.Errorf("Cube node verification failed: %w", e)
		}
		if _, e = m.host.Models(probeCtx); e != nil {
			return fmt.Errorf("GPUWorks model catalog verification failed: %w", e)
		}
	}

	broker := &portal.Broker{HostClient: m.host.InferenceClient(), HostToken: m.host.Token, Store: m.db, Secret: []byte(m.key)}
	life := &app.Lifecycle{Store: m.db, Runtime: runtime, Idle: time.Duration(cfg.IdleSeconds) * time.Second, TemplateID: cfg.Cube.TemplateID, HermesTemplateID: cfg.HermesTemplateID, Capacity: min(cfg.CapacityCPU/2, cfg.CapacityMemoryMiB/2048), Deployment: func(ctx context.Context, w store.Workspace) (cubesandbox.Deployment, error) {
		model, e := m.host.ModelBinding(ctx, w.DeploymentID, w.Model.InstanceEpoch)
		if e != nil {
			return cubesandbox.Deployment{}, e
		}
		if model.InstanceEpoch != w.Model.InstanceEpoch || w.Model.InstanceEpoch == "" {
			return cubesandbox.Deployment{}, errors.New("selected deployment instance changed; explicit reselection required")
		}
		return cubesandbox.Deployment{AgentKind: w.AgentKind, ID: model.DeploymentID, InstanceEpoch: model.InstanceEpoch, Endpoint: strings.TrimRight(cfg.BrokerBaseURL, "/") + "/v1", Model: w.Model.Model, APIKey: broker.Token(w), ContextWindow: w.Model.ContextWindow, MaxTokens: modelbudget.Output(w.Model.ContextWindow, w.Model.MaxOutputTokens)}, nil
	}}
	broker.SetBufferToolResponses(cfg.BufferToolResponses)
	broker.Life = life
	service := &portal.Server{DefaultAgent: cfg.DefaultAgent, HermesSmallContext: cfg.HermesCompatibilitySHA != "", Shutdown: m.shutdown, Uploads: m.uploads, EventKey: []byte(m.key), Archives: &artifact.Manager{Root: filepath.Join(m.state, "archives")}, Store: m.db, Auth: &auth.Service{Store: m.db, Secure: cfg.SecureCookie}, Life: life, Host: m.host, Hermes: &hermes.Client{HTTP: &http.Client{Transport: runtime.HTTPTransport(), Timeout: 30 * time.Minute}}, Gateway: &openclaw.Client{HTTP: &http.Client{Transport: runtime.HTTPTransport(), Timeout: 30 * time.Minute}}, Origin: cfg.Origin}
	if persist {
		if e = m.saveConfig(ctx, cfg); e != nil {
			return e
		}
	}

	process := m.shutdown
	if process == nil {
		process = context.Background()
	}
	runner, startRunner, e := service.PrepareRunner(process)
	if e != nil {
		return e
	}
	// The old lifecycle is drained. Join its workers before the new generation
	// can dispatch through the broker; ownership maps are generation-local.
	if previous != nil && previous.runner != nil {
		_ = previous.runner.Stop(context.Background())
	}
	old := m.active.Swap(&activeService{service: service, broker: broker, runtime: runtime, runner: runner})
	dispatch(startRunner)
	swapped = true
	m.setupError = ""
	m.cfg = cfg
	ok = true
	if old != nil {
		old.runtime.Close()
	}
	return nil
}
func (m *manager) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead && r.URL.Path != "/v1/chat/completions" {
		if !m.admission.TryRLock() {
			http.Error(w, errMaintenance.Error(), http.StatusServiceUnavailable)
			return
		}
		defer m.admission.RUnlock()
		if m.maintenance.Load() {
			http.Error(w, errMaintenance.Error(), http.StatusServiceUnavailable)
			return
		}
	}
	active := m.active.Load()
	if active == nil {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(503)
		_, _ = w.Write([]byte("<!doctype html><title>云端 Agent</title><h1>等待管理员配置执行节点</h1><p>请在 GPUWorks 设置的云端 Agent 插件页面配置 CubeSandbox 标准服务。</p>"))
		return
	}
	if r.URL.Path == "/v1/chat/completions" {
		active.broker.ServeHTTP(w, r)
		return
	}
	active.service.Handler().ServeHTTP(w, r)
}
func reply(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
func (m *manager) admin() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/healthz", "/v1/health":
			reply(w, 200, struct {
				Protocol      string `json:"protocol"`
				ID            string `json:"id"`
				Version       string `json:"version"`
				Ready         bool   `json:"ready"`
				SetupRequired bool   `json:"setup_required"`
			}{"gpuworks.plugin/v1", "cloud-agent", "0.3.2", true, m.active.Load() == nil})
		case "/v1/admin/portal":
			m.mu.Lock()
			origin := m.cfg.Origin
			m.mu.Unlock()
			reply(w, http.StatusOK, struct {
				URL string `json:"url"`
			}{origin})
		case "/v1/admin/config":
			if r.Method == "GET" {
				m.mu.Lock()
				setupRequired, setupError := m.active.Load() == nil, m.setupError
				cfg := m.cfg
				cfg.Cube.APIKey = ""
				m.mu.Unlock()
				reply(w, 200, struct {
					SetupRequired bool   `json:"setup_required"`
					Error         string `json:"error,omitempty"`
					Config        config `json:"config"`
					Defaults      config `json:"defaults"`
					Limits        struct {
						MinCPU         int `json:"min_cpu"`
						MinMemoryMiB   int `json:"min_memory_mib"`
						MinIdleSeconds int `json:"min_idle_seconds"`
					} `json:"limits"`
				}{setupRequired, setupError, cfg, config{DefaultAgent: "hermes", IdleSeconds: 900, CapacityCPU: 2, CapacityMemoryMiB: 2048, Cube: sdk.Config{ProxyPortHTTP: 80, SandboxDomain: "cube.app"}}, struct {
					MinCPU         int `json:"min_cpu"`
					MinMemoryMiB   int `json:"min_memory_mib"`
					MinIdleSeconds int `json:"min_idle_seconds"`
				}{2, 2048, 60}})
				return
			}
			if r.Method != "PUT" {
				w.WriteHeader(405)
				return
			}
			var cfg config
			d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
			d.DisallowUnknownFields()
			if e := d.Decode(&cfg); e != nil {
				reply(w, 400, struct {
					Error string `json:"error"`
				}{e.Error()})
				return
			}
			if e := m.activate(r.Context(), cfg, true); e != nil {
				reply(w, 409, struct {
					Error string `json:"error"`
				}{e.Error()})
				return
			}
			reply(w, 200, struct {
				Configured bool `json:"configured"`
			}{true})
		case "/v1/lifecycle/drain":
			if active := m.active.Load(); active != nil {
				active.service.Admin().ServeHTTP(w, r)
			} else if r.Header.Get("X-Gpuworks-Plugin-Token") == m.host.Token && m.host.Token != "" {
				w.WriteHeader(204)
			} else {
				w.WriteHeader(401)
			}
		case "/v1/admin/ui":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(portal.AdminUI()))
		default:
			if active := m.active.Load(); active != nil {
				active.service.Admin().ServeHTTP(w, r)
			} else {
				reply(w, 503, struct {
					Error string `json:"error"`
				}{"setup_required"})
			}
		}
	})
}

func (m *manager) saveConfig(ctx context.Context, cfg config) error {
	if e := ctx.Err(); e != nil {
		return e
	}
	data, e := json.MarshalIndent(cfg, "", "  ")
	if e != nil {
		return e
	}
	path := filepath.Join(m.state, "config.json")
	temp := path + ".new"
	file, e := os.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
	if e != nil {
		return e
	}
	if _, e = file.Write(data); e == nil {
		e = file.Sync()
	}
	closeErr := file.Close()
	if e != nil {
		return e
	}
	if closeErr != nil {
		return closeErr
	}
	if e = ctx.Err(); e != nil {
		_ = os.Remove(temp)
		return e
	}
	if e = os.Rename(temp, path); e != nil {
		return e
	}
	dir, e := os.Open(m.state)
	if e != nil {
		return e
	}
	defer dir.Close()
	return dir.Sync()
}
