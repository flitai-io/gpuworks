package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/provision"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/server/store/marketstate"
	"gpuworks.ai/gpuworks/internal/server/usagereport"
	"gpuworks.ai/gpuworks/internal/server/webterm"
)

func init() {
	const retryNodeUUID = "0123456789abcdef0123456789abcdef"

	platformCases := map[string][]auditCase{
		"PUT /api/v1/access-address": {{
			deps: func(d *Deps) { d.Server = &auditPlatformServer{st: d.Store} },
			request: func(*testing.T, *tokenRig) (string, string, auditCaseObject) {
				return "/api/v1/access-address", `{"url":"https://console.example.com:8443"}`, settingObject(store.SettingAccessAddress)
			},
		}},
		"DELETE /api/v1/access-address": {{
			deps: func(d *Deps) { d.Server = &auditPlatformServer{st: d.Store} },
			request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
				if err := rig.st.SetAccessAddress(t.Context(), "https://console.example.com:8443", nil); err != nil {
					t.Fatal(err)
				}
				return "/api/v1/access-address", "", settingObject(store.SettingAccessAddress)
			},
		}},
		"POST /api/v1/access-address/check": {{
			afterEffect: true,
			deps:        func(d *Deps) { d.Server = &auditPlatformServer{st: d.Store} },
			request: func(*testing.T, *tokenRig) (string, string, auditCaseObject) {
				return "/api/v1/access-address/check", `{"url":"https://console.example.com:8443"}`, settingObject(store.SettingAccessAddress)
			},
		}},
		"POST /api/v1/access-address/retry": {{
			afterEffect: true,
			deps:        func(d *Deps) { d.Server = &auditPlatformServer{st: d.Store, retryNode: retryNodeUUID} },
			request: func(*testing.T, *tokenRig) (string, string, auditCaseObject) {
				return "/api/v1/access-address/retry", `{"node_uuids":["` + retryNodeUUID + `"]}`, auditCaseObject{kind: "node", id: retryNodeUUID, name: retryNodeUUID}
			},
		}},
		"PATCH /api/v1/branding": {{
			request: func(*testing.T, *tokenRig) (string, string, auditCaseObject) {
				return "/api/v1/branding", `{"product_name":"` + auditSentinel + `"}`, settingObject(store.SettingBranding)
			},
		}},
		"POST /api/v1/terminal/sessions/{id}/disconnect": {{
			afterEffect: true,
			deps: func(d *Deps) {
				mgr := webterm.New(d.Store.WebTermRepo())
				d.Terminal.Sessions = mgr
			},
			request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
				sess, err := rig.deps.Terminal.Sessions.Begin(webterm.Request{UserID: 1, Username: "admin", NodeUUID: "n-1", Target: "host"})
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = sess.Close(webterm.ReasonAdminDisconnected) })
				idStr := fmt.Sprintf("%d", sess.ID)
				return "/api/v1/terminal/sessions/" + idStr + "/disconnect", "", auditCaseObject{kind: "terminal_session", id: idStr}
			},
		}},
		"POST /api/v1/terminal/sessions/disconnect-all": {{
			afterEffect: true,
			deps: func(d *Deps) {
				mgr := webterm.New(d.Store.WebTermRepo())
				d.Terminal.Sessions = mgr
			},
			request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
				sess, err := rig.deps.Terminal.Sessions.Begin(webterm.Request{UserID: 1, Username: "admin", NodeUUID: "n-1", Target: "host"})
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = sess.Close(webterm.ReasonAdminDisconnected) })
				return "/api/v1/terminal/sessions/disconnect-all", "", auditCaseObject{}
			},
		}},
		"PUT /api/v1/data-retention": {{
			deps: func(d *Deps) { d.Analytics = &auditAnalytics{st: d.Store} },
			request: func(*testing.T, *tokenRig) (string, string, auditCaseObject) {
				body := `{"metrics_hours":72,"logs_hours":48,"request_log_days":14,"request_log_max_mb":256,"usage_hourly_days":30,"usage_daily_days":90,"stats_hourly_days":30,"stats_daily_days":90,"quality":true,"gpu":true,"gpu_time":true,"time_zone":"UTC"}`
				return "/api/v1/data-retention", body, settingObject(store.SettingDataRetention)
			},
		}},
		"PUT /api/v1/mcp/settings": {{
			request: func(*testing.T, *tokenRig) (string, string, auditCaseObject) {
				return "/api/v1/mcp/settings", `{"enabled":true}`, settingObject(store.SettingMCPEnabled)
			},
		}},
		"PATCH /api/v1/security/settings": {{
			request: func(*testing.T, *tokenRig) (string, string, auditCaseObject) {
				return "/api/v1/security/settings", `{"inference_open_access":true}`, settingObject(store.SettingSecurityPolicy)
			},
		}},
		"PUT /api/v1/server/listen": {{
			afterEffect: true,
			deps:        func(d *Deps) { d.Server = &auditPlatformServer{st: d.Store} },
			request: func(*testing.T, *tokenRig) (string, string, auditCaseObject) {
				return "/api/v1/server/listen", `{"console":[":9001"],"agent":[":9002"],"gateway":[":9003"]}`, settingObject(store.SettingServerListen)
			},
		}},
		"PUT /api/v1/server/outbound-policy": {
			outboundPolicyCase("server.yaml", saveInFile),
			outboundPolicyCase("replicated row", saveInRow),
		},
		"POST /api/v1/server/restart": {{
			afterEffect: true,
			deps:        func(d *Deps) { d.Server = &auditPlatformServer{st: d.Store} },
			request: func(*testing.T, *tokenRig) (string, string, auditCaseObject) {
				return "/api/v1/server/restart", "", auditCaseObject{}
			},
		}},
		"POST /api/v1/cluster/standby/activate": {{
			deps: func(d *Deps) {
				_ = d.Store.SetStandbyFenceOffline(context.Background(), true, "audit-test", "tester")
				d.Health.Standby = &auditStandbyControl{fenced: true}
			},
			request: func(*testing.T, *tokenRig) (string, string, auditCaseObject) {
				return "/api/v1/cluster/standby/activate", "", settingObject(store.SettingStandbyFence)
			},
		}},
		"PUT /api/v1/maintenance/write-freeze": {{
			deps: func(d *Deps) { d.Health.Standby = &auditStandbyControl{} },
			request: func(*testing.T, *tokenRig) (string, string, auditCaseObject) {
				return "/api/v1/maintenance/write-freeze", `{"frozen":true,"reason":"migration"}`, settingObject(store.SettingWriteFreeze)
			},
		}},
		"PUT /api/v1/server/template-repository": {{
			noQuery: true,
			deps:    func(d *Deps) { d.Outside.Marketplace = &auditTemplateRepo{} },
			request: func(*testing.T, *tokenRig) (string, string, auditCaseObject) {
				return "/api/v1/server/template-repository", `{"mode":"offline","revision":"rev-1","enabled":false}`, settingObject(store.SettingTemplateRepository)
			},
		}},
		"PUT /api/v1/ssh-key": {{
			deps: withAuditSecretbox,
			request: func(t *testing.T, _ *tokenRig) (string, string, auditCaseObject) {
				key, err := provision.GeneratePlatformKey("audit-test")
				if err != nil {
					t.Fatal(err)
				}
				raw, err := json.Marshal(map[string]string{"private_key_pem": key.PrivatePEM})
				if err != nil {
					t.Fatal(err)
				}
				return "/api/v1/ssh-key", string(raw), auditCaseObject{kind: "platform_ssh_key", id: "1", name: key.Fingerprint}
			},
		}},
		"POST /api/v1/ssh-key/rotate": {{
			deps: withAuditSecretbox,
			request: func(*testing.T, *tokenRig) (string, string, auditCaseObject) {
				return "/api/v1/ssh-key/rotate", "", auditCaseObject{kind: "platform_ssh_key", id: "1"}
			},
			objectFrom: func(t *testing.T, rec *httptest.ResponseRecorder, obj *auditCaseObject) {
				var resp platformSSHKeyResponse
				if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
					t.Fatal(err)
				}
				obj.name = resp.Fingerprint
			},
		}},
		"PUT /api/v1/telemetry/export": {{
			deps: func(d *Deps) { d.Telemetry = &auditTelemetry{st: d.Store} },
			request: func(*testing.T, *tokenRig) (string, string, auditCaseObject) {
				return "/api/v1/telemetry/export", `{"enabled":true,"endpoint":"https://otel.example.com:4318","headers":[{"name":"Authorization","value":"Bearer ` + auditSentinel + `"}]}`, settingObject(store.SettingTelemetryExport)
			},
		}},
		"POST /api/v1/telemetry/export/test": {{
			afterEffect: true,
			deps:        func(d *Deps) { d.Telemetry = &auditTelemetry{st: d.Store} },
			request: func(*testing.T, *tokenRig) (string, string, auditCaseObject) {
				return "/api/v1/telemetry/export/test", `{"enabled":true,"endpoint":"https://otel.example.com:4318","headers":[{"name":"Authorization","value":"Bearer ` + auditSentinel + `"}]}`, settingObject(store.SettingTelemetryExport)
			},
		}},
		"PUT /api/v1/updates/auto-check": {
			autoCheckCase("server.yaml", saveInFile),
			autoCheckCase("replicated row", saveInRow),
		},
		"PUT /api/v1/updates/channel": {
			updateChannelCase("server.yaml", saveInFile),
			updateChannelCase("replicated row", saveInRow),
		},
		"POST /api/v1/updates/server": {{
			afterEffect: true,
			customRouter: func(t *testing.T, rig *tokenRig) http.Handler {
				ch := newTestChannel(t)
				return Router(Deps{
					Store: rig.st, AuthSigner: rig.signer,
					Server:  &auditPlatformServer{st: rig.st, channel: "nightly"},
					Outside: ch.sources(),
				})
			},
			request: func(*testing.T, *tokenRig) (string, string, auditCaseObject) {
				return "/api/v1/updates/server", `{"channel":"nightly","version":"rel-0001"}`, auditCaseObject{}
			},
		}},
		"POST /api/v1/updates/server/upload": {{
			afterEffect: true,
			deps:        func(d *Deps) { d.Server = &auditPlatformServer{st: d.Store} },
			request: func(*testing.T, *tokenRig) (string, string, auditCaseObject) {
				return "/api/v1/updates/server/upload", "fake-archive-bytes", auditCaseObject{}
			},
		}},
		"PUT /api/v1/usage-report/enabled": {
			usageReportCase("server.yaml", saveInFile),
			usageReportCase("replicated row", saveInRow),
		},
		"POST /api/v1/ai/configs": {{
			deps: withAuditSecretbox,
			request: func(*testing.T, *tokenRig) (string, string, auditCaseObject) {
				return "/api/v1/ai/configs", `{"name":"Assistant","base_url":"https://ai.example.com/v1","api_key":"sk-` + auditSentinel + `","model":"gpt-4o"}`, auditCaseObject{kind: "ai_config", name: "Assistant"}
			},
			objectID: func(t *testing.T, rec *httptest.ResponseRecorder) string {
				var resp dto.AIConfigView
				if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
					t.Fatal(err)
				}
				return fmt.Sprint(resp.ID)
			},
		}},
		"PATCH /api/v1/ai/configs/{id}": {{
			deps: withAuditSecretbox,
			request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
				cfg := createTestAIConfig(t, rig.st)
				return fmt.Sprintf("/api/v1/ai/configs/%d", cfg.ID), `{"name":"Renamed","api_key":"sk-` + auditSentinel + `"}`, auditCaseObject{kind: "ai_config", id: fmt.Sprint(cfg.ID), name: "Renamed"}
			},
		}},
		"DELETE /api/v1/ai/configs/{id}": {{
			request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
				cfg := createTestAIConfig(t, rig.st)
				return fmt.Sprintf("/api/v1/ai/configs/%d", cfg.ID), "", auditCaseObject{kind: "ai_config", id: fmt.Sprint(cfg.ID), name: cfg.Name}
			},
		}},
		"POST /api/v1/ai/configs/test": {
			{
				storage:     "existing config",
				afterEffect: true,
				request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
					srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
						w.Header().Set("Content-Type", "application/json")
						_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"ok"}}]}`))
					}))
					t.Cleanup(srv.Close)
					cfg := createTestAIConfigAt(t, rig.st, srv.URL+"/v1")
					body := fmt.Sprintf(`{"id":%d,"base_url":%q,"api_key":"sk-%s","model":"gpt-4o"}`, cfg.ID, srv.URL+"/v1", auditSentinel)
					return "/api/v1/ai/configs/test", body, auditCaseObject{kind: "ai_config", id: fmt.Sprint(cfg.ID), name: cfg.Name}
				},
			},
			{
				storage:     "unsaved draft",
				afterEffect: true,
				request: func(t *testing.T, _ *tokenRig) (string, string, auditCaseObject) {
					srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
						w.Header().Set("Content-Type", "application/json")
						_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"ok"}}]}`))
					}))
					t.Cleanup(srv.Close)
					body := fmt.Sprintf(`{"base_url":%q,"api_key":"sk-%s","model":"gpt-4o"}`, srv.URL+"/v1", auditSentinel)
					return "/api/v1/ai/configs/test", body, auditCaseObject{}
				},
			},
		},
		"PUT /api/v1/experience/enabled": {{
			afterEffect: true,
			deps:        func(d *Deps) { d.Experience = &auditExperience{} },
			request: func(*testing.T, *tokenRig) (string, string, auditCaseObject) {
				return "/api/v1/experience/enabled", `{"enabled":true}`, auditCaseObject{}
			},
		}},
		"POST /api/v1/experience/password": {{
			afterEffect: true,
			deps:        func(d *Deps) { d.Experience = &auditExperience{enabled: true} },
			request: func(*testing.T, *tokenRig) (string, string, auditCaseObject) {
				return "/api/v1/experience/password", "", auditCaseObject{}
			},
		}},
		"POST /api/v1/experience/reset": {{
			afterEffect: true,
			deps:        func(d *Deps) { d.Experience = &auditExperience{enabled: true} },
			request: func(*testing.T, *tokenRig) (string, string, auditCaseObject) {
				return "/api/v1/experience/reset", "", auditCaseObject{}
			},
		}},
	}
	for route, cases := range platformCases {
		auditCases[route] = cases
	}
}

func withAuditSecretbox(d *Deps) {
	box, err := auth.NewSecretbox("audit-platform-secretbox")
	if err != nil {
		panic(err)
	}
	d.AISecretbox = box
	if d.Store != nil {
		d.Store.SetSecretbox(box)
	}
}

func settingObject(key store.SettingKey) auditCaseObject {
	return auditCaseObject{kind: "setting", id: key.String(), name: key.String()}
}

type auditStandbyControl struct {
	fenced bool
	frozen bool
}

func (c *auditStandbyControl) Fenced() bool { return c.fenced }
func (c *auditStandbyControl) Frozen() bool { return c.frozen }
func (c *auditStandbyControl) StandbyStatus() dto.StandbyFenceStatus {
	return dto.StandbyFenceStatus{Fenced: c.fenced}
}
func (c *auditStandbyControl) ActivateStandby(ctx context.Context, by string, write func(ctx context.Context, key, raw string, committed func()) error) (dto.StandbyFenceStatus, error) {
	st := dto.StandbyFenceStatus{Fenced: false, UpdatedAt: "2026-01-01T00:00:00Z", UpdatedBy: by}
	raw, _ := json.Marshal(st)
	if err := write(ctx, store.SettingStandbyFence.String(), string(raw), func() { c.fenced = false }); err != nil {
		return dto.StandbyFenceStatus{}, err
	}
	return st, nil
}
func (c *auditStandbyControl) WriteFreezeStatus() dto.WriteFreezeStatus {
	return dto.WriteFreezeStatus{Frozen: c.frozen}
}
func (c *auditStandbyControl) SetWriteFreeze(ctx context.Context, frozen bool, reason, by string, write func(ctx context.Context, key, raw string, committed func()) error) (dto.WriteFreezeStatus, error) {
	st := dto.WriteFreezeStatus{Frozen: frozen, Reason: reason, UpdatedAt: "2026-01-01T00:00:00Z", UpdatedBy: by}
	raw, _ := json.Marshal(st)
	if err := write(ctx, store.SettingWriteFreeze.String(), string(raw), func() { c.frozen = frozen }); err != nil {
		return dto.WriteFreezeStatus{}, err
	}
	return st, nil
}

func outboundPolicyCase(where string, save saveSetting) auditCase {
	return auditCase{
		storage:     where,
		afterEffect: where == "server.yaml",
		deps:        func(d *Deps) { d.Server = &auditPlatformServer{st: d.Store, save: save} },
		request: func(*testing.T, *tokenRig) (string, string, auditCaseObject) {
			return "/api/v1/server/outbound-policy", `{"restrict_private_hosts":true,"allow_private_hosts":["10.0.0.1"],"revision":"rev-1"}`, settingObject(store.SettingOutboundPolicy)
		},
	}
}

func autoCheckCase(where string, save saveSetting) auditCase {
	return auditCase{
		storage:     where,
		afterEffect: where == "server.yaml",
		deps:        func(d *Deps) { d.Server = &auditPlatformServer{st: d.Store, save: save} },
		request: func(*testing.T, *tokenRig) (string, string, auditCaseObject) {
			return "/api/v1/updates/auto-check", `{"enabled":false}`, settingObject(store.SettingAutoCheckUpdates)
		},
	}
}

func updateChannelCase(where string, save saveSetting) auditCase {
	return auditCase{
		storage:     where,
		afterEffect: where == "server.yaml",
		customRouter: func(t *testing.T, rig *tokenRig) http.Handler {
			ch := newTestChannel(t)
			return Router(Deps{
				Store: rig.st, AuthSigner: rig.signer,
				Server:  &auditPlatformServer{st: rig.st, save: save},
				Outside: ch.sources(),
			})
		},
		request: func(*testing.T, *tokenRig) (string, string, auditCaseObject) {
			return "/api/v1/updates/channel", `{"channel":"release"}`, settingObject(store.SettingUpdateChannel)
		},
	}
}

func usageReportCase(where string, save saveSetting) auditCase {
	return auditCase{
		storage:     where,
		afterEffect: where == "server.yaml",
		deps:        func(d *Deps) { d.UsageReport = &auditUsageReport{st: d.Store, save: save} },
		request: func(*testing.T, *tokenRig) (string, string, auditCaseObject) {
			return "/api/v1/usage-report/enabled", `{"enabled":true}`, settingObject(store.SettingUsageReport)
		},
	}
}

func createTestAIConfig(t *testing.T, st *store.Store) *store.AIConfig {
	return createTestAIConfigAt(t, st, "https://ai.example.com/v1")
}

func createTestAIConfigAt(t *testing.T, st *store.Store, baseURL string) *store.AIConfig {
	t.Helper()
	cfg, err := st.CreateAIConfig(&store.AIConfig{Name: "Assistant", BaseURL: baseURL, Model: "gpt-4o", APIKey: "sk-initial-secret", IsDefault: true})
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

type auditPlatformServer struct {
	StaticServerSettings
	st        *store.Store
	save      saveSetting
	channel   string
	autoCheck bool
	listen    dto.ServerListen
	retryNode string
}

func (s *auditPlatformServer) SelfUpgradeBlocker() string { return "" }

func (s *auditPlatformServer) Listen() dto.ServerListen { return s.listen }

func (s *auditPlatformServer) UpdateListen(update dto.ServerListenUpdate, _ string) (dto.ServerListen, error) {
	s.listen = dto.ServerListen{Console: update.Console, Agent: update.Agent, Gateway: update.Gateway}
	return s.listen, nil
}

func (s *auditPlatformServer) Restart() error { return nil }

func (s *auditPlatformServer) Upgrade(_ context.Context, _ io.Reader, _ string, target dto.ServerUpgradeSelection) (dto.ServerUpgradeStarted, error) {
	return dto.ServerUpgradeStarted{From: "dev", To: target.Version}, nil
}

func (s *auditPlatformServer) UpdateChannel() (string, bool) {
	if s.channel != "" {
		return s.channel, true
	}
	return "nightly", true
}

func (s *auditPlatformServer) SetUpdateChannel(ctx context.Context, by store.Audit, channel string) error {
	s.channel = channel
	return s.save(ctx, s.st, by, store.SettingUpdateChannel, channel)
}

func (s *auditPlatformServer) AutoCheckUpdates() (bool, bool) { return s.autoCheck, true }

func (s *auditPlatformServer) SetAutoCheckUpdates(ctx context.Context, by store.Audit, on bool) error {
	s.autoCheck = on
	v := "false"
	if on {
		v = "true"
	}
	return s.save(ctx, s.st, by, store.SettingAutoCheckUpdates, v)
}

func (s *auditPlatformServer) OutboundPolicy() (dto.ServerOutboundPolicy, error) {
	return dto.ServerOutboundPolicy{Revision: "rev-1", AllowPrivateHosts: []string{}}, nil
}

func (s *auditPlatformServer) UpdateOutboundPolicy(ctx context.Context, by store.Audit, u dto.ServerOutboundPolicyUpdate) (dto.ServerOutboundPolicy, error) {
	raw, err := json.Marshal(u)
	if err != nil {
		return dto.ServerOutboundPolicy{}, err
	}
	if err := s.save(ctx, s.st, by, store.SettingOutboundPolicy, string(raw)); err != nil {
		return dto.ServerOutboundPolicy{}, err
	}
	return dto.ServerOutboundPolicy{RestrictPrivateHosts: *u.RestrictPrivateHosts, AllowPrivateHosts: u.AllowPrivateHosts, Revision: "rev-2"}, nil
}

func (s *auditPlatformServer) AccessAddressStatus(context.Context) (dto.AccessAddressStatus, error) {
	return dto.AccessAddressStatus{URL: s.st.AccessAddress()}, nil
}

func (s *auditPlatformServer) CheckAccessAddress(_ context.Context, rawURL string) dto.AccessAddressCheck {
	return dto.AccessAddressCheck{URL: rawURL, OK: true}
}

func (s *auditPlatformServer) SaveAccessAddress(ctx context.Context, by store.Audit, rawURL, _ string) (dto.AccessAddressSaveResponse, bool, error) {
	if _, err := s.st.SetAccessAddressWithEntries(ctx, by, rawURL); err != nil {
		return dto.AccessAddressSaveResponse{}, false, err
	}
	return dto.AccessAddressSaveResponse{URL: rawURL, Check: dto.AccessAddressCheck{URL: rawURL, OK: true}}, true, nil
}

func (s *auditPlatformServer) ClearAccessAddress(ctx context.Context, by store.Audit, _ string) error {
	return s.st.ClearAccessAddressAudited(ctx, by)
}

func (s *auditPlatformServer) RetryAccessAddressReverted(_ context.Context, _ dto.AccessAddressRetryRequest, _ string) (dto.AccessAddressRetryResponse, error) {
	if s.retryNode == "" {
		return dto.AccessAddressRetryResponse{Items: []dto.AccessAddressRetryItem{}}, nil
	}
	return dto.AccessAddressRetryResponse{Items: []dto.AccessAddressRetryItem{{NodeUUID: s.retryNode, OK: true}}}, nil
}

func (s *auditPlatformServer) ServeEntryProof(http.ResponseWriter, *http.Request) {}

type auditUsageReport struct {
	st      *store.Store
	save    saveSetting
	enabled bool
}

func (u *auditUsageReport) Counters() *usagereport.Counters { return nil }
func (u *auditUsageReport) Status() dto.UsageReportStatus {
	return dto.UsageReportStatus{Enabled: u.enabled, Editable: true}
}
func (u *auditUsageReport) SetEnabled(ctx context.Context, by store.Audit, on bool) error {
	u.enabled = on
	v := "false"
	if on {
		v = "true"
	}
	return u.save(ctx, u.st, by, store.SettingUsageReport, v)
}
func (u *auditUsageReport) Preview(context.Context) ([]byte, error) { return []byte(`{}`), nil }

type auditAnalytics struct {
	st *store.Store
}

func (a *auditAnalytics) Retention() dto.DataRetentionView { return dto.DataRetentionView{} }
func (a *auditAnalytics) SetRetention(ctx context.Context, by store.Audit, req dto.DataRetention) (dto.DataRetentionView, error) {
	raw, err := json.Marshal(req)
	if err != nil {
		return dto.DataRetentionView{}, err
	}
	if err := a.st.SettingRowWriterIfChanged(by)(ctx, store.SettingDataRetention.String(), string(raw), func() {}); err != nil {
		return dto.DataRetentionView{}, err
	}
	return dto.DataRetentionView{}, nil
}
func (a *auditAnalytics) RetentionStatus(context.Context) (dto.DataRetentionStatus, error) {
	return dto.DataRetentionStatus{}, nil
}
func (a *auditAnalytics) Usage(context.Context, AnalyticsQuery) (dto.UsageAnalytics, error) {
	return dto.UsageAnalytics{}, nil
}
func (a *auditAnalytics) Quality(context.Context, AnalyticsQuery) (dto.QualityAnalytics, error) {
	return dto.QualityAnalytics{}, nil
}
func (a *auditAnalytics) GPUs(context.Context, AnalyticsQuery) (dto.GPUAnalytics, error) {
	return dto.GPUAnalytics{}, nil
}
func (a *auditAnalytics) GPUTime(context.Context, AnalyticsQuery) (dto.GPUTimeAnalytics, error) {
	return dto.GPUTimeAnalytics{}, nil
}
func (a *auditAnalytics) KeyUsage(context.Context, store.TenantID) (dto.KeyUsageList, error) {
	return dto.KeyUsageList{}, nil
}

type auditTelemetry struct {
	st *store.Store
}

func (t *auditTelemetry) Export() dto.TelemetryExport { return dto.TelemetryExport{} }
func (t *auditTelemetry) UpdateExport(ctx context.Context, by store.Audit, u dto.TelemetryExportUpdate) (dto.TelemetryExport, error) {
	raw, err := json.Marshal(u)
	if err != nil {
		return dto.TelemetryExport{}, err
	}
	if err := t.st.SettingRowWriterIfChanged(by)(ctx, store.SettingTelemetryExport.String(), string(raw), func() {}); err != nil {
		return dto.TelemetryExport{}, err
	}
	return dto.TelemetryExport{Enabled: u.Enabled, Endpoint: u.Endpoint}, nil
}
func (t *auditTelemetry) TestExport(context.Context, dto.TelemetryExportUpdate) (dto.TelemetryExportTest, error) {
	return dto.TelemetryExportTest{OK: true}, nil
}

type auditTemplateRepo struct {
	CommunityMarketplace
}

func (r *auditTemplateRepo) Settings() dto.TemplateRepository {
	return dto.TemplateRepository{Mode: "offline", Revision: "rev-1"}
}
func (r *auditTemplateRepo) SetRepository(context.Context, dto.TemplateRepositoryUpdate, []byte) (dto.TemplateRepository, error) {
	return dto.TemplateRepository{Mode: "offline", Revision: "rev-2"}, nil
}
func (r *auditTemplateRepo) SetRepositoryWith(ctx context.Context, u dto.TemplateRepositoryUpdate, _ []byte, save func(context.Context, marketstate.RepositoryChange) error) (dto.TemplateRepository, error) {
	raw, err := json.Marshal(u)
	if err != nil {
		return dto.TemplateRepository{}, err
	}
	if err := save(ctx, marketstate.RepositoryChange{Next: string(raw)}); err != nil {
		return dto.TemplateRepository{}, err
	}
	return dto.TemplateRepository{Mode: u.Mode, Revision: "rev-2"}, nil
}

type auditExperience struct {
	enabled bool
}

func (e *auditExperience) Status(context.Context) dto.ExperienceStatus {
	return dto.ExperienceStatus{Enabled: e.enabled, Password: "exp-secret-password-" + auditSentinel}
}
func (e *auditExperience) SetEnabled(_ context.Context, on bool) error { e.enabled = on; return nil }
func (e *auditExperience) Reset(context.Context) error                 { return nil }
func (e *auditExperience) RotatePassword(context.Context) error        { return nil }

// No-op / idempotent platform writes mark unchanged and leave no phantom audit row.
func TestPlatformAuditNoOpUnchanged(t *testing.T) {
	st, _ := auditedStore(t)
	srv := &auditPlatformServer{st: st}
	exp := &auditExperience{}
	rig := newTokenRigOn(t, st, func(d *Deps) {
		withAuditSecretbox(d)
		d.Server = srv
		d.Experience = exp
		d.Analytics = &auditAnalytics{st: d.Store}
		d.Telemetry = &auditTelemetry{st: d.Store}
	})
	key, err := provision.GeneratePlatformKey("noop-test")
	if err != nil {
		t.Fatal(err)
	}
	keyBody, _ := json.Marshal(map[string]string{"private_key_pem": key.PrivatePEM})
	cfg := createTestAIConfig(t, st)
	steps := []struct {
		name, method, path, body string
	}{
		{"branding", http.MethodPatch, "/api/v1/branding", `{"product_name":"SameName"}`},
		{"security", http.MethodPatch, "/api/v1/security/settings", `{"inference_open_access":true}`},
		{"mcp", http.MethodPut, "/api/v1/mcp/settings", `{"enabled":true}`},
		{"access-address put", http.MethodPut, "/api/v1/access-address", `{"url":"https://same.example.com:8443"}`},
		{"access-address delete", http.MethodDelete, "/api/v1/access-address", ""},
		{"ssh-key import", http.MethodPut, "/api/v1/ssh-key", string(keyBody)},
		{"ai config patch", http.MethodPatch, fmt.Sprintf("/api/v1/ai/configs/%d", cfg.ID), `{"name":"Assistant"}`},
		{"server listen", http.MethodPut, "/api/v1/server/listen", `{"console":[":9001"],"agent":[":9002"],"gateway":[":9003"]}`},
		{"experience enabled", http.MethodPut, "/api/v1/experience/enabled", `{"enabled":true}`},
		{"data retention", http.MethodPut, "/api/v1/data-retention", `{"metrics_hours":72,"logs_hours":48,"request_log_days":14,"request_log_max_mb":256,"usage_hourly_days":30,"usage_daily_days":90,"stats_hourly_days":30,"stats_daily_days":90,"quality":true,"gpu":true,"gpu_time":true,"time_zone":"UTC"}`},
		{"telemetry export", http.MethodPut, "/api/v1/telemetry/export", `{"enabled":true,"endpoint":"https://otel.example.com:4318"}`},
	}
	for _, step := range steps {
		t.Run(step.name, func(t *testing.T) {
			if rec := rig.do(rig.session, step.method, step.path, step.body); rec.Code < 200 || rec.Code > 299 {
				t.Fatalf("first call = %d %s", rec.Code, rec.Body)
			}
			beforeRows, beforeMissed := len(auditRows(t, st)), unreported(st)
			if rec := rig.do(rig.session, step.method, step.path, step.body); rec.Code < 200 || rec.Code > 299 {
				t.Fatalf("repeat call = %d %s", rec.Code, rec.Body)
			}
			if got := len(auditRows(t, st)) - beforeRows; got != 0 {
				t.Errorf("repeat call left %d audit rows, want 0", got)
			}
			if got := unreported(st) - beforeMissed; got != 0 {
				t.Errorf("repeat call was counted as unreported %d times, want 0", got)
			}
		})
	}
	// Empty access-address retry leaves no event and is not unreported.
	beforeRows, beforeMissed := len(auditRows(t, st)), unreported(st)
	if rec := rig.do(rig.session, http.MethodPost, "/api/v1/access-address/retry", `{"filter":"reverted"}`); rec.Code != http.StatusOK {
		t.Fatalf("empty retry = %d %s", rec.Code, rec.Body)
	}
	if len(auditRows(t, st)) != beforeRows || unreported(st) != beforeMissed {
		t.Errorf("empty retry: rows=%d (want %d), missed=%d (want %d)", len(auditRows(t, st)), beforeRows, unreported(st), beforeMissed)
	}
}

// Secrets sent to platform/AI/SSH/telemetry/experience routes never appear in
// any column of audit_events.
func TestPlatformAuditSecretsNeverLeak(t *testing.T) {
	st, _ := auditedStore(t)
	rig := newTokenRigOn(t, st, func(d *Deps) {
		withAuditSecretbox(d)
		d.Telemetry = &auditTelemetry{st: d.Store}
		d.Experience = &auditExperience{enabled: true}
	})
	key, err := provision.GeneratePlatformKey("secret-leak-test")
	if err != nil {
		t.Fatal(err)
	}
	aiSecret := "sk-super-secret-ai-key-9911"
	proxySecret := "proxy-user:proxy-pass-9911"
	otelSecret := "otel-bearer-secret-9911"
	sshKeyBody, _ := json.Marshal(map[string]string{"private_key_pem": key.PrivatePEM})

	for _, call := range []struct{ method, path, body string }{
		{http.MethodPut, "/api/v1/ssh-key", string(sshKeyBody)},
		{http.MethodPost, "/api/v1/ai/configs", `{"name":"SecAI","base_url":"https://ai.example.com/v1","api_key":"` + aiSecret + `","model":"gpt-4o","proxy_mode":"custom","proxy_url":"http://` + proxySecret + `@proxy.example.com:8080"}`},
		{http.MethodPut, "/api/v1/telemetry/export", `{"enabled":true,"endpoint":"https://otel.example.com:4318","headers":[{"name":"Authorization","value":"Bearer ` + otelSecret + `"}]}`},
		{http.MethodPost, "/api/v1/telemetry/export/test", `{"enabled":true,"endpoint":"https://otel.example.com:4318","headers":[{"name":"Authorization","value":"Bearer ` + otelSecret + `"}]}`},
		{http.MethodPost, "/api/v1/experience/password", ""},
	} {
		if rec := rig.do(rig.session, call.method, call.path, call.body); rec.Code < 200 || rec.Code > 299 {
			t.Fatalf("%s %s = %d %s", call.method, call.path, rec.Code, rec.Body)
		}
	}
	secrets := []string{
		key.PrivatePEM,
		"PRIVATE KEY",
		aiSecret,
		proxySecret,
		otelSecret,
		"exp-secret-password-",
	}
	for _, row := range auditRows(t, st) {
		for col, val := range row {
			for _, sec := range secrets {
				if strings.Contains(val, sec) {
					t.Errorf("audit_events.%s leaked secret %q: %q", col, sec, val)
				}
			}
		}
	}
}
