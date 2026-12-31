package api

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/debuglog"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/diagnostics"
	"gpuworks.ai/gpuworks/internal/server/replicated"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/testenv/memdb"
)

const backgroundPolicyRoute = "/api/v1/diagnostics/background-policy"

func backgroundPolicyAPI(t *testing.T) (*store.Store, *diagnostics.Manager, func(string, string, string, int) string) {
	t.Helper()
	st, err := store.Open(memdb.DSN(t, ""), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	signer, token := roleTestToken(t, st, "admin")
	manager := diagnostics.NewManager(t.TempDir(), debuglog.New(slog.DiscardHandler), offlineNodes{}, testScope{st}, slog.New(slog.DiscardHandler))
	router := Router(Deps{Store: st, AuthSigner: signer, Diagnostics: manager})
	call := func(method, path, body string, want int) string {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s %s = %d %s", method, path, w.Code, w.Body)
		}
		return strings.TrimSpace(w.Body.String())
	}
	return st, manager, call
}

func TestBackgroundDebugPolicyWireAndPersistence(t *testing.T) {
	st, manager, call := backgroundPolicyAPI(t)
	const route = backgroundPolicyRoute
	if got := call("GET", route, "", http.StatusServiceUnavailable); !strings.Contains(got, `"code":"DIAGNOSTICS_UNAVAILABLE"`) {
		t.Fatalf("unknown policy advertised as configured: %s", got)
	}
	rollingDir := t.TempDir()
	rolling, err := debuglog.NewRolling(rollingDir, false, 100<<20)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(rolling.Close)
	g := replicated.NewGroup(slog.New(slog.DiscardHandler))
	if err := manager.AttachBackground(rolling, g, st, string(store.SettingBackgroundDebugPolicy), nil); err != nil {
		t.Fatal(err)
	}
	const settings = `"enabled":true,"retention_minutes":60,"server_max_mib":100,"agent_max_mib":30`
	const limits = `"limits":{"min_retention_minutes":1,"max_retention_minutes":60,"min_capacity_mib":1,"max_server_mib":4096,"max_agent_mib":1024}`
	defaults := "{" + settings + "," + limits + "}"
	if got := call("GET", route, "", 200); got != defaults {
		t.Fatalf("default wire = %s", got)
	}
	var decoded dto.BackgroundDebugPolicy
	if err := json.Unmarshal([]byte(defaults), &decoded); err != nil {
		t.Fatal(err)
	}
	if encoded, err := json.Marshal(decoded); err != nil || string(encoded) != defaults {
		t.Fatalf("round trip = %s, %v", encoded, err)
	}
	call("POST", route, "{}", http.StatusMethodNotAllowed)
	for _, invalid := range []string{"", strings.Replace(settings, `"enabled":true,`, "", 1), strings.Replace(settings, "100", "4097", 1)} {
		if got := call("PUT", route, "{"+invalid+"}", 400); !strings.Contains(got, `"code":"BACKGROUND_DEBUG_POLICY_INVALID"`) {
			t.Fatal(got)
		}
	}
	for _, extra := range []string{`"record_request_bodies":true`, `"deployment_ids":[1]`, `"unknown":1`} {
		if got := call("PUT", route, "{"+settings+","+extra+"}", 400); !strings.Contains(got, `"code":"REQUEST_FIELD_UNKNOWN"`) {
			t.Fatal(got)
		}
	}
	const max = `"enabled":false,"retention_minutes":1,"server_max_mib":4096,"agent_max_mib":1024`
	updated := "{" + max + "," + limits + "}"
	if got := call("PUT", route, "{"+max+"}", 200); got != updated {
		t.Fatalf("saved wire = %s", got)
	}
	if got := call("GET", route, "", 200); got != updated {
		t.Fatalf("readback = %s", got)
	}
	if raw, err := st.LookupSetting(store.SettingBackgroundDebugPolicy); err != nil || raw != "{"+max+"}" {
		t.Fatalf("durable policy = %q, %v", raw, err)
	}
	block := filepath.Join(rollingDir, "policy.json.new")
	if err := os.Mkdir(block, 0700); err != nil {
		t.Fatal(err)
	}
	for _, response := range []string{call("PUT", route, "{"+settings+"}", 200), call("GET", route, "", 200)} {
		var policy dto.BackgroundDebugPolicy
		if err := json.Unmarshal([]byte(response), &policy); err != nil || !policy.Enabled || !policy.LocalApplyFailed {
			t.Fatalf("local storage failure hid the saved policy: %s", response)
		}
	}
	if err := os.Remove(block); err != nil {
		t.Fatal(err)
	}
	if err := g.Refresh(); err != nil {
		t.Fatal(err)
	}
	if got := call("GET", route, "", 200); got != defaults {
		t.Fatalf("recovered member reports stale error: %s", got)
	}
	if got := call("PUT", "/api/v1/settings/"+store.SettingBackgroundDebugPolicy.String(), "{}", 400); !strings.Contains(got, `"code":"SETTING_HAS_OWN_ROUTE"`) {
		t.Fatal(got)
	}
}

func TestBackgroundDebugPolicyRepairRequiresExplicitSave(t *testing.T) {
	st, manager, call := backgroundPolicyAPI(t)
	if got := call("GET", backgroundPolicyRoute, "", 503); strings.Contains(got, "defaults") {
		t.Fatalf("offered to replace a policy before storage was available: %s", got)
	}
	const bad = `{"enabled":false,"retention_minutes":99,"server_max_mib":50,"agent_max_mib":8}`
	key := store.SettingBackgroundDebugPolicy
	if err := st.SaveSettingRow(t.Context(), key.String(), bad); err != nil {
		t.Fatal(err)
	}
	if err := manager.AttachBackground(nil, replicated.NewGroup(slog.New(slog.DiscardHandler)), st, key.String(), nil); err != nil {
		t.Fatal(err)
	}
	var result struct {
		Code   string `json:"code"`
		Params struct {
			Defaults dto.BackgroundDebugPolicy `json:"defaults"`
		} `json:"params"`
	}
	got := call("GET", backgroundPolicyRoute, "", 503)
	if err := json.Unmarshal([]byte(got), &result); err != nil || result.Code != "DIAGNOSTICS_UNAVAILABLE" ||
		result.Params.Defaults != backgroundPolicyDTO(diagnostics.DefaultBackgroundPolicy(), false) {
		t.Fatalf("missing repair defaults and limits: %s", got)
	}
	if raw, err := st.LookupSetting(key); err != nil || raw != bad {
		t.Fatalf("GET replaced the saved policy: %q, %v", raw, err)
	}
	if _, ok := manager.AgentDebugPolicy(); ok {
		t.Fatal("repair defaults reached the agent before saving")
	}
	const repaired = `{"enabled":false,"retention_minutes":15,"server_max_mib":50,"agent_max_mib":8}`
	saved := call("PUT", backgroundPolicyRoute, repaired, 200)
	if got := call("GET", backgroundPolicyRoute, "", 200); saved != got || !strings.Contains(got, `"enabled":false`) || !strings.Contains(got, `"retention_minutes":15`) {
		t.Fatalf("explicitly saved settings not restored: %s", got)
	}
}
