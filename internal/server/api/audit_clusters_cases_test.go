package api

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/auditlog"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/provider"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/testenv/memdb"
)

func init() {
	maps.Copy(auditCases, clusterAuditCases)
}

var clusterAuditCases = map[string][]auditCase{
	"POST /api/v1/kube/clusters": {{
		objectID: jsonFieldID("uuid"),
		request: func(*testing.T, *tokenRig) (string, string, auditCaseObject) {
			return "/api/v1/kube/clusters", `{"name":"prod-k8s","server_url":"https://cp.example.com"}`, auditCaseObject{kind: "kube_cluster", name: "prod-k8s"}
		},
	}},
	"PUT /api/v1/kube/clusters/{uuid}": {{
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			c := addAuditKubeCluster(t, rig.st, "edit-k8s", nil, "")
			return "/api/v1/kube/clusters/" + c.UUID, `{"name":"renamed-k8s"}`, auditCaseObject{kind: "kube_cluster", id: c.UUID, name: "renamed-k8s"}
		},
	}},
	"DELETE /api/v1/kube/clusters/{uuid}": {{
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			c := addAuditKubeCluster(t, rig.st, "del-k8s", nil, "")
			return "/api/v1/kube/clusters/" + c.UUID, "", auditCaseObject{kind: "kube_cluster", id: c.UUID, name: c.Name}
		},
	}},
	"POST /api/v1/kube/clusters/{uuid}/revoke": {{
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			c := addAuditKubeCluster(t, rig.st, "rev-k8s", nil, "")
			return "/api/v1/kube/clusters/" + c.UUID + "/revoke", "", auditCaseObject{kind: "kube_cluster", id: c.UUID, name: c.Name}
		},
	}},
	"PUT /api/v1/kube/clusters/{uuid}/pools": {{
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			pid := wireAuditKubeProvider(t, rig)
			c := addAuditKubeCluster(t, rig.st, "pools-k8s", &pid, "c-gpu", store.KubeClusterPool{PoolID: "np-1", LabelKey: "alibabacloud.com/nodepool-id"})
			return "/api/v1/kube/clusters/" + c.UUID + "/pools", `{"provider_pool_ids":["np-2"]}`, auditCaseObject{kind: "kube_cluster", id: c.UUID, name: c.Name}
		},
	}},
	"POST /api/v1/kube/clusters/{uuid}/apply": {{
		afterEffect: true,
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			pid := wireAuditKubeProvider(t, rig)
			c := addAuditKubeCluster(t, rig.st, "apply-k8s", &pid, "c-gpu", store.KubeClusterPool{PoolID: "np-1", LabelKey: "alibabacloud.com/nodepool-id"})
			return "/api/v1/kube/clusters/" + c.UUID + "/apply", `{"dry_run":true}`, auditCaseObject{kind: "kube_cluster", id: c.UUID, name: c.Name}
		},
	}},
	"POST /api/v1/kube/clusters/{uuid}/remove": {{
		afterEffect: true,
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			pid := wireAuditKubeProvider(t, rig)
			c := addAuditKubeCluster(t, rig.st, "remove-k8s", &pid, "c-gpu", store.KubeClusterPool{PoolID: "np-1", LabelKey: "alibabacloud.com/nodepool-id"})
			return "/api/v1/kube/clusters/" + c.UUID + "/remove", `{"dry_run":true}`, auditCaseObject{kind: "kube_cluster", id: c.UUID, name: c.Name}
		},
	}},
	"POST /api/v1/kube/enroll": {{
		enrollment: "enroll-k8s",
		action:     auth.ActionNodesEnroll.Name(),
		objectID:   jsonFieldID("node_uuid"),
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			c := addAuditKubeCluster(t, rig.st, "enroll-k8s", nil, "")
			body := fmt.Sprintf(`{"token":%q,"cluster_uid":"uid-1","node_name":"k8s-gpu-1"}`, c.Token)
			return "/api/v1/kube/enroll", body, auditCaseObject{kind: "node", name: "k8s-gpu-1"}
		},
	}},
	"POST /api/v1/slurm/clusters": {{
		objectID: jsonFieldID("uuid"),
		request: func(*testing.T, *tokenRig) (string, string, auditCaseObject) {
			return "/api/v1/slurm/clusters", `{"name":"prod-slurm","server_url":"https://cp.example.com"}`, auditCaseObject{kind: "slurm_cluster", name: "prod-slurm"}
		},
	}},
	"PUT /api/v1/slurm/clusters/{uuid}": {{
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			c := addAuditSlurmCluster(t, rig.st, "edit-slurm", nil, "")
			return "/api/v1/slurm/clusters/" + c.UUID, `{"name":"renamed-slurm"}`, auditCaseObject{kind: "slurm_cluster", id: c.UUID, name: "renamed-slurm"}
		},
	}},
	"DELETE /api/v1/slurm/clusters/{uuid}": {{
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			c := addAuditSlurmCluster(t, rig.st, "del-slurm", nil, "")
			return "/api/v1/slurm/clusters/" + c.UUID, "", auditCaseObject{kind: "slurm_cluster", id: c.UUID, name: c.Name}
		},
	}},
	"POST /api/v1/slurm/clusters/{uuid}/revoke": {{
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			c := addAuditSlurmCluster(t, rig.st, "rev-slurm", nil, "")
			return "/api/v1/slurm/clusters/" + c.UUID + "/revoke", "", auditCaseObject{kind: "slurm_cluster", id: c.UUID, name: c.Name}
		},
	}},
	"POST /api/v1/slurm/clusters/{uuid}/apply": {{
		afterEffect: true,
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			pid := wireAuditSlurmProvider(t, rig)
			c := addAuditSlurmCluster(t, rig.st, "apply-slurm", &pid, "ehpc-sz-1")
			return "/api/v1/slurm/clusters/" + c.UUID + "/apply", `{"dry_run":false}`, auditCaseObject{kind: "slurm_cluster", id: c.UUID, name: c.Name}
		},
	}},
	"POST /api/v1/slurm/clusters/{uuid}/remove": {{
		afterEffect: true,
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			pid := wireAuditSlurmProvider(t, rig)
			c := addAuditSlurmCluster(t, rig.st, "remove-slurm", &pid, "ehpc-sz-1")
			return "/api/v1/slurm/clusters/" + c.UUID + "/remove", `{"step":"remove_check"}`, auditCaseObject{kind: "slurm_cluster", id: c.UUID, name: c.Name}
		},
	}},
	"POST /api/v1/slurm/enroll": {{
		enrollment: "enroll-slurm",
		action:     auth.ActionNodesEnroll.Name(),
		objectID:   jsonFieldID("node_uuid"),
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			c := addAuditSlurmCluster(t, rig.st, "enroll-slurm", nil, "")
			body := fmt.Sprintf(`{"token":%q,"slurm_cluster_name":"hpc-1","node_name":"gpu001"}`, c.Token)
			return "/api/v1/slurm/enroll", body, auditCaseObject{kind: "node", name: "gpu001"}
		},
	}},
}

func addAuditKubeCluster(t *testing.T, st *store.Store, name string, providerID *uint, providerClusterID string, pools ...store.KubeClusterPool) *store.KubeCluster {
	t.Helper()
	c, err := st.CreateKubeCluster(store.KubeCluster{
		Name: name, Namespace: kubeDefaultNamespace, ServerURL: "https://cp.example.com",
		AgentImageSource: "dockerhub", StateDir: kubeDefaultStateDir, EnginePorts: kubeDefaultEnginePorts,
		IdleReturnSeconds: store.KubeDefaultIdleReturnSeconds, Priority: store.KubeDefaultPriority,
		ProviderID: providerID, ProviderClusterID: providerClusterID,
	}, pools...)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func addAuditSlurmCluster(t *testing.T, st *store.Store, name string, providerID *uint, providerClusterID string) *store.SlurmCluster {
	t.Helper()
	c, err := st.CreateSlurmCluster(store.SlurmCluster{
		Name: name, ServerURL: "https://cp.example.com", RunAs: store.SlurmDefaultRunAs,
		InstallDir: store.SlurmDefaultInstallDir, ScriptDir: store.SlurmDefaultScriptDir,
		IdleReturnSeconds: store.SlurmDefaultIdleReturnSeconds, PendingTimeoutSeconds: store.SlurmDefaultPendingTimeoutSeconds,
		ProviderID: providerID, ProviderClusterID: providerClusterID,
	})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func wireAuditKubeProvider(t *testing.T, rig *tokenRig) uint {
	t.Helper()
	box, err := auth.NewSecretbox("audit-kube-secret")
	if err != nil {
		t.Fatal(err)
	}
	rig.st.SetSecretbox(box)
	fake := &objectAPI{objects: map[string]bool{}}
	drv := &apiClusterDriver{kubeconfig: objectAPIKubeconfig(t, fake)}
	provider.Register(drv)
	svc := provider.NewService(rig.st, box)
	p, err := svc.Add(context.Background(), drv.Name(), "ack", provider.Credentials{APIKey: auditSentinel})
	if err != nil {
		t.Fatal(err)
	}
	rig.deps.Providers = svc
	rig.h = Router(rig.deps)
	return p.ID
}

func wireAuditSlurmProvider(t *testing.T, rig *tokenRig) uint {
	t.Helper()
	box, err := auth.NewSecretbox("audit-slurm-secret")
	if err != nil {
		t.Fatal(err)
	}
	rig.st.SetSecretbox(box)
	drv := &applyDriver{answer: func(script string) (provider.SlurmManagerRun, error) {
		if strings.Contains(script, "mode='remove_check'") || strings.Contains(script, "mode='uninstall_agents'") {
			return provider.SlurmManagerRun{ManagerInstance: "i-mgr", Output: "GWKS_SLURM step=precheck status=ok cluster=demo\nGWKS_SLURM step=remove status=ok path=/etc/slurm/slurm.conf backup=none\nGWKS_SLURM step=reconfigure status=ok\nGWKS_SLURM step=done status=ok\n"}, nil
		}
		return provider.SlurmManagerRun{ManagerInstance: "i-mgr", Output: setupDoneOutput}, nil
	}}
	drv.instances = map[string]provider.Instance{
		"i-gpu000": ehpcNode("i-gpu000", "gpu000", "ehpc-sz-1", "slurm", 1),
	}
	provider.Register(drv)
	svc := provider.NewService(rig.st, box)
	p, err := svc.Add(context.Background(), drv.Name(), "ehpc", provider.Credentials{APIKey: auditSentinel})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Sync(context.Background(), p.ID); err != nil {
		t.Fatal(err)
	}
	rig.deps.Providers = svc
	rig.h = Router(rig.deps)
	return p.ID
}

// Kube and Slurm enrollment: first enroll records one nodes.enroll event with
// actor_kind=enrollment_token and leaks neither enrollment nor node tokens;
// idempotent repeat (created == false) leaves no event and no unreported count;
// known-cluster refusal records refused, while unknown-token refusal leaves no
// event (ADR 0104 revision, item 5).
func TestKubeAndSlurmEnrollAuditSemantics(t *testing.T) {
	st, memory := auditedStore(t)
	rig := newTokenRigOn(t, st)
	kc := addAuditKubeCluster(t, st, "k8s-prod", nil, "")
	sc := addAuditSlurmCluster(t, st, "slurm-prod", nil, "")

	send := func(path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		rig.h.ServeHTTP(rec, req)
		return rec
	}

	// Kube: first enroll creates node and records 1 ok event.
	rec := send("/api/v1/kube/enroll", fmt.Sprintf(`{"token":%q,"cluster_uid":"uid-a","node_name":"n-k1"}`, kc.Token))
	if rec.Code != http.StatusOK {
		t.Fatalf("kube first enroll = %d %s", rec.Code, rec.Body)
	}
	var kResp struct {
		NodeUUID  string `json:"node_uuid"`
		NodeToken string `json:"node_token"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &kResp); err != nil {
		t.Fatal(err)
	}

	// Kube: idempotent repeat (created == false) leaves no event and no unreported count.
	rec = send("/api/v1/kube/enroll", fmt.Sprintf(`{"token":%q,"cluster_uid":"uid-a","node_name":"n-k1"}`, kc.Token))
	if rec.Code != http.StatusOK {
		t.Fatalf("kube repeat enroll = %d %s", rec.Code, rec.Body)
	}
	// Kube: known cluster mismatch -> refused event.
	rec = send("/api/v1/kube/enroll", fmt.Sprintf(`{"token":%q,"cluster_uid":"uid-wrong","node_name":"n-k2"}`, kc.Token))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("kube mismatch = %d %s", rec.Code, rec.Body)
	}
	// Kube: unknown token -> no event.
	rec = send("/api/v1/kube/enroll", `{"token":"unknown-kube-token","cluster_uid":"uid-a","node_name":"n-k3"}`)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("kube unknown = %d %s", rec.Code, rec.Body)
	}

	// Slurm: first enroll creates node and records 1 ok event.
	rec = send("/api/v1/slurm/enroll", fmt.Sprintf(`{"token":%q,"slurm_cluster_name":"hpc-a","node_name":"n-s1"}`, sc.Token))
	if rec.Code != http.StatusOK {
		t.Fatalf("slurm first enroll = %d %s", rec.Code, rec.Body)
	}
	var sResp struct {
		NodeUUID  string `json:"node_uuid"`
		NodeToken string `json:"node_token"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &sResp); err != nil {
		t.Fatal(err)
	}
	// Slurm: idempotent repeat (created == false) leaves no event.
	rec = send("/api/v1/slurm/enroll", fmt.Sprintf(`{"token":%q,"slurm_cluster_name":"hpc-a","node_name":"n-s1"}`, sc.Token))
	if rec.Code != http.StatusOK {
		t.Fatalf("slurm repeat enroll = %d %s", rec.Code, rec.Body)
	}
	// Slurm: known cluster mismatch -> refused event.
	rec = send("/api/v1/slurm/enroll", fmt.Sprintf(`{"token":%q,"slurm_cluster_name":"hpc-wrong","node_name":"n-s2"}`, sc.Token))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("slurm mismatch = %d %s", rec.Code, rec.Body)
	}
	// Slurm: unknown token -> no event.
	rec = send("/api/v1/slurm/enroll", `{"token":"unknown-slurm-token","slurm_cluster_name":"hpc-a","node_name":"n-s3"}`)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("slurm unknown = %d %s", rec.Code, rec.Body)
	}

	if n := unreported(st); n != 0 {
		t.Fatalf("unreported = %d, want 0", n)
	}
	events := recorded(t, st, memory)
	want := []auditlog.Event{
		{TenantID: 1, ActorKind: auditlog.ActorEnrollmentToken, ActorName: "k8s-prod", Action: "nodes.enroll", ObjectKind: "node", ObjectID: kResp.NodeUUID, ObjectName: "n-k1", Result: auditlog.ResultOK, ClientAddr: "192.0.2.1"},
		{TenantID: 1, ActorKind: auditlog.ActorEnrollmentToken, ActorName: "slurm-prod", Action: "nodes.enroll", ObjectKind: "node", ObjectID: sResp.NodeUUID, ObjectName: "n-s1", Result: auditlog.ResultOK, ClientAddr: "192.0.2.1"},
		{TenantID: 1, ActorKind: auditlog.ActorEnrollmentToken, ActorName: "k8s-prod", Action: "nodes.enroll", Result: auditlog.ResultRefused, Code: ErrorKubeEnrollRefused, ClientAddr: "192.0.2.1"},
		{TenantID: 1, ActorKind: auditlog.ActorEnrollmentToken, ActorName: "slurm-prod", Action: "nodes.enroll", Result: auditlog.ResultRefused, Code: ErrorSlurmEnrollRefused, ClientAddr: "192.0.2.1"},
	}
	wantEvents(t, events, want)

	// Neither enrollment tokens nor node tokens may appear anywhere in recorded events.
	raw, _ := json.Marshal(events)
	for _, secret := range []string{kc.Token, sc.Token, kResp.NodeToken, sResp.NodeToken, "unknown-kube-token", "unknown-slurm-token"} {
		if strings.Contains(string(raw), secret) {
			t.Fatalf("secret %q leaked into audit events: %s", secret, raw)
		}
	}
}

// Re-revoking an already revoked cluster or submitting an unchanged edit leaves
// no audit event and no unreported count.
func TestClusterUnchangedOperationsLeaveNoEvent(t *testing.T) {
	st, err := store.OpenWith(memdb.DSN(t, "clusters-noop"), bus.New(), store.OpenOptions{Audit: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	rig := newTokenRigOn(t, st)
	kc := addAuditKubeCluster(t, st, "k-noop", nil, "")
	sc := addAuditSlurmCluster(t, st, "s-noop", nil, "")
	if err := st.RevokeKubeCluster(kc.UUID); err != nil {
		t.Fatal(err)
	}
	if err := st.RevokeSlurmCluster(sc.UUID); err != nil {
		t.Fatal(err)
	}
	before := len(auditRows(t, st))
	for _, c := range []struct{ method, path, body string }{
		{http.MethodPost, "/api/v1/kube/clusters/" + kc.UUID + "/revoke", ""},
		{http.MethodPut, "/api/v1/kube/clusters/" + kc.UUID, `{"name":"k-noop"}`},
		{http.MethodPost, "/api/v1/slurm/clusters/" + sc.UUID + "/revoke", ""},
		{http.MethodPut, "/api/v1/slurm/clusters/" + sc.UUID, `{"name":"s-noop"}`},
	} {
		rec := rig.do(rig.session, c.method, c.path, c.body)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s %s = %d %s", c.method, c.path, rec.Code, rec.Body)
		}
	}
	if got := len(auditRows(t, st)); got != before || unreported(st) != 0 {
		t.Fatalf("unchanged cluster ops left %d events, unreported=%d", got-before, unreported(st))
	}
}
