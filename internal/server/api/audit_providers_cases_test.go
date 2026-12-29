package api

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/auditlog"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/provider"
	"gpuworks.ai/gpuworks/internal/server/provision"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func init() {
	maps.Copy(auditCases, providerAuditCases)
}

type auditProviderDriver struct {
	apiProviderTestDriver
	instances []provider.Instance
}

func (auditProviderDriver) Name() string { return "audit-cloud" }

func (auditProviderDriver) Capabilities() provider.Capabilities {
	return provider.Capabilities{
		CanListInstances: true,
		CanCreate:        true,
		CanDelete:        true,
		CanPowerControl:  true,
		CanInstallAgent:  true,
	}
}

func (d *auditProviderDriver) ListInstances(context.Context, provider.Credentials) ([]provider.Instance, error) {
	return d.instances, nil
}

func (auditProviderDriver) CreateInstance(_ context.Context, _ provider.Credentials, req provider.CreateInstanceRequest) (provider.Instance, error) {
	return provider.Instance{ExternalID: "ext-new", Name: req.Name, Power: provider.PowerRunning}, nil
}

func (auditProviderDriver) DeleteInstance(context.Context, provider.Credentials, string) error {
	return nil
}

func (auditProviderDriver) PowerOn(context.Context, provider.Credentials, string) error {
	return nil
}

func (auditProviderDriver) PowerOff(context.Context, provider.Credentials, string) error {
	return nil
}

func (auditProviderDriver) ResizeInstance(context.Context, provider.Credentials, string, provider.ResizeInstanceRequest) error {
	return nil
}

func (auditProviderDriver) InstallAgentWithReport(context.Context, provider.Credentials, provider.InstallRequest) (provider.InstallReport, error) {
	return provider.InstallReport{PlatformKeyAuthorized: true, AuthUsed: provision.AuthPlatformKey}, nil
}

type auditProviderPrechecker struct{}

func (auditProviderPrechecker) PrecheckSSH(context.Context, provision.SSHPrecheckRequest) (provision.SSHPrecheckReport, error) {
	return provision.SSHPrecheckReport{Target: "192.0.2.50:22"}, nil
}

func wireAuditProviders(t *testing.T, rig *tokenRig) (*provider.Service, *auditProviderDriver) {
	t.Helper()
	box, err := auth.NewSecretbox("audit-provider-test-secret-key")
	if err != nil {
		t.Fatal(err)
	}
	rig.st.SetSecretbox(box)
	drv := &auditProviderDriver{
		instances: []provider.Instance{{
			ExternalID: "ext-1",
			Name:       "gpu-vm-1",
			Power:      provider.PowerRunning,
			PublicIP:   "192.0.2.50",
			SSHPort:    22,
			SSHUser:    "root",
			Kind:       "vm",
			SSHConnections: []provider.SSHConnection{{
				ID: "direct", Type: "ssh", Host: "192.0.2.50", Port: 22, User: "root", InstallSupported: true,
			}},
		}},
	}
	svc := provider.NewService(rig.st, box)
	svc.SetDriver(drv)
	svc.SetConnectionTestRunner(hermeticTestconnRunner(nil, nil))
	svc.SetSSHPrechecker(auditProviderPrechecker{})
	rig.deps.Providers = svc
	rig.h = Router(rig.deps)
	return svc, drv
}

func seedAuditProvider(t *testing.T, svc *provider.Service, name string) *store.Provider {
	t.Helper()
	p, err := svc.Record("audit-cloud", name, provider.Credentials{
		Endpoint:   "http://192.0.2.10",
		APIKey:     "secret-api-" + auditSentinel,
		PublicKey:  "pub-" + auditSentinel,
		PrivateKey: "priv-" + auditSentinel,
		Extra:      map[string]string{"token": "extra-" + auditSentinel},
	}, []provider.Instance{{
		ExternalID: "ext-1", Name: "gpu-vm-1", Power: provider.PowerRunning,
		PublicIP: "192.0.2.50", SSHPort: 22, SSHUser: "root", Kind: "vm",
	}})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func providerObject(p *store.Provider) auditCaseObject {
	return auditCaseObject{kind: "provider", id: fmt.Sprint(p.ID), name: p.Name}
}

var providerAuditCases = map[string][]auditCase{
	"POST /api/v1/providers": {{
		objectID: auditJSONID("id"),
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			wireAuditProviders(t, rig)
			body := fmt.Sprintf(`{"kind":"audit-cloud","name":"acct-new","endpoint":"http://192.0.2.10","api_key":"ak-%s","public_key":"pk-%s","private_key":"sk-%s","extra":{"secret":"ex-%s"}}`,
				auditSentinel, auditSentinel, auditSentinel, auditSentinel)
			return "/api/v1/providers", body, auditCaseObject{kind: "provider", name: "acct-new"}
		},
	}},
	"POST /api/v1/providers/test": {{
		afterEffect: true,
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			wireAuditProviders(t, rig)
			body := fmt.Sprintf(`{"kind":"audit-cloud","endpoint":"http://192.0.2.10","api_key":"ak-%s","private_key":"sk-%s"}`, auditSentinel, auditSentinel)
			return "/api/v1/providers/test", body, auditCaseObject{}
		},
	}},
	"DELETE /api/v1/providers/{id}": {{
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			svc, _ := wireAuditProviders(t, rig)
			p := seedAuditProvider(t, svc, "acct-del")
			return fmt.Sprintf("/api/v1/providers/%d", p.ID), "", providerObject(p)
		},
	}},
	"PUT /api/v1/providers/{id}": {{
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			svc, _ := wireAuditProviders(t, rig)
			p := seedAuditProvider(t, svc, "acct-old")
			body := fmt.Sprintf(`{"name":"acct-upd","endpoint":"http://192.0.2.11","api_key":"new-ak-%s","private_key":"new-sk-%s"}`, auditSentinel, auditSentinel)
			return fmt.Sprintf("/api/v1/providers/%d", p.ID), body, auditCaseObject{kind: "provider", id: fmt.Sprint(p.ID), name: "acct-upd"}
		},
	}},
	"POST /api/v1/providers/{id}/install": {{
		objectID: auditJSONID("node_uuid"),
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			svc, _ := wireAuditProviders(t, rig)
			p := seedAuditProvider(t, svc, "acct-inst")
			body := fmt.Sprintf(`{"external_id":"ext-1","server_url":"https://cp.example.com","password":"pw-%s","ssh_key_pem":"pem-%s"}`, auditSentinel, auditSentinel)
			return fmt.Sprintf("/api/v1/providers/%d/install", p.ID), body, auditCaseObject{kind: "node", name: "gpu-vm-1"}
		},
	}},
	"POST /api/v1/providers/{id}/instances": {{
		afterEffect: true,
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			svc, _ := wireAuditProviders(t, rig)
			p := seedAuditProvider(t, svc, "acct-rent")
			return fmt.Sprintf("/api/v1/providers/%d/instances", p.ID), `{"name":"rented-1","gpu_model":"A100","gpu_count":1}`, providerObject(p)
		},
	}},
	"DELETE /api/v1/providers/{id}/instances/{externalID}": {{
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			svc, _ := wireAuditProviders(t, rig)
			p := seedAuditProvider(t, svc, "acct-rel")
			return fmt.Sprintf("/api/v1/providers/%d/instances/ext-1", p.ID), "", providerObject(p)
		},
	}},
	"POST /api/v1/providers/{id}/instances/{externalID}/power": {{
		afterEffect: true,
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			svc, _ := wireAuditProviders(t, rig)
			p := seedAuditProvider(t, svc, "acct-pwr")
			return fmt.Sprintf("/api/v1/providers/%d/instances/ext-1/power", p.ID), `{"action":"off"}`, providerObject(p)
		},
	}},
	"POST /api/v1/providers/{id}/instances/{externalID}/resize": {{
		afterEffect: true,
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			svc, _ := wireAuditProviders(t, rig)
			p := seedAuditProvider(t, svc, "acct-rsz")
			return fmt.Sprintf("/api/v1/providers/%d/instances/ext-1/resize", p.ID), `{"gpu_count":2}`, providerObject(p)
		},
	}},
	"POST /api/v1/providers/{id}/sync": {{
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			svc, _ := wireAuditProviders(t, rig)
			p := seedAuditProvider(t, svc, "acct-sync")
			return fmt.Sprintf("/api/v1/providers/%d/sync", p.ID), "", providerObject(p)
		},
	}},
	"POST /api/v1/providers/{id}/test": {{
		afterEffect: true,
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			svc, _ := wireAuditProviders(t, rig)
			p := seedAuditProvider(t, svc, "acct-test")
			body := fmt.Sprintf(`{"api_key":"override-ak-%s","private_key":"override-sk-%s"}`, auditSentinel, auditSentinel)
			return fmt.Sprintf("/api/v1/providers/%d/test", p.ID), body, providerObject(p)
		},
	}},
}

// Deleting a missing provider is idempotent (no event, not unreported), a
// broken provider connection test records failed with PROVIDER_TEST_UNAVAILABLE,
// and no cloud secret ever appears in audit_events.
func TestProviderAuditIdempotentDeleteFailureAndSecretNonLeakage(t *testing.T) {
	st, memory := auditedStore(t)
	rig := newTokenRigOn(t, st)
	svc, _ := wireAuditProviders(t, rig)

	// Idempotent delete of absent provider -> 200, 0 events, 0 unreported.
	if rec := rig.do(rig.session, http.MethodDelete, "/api/v1/providers/999", ""); rec.Code != http.StatusOK {
		t.Fatalf("delete absent = %d %s", rec.Code, rec.Body)
	}
	if len(memory.Events()) != 0 || unreported(st) != 0 {
		t.Fatalf("absent delete left events=%d unreported=%d", len(memory.Events()), unreported(st))
	}

	// Secret non-leakage across add, update, test, and saved-test.
	const secretKey = "super-secret-cloud-key-9911"
	const sshSecret = "super-secret-ssh-pass-8822"
	rec := rig.do(rig.session, http.MethodPost, "/api/v1/providers",
		fmt.Sprintf(`{"kind":"audit-cloud","name":"prod-cloud","endpoint":"http://192.0.2.10","api_key":%q,"private_key":%q}`, secretKey, sshSecret))
	if rec.Code != http.StatusCreated {
		t.Fatalf("add provider = %d %s", rec.Code, rec.Body)
	}
	pid := auditJSONID("id")(t, rec)
	if rec := rig.do(rig.session, http.MethodPut, "/api/v1/providers/"+pid,
		fmt.Sprintf(`{"name":"prod-cloud-2","api_key":%q,"private_key":%q}`, secretKey+"-2", sshSecret+"-2")); rec.Code != http.StatusOK {
		t.Fatalf("update provider = %d %s", rec.Code, rec.Body)
	}
	if rec := rig.do(rig.session, http.MethodPost, "/api/v1/providers/"+pid+"/test",
		fmt.Sprintf(`{"api_key":%q}`, secretKey+"-3")); rec.Code != http.StatusOK {
		t.Fatalf("test saved provider = %d %s", rec.Code, rec.Body)
	}

	// Unreadable stored credentials cause TestSavedConnection to return an error -> failed event.
	otherBox, err := auth.NewSecretbox("different-key-breaks-decrypt")
	if err != nil {
		t.Fatal(err)
	}
	svcBroken := provider.NewService(st, otherBox)
	svcBroken.SetDriver(&auditProviderDriver{})
	rig.deps.Providers = svcBroken
	rig.h = Router(rig.deps)
	if rec := rig.do(rig.session, http.MethodPost, "/api/v1/providers/"+pid+"/test", `{}`); rec.Code != http.StatusOK {
		t.Fatalf("broken test = %d %s", rec.Code, rec.Body)
	}

	_ = svc
	got := recorded(t, st, memory)
	if len(got) != 4 {
		t.Fatalf("events = %d, want 4: %+v", len(got), got)
	}
	if got[3].Result != auditlog.ResultFailed || got[3].Code != messages.ErrorProviderTestUnavailable {
		t.Errorf("failed test event = %+v", got[3])
	}
	for _, ev := range got {
		joined := strings.Join([]string{ev.Action, ev.ObjectKind, ev.ObjectID, ev.ObjectName, ev.Code, ev.ActorName}, " ")
		if strings.Contains(joined, secretKey) || strings.Contains(joined, sshSecret) {
			t.Errorf("provider secret leaked into audit event: %+v", ev)
		}
	}
}
