package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/accelerator"
	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/store"
)

const auditSettingsRoute = "PUT /api/v1/settings/{key}"

// auditCases are the covered write routes, by "METHOD pattern", with a case for
// each place a route stores in.
var auditCases = map[string][]auditCase{
	"POST /api/v1/priority-classes": {{request: func(*testing.T, *tokenRig) (string, string, auditCaseObject) {
		return "/api/v1/priority-classes", `{"name":"gold","value":30,"description":"` + auditSentinel + `"}`, priorityClassObject("gold")
	}}},
	"PUT /api/v1/priority-classes/{name}": {{request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
		return addPriorityClass(t, rig), `{"description":"` + auditSentinel + `"}`, priorityClassObject("gold")
	}}},
	"DELETE /api/v1/priority-classes/{name}": {{request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
		return addPriorityClass(t, rig), "", priorityClassObject("gold")
	}}},
	"PUT /api/v1/priority-classes/{name}/default": {{request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
		return addPriorityClass(t, rig) + "/default", "", priorityClassObject("gold")
	}}},
	"POST /api/v1/nodes/{uuid}/gpus/vf-pool": {{
		afterEffect: true,
		deps: func(d *Deps) {
			d.Online = func(id string) bool { return id == "audit-vf-node" }
			d.NodeCaps = func(id string) []string {
				if id == "audit-vf-node" {
					return []string{proto.CapVFPool}
				}
				return nil
			}
			d.CallNode = func(_ context.Context, _ string, _ string, _ any) (json.RawMessage, error) {
				return json.RawMessage(`{"verified":true}`), nil
			}
		},
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			t.Helper()
			if _, err := rig.st.RegisterNode("audit-vf-node", store.HashToken("audit-vf-node"), "oam-audit-1"); err != nil {
				t.Fatal(err)
			}
			ok := true
			pf := proto.GPUInfo{UUID: "GPU-audit", Index: 0, Vendor: accelerator.VendorKunlunxin, Name: "P800 OAM", ArchID: "kl3", MemoryTotalBytes: 96 << 30, PCIeBDF: "0000:3f:00.0", Healthy: true}
			if err := rig.st.UpdateNodeStatus("audit-vf-node", proto.NodeStatus{GPUProbeOK: &ok, GPUs: []proto.GPUInfo{pf}, Sys: proto.SysInfo{Hostname: "oam-audit-1", OS: "linux", Arch: "amd64", RuntimeDriver: "docker"}}); err != nil {
				t.Fatal(err)
			}
			return "/api/v1/nodes/audit-vf-node/gpus/vf-pool", `{"uuid":"GPU-audit","pcie_bdf":"0000:3f:00.0","from_count":0,"count":4}`, auditCaseObject{kind: "node", id: "audit-vf-node", name: "oam-audit-1"}
		},
	}},
	auditSettingsRoute: {
		settingCase("tests.setting", "ordinary row", nil, `"`+auditSentinel+`"`),
		settingCase("auth_policy", "server.yaml", saveInFile, `{"local_password":"local_admin","external_provision":"existing"}`),
		settingCase("auth_policy", "replicated row", saveInRow, `{"local_password":"local_admin","external_provision":"existing"}`),
		settingCase("session_policy", "server.yaml", saveInFile, `{"idle_timeout":"45m","max_lifetime":"48h"}`),
		settingCase("session_policy", "replicated row", saveInRow, `{"idle_timeout":"45m","max_lifetime":"48h"}`),
	},
}

func priorityClassObject(name string) auditCaseObject {
	return auditCaseObject{kind: "priority_class", id: name, name: name}
}

// addPriorityClass adds the class gold and returns its path.
func addPriorityClass(t *testing.T, rig *tokenRig) string {
	t.Helper()
	if rec := rig.do(rig.session, http.MethodPost, "/api/v1/priority-classes", `{"name":"gold","value":30}`); rec.Code != http.StatusCreated {
		t.Fatalf("add a priority class = %d %s", rec.Code, rec.Body)
	}
	return "/api/v1/priority-classes/gold"
}

// settingCase saves key, which save stores when it is not an ordinary row.
func settingCase(key, where string, save saveSetting, body string) auditCase {
	c := auditCase{storage: key + " in " + where, request: func(*testing.T, *tokenRig) (string, string, auditCaseObject) {
		return "/api/v1/settings/" + key, body, auditCaseObject{kind: "setting", id: key, name: key}
	}}
	c.afterEffect = where == "server.yaml"
	if save != nil {
		c.deps = func(d *Deps) {
			d.Server = policyServer{ServerSettings: StaticServerSettings{}, st: d.Store, save: save}
		}
	}
	return c
}

// auditSettingProblems names the keys the settings route stores apart
// (authSessionSettingSaves) for which cases lacks one of the two places, and
// the ordinary row when that is missing. The server.yaml cases use a stand-in
// that appends the event itself, so they prove only what the handler hands on:
// a key added here needs its real save in the app package's
// TestSettingsInServerYAMLAreRecorded as well.
func auditSettingProblems(cases []auditCase) []string {
	has := map[string]bool{}
	for _, c := range cases {
		has[c.storage] = true
	}
	want := []string{"tests.setting in ordinary row"}
	for key := range authSessionSettingSaves {
		want = append(want, key.String()+" in server.yaml", key.String()+" in replicated row")
	}
	sort.Strings(want)
	var problems []string
	for _, storage := range want {
		if !has[storage] {
			problems = append(problems, fmt.Sprintf("%s has no case for %s", auditSettingsRoute, storage))
		}
	}
	return problems
}

// saveSetting stores a setting and its event as one of the server's two ways
// does.
type saveSetting func(ctx context.Context, st *store.Store, by store.Audit, key store.SettingKey, value string) error

// saveInFile records after the effect, as a single server does once server.yaml
// has the change (app's TestSettingsInServerYAMLAreRecorded has the real file).
func saveInFile(ctx context.Context, st *store.Store, by store.Audit, key store.SettingKey, _ string) error {
	_ = st.AppendAudit(ctx, by, store.SettingAuditObject(key), store.AuditResultOK, "")
	return nil
}

// saveInRow saves through the writer a cluster member's settings use.
func saveInRow(ctx context.Context, st *store.Store, by store.Audit, key store.SettingKey, value string) error {
	return st.SettingRowWriter(by)(ctx, key.String(), value, func() {})
}

// policyServer is the server's settings as far as auth_policy and
// session_policy go.
type policyServer struct {
	ServerSettings
	st   *store.Store
	save saveSetting
}

func (s policyServer) SetAuthPolicy(ctx context.Context, by store.Audit, localPassword, externalProvision string) error {
	raw, err := auth.EncodePolicySetting(auth.PolicySetting{LocalPassword: localPassword, ExternalProvision: externalProvision})
	if err != nil {
		return err
	}
	return s.save(ctx, s.st, by, store.SettingAuthPolicy, string(raw))
}

func (s policyServer) SetSessionPolicy(ctx context.Context, by store.Audit, idleTimeout, maxLifetime time.Duration) error {
	raw, err := auth.EncodeSessionPolicySetting(auth.SessionPolicySetting{IdleTimeout: idleTimeout, MaxLifetime: maxLifetime})
	if err != nil {
		return err
	}
	return s.save(ctx, s.st, by, store.SettingSessionPolicy, string(raw))
}

// A row the replicated writer saves is a row: the case above does not pass on
// an event alone.
func TestTheReplicatedSettingCaseStoresItsValue(t *testing.T) {
	st, _ := auditedStore(t)
	rig := newTokenRigOn(t, st, func(d *Deps) {
		d.Server = policyServer{ServerSettings: StaticServerSettings{}, st: d.Store, save: saveInRow}
	})
	if rec := rig.do(rig.session, http.MethodPut, "/api/v1/settings/session_policy", `{"idle_timeout":"45m","max_lifetime":"48h"}`); rec.Code != http.StatusOK {
		t.Fatalf("save = %d %s", rec.Code, rec.Body)
	}
	if raw := st.GetSetting(store.SettingSessionPolicy); !json.Valid([]byte(raw)) || !strings.Contains(raw, "45m") {
		t.Errorf("session_policy = %q", raw)
	}
}
