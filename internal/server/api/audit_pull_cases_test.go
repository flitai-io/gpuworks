package api

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func init() {
	maps.Copy(auditCases, pullAuditCases)
}

func withPullSecretbox(t *testing.T, st *store.Store) {
	t.Helper()
	box, err := auth.NewSecretbox("audit-pull-test-secret-key")
	if err != nil {
		t.Fatal(err)
	}
	st.SetSecretbox(box)
}

func seedPullCredential(t *testing.T, st *store.Store, host string) store.SourceCredentialView {
	t.Helper()
	withPullSecretbox(t, st)
	view, err := st.PutSourceCredential(0, host, "bot", "tok-"+auditSentinel)
	if err != nil {
		t.Fatal(err)
	}
	return view
}

func seedPullProxy(t *testing.T, st *store.Store, addr string) store.PullProxySpec {
	t.Helper()
	withPullSecretbox(t, st)
	spec, err := st.CreatePullProxy(store.PullProxySpec{
		HTTPProxy: addr, Username: "proxyuser", Note: "note-" + auditSentinel,
	}, "proxypass-"+auditSentinel)
	if err != nil {
		t.Fatal(err)
	}
	return spec
}

func seedPullRule(t *testing.T, st *store.Store, match, endpoint string) store.PullSourceRuleSpec {
	t.Helper()
	spec, err := st.CreatePullSourceRule(store.PullSourceRuleSpec{
		Match: match, Endpoints: []string{endpoint}, AllowUpstream: true, Note: "note-" + auditSentinel,
	})
	if err != nil {
		t.Fatal(err)
	}
	return spec
}

func seedSyncGroup(t *testing.T, st *store.Store, name string) store.SyncGroupSpec {
	t.Helper()
	spec, err := st.CreateSyncGroup(store.SyncGroupSpec{Name: name, RateLimitKiB: 1024})
	if err != nil {
		t.Fatal(err)
	}
	return spec
}

var pullAuditCases = map[string][]auditCase{
	"POST /api/v1/pull/credentials": {{
		objectID: auditJSONID("id"),
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			withPullSecretbox(t, rig.st)
			body := fmt.Sprintf(`{"host":"ghcr.io","username":"bot-%s","secret":"sec-%s"}`, auditSentinel, auditSentinel)
			return "/api/v1/pull/credentials", body, auditCaseObject{kind: "pull_credential", name: "ghcr.io"}
		},
	}},
	"PUT /api/v1/pull/credentials/{id}": {{
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			view := seedPullCredential(t, rig.st, "ghcr.io")
			body := fmt.Sprintf(`{"host":"quay.io","username":"bot-%s","secret":"sec-%s"}`, auditSentinel, auditSentinel)
			return fmt.Sprintf("/api/v1/pull/credentials/%d", view.ID), body, auditCaseObject{kind: "pull_credential", id: fmt.Sprint(view.ID), name: "quay.io"}
		},
	}},
	"DELETE /api/v1/pull/credentials/{id}": {{
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			view := seedPullCredential(t, rig.st, "ghcr.io")
			return fmt.Sprintf("/api/v1/pull/credentials/%d", view.ID), "", auditCaseObject{kind: "pull_credential", id: fmt.Sprint(view.ID), name: view.Host}
		},
	}},
	"POST /api/v1/pull/credentials/{id}/test": {{
		afterEffect: true,
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			view := seedPullCredential(t, rig.st, "ghcr.io")
			prev := checkSourceLogin
			checkSourceLogin = func(context.Context, *http.Client, proto.SourceAuth) error { return nil }
			t.Cleanup(func() { checkSourceLogin = prev })
			return fmt.Sprintf("/api/v1/pull/credentials/%d/test", view.ID), "", auditCaseObject{kind: "pull_credential", id: fmt.Sprint(view.ID), name: view.Host}
		},
	}},
	"POST /api/v1/pull/proxies": {{
		objectID: auditJSONID("id"),
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			withPullSecretbox(t, rig.st)
			body := fmt.Sprintf(`{"http_proxy":"http://proxy.corp:3128","username":"u-%s","password":"pw-%s","note":%q}`, auditSentinel, auditSentinel, auditSentinel)
			return "/api/v1/pull/proxies", body, auditCaseObject{kind: "pull_proxy", name: "http://proxy.corp:3128"}
		},
	}},
	"PUT /api/v1/pull/proxies/order": {{
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			p1 := seedPullProxy(t, rig.st, "http://p1.corp:3128")
			p2 := seedPullProxy(t, rig.st, "http://p2.corp:3128")
			return "/api/v1/pull/proxies/order", fmt.Sprintf(`{"ids":[%d,%d]}`, p2.ID, p1.ID),
				auditCaseObject{kind: "pull_proxy", id: fmt.Sprint(p2.ID), name: "http://p2.corp:3128"}
		},
		also: []auditCaseObject{{kind: "pull_proxy", id: "1", name: "http://p1.corp:3128", tenant: store.DefaultTenantID}},
	}},
	"DELETE /api/v1/pull/proxies/{id}": {{
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			p := seedPullProxy(t, rig.st, "http://del.corp:3128")
			return fmt.Sprintf("/api/v1/pull/proxies/%d", p.ID), "", auditCaseObject{kind: "pull_proxy", id: fmt.Sprint(p.ID), name: "http://del.corp:3128"}
		},
	}},
	"PUT /api/v1/pull/proxies/{id}": {{
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			p := seedPullProxy(t, rig.st, "http://old.corp:3128")
			body := fmt.Sprintf(`{"http_proxy":"http://new.corp:3128","username":"u-%s","password":"pw-%s","note":%q}`, auditSentinel, auditSentinel, auditSentinel)
			return fmt.Sprintf("/api/v1/pull/proxies/%d", p.ID), body, auditCaseObject{kind: "pull_proxy", id: fmt.Sprint(p.ID), name: "http://new.corp:3128"}
		},
	}},
	"POST /api/v1/pull/source-rules": {{
		objectID: auditJSONID("id"),
		request: func(*testing.T, *tokenRig) (string, string, auditCaseObject) {
			body := fmt.Sprintf(`{"match":"docker.io/*","endpoints":["mirror.corp:5000"],"allow_upstream":true,"note":%q}`, auditSentinel)
			return "/api/v1/pull/source-rules", body, auditCaseObject{kind: "pull_source_rule", name: "docker.io/*"}
		},
	}},
	"PUT /api/v1/pull/source-rules/order": {{
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			r1 := seedPullRule(t, rig.st, "docker.io/*", "m1.corp:5000")
			r2 := seedPullRule(t, rig.st, "ghcr.io/*", "m2.corp:5000")
			return "/api/v1/pull/source-rules/order", fmt.Sprintf(`{"ids":[%d,%d]}`, r2.ID, r1.ID),
				auditCaseObject{kind: "pull_source_rule", id: fmt.Sprint(r2.ID), name: "ghcr.io/*"}
		},
		also: []auditCaseObject{{kind: "pull_source_rule", id: "1", name: "docker.io/*", tenant: store.DefaultTenantID}},
	}},
	"POST /api/v1/pull/source-rules/test": {{
		afterEffect: true,
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			node, err := rig.st.RegisterNode("probe-node", store.HashToken("probe-tok"), "probe-node")
			if err != nil {
				t.Fatal(err)
			}
			rig.deps.Online = func(uuid string) bool { return uuid == node.UUID }
			rig.deps.CallNode = func(_ context.Context, _ string, _ string, _ any) (json.RawMessage, error) {
				return json.Marshal(proto.SourceProbeResult{
					Outcomes: []proto.SourceProbeOutcome{{Base: "https://hf-mirror.com", Status: "ok", Code: 200}},
				})
			}
			rig.h = Router(rig.deps)
			body := fmt.Sprintf(`{"match":"https://huggingface.co","endpoints":["https://hf-mirror.com"],"allow_upstream":true,"node_uuid":%q,"repo":"org/%s"}`, node.UUID, auditSentinel)
			return "/api/v1/pull/source-rules/test", body, auditCaseObject{kind: "node", id: node.UUID, name: "probe-node"}
		},
	}},
	"DELETE /api/v1/pull/source-rules/{id}": {{
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			r := seedPullRule(t, rig.st, "docker.io/*", "m1.corp:5000")
			return fmt.Sprintf("/api/v1/pull/source-rules/%d", r.ID), "", auditCaseObject{kind: "pull_source_rule", id: fmt.Sprint(r.ID), name: r.Match}
		},
	}},
	"PUT /api/v1/pull/source-rules/{id}": {{
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			r := seedPullRule(t, rig.st, "docker.io/*", "m1.corp:5000")
			body := fmt.Sprintf(`{"match":"quay.io/*","endpoints":["m2.corp:5000"],"allow_upstream":true,"note":%q}`, auditSentinel)
			return fmt.Sprintf("/api/v1/pull/source-rules/%d", r.ID), body, auditCaseObject{kind: "pull_source_rule", id: fmt.Sprint(r.ID), name: "quay.io/*"}
		},
	}},
	"POST /api/v1/pull/sync-groups": {{
		objectID: auditJSONID("id"),
		request: func(*testing.T, *tokenRig) (string, string, auditCaseObject) {
			return "/api/v1/pull/sync-groups", `{"name":"rack-east","rate_limit_kib_s":512}`, auditCaseObject{kind: "sync_group", name: "rack-east"}
		},
	}},
	"DELETE /api/v1/pull/sync-groups/{id}": {{
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			g := seedSyncGroup(t, rig.st, "rack-del")
			return fmt.Sprintf("/api/v1/pull/sync-groups/%d", g.ID), "", auditCaseObject{kind: "sync_group", id: fmt.Sprint(g.ID), name: g.Name}
		},
	}},
	"PUT /api/v1/pull/sync-groups/{id}": {{
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			g := seedSyncGroup(t, rig.st, "rack-old")
			return fmt.Sprintf("/api/v1/pull/sync-groups/%d", g.ID), `{"name":"rack-new","rate_limit_kib_s":2048}`,
				auditCaseObject{kind: "sync_group", id: fmt.Sprint(g.ID), name: "rack-new"}
		},
	}},
}

// Reordering proxies or source rules with no position change leaves zero
// events (and zero unreported), and neither credential secrets nor proxy
// userinfo/passwords ever appear in audit_events (including on refusal).
func TestPullAuditReorderUnchangedAndSecretNonLeakage(t *testing.T) {
	st, memory := auditedStore(t)
	rig := newTokenRigOn(t, st)
	withPullSecretbox(t, st)

	p1 := seedPullProxy(t, st, "http://p1.corp:3128")
	p2 := seedPullProxy(t, st, "http://p2.corp:3128")
	r1 := seedPullRule(t, st, "docker.io/*", "m1.corp:5000")
	r2 := seedPullRule(t, st, "ghcr.io/*", "m2.corp:5000")

	if rec := rig.do(rig.session, http.MethodPut, "/api/v1/pull/proxies/order", fmt.Sprintf(`{"ids":[%d,%d]}`, p1.ID, p2.ID)); rec.Code != http.StatusOK {
		t.Fatalf("unchanged proxy order = %d %s", rec.Code, rec.Body)
	}
	if rec := rig.do(rig.session, http.MethodPut, "/api/v1/pull/source-rules/order", fmt.Sprintf(`{"ids":[%d,%d]}`, r1.ID, r2.ID)); rec.Code != http.StatusOK {
		t.Fatalf("unchanged rule order = %d %s", rec.Code, rec.Body)
	}
	if len(memory.Events()) != 0 || unreported(st) != 0 {
		t.Fatalf("unchanged reorders left events=%d unreported=%d", len(memory.Events()), unreported(st))
	}

	const credSecret = "pull-cred-secret-7733"
	const proxyPass = "proxy-pass-6644"
	const inlinePass = "inline-userinfo-pass-5555"

	if rec := rig.do(rig.session, http.MethodPost, "/api/v1/pull/credentials",
		fmt.Sprintf(`{"host":"registry.example.com","username":"ci-user","secret":%q}`, credSecret)); rec.Code != http.StatusCreated {
		t.Fatalf("create cred = %d %s", rec.Code, rec.Body)
	}
	if rec := rig.do(rig.session, http.MethodPost, "/api/v1/pull/proxies",
		fmt.Sprintf(`{"http_proxy":"http://p3.corp:3128","username":"pu","password":%q}`, proxyPass)); rec.Code != http.StatusCreated {
		t.Fatalf("create proxy = %d %s", rec.Code, rec.Body)
	}
	// Refused proxy URL carrying user:pass@ must never leak the password into refusal events.
	if rec := rig.do(rig.session, http.MethodPost, "/api/v1/pull/proxies",
		fmt.Sprintf(`{"http_proxy":"http://bob:%s@p4.corp:3128"}`, inlinePass)); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad proxy URL = %d %s", rec.Code, rec.Body)
	}

	got := recorded(t, st, memory)
	if len(got) != 3 {
		t.Fatalf("events = %d, want 3: %+v", len(got), got)
	}
	for _, ev := range got {
		joined := strings.Join([]string{ev.Action, ev.ObjectKind, ev.ObjectID, ev.ObjectName, ev.Code, ev.ActorName}, " ")
		for _, secret := range []string{credSecret, proxyPass, inlinePass} {
			if strings.Contains(joined, secret) {
				t.Errorf("pull secret %q leaked into audit event: %+v", secret, ev)
			}
		}
	}
}
