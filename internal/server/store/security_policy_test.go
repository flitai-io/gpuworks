package store

import (
	"encoding/json"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/testenv/memdb"
)

// A database without the row, or with a corrupt one, is the restrictive
// policy; a written policy reads back unchanged.
func TestSecurityPolicyDefaultsAndRoundTrip(t *testing.T) {
	st, err := Open(memdb.DSN(t, ""), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if got := st.SecurityPolicy(); got != (SecurityPolicy{}) {
		t.Fatalf("fresh policy = %+v, want zero", got)
	}
	if err := st.SetSecurityPolicy(SecurityPolicy{PlaygroundPreviewNetwork: true}); err != nil {
		t.Fatal(err)
	}
	if raw := st.GetSetting(SettingSecurityPolicy); raw != `{"playground_preview_network":true,"inference_open_access":false,"container_host_access":false}` {
		t.Fatalf("stored value = %s", raw)
	}
	if got := st.SecurityPolicy(); !got.PlaygroundPreviewNetwork || got.InferenceOpenAccess {
		t.Fatalf("round trip = %+v", got)
	}
	if err := st.SetSecurityPolicy(SecurityPolicy{InferenceOpenAccess: true}); err != nil {
		t.Fatal(err)
	}
	if got := st.SecurityPolicy(); got.PlaygroundPreviewNetwork || !got.InferenceOpenAccess {
		t.Fatalf("open access round trip = %+v", got)
	}
	if err := st.SetSetting(SettingSecurityPolicy, `{"playground_preview_network":`); err != nil {
		t.Fatal(err)
	}
	if got := st.SecurityPolicy(); got != (SecurityPolicy{}) {
		t.Fatalf("corrupt value = %+v, want zero", got)
	}
}

// The decision path reports an unreadable setting instead of answering with
// the default, so the gateway can tell "closed" from "cannot tell".
func TestInferenceOpenAccessFailsClosedAndReportsReadErrors(t *testing.T) {
	st, err := Open(memdb.DSN(t, ""), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	// No row at all: the default, closed, and not an error.
	if open, err := st.InferenceOpenAccess(); open || err != nil {
		t.Fatalf("missing row = %v, %v; want false, nil", open, err)
	}
	if err := st.SetSecurityPolicy(SecurityPolicy{InferenceOpenAccess: true}); err != nil {
		t.Fatal(err)
	}
	if open, err := st.InferenceOpenAccess(); !open || err != nil {
		t.Fatalf("enabled = %v, %v; want true, nil", open, err)
	}
	// A corrupt value is the restrictive policy, not a storage failure.
	if err := st.SetSetting(SettingSecurityPolicy, `{"inference_open_access":`); err != nil {
		t.Fatal(err)
	}
	if open, err := st.InferenceOpenAccess(); open || err != nil {
		t.Fatalf("corrupt row = %v, %v; want false, nil (the restrictive policy)", open, err)
	}
}

// A security value written before container_host_access existed (ADR 0129)
// reads as off, keeping the switches it states; a written one round-trips.
func TestSecurityPolicyContainerHostAccessReadsOldValuesAsOff(t *testing.T) {
	st, err := Open(memdb.DSN(t, ""), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.SetSetting(SettingSecurityPolicy, `{"playground_preview_network":true,"inference_open_access":true}`); err != nil {
		t.Fatal(err)
	}
	policy, err := st.ReadSecurityPolicy()
	if err != nil || policy != (SecurityPolicy{PlaygroundPreviewNetwork: true, InferenceOpenAccess: true}) {
		t.Fatalf("old value = %+v err=%v, want both old switches on and host access off", policy, err)
	}
	policy.ContainerHostAccess = true
	if err := st.SetSecurityPolicy(policy); err != nil {
		t.Fatal(err)
	}
	if raw := st.GetSetting(SettingSecurityPolicy); raw != `{"playground_preview_network":true,"inference_open_access":true,"container_host_access":true}` {
		t.Fatalf("stored value = %s", raw)
	}
	if got := st.SecurityPolicy(); !got.ContainerHostAccess {
		t.Fatalf("round trip = %+v", got)
	}
}

func TestSecurityPolicyAtLeast(t *testing.T) {
	for _, tc := range []struct{ guard, guardMin, want string }{
		{"", "enforce", "enforce"}, {"off", "enforce", "enforce"}, {"observe", "enforce", "enforce"},
		{"off", "observe", "observe"}, {"enforce", "observe", "enforce"}, {"off", "off", "off"}, {"", "off", "enforce"},
	} {
		got := SecurityPolicy{WebTermGuardMode: tc.guard}.AtLeast(tc.guardMin, HighRiskVerificationOff).EffectiveWebTermGuardMode()
		if got != tc.want {
			t.Errorf("guard %q under %q = %q, want %q", tc.guard, tc.guardMin, got, tc.want)
		}
	}
	for _, tc := range []struct{ mode, min, want string }{
		{"", "off", "off"}, {"", "totp", "totp"}, {"off", "password", "password"}, {"password", "off", "password"},
		{"password", "totp", "password_and_totp"}, {"totp", "password", "password_and_totp"}, {"password_and_totp", "totp", "password_and_totp"},
	} {
		got := SecurityPolicy{HighRiskActionVerificationMode: tc.mode}.AtLeast(WebTermGuardModeEnforce, tc.min).EffectiveHighRiskVerificationMode()
		if got != tc.want {
			t.Errorf("verification %q under %q = %q, want %q", tc.mode, tc.min, got, tc.want)
		}
	}
}

// A release from before the rename reads the same row after a rollback, and
// this one reads what that release stored.
func TestSecurityPolicyKeepsTheStoredVerificationKey(t *testing.T) {
	raw, err := json.Marshal(SecurityPolicy{HighRiskActionVerificationMode: HighRiskVerificationTOTP})
	if err != nil || !strings.Contains(string(raw), `"step_up_mode":"totp"`) {
		t.Fatalf("stored = %s, %v", raw, err)
	}
	policy, err := decodeSecurityPolicy(`{"step_up_mode":"password"}`)
	if err != nil || policy.EffectiveHighRiskVerificationMode() != HighRiskVerificationPassword {
		t.Fatalf("policy = %+v, %v", policy, err)
	}
}
