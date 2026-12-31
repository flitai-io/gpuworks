package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"gpuworks.ai/gpuworks/internal/accelerator"
	"gpuworks.ai/gpuworks/internal/debuglog"
	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/agentupgrade"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/diagnostics"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/network"
	"gpuworks.ai/gpuworks/internal/server/provision"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/server/webterm"
	"gpuworks.ai/gpuworks/internal/testenv/memdb"
)

func init() {
	maps.Copy(auditCases, nodeAndOpsAuditCases)
}

var nodeAndOpsAuditCases = map[string][]auditCase{
	"POST /api/v1/nodes": {{
		objectID: jsonFieldID("node", "uuid"),
		request: func(t *testing.T, _ *tokenRig) (string, string, auditCaseObject) {
			return "/api/v1/nodes", `{"name":"gpu-node-1","server_url":"https://cp.example.com"}`, auditCaseObject{kind: "node", name: "gpu-node-1"}
		},
	}},
	"POST /api/v1/nodes/install": {{
		objectID: jsonFieldID("node_uuid"),
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			withNodeSecretbox(t, rig.st)
			rig.deps.NodeInstaller = auditSSHInstaller{}
			rig.h = Router(rig.deps)
			body := fmt.Sprintf(`{"name":"gpu-install-1","target":"root@10.0.0.5","password":%q,"server_url":"https://cp.example.com"}`, auditSentinel)
			return "/api/v1/nodes/install", body, auditCaseObject{kind: "node", name: "gpu-install-1"}
		},
	}},
	"POST /api/v1/nodes/precheck": {{
		afterEffect: true,
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			rig.deps.NodePrecheck = auditSSHPrechecker{}
			rig.h = Router(rig.deps)
			body := fmt.Sprintf(`{"target":"root@10.0.0.5","password":%q,"private_key_pem":%q}`, auditSentinel, auditSentinel)
			return "/api/v1/nodes/precheck", body, auditCaseObject{}
		},
	}},
	"PATCH /api/v1/nodes/management-roles": {{
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			n := addAuditNode(t, rig.st, "roles-batch")
			rig.deps.Networks = network.New(rig.st, network.StoreCatalog{Store: rig.st})
			rig.h = Router(rig.deps)
			return "/api/v1/nodes/management-roles", fmt.Sprintf(`{"node_uuids":[%q],"deny":["serving"]}`, n.UUID), nodeObject(n)
		},
	}},
	"DELETE /api/v1/nodes/{uuid}": {{
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			n := addAuditNode(t, rig.st, "delete-me")
			return "/api/v1/nodes/" + n.UUID + "?force=true", "", nodeObject(n)
		},
	}},
	"PATCH /api/v1/nodes/{uuid}/accelerator": {{
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			n := addAuditNode(t, rig.st, "accel-node")
			if err := rig.st.UpdateNodeStatus(n.UUID, proto.NodeStatus{
				Sys: proto.SysInfo{AcceleratorVendors: []proto.AcceleratorPresence{{Vendor: "nvidia", Cards: 2}}},
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := rig.st.DesiredStateForNode(n.ID); err != nil {
				t.Fatal(err)
			}
			rig.deps.CallNode = func(context.Context, string, string, any) (json.RawMessage, error) {
				return json.RawMessage(`{"accelerator":"nvidia"}`), nil
			}
			rig.h = Router(rig.deps)
			return "/api/v1/nodes/" + n.UUID + "/accelerator", `{"accelerator":"nvidia"}`, nodeObject(n)
		},
	}},
	"POST /api/v1/nodes/{uuid}/connection-diagnostics": {{
		afterEffect: true,
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			n := addAuditNode(t, rig.st, "conn-diag")
			return "/api/v1/nodes/" + n.UUID + "/connection-diagnostics", `{}`, nodeObject(n)
		},
	}},
	"POST /api/v1/nodes/{uuid}/doctor": {{
		afterEffect: true,
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			n := addAuditNode(t, rig.st, "doctor-node")
			rig.deps.CallNode = func(context.Context, string, string, any) (json.RawMessage, error) {
				return json.RawMessage(`{"checks":[]}`), nil
			}
			rig.h = Router(rig.deps)
			return "/api/v1/nodes/" + n.UUID + "/doctor", "", nodeObject(n)
		},
	}},
	"POST /api/v1/nodes/{uuid}/evict": {{
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			n := addAuditNode(t, rig.st, "evict-node")
			if _, err := rig.st.SetNodeScheduling(n.UUID, store.NodeCordoned); err != nil {
				t.Fatal(err)
			}
			dep := &store.Deployment{TenantID: store.DefaultTenantID, Name: "evict-dep", ServedName: "evict-dep", Engine: "vllm", State: store.DeployActive, NodeID: n.ID}
			if err := rig.st.DB().Create(dep).Error; err != nil {
				t.Fatal(err)
			}
			inst := &store.Instance{TenantID: store.DefaultTenantID, UUID: auth.NewUUID(), DeploymentID: dep.ID, NodeID: n.ID, State: proto.InstRunning}
			if err := rig.st.DB().Create(inst).Error; err != nil {
				t.Fatal(err)
			}
			return "/api/v1/nodes/" + n.UUID + "/evict", "", nodeObject(n)
		},
	}},
	"POST /api/v1/nodes/{uuid}/gpus/recheck": {{
		afterEffect: true,
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			n := addAuditNode(t, rig.st, "recheck-node")
			rig.deps.Online = func(string) bool { return true }
			rig.deps.NodeCaps = func(string) []string { return []string{proto.CapCardChecks} }
			rig.deps.CallNode = func(context.Context, string, string, any) (json.RawMessage, error) {
				return json.RawMessage(`{"ident":"0000:01:00.0","check":"runtime"}`), nil
			}
			rig.h = Router(rig.deps)
			return "/api/v1/nodes/" + n.UUID + "/gpus/recheck", `{"pcie_bdf":"0000:01:00.0"}`, nodeObject(n)
		},
	}},
	"PUT /api/v1/nodes/{uuid}/gpus/scheduling": {{
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			n := addAuditNode(t, rig.st, "card-sched")
			if err := rig.st.DB().Create(&store.GPU{NodeID: n.ID, Index: 0, Ident: accelerator.CardIdent("", "0000:01:00.0"), PCIeBDF: "0000:01:00.0", Name: "RTX 4090", Ownership: "owned"}).Error; err != nil {
				t.Fatal(err)
			}
			return "/api/v1/nodes/" + n.UUID + "/gpus/scheduling", `{"pcie_bdf":"0000:01:00.0","scheduling":"stopped"}`, nodeObject(n)
		},
	}},
	"PUT /api/v1/nodes/{uuid}/labels": {{
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			n := addAuditNode(t, rig.st, "label-node")
			return "/api/v1/nodes/" + n.UUID + "/labels", `{"labels":{"role":"train"}}`, nodeObject(n)
		},
	}},
	"PUT /api/v1/nodes/{uuid}/management-roles": {{
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			n := addAuditNode(t, rig.st, "roles-node")
			rig.deps.Networks = network.New(rig.st, network.StoreCatalog{Store: rig.st})
			rig.h = Router(rig.deps)
			return "/api/v1/nodes/" + n.UUID + "/management-roles", `{"roles_off":["serving"]}`, nodeObject(n)
		},
	}},
	"PATCH /api/v1/nodes/{uuid}/name": {{
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			n := addAuditNode(t, rig.st, "old-name")
			return "/api/v1/nodes/" + n.UUID + "/name", `{"name":"new-name"}`, auditCaseObject{kind: "node", id: n.UUID, name: "new-name"}
		},
	}},
	"POST /api/v1/nodes/{uuid}/recovery/probe": {{
		afterEffect: true,
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			n := addAuditNode(t, rig.st, "probe-node")
			rig.deps.Recovery = &recoveryTriggerStub{outcome: dto.NodeRecoveryOutcome{NodeUUID: n.UUID, Action: "probed"}}
			rig.h = Router(rig.deps)
			return "/api/v1/nodes/" + n.UUID + "/recovery/probe", "", nodeObject(n)
		},
	}},
	"PATCH /api/v1/nodes/{uuid}/runtime": {{
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			n := addAuditNode(t, rig.st, "rt-node")
			rig.deps.CallNode = func(context.Context, string, string, any) (json.RawMessage, error) {
				return json.RawMessage(`{"runtime":"docker"}`), nil
			}
			rig.h = Router(rig.deps)
			return "/api/v1/nodes/" + n.UUID + "/runtime", `{"runtime":"docker"}`, nodeObject(n)
		},
	}},
	"POST /api/v1/nodes/{uuid}/runtime/restart": {{
		afterEffect: true,
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			n := addAuditNode(t, rig.st, "rt-restart")
			rig.deps.Online = func(string) bool { return true }
			rig.deps.NodeRuntime = &fakeNodeRuntime{
				proxies:      map[string]*proto.RuntimeProxyStatus{},
				afterRestart: map[string]*proto.RuntimeProxyStatus{n.UUID: {}},
			}
			rig.h = Router(rig.deps)
			return "/api/v1/nodes/" + n.UUID + "/runtime/restart", "", nodeObject(n)
		},
	}},
	"PUT /api/v1/nodes/{uuid}/scheduling": {{
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			n := addAuditNode(t, rig.st, "sched-node")
			return "/api/v1/nodes/" + n.UUID + "/scheduling", `{"scheduling":"cordoned"}`, nodeObject(n)
		},
	}},
	"PUT /api/v1/nodes/{uuid}/server-dial-address": {{
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			n, _, err := rig.st.CreateNodePending("dial-node", "server_dial")
			if err != nil {
				t.Fatal(err)
			}
			if err := rig.st.SetNodeServerDialListen(n.UUID, ":9091"); err != nil {
				t.Fatal(err)
			}
			return "/api/v1/nodes/" + n.UUID + "/server-dial-address", `{"host_address":"10.0.0.9"}`, nodeObject(n)
		},
	}},
	"PUT /api/v1/nodes/{uuid}/server-url": {{
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			n := addAuditNode(t, rig.st, "url-node")
			if err := rig.st.SetNodeServerURL(n.UUID, "https://old.example.com"); err != nil {
				t.Fatal(err)
			}
			return "/api/v1/nodes/" + n.UUID + "/server-url", `{"server_url":"https://new.example.com"}`, nodeObject(n)
		},
	}},
	"PUT /api/v1/nodes/{uuid}/ssh": {{
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			withNodeSecretbox(t, rig.st)
			n := addAuditNode(t, rig.st, "ssh-put")
			body := fmt.Sprintf(`{"host":"10.0.0.10","port":22,"user":"root","auth_mode":"password","password":%q}`, auditSentinel)
			return "/api/v1/nodes/" + n.UUID + "/ssh", body, nodeObject(n)
		},
	}},
	"DELETE /api/v1/nodes/{uuid}/ssh": {{
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			withNodeSecretbox(t, rig.st)
			n := addAuditNode(t, rig.st, "ssh-del")
			if _, err := rig.st.SetNodeSSHCredential(n.UUID, "10.0.0.10", 22, "root", store.NodeSSHSecrets{Password: auditSentinel}); err != nil {
				t.Fatal(err)
			}
			return "/api/v1/nodes/" + n.UUID + "/ssh", "", nodeObject(n)
		},
	}},
	"GET /api/v1/nodes/{uuid}/terminal": {{
		send: sendTerminalWebSocket,
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			n := addAuditNode(t, rig.st, "term-node")
			rig.deps.Online = func(string) bool { return true }
			rig.deps.NodeCaps = func(string) []string { return []string{proto.CapWebterm} }
			rig.deps.Terminal.Sessions = webterm.New(rig.st.WebTermRepo())
			rig.deps.Terminal.Open = func(string, string, string, uint16, uint16, int) (net.Conn, error) {
				s, c := net.Pipe()
				_ = c.Close()
				return s, nil
			}
			rig.h = Router(rig.deps)
			return "/api/v1/nodes/" + n.UUID + "/terminal", "", auditCaseObject{kind: "terminal_session", id: "1", name: n.UUID}
		},
	}},
	"POST /api/v1/nodes/{uuid}/token/regenerate": {{
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			n := addAuditNode(t, rig.st, "regen-node")
			return "/api/v1/nodes/" + n.UUID + "/token/regenerate", "", nodeObject(n)
		},
	}},
	"POST /api/v1/nodes/{uuid}/upgrade": {
		{
			storage: "durable service",
			request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
				n := wireAuditUpgradeService(t, rig, "v26.12.0")
				return "/api/v1/nodes/" + n.UUID + "/upgrade", "", nodeObject(n)
			},
		},
		{
			storage:     "direct node rpc",
			afterEffect: true,
			request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
				n := addAuditNode(t, rig.st, "rpc-upgrade")
				rig.deps.Online = func(string) bool { return true }
				rig.deps.CallNode = func(context.Context, string, string, any) (json.RawMessage, error) {
					return json.RawMessage(`{"ok":true}`), nil
				}
				rig.h = Router(rig.deps)
				return "/api/v1/nodes/" + n.UUID + "/upgrade", "", nodeObject(n)
			},
		},
	},
	"POST /api/v1/agent-upgrades": {{
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			wireAuditUpgradeService(t, rig, "v26.12.0")
			rec := rig.do(rig.session, http.MethodPost, "/api/v1/agent-upgrades/preview", `{"scope":"all"}`)
			if rec.Code != http.StatusOK {
				t.Fatalf("preview = %d %s", rec.Code, rec.Body)
			}
			var p dto.AgentUpgradePreview
			if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
				t.Fatal(err)
			}
			body, err := json.Marshal(dto.AgentUpgradeCreateRequest{
				NodeUUIDs: p.NodeUUIDs, ExpectedTargetVersion: p.TargetVersion,
				ExpectedManifestFingerprint: p.ManifestFingerprint, IdempotencyKey: "audit-key-" + auditSentinel,
			})
			if err != nil {
				t.Fatal(err)
			}
			return "/api/v1/agent-upgrades", string(body), auditCaseObject{kind: "agent_upgrade", id: "1", name: "v26.12.0"}
		},
	}},
	"POST /api/v1/agent-upgrades/{id}/stop": {{
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			n := wireAuditUpgradeService(t, rig, "v26.12.0")
			run, err := rig.st.CreateAgentUpgrade(&store.AgentUpgradeRun{
				IdempotencyKey: "stop-k", RequestFingerprint: "stop-f", TargetVersion: "v26.12.0",
			}, []store.AgentUpgradeItem{{NodeUUID: n.UUID, Name: n.Name, Phase: "queued"}}, time.Now().UTC())
			if err != nil {
				t.Fatal(err)
			}
			return fmt.Sprintf("/api/v1/agent-upgrades/%d/stop", run.ID), "", auditCaseObject{kind: "agent_upgrade", id: fmt.Sprint(run.ID), name: "v26.12.0"}
		},
	}},
	"POST /api/v1/agent-upgrades/{id}/items/{uuid}/release": {{
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			n := wireAuditUpgradeService(t, rig, "v26.12.0")
			run, err := rig.st.CreateAgentUpgrade(&store.AgentUpgradeRun{
				IdempotencyKey: "rel-k", RequestFingerprint: "rel-f", TargetVersion: "v26.12.0",
			}, []store.AgentUpgradeItem{{NodeUUID: n.UUID, Name: n.Name, Phase: "unconfirmed"}}, time.Now().UTC())
			if err != nil {
				t.Fatal(err)
			}
			body := fmt.Sprintf(`{"note":"verified ended %s"}`, auditSentinel)
			return fmt.Sprintf("/api/v1/agent-upgrades/%d/items/%s/release", run.ID, n.UUID), body, auditCaseObject{kind: "agent_upgrade", id: fmt.Sprint(run.ID), name: "v26.12.0"}
		},
	}},
	"POST /api/v1/diagnostics/bundles": {{
		afterEffect: true,
		objectFrom: func(t *testing.T, rec *httptest.ResponseRecorder, obj *auditCaseObject) {
			id := jsonFieldID("id")(t, rec)
			obj.id, obj.name = id, id
		},
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			wireAuditDiagnostics(t, rig, true)
			return "/api/v1/diagnostics/bundles", `{"doctor":false}`, auditCaseObject{kind: "diagnostics_bundle"}
		},
	}},
	"POST /api/v1/diagnostics/debug-session": {{
		objectFrom: func(t *testing.T, rec *httptest.ResponseRecorder, obj *auditCaseObject) {
			id := jsonFieldID("session", "id")(t, rec)
			obj.id, obj.name = id, id
		},
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			wireAuditDiagnostics(t, rig, false)
			return "/api/v1/diagnostics/debug-session", `{"duration_seconds":60}`, auditCaseObject{kind: "debug_session"}
		},
	}},
	"DELETE /api/v1/diagnostics/debug-session": {{
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			mgr := wireAuditDiagnostics(t, rig, false)
			sess, err := mgr.StartDebug(context.Background(), diagnostics.DebugRequest{Duration: time.Minute, StartedBy: "admin"})
			if err != nil {
				t.Fatal(err)
			}
			return "/api/v1/diagnostics/debug-session", "", auditCaseObject{kind: "debug_session", id: sess.ID, name: sess.ID}
		},
	}},
}

func nodeObject(n *store.Node) auditCaseObject {
	name := n.Name
	if name == "" {
		name = n.Hostname
	}
	return auditCaseObject{kind: "node", id: n.UUID, name: name}
}

func addAuditNode(t *testing.T, st *store.Store, name string) *store.Node {
	t.Helper()
	n, _, err := st.CreateNodePending(name)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func withNodeSecretbox(t *testing.T, st *store.Store) {
	t.Helper()
	box, err := auth.NewSecretbox("audit-nodes-secret")
	if err != nil {
		t.Fatal(err)
	}
	st.SetSecretbox(box)
}

func jsonFieldID(keys ...string) func(*testing.T, *httptest.ResponseRecorder) string {
	return func(t *testing.T, rec *httptest.ResponseRecorder) string {
		t.Helper()
		dec := json.NewDecoder(strings.NewReader(rec.Body.String()))
		dec.UseNumber()
		var cur any
		if err := dec.Decode(&cur); err != nil {
			t.Fatalf("decode response %s: %v", rec.Body, err)
		}
		for _, k := range keys {
			m, ok := cur.(map[string]any)
			if !ok {
				t.Fatalf("missing %q in %s", k, rec.Body)
			}
			cur = m[k]
		}
		switch v := cur.(type) {
		case string:
			if v == "" {
				t.Fatalf("empty id at %v in %s", keys, rec.Body)
			}
			return v
		case json.Number:
			if v.String() == "" {
				t.Fatalf("empty numeric id at %v in %s", keys, rec.Body)
			}
			return v.String()
		default:
			t.Fatalf("non-id %T at %v in %s", cur, keys, rec.Body)
			return ""
		}
	}
}

type auditSSHPrechecker struct{}

func (auditSSHPrechecker) PrecheckSSH(_ context.Context, req provision.SSHPrecheckRequest) (provision.SSHPrecheckReport, error) {
	return provision.SSHPrecheckReport{Target: req.Target, Host: "10.0.0.5", Port: 22, User: "root"}, nil
}

type auditSSHInstaller struct{}

func (auditSSHInstaller) InstallSSH(_ context.Context, req provision.SSHInstallRequest) (provision.SSHInstallReport, error) {
	return provision.SSHInstallReport{
		Target: req.Target, Host: "10.0.0.5", Port: 22, User: "root",
		InstallDir: "/opt/gpuworks", ServerURL: req.ServerURL, AuthUsed: provision.AuthPassword,
	}, nil
}

func wireAuditUpgradeService(t *testing.T, rig *tokenRig, target string) *store.Node {
	t.Helper()
	n := addAuditNode(t, rig.st, "upg-node")
	if err := rig.st.SetNodeAgentInfo(n.UUID, "v26.11.0", ""); err != nil {
		t.Fatal(err)
	}
	if err := rig.st.UpdateNodeStatus(n.UUID, proto.NodeStatus{Sys: proto.SysInfo{OS: "linux", Arch: "amd64"}}); err != nil {
		t.Fatal(err)
	}
	tr := &upgradeAPITransport{connections: map[string]agentupgrade.Connection{
		n.UUID: {SessionID: "sess-1", Version: "v26.11.0", Caps: []string{proto.CapUpgradePush}, Ready: true},
	}}
	svc, err := agentupgrade.New(rig.st.AgentUpgradeRepo(), agentupgrade.Config{
		TargetVersion: target, ArtifactDir: t.TempDir(), Transport: tr, Gateway: upgradeAPIGateway{},
		BinaryAvailable: func(name string) bool { return name == "gpuworks-agent-linux-amd64" },
		ReadBinary:      func(string) ([]byte, error) { return []byte("binary"), nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	rig.deps.AgentUpgrades = AgentUpgradeHooks{Service: upgradeAPITestAdapter{service: svc}}
	rig.h = Router(rig.deps)
	return n
}

func wireAuditDiagnostics(t *testing.T, rig *tokenRig, withTerm bool) *diagnostics.Manager {
	t.Helper()
	mgr := diagnostics.NewManager(t.TempDir(), debuglog.New(slog.NewTextHandler(io.Discard, nil)), offlineNodes{}, testScope{rig.st}, slog.New(slog.DiscardHandler))
	mgr.SetRecords(rig.st.DiagnosticsRepo())
	logFile := t.TempDir() + "/gpuworks-server.log"
	if err := os.WriteFile(logFile, []byte("time="+time.Now().UTC().Format(time.RFC3339Nano)+" level=INFO msg=ok\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	mgr.SetSources(apiBundleSources{logFile: logFile})
	if withTerm {
		termCtx, endTerm := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			defer close(done)
			mgr.RunTerm(termCtx, time.Second)
		}()
		t.Cleanup(func() { endTerm(); <-done })
		// StartBundle checks the term before the scope. A missing deployment
		// proves the term is ready without starting a collection.
		for deadline := time.Now().Add(5 * time.Second); ; {
			_, err := mgr.StartBundle(context.Background(), diagnostics.BundleRequest{DeploymentIDs: []uint{999999}})
			code := productErrorCode(t, err)
			if code == ErrorDiagnosticsScopeUnknown {
				break
			}
			if code != messages.ErrorDiagnosticsCollectionTermEnded {
				t.Fatalf("unexpected diagnostics term probe result: %s (%v)", code, err)
			}
			if time.Now().After(deadline) {
				t.Fatal("diagnostics term did not start")
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	t.Cleanup(func() { _, _ = mgr.StopDebug() })
	rig.deps.Diagnostics = mgr
	rig.h = Router(rig.deps)
	return mgr
}

func sendTerminalWebSocket(t *testing.T, run auditCaseRun) (*httptest.ResponseRecorder, string) {
	t.Helper()
	srv := httptest.NewServer(run.rig.h)
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	hdr := run.req.Header.Clone()
	hdr.Del("Content-Type")
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + run.req.URL.RequestURI()
	conn, resp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{HTTPHeader: hdr})
	rec := httptest.NewRecorder()
	if err != nil {
		if resp != nil {
			rec.WriteHeader(resp.StatusCode)
			body, _ := io.ReadAll(resp.Body)
			_, _ = rec.Write(body)
		} else {
			rec.WriteHeader(http.StatusInternalServerError)
		}
		return rec, "127.0.0.1"
	}
	// Drain until the server closes the pipe so sess.Close finishes cleanly.
	_, _, _ = conn.Read(ctx)
	_ = conn.CloseNow()
	rec.WriteHeader(http.StatusSwitchingProtocols)
	return rec, "127.0.0.1"
}

// Terminal sessions keep the socket peer in TerminalSession.ClientIP while the
// nodes.terminal audit event records the trusted-proxy client_addr and peer_addr
// (ADR 0104 decision 4).
func TestTerminalAuditRecordsProxyAddrsWhileSessionKeepsSocketPeer(t *testing.T) {
	st, err := store.OpenWith(memdb.DSN(t, "term-proxy"), bus.New(), store.OpenOptions{Audit: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	proxies, invalid := auth.NewProxyTrust("127.0.0.0/8", nil)
	if len(invalid) != 0 {
		t.Fatal(invalid)
	}
	n := addAuditNode(t, st, "term-proxy-node")
	rig := newTokenRigOn(t, st, func(d *Deps) {
		d.Online = func(string) bool { return true }
		d.NodeCaps = func(string) []string { return []string{proto.CapWebterm} }
		d.Terminal.Sessions = webterm.New(st.WebTermRepo())
		d.Terminal.Open = func(string, string, string, uint16, uint16, int) (net.Conn, error) {
			s, c := net.Pipe()
			_ = c.Close()
			return s, nil
		}
	})
	rig.h = Router(rig.deps, auth.SessionPolicy{Proxies: proxies})
	srv := httptest.NewServer(rig.h)
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	before := len(auditRows(t, st))
	hdr := http.Header{
		"Authorization":   {"Bearer " + rig.session},
		"X-Forwarded-For": {"198.51.100.42"},
	}
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/api/v1/nodes/"+n.UUID+"/terminal", &websocket.DialOptions{HTTPHeader: hdr})
	if err != nil {
		t.Fatal(err)
	}
	_, _, _ = conn.Read(ctx)
	_ = conn.CloseNow()

	sessions, err := st.TerminalSessions(10)
	if err != nil || len(sessions) != 1 {
		t.Fatalf("sessions = %+v, err=%v", sessions, err)
	}
	if sessions[0].ClientIP != "127.0.0.1" {
		t.Fatalf("TerminalSession.ClientIP = %q, want socket peer 127.0.0.1", sessions[0].ClientIP)
	}
	rows := auditRows(t, st)[before:]
	if len(rows) != 1 {
		t.Fatalf("audit rows = %d, want 1", len(rows))
	}
	got := rows[0]
	if got["action"] != "nodes.terminal" || got["object_kind"] != "terminal_session" || got["object_id"] != fmt.Sprint(sessions[0].ID) ||
		got["client_addr"] != "198.51.100.42" || got["peer_addr"] != "127.0.0.1" {
		t.Fatalf("terminal audit row = %+v", got)
	}
}

// No-op / unchanged writes across nodes, agent upgrades, and debug sessions
// leave no audit events and do not trigger unreported counts.
func TestNodesUpgradesDiagnosticsUnchangedAndBatch(t *testing.T) {
	st, err := store.OpenWith(memdb.DSN(t, "nodes-noop"), bus.New(), store.OpenOptions{Audit: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	rig := newTokenRigOn(t, st, func(d *Deps) {
		d.Networks = network.New(st, network.StoreCatalog{Store: st})
	})
	wireAuditDiagnostics(t, rig, false)
	n1 := addAuditNode(t, st, "n1")
	n2 := addAuditNode(t, st, "n2")
	if err := st.SetNodeServerURL(n1.UUID, "https://same.example.com"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetNodeScheduling(n1.UUID, store.NodeCordoned); err != nil {
		t.Fatal(err)
	}

	before := len(auditRows(t, st))
	for _, c := range []struct{ method, path, body string }{
		{http.MethodPatch, "/api/v1/nodes/" + n1.UUID + "/name", `{"name":"n1"}`},
		{http.MethodPut, "/api/v1/nodes/" + n1.UUID + "/server-url", `{"server_url":"https://same.example.com"}`},
		{http.MethodPut, "/api/v1/nodes/" + n1.UUID + "/scheduling", `{"scheduling":"cordoned"}`},
		{http.MethodPost, "/api/v1/nodes/" + n1.UUID + "/evict", ""},
		{http.MethodDelete, "/api/v1/diagnostics/debug-session", ""},
	} {
		rec := rig.do(rig.session, c.method, c.path, c.body)
		if rec.Code < 200 || rec.Code > 299 {
			t.Fatalf("%s %s = %d %s", c.method, c.path, rec.Code, rec.Body)
		}
	}
	if got := len(auditRows(t, st)); got != before {
		t.Fatalf("no-op writes left %d events, want 0", got-before)
	}
	if n := unreported(st); n != 0 {
		t.Fatalf("unreported = %d, want 0", n)
	}

	// Multi-node management-roles batch records one event per changed node.
	rec := rig.do(rig.session, http.MethodPatch, "/api/v1/nodes/management-roles", fmt.Sprintf(`{"node_uuids":[%q,%q],"deny":["serving"]}`, n1.UUID, n2.UUID))
	if rec.Code != http.StatusOK {
		t.Fatalf("batch roles = %d %s", rec.Code, rec.Body)
	}
	rows := auditRows(t, st)[before:]
	if len(rows) != 2 || rows[0]["object_id"] != n1.UUID || rows[1]["object_id"] != n2.UUID {
		t.Fatalf("batch rows = %+v", rows)
	}
	// Repeating the same batch leaves no new event.
	rec = rig.do(rig.session, http.MethodPatch, "/api/v1/nodes/management-roles", fmt.Sprintf(`{"node_uuids":[%q,%q],"deny":["serving"]}`, n1.UUID, n2.UUID))
	if rec.Code != http.StatusOK {
		t.Fatalf("repeat batch roles = %d %s", rec.Code, rec.Body)
	}
	if got := len(auditRows(t, st)); got != before+2 || unreported(st) != 0 {
		t.Fatalf("repeat batch left %d events, unreported=%d", got-before-2, unreported(st))
	}
}
