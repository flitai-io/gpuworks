package serverconfig

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSecurityCeilingsDefaultsAndValidation(t *testing.T) {
	if got := EffectiveWebTermMaxMode(""); got != WebTermModeHost {
		t.Fatalf("EffectiveWebTermMaxMode(\"\") = %q, want %q", got, WebTermModeHost)
	}
	if got := EffectiveConsoleUpgrade(""); got != ConsoleUpgradeSignedOnly {
		t.Fatalf("EffectiveConsoleUpgrade(\"\") = %q, want %q", got, ConsoleUpgradeSignedOnly)
	}
	if !WebTermModeAllows(WebTermModeHost, "host") || !WebTermModeAllows(WebTermModeHost, "container") {
		t.Fatal("host mode must allow both host and container")
	}
	if WebTermModeAllows(WebTermModeContainer, "host") || !WebTermModeAllows(WebTermModeContainer, "container") {
		t.Fatal("container mode must allow only container")
	}
	if WebTermModeAllows(WebTermModeOff, "host") || WebTermModeAllows(WebTermModeOff, "container") {
		t.Fatal("off mode must allow neither")
	}
	if WebTermModeAllows("invalid", "container") {
		t.Fatal("unknown webterm mode must fail closed")
	}

	dir := t.TempDir()
	path := filepath.Join(dir, FileName)
	validYAML := strings.Join([]string{
		"webterm_max_mode: container",
		"webterm_guard_min_mode: observe",
		"high_risk_action_verification_min_mode: totp",
		"allow_container_host_access: true",
		"console_upgrade: all",
	}, "\n") + "\n"
	if err := os.WriteFile(path, []byte(validYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load valid security ceilings: %v", err)
	}
	if EffectiveWebTermGuardMinMode("") != WebTermGuardEnforce || EffectiveHighRiskActionVerificationMinMode("") != HighRiskVerificationOff {
		t.Fatal("unexpected default floors")
	}
	if cfg.WebTermGuardMinMode != WebTermGuardObserve || cfg.HighRiskActionVerificationMinMode != HighRiskVerificationTOTP {
		t.Fatalf("unexpected parsed floors: %+v", cfg)
	}
	if cfg.WebTermMaxMode != WebTermModeContainer || !cfg.AllowContainerHostAccess || cfg.ConsoleUpgrade != ConsoleUpgradeAll {
		t.Fatalf("unexpected parsed ceilings: %+v", cfg)
	}

	for _, bad := range []string{
		"webterm_max_mode: root\n",
		"webterm_guard_min_mode: strict\n",
		"high_risk_action_verification_min_mode: sms\n",
		"console_upgrade: channel_only\n",
	} {
		if err := os.WriteFile(path, []byte(bad), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(path); err == nil {
			t.Fatalf("expected Load to reject %q", bad)
		}
	}
}
