package api

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/auth"
	clusteridentity "gpuworks.ai/gpuworks/internal/server/cluster/identity"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/server/store/pstate"
)

func init() {
	const demoPlugin = "acme_demo"
	const memberAddr = "10.0.0.2:9900"

	pluginAndClusterCases := map[string][]auditCase{
		"POST /api/v1/plugins/install": {{
			afterEffect: true,
			deps:        func(d *Deps) { d.Extensions.Plugins = &auditPluginAdmin{st: d.Store, id: demoPlugin} },
			request: func(*testing.T, *tokenRig) (string, string, auditCaseObject) {
				return "/api/v1/plugins/install?approve=ok", "pkg-bytes", auditCaseObject{kind: "plugin", id: demoPlugin, name: demoPlugin}
			},
		}},
		"POST /api/v1/plugins/overrides": {{
			deps: func(d *Deps) { d.Extensions.Plugins = &auditPluginAdmin{st: d.Store, id: demoPlugin} },
			request: func(*testing.T, *tokenRig) (string, string, auditCaseObject) {
				body := `{"owner":"` + demoPlugin + `","kind":"node_holds","entry":"12","action":"delete","reason":"` + auditSentinel + `"}`
				return "/api/v1/plugins/overrides", body, auditCaseObject{kind: "plugin_override", name: demoPlugin}
			},
			objectID: func(t *testing.T, rec *httptest.ResponseRecorder) string {
				var resp dto.PluginOverride
				if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
					t.Fatal(err)
				}
				return fmt.Sprint(resp.ID)
			},
		}},
		"DELETE /api/v1/plugins/overrides/{oid}": {{
			deps: func(d *Deps) { d.Extensions.Plugins = &auditPluginAdmin{st: d.Store, id: demoPlugin} },
			request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
				res, err := rig.st.WritePushedState(t.Context(), &pstate.Batch{
					Overrides: []pstate.Override{{
						Owner: demoPlugin, Kind: "node_holds", EntryKey: "12",
						Generation: 1, Action: pstate.OverrideDelete, Reason: "seed", ByUser: 1, AtMS: time.Now().UnixMilli(),
					}},
				})
				if err != nil || len(res.OverrideIDs) != 1 {
					t.Fatalf("seed override = %+v, %v", res, err)
				}
				id := fmt.Sprint(res.OverrideIDs[0])
				return "/api/v1/plugins/overrides/" + id, "", auditCaseObject{kind: "plugin_override", id: id, name: demoPlugin}
			},
		}},
		"DELETE /api/v1/plugins/{id}": {{
			afterEffect: true,
			deps:        func(d *Deps) { d.Extensions.Plugins = &auditPluginAdmin{st: d.Store, id: demoPlugin} },
			request: func(*testing.T, *tokenRig) (string, string, auditCaseObject) {
				return "/api/v1/plugins/" + demoPlugin + "?confirm=ok", "", auditCaseObject{kind: "plugin", id: demoPlugin, name: demoPlugin}
			},
		}},
		"POST /api/v1/plugins/{id}/disable": {{
			afterEffect: true,
			deps:        func(d *Deps) { d.Extensions.Plugins = &auditPluginAdmin{st: d.Store, id: demoPlugin} },
			request: func(*testing.T, *tokenRig) (string, string, auditCaseObject) {
				return "/api/v1/plugins/" + demoPlugin + "/disable", "", auditCaseObject{kind: "plugin", id: demoPlugin, name: demoPlugin}
			},
		}},
		"POST /api/v1/plugins/{id}/enable": {{
			afterEffect: true,
			deps:        func(d *Deps) { d.Extensions.Plugins = &auditPluginAdmin{st: d.Store, id: demoPlugin} },
			request: func(*testing.T, *tokenRig) (string, string, auditCaseObject) {
				return "/api/v1/plugins/" + demoPlugin + "/enable", "", auditCaseObject{kind: "plugin", id: demoPlugin, name: demoPlugin}
			},
		}},
		"POST /api/v1/plugins/{id}/restart": {{
			afterEffect: true,
			deps:        func(d *Deps) { d.Extensions.Plugins = &auditPluginAdmin{st: d.Store, id: demoPlugin} },
			request: func(*testing.T, *tokenRig) (string, string, auditCaseObject) {
				return "/api/v1/plugins/" + demoPlugin + "/restart", "", auditCaseObject{kind: "plugin", id: demoPlugin, name: demoPlugin}
			},
		}},
		"POST /api/v1/plugins/{id}/rollback": {{
			afterEffect: true,
			deps:        func(d *Deps) { d.Extensions.Plugins = &auditPluginAdmin{st: d.Store, id: demoPlugin} },
			request: func(*testing.T, *tokenRig) (string, string, auditCaseObject) {
				return "/api/v1/plugins/" + demoPlugin + "/rollback", "", auditCaseObject{kind: "plugin", id: demoPlugin, name: demoPlugin}
			},
		}},
		"POST /api/v1/plugins/{id}/upgrade": {{
			afterEffect: true,
			deps:        func(d *Deps) { d.Extensions.Plugins = &auditPluginAdmin{st: d.Store, id: demoPlugin} },
			request: func(*testing.T, *tokenRig) (string, string, auditCaseObject) {
				return "/api/v1/plugins/" + demoPlugin + "/upgrade?approve=ok", "pkg-bytes", auditCaseObject{kind: "plugin", id: demoPlugin, name: demoPlugin}
			},
		}},
		"POST /api/v1/cluster/invitations": {{
			action:       auth.ActionServerConfigure.Name(),
			noQuery:      true,
			tls:          true,
			customRouter: func(t *testing.T, rig *tokenRig) http.Handler { return newAuditClusterRouter(t, rig, nil) },
			request: func(*testing.T, *tokenRig) (string, string, auditCaseObject) {
				return "/api/v1/cluster/invitations", `{"valid_for_seconds":600}`, auditCaseObject{kind: "cluster_invitation"}
			},
			objectFrom: func(t *testing.T, rec *httptest.ResponseRecorder, obj *auditCaseObject) {
				var resp dto.ClusterInvitationResponse
				if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
					t.Fatal(err)
				}
				ref := store.ClusterInvitationRef(store.HashToken(resp.Token))
				obj.id, obj.name = ref, ref
			},
		}},
		"POST /api/v1/cluster/enrollment/certificate": {{
			action:       auth.ActionServerConfigure.Name(),
			noQuery:      true,
			tls:          true,
			customRouter: func(t *testing.T, rig *tokenRig) http.Handler { return newAuditClusterRouter(t, rig, nil) },
			request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
				id, err := rig.st.ClusterIdentity(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				keyPEM, err := clusteridentity.NewMemberKey()
				if err != nil {
					t.Fatal(err)
				}
				csrPEM, err := clusteridentity.NewMemberCSR(keyPEM)
				if err != nil {
					t.Fatal(err)
				}
				fp, err := clusteridentity.CSRKeyFingerprint(csrPEM)
				if err != nil {
					t.Fatal(err)
				}
				body, err := json.Marshal(dto.ClusterCertificateRequest{
					ClusterID: id.ClusterID,
					Protocol:  id.Protocol,
					Address:   memberAddr,
					CSRPEM:    string(csrPEM),
				})
				if err != nil {
					t.Fatal(err)
				}
				return "/api/v1/cluster/enrollment/certificate", string(body), auditCaseObject{kind: "cluster_member", id: fp, name: memberAddr}
			},
			prepareReq: func(t *testing.T, rig *tokenRig, req *http.Request) map[string]string {
				id, err := rig.st.ClusterIdentity(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				_, token, err := rig.st.IssueClusterInvitation(t.Context(), id.ClusterID, 1, 10*time.Minute)
				if err != nil {
					t.Fatal(err)
				}
				req.Header.Set("Authorization", "Bearer "+token)
				return map[string]string{
					"actor_kind":     store.AuditActorEnrollmentToken,
					"actor_user_id":  "",
					"actor_name":     memberAddr,
					"credential_ref": store.ClusterInvitationRef(store.HashToken(token)),
				}
			},
		}},
		"POST /api/v1/cluster/members/remove": {{
			action:      auth.ActionServerConfigure.Name(),
			afterEffect: true,
			noQuery:     true,
			tls:         true,
			customRouter: func(t *testing.T, rig *tokenRig) http.Handler {
				return newAuditClusterRouter(t, rig, &fakeMembership{
					result: dto.ClusterMembershipChangeResponse{
						Steps: []string{"remove"},
						Members: dto.ClusterMembersResponse{
							Members: []dto.ClusterMember{{ID: "2", KeyFingerprint: memberKey("a"), Address: memberAddr}},
						},
					},
				})
			},
			request: func(*testing.T, *tokenRig) (string, string, auditCaseObject) {
				return "/api/v1/cluster/members/remove", `{"key_fingerprint":"` + memberKey("a") + `"}`, auditCaseObject{kind: "cluster_member", id: memberKey("a"), name: memberAddr}
			},
		}},
		"POST /api/v1/cluster/members/replace": {{
			action:      auth.ActionServerConfigure.Name(),
			afterEffect: true,
			noQuery:     true,
			tls:         true,
			customRouter: func(t *testing.T, rig *tokenRig) http.Handler {
				return newAuditClusterRouter(t, rig, &fakeMembership{
					result: dto.ClusterMembershipChangeResponse{
						Steps: []string{"replace"},
						Members: dto.ClusterMembersResponse{
							Members: []dto.ClusterMember{{ID: "2", KeyFingerprint: memberKey("a"), Address: memberAddr}},
						},
					},
				})
			},
			request: func(*testing.T, *tokenRig) (string, string, auditCaseObject) {
				return "/api/v1/cluster/members/replace", `{"key_fingerprint":"` + memberKey("a") + `","replacement_key_fingerprint":"` + memberKey("b") + `"}`, auditCaseObject{kind: "cluster_member", id: memberKey("a"), name: memberAddr}
			},
		}},
	}
	for route, cases := range pluginAndClusterCases {
		auditCases[route] = cases
	}
}

func newAuditClusterRouter(t *testing.T, rig *tokenRig, membership ClusterMembership) http.Handler {
	t.Helper()
	now := time.Now()
	clusterID := strings.Repeat("c", 32)
	ca, caKey, err := clusteridentity.NewAuthority(clusterID, now)
	if err != nil {
		t.Fatal(err)
	}
	pin, err := clusteridentity.CertificateFingerprint(ca)
	if err != nil {
		t.Fatal(err)
	}
	authority, err := clusteridentity.LoadAuthority(ca, caKey, clusterID, pin, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rig.st.InitializeClusterIdentity(t.Context(), store.ClusterIdentity{
		ClusterID: clusterID, CAFingerprint: pin, Protocol: store.ClusterProtocolVersion,
	}); err != nil {
		t.Fatal(err)
	}
	h, err := ClusterEnrollmentRouter(t.Context(), ClusterEnrollmentDeps{
		Store:      rig.st,
		Signer:     rig.signer,
		Issuer:     authority,
		PublicURL:  "https://127.0.0.1:9910",
		Membership: membership,
	})
	if err != nil {
		t.Fatal(err)
	}
	return h
}

type auditPluginAdmin struct {
	st        *store.Store
	id        string
	unchanged bool
}

func (p *auditPluginAdmin) List(context.Context) []dto.Plugin         { return nil }
func (p *auditPluginAdmin) Check(context.Context) dto.DiagnosticCheck { return dto.DiagnosticCheck{} }
func (p *auditPluginAdmin) WriteMetrics(io.Writer) error              { return nil }
func (p *auditPluginAdmin) Impact(context.Context, string) (dto.PluginImpact, error) {
	return dto.PluginImpact{}, nil
}
func (p *auditPluginAdmin) State(context.Context, string) (dto.PluginState, error) {
	return dto.PluginState{}, nil
}
func (p *auditPluginAdmin) Catalog(context.Context) (dto.PluginCatalog, error) {
	return dto.PluginCatalog{}, nil
}
func (p *auditPluginAdmin) Logs(context.Context, string, PluginLogCursor) (PluginLogs, <-chan struct{}, error) {
	return PluginLogs{}, nil, nil
}
func (p *auditPluginAdmin) Overrides(context.Context) []dto.PluginOverride { return nil }

func (p *auditPluginAdmin) Install(context.Context, io.Reader, string, bool, string) (dto.PluginInstalled, error) {
	return dto.PluginInstalled{Plugin: dto.Plugin{ID: p.id}, Unchanged: p.unchanged}, nil
}
func (p *auditPluginAdmin) Enable(_ context.Context, id, _ string) (dto.Plugin, error) {
	return dto.Plugin{ID: id, Enabled: true}, nil
}
func (p *auditPluginAdmin) Disable(_ context.Context, id, _ string) (dto.Plugin, error) {
	return dto.Plugin{ID: id}, nil
}
func (p *auditPluginAdmin) Restart(_ context.Context, id, _ string) (dto.Plugin, error) {
	return dto.Plugin{ID: id, Enabled: true}, nil
}
func (p *auditPluginAdmin) Upgrade(_ context.Context, id string, _ io.Reader, _, _ string) (dto.PluginUpgraded, error) {
	return dto.PluginUpgraded{Plugin: dto.Plugin{ID: id}, Unchanged: p.unchanged}, nil
}
func (p *auditPluginAdmin) Rollback(_ context.Context, id string, _ bool, _ string) (dto.Plugin, error) {
	return dto.Plugin{ID: id}, nil
}
func (p *auditPluginAdmin) Uninstall(context.Context, string, bool, string, string) (dto.PluginImpact, error) {
	return dto.PluginImpact{}, nil
}
func (p *auditPluginAdmin) Override(ctx context.Context, req dto.PluginOverrideRequest, by PluginAdministrator) (dto.PluginOverride, error) {
	row := pstate.Override{
		Owner: req.Owner, Kind: req.Kind, EntryKey: req.Entry,
		Generation: 1, Action: req.Action, Value: req.Value,
		Reason: req.Reason, ByUser: by.UserID, AtMS: time.Now().UnixMilli(),
	}
	res, err := p.st.WritePushedState(ctx, &pstate.Batch{
		Overrides:      []pstate.Override{row},
		OverrideAudits: []*pstate.OverrideAudit{by.Audit.PstateOverrideAudit()},
	})
	if err != nil {
		return dto.PluginOverride{}, err
	}
	return dto.PluginOverride{
		ID: res.OverrideIDs[0], Owner: req.Owner, Kind: req.Kind, Entry: req.Entry, Action: req.Action, Reason: req.Reason,
	}, nil
}
func (p *auditPluginAdmin) RemoveOverride(ctx context.Context, id int64, by PluginAdministrator) error {
	_, err := p.st.WritePushedState(ctx, &pstate.Batch{
		DropOverrides: []int64{id},
		DropOverrideAudits: map[int64]pstate.DropOverrideAudit{
			id: {Owner: p.id, Audit: by.Audit.PstateOverrideAudit()},
		},
	})
	return err
}

// No-op plugin install/upgrade and empty cluster membership changes mark
// unchanged and leave no phantom audit row.
func TestPluginsAndClusterAuditNoOpUnchanged(t *testing.T) {
	st, _ := auditedStore(t)
	rig := newTokenRigOn(t, st, func(d *Deps) {
		d.Extensions.Plugins = &auditPluginAdmin{st: d.Store, id: "example.demo", unchanged: true}
	})
	for _, call := range []struct{ path, body string }{
		{"/api/v1/plugins/install?approve=ok", "pkg"},
		{"/api/v1/plugins/example.demo/upgrade?approve=ok", "pkg"},
	} {
		beforeRows, beforeMissed := len(auditRows(t, st)), unreported(st)
		if rec := rig.do(rig.session, http.MethodPost, call.path, call.body); rec.Code != http.StatusOK {
			t.Fatalf("POST %s = %d %s", call.path, rec.Code, rec.Body)
		}
		if len(auditRows(t, st)) != beforeRows || unreported(st) != beforeMissed {
			t.Errorf("POST %s unchanged: rows=%d (want %d), missed=%d (want %d)", call.path, len(auditRows(t, st)), beforeRows, unreported(st), beforeMissed)
		}
	}

	h := newAuditClusterRouter(t, rig, &fakeMembership{result: dto.ClusterMembershipChangeResponse{}})
	for _, call := range []struct{ path, body string }{
		{"/api/v1/cluster/members/remove", `{"key_fingerprint":"` + memberKey("a") + `"}`},
		{"/api/v1/cluster/members/replace", `{"key_fingerprint":"` + memberKey("a") + `","replacement_key_fingerprint":"` + memberKey("b") + `"}`},
	} {
		beforeRows, beforeMissed := len(auditRows(t, st)), unreported(st)
		req := httptest.NewRequest(http.MethodPost, call.path, strings.NewReader(call.body))
		req.TLS = &tls.ConnectionState{HandshakeComplete: true}
		req.Header.Set("Authorization", "Bearer "+rig.session)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("POST %s = %d %s", call.path, rec.Code, rec.Body)
		}
		if len(auditRows(t, st)) != beforeRows || unreported(st) != beforeMissed {
			t.Errorf("POST %s empty steps: rows=%d (want %d), missed=%d (want %d)", call.path, len(auditRows(t, st)), beforeRows, unreported(st), beforeMissed)
		}
	}
}

// Cluster invitation bearer tokens, their SHA-256 hashes, member CSRs/private
// keys, and plugin override free-text reasons never appear in audit_events.
func TestPluginsAndClusterAuditSecretsNeverLeak(t *testing.T) {
	st, _ := auditedStore(t)
	rig := newTokenRigOn(t, st, func(d *Deps) {
		d.Extensions.Plugins = &auditPluginAdmin{st: d.Store, id: "example.demo"}
	})
	overrideReason := "confidential-override-reason-9911"
	if rec := rig.do(rig.session, http.MethodPost, "/api/v1/plugins/overrides",
		`{"owner":"example.demo","kind":"node_holds","entry":"12","action":"delete","reason":"`+overrideReason+`"}`); rec.Code != http.StatusCreated {
		t.Fatalf("override = %d %s", rec.Code, rec.Body)
	}

	h := newAuditClusterRouter(t, rig, nil)
	invReq := httptest.NewRequest(http.MethodPost, "/api/v1/cluster/invitations", strings.NewReader(`{"valid_for_seconds":600}`))
	invReq.TLS = &tls.ConnectionState{HandshakeComplete: true}
	invReq.Header.Set("Authorization", "Bearer "+rig.session)
	invRec := httptest.NewRecorder()
	h.ServeHTTP(invRec, invReq)
	if invRec.Code != http.StatusCreated {
		t.Fatalf("invite = %d %s", invRec.Code, invRec.Body)
	}
	var inv dto.ClusterInvitationResponse
	if err := json.Unmarshal(invRec.Body.Bytes(), &inv); err != nil {
		t.Fatal(err)
	}
	keyPEM, err := clusteridentity.NewMemberKey()
	if err != nil {
		t.Fatal(err)
	}
	csrPEM, err := clusteridentity.NewMemberCSR(keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	certBody, _ := json.Marshal(dto.ClusterCertificateRequest{
		ClusterID: inv.ClusterID,
		Protocol:  inv.Protocol,
		Address:   "10.0.0.9:9900",
		CSRPEM:    string(csrPEM),
	})
	certReq := httptest.NewRequest(http.MethodPost, "/api/v1/cluster/enrollment/certificate", strings.NewReader(string(certBody)))
	certReq.TLS = &tls.ConnectionState{HandshakeComplete: true}
	certReq.Header.Set("Authorization", "Bearer "+inv.Token)
	certRec := httptest.NewRecorder()
	h.ServeHTTP(certRec, certReq)
	if certRec.Code != http.StatusCreated {
		t.Fatalf("enroll = %d %s", certRec.Code, certRec.Body)
	}

	secrets := []string{
		overrideReason,
		inv.Token,
		store.HashToken(inv.Token),
		string(keyPEM),
		string(csrPEM),
		"CERTIFICATE REQUEST",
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
