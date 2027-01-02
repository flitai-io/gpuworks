package store

import (
	"slices"
	"testing"
)

func TestTerminalSettingsLegacyJSONAndNormalization(t *testing.T) {
	t.Run("legacy JSON without split switches or allowed_cidrs defaults them safely", func(t *testing.T) {
		for _, tc := range []struct {
			name          string
			raw           string
			wantEnabled   bool
			wantHost      bool
			wantContainer bool
		}{
			{"enabled true", `{"enabled":true,"idle_timeout_min":20}`, true, true, true},
			{"enabled false", `{"enabled":false}`, false, true, true},
			{"explicit host false", `{"enabled":true,"host_enabled":false}`, true, false, true},
			{"explicit container false", `{"enabled":true,"container_enabled":false}`, true, true, false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				got, err := decodeTerminalSettings(tc.raw)
				if err != nil {
					t.Fatalf("decode(%s): %v", tc.raw, err)
				}
				if got.Enabled != tc.wantEnabled || got.HostEnabled != tc.wantHost || got.ContainerEnabled != tc.wantContainer {
					t.Fatalf("decode(%s) = %+v", tc.raw, got)
				}
				if len(got.AllowedCIDRs) != 0 {
					t.Fatalf("allowed_cidrs = %v, want empty", got.AllowedCIDRs)
				}
				if got.EffectiveHostEnabled() != (tc.wantEnabled && tc.wantHost) {
					t.Fatalf("EffectiveHostEnabled mismatch")
				}
				if got.EffectiveContainerEnabled() != (tc.wantEnabled && tc.wantContainer) {
					t.Fatalf("EffectiveContainerEnabled mismatch")
				}
			})
		}
	})

	t.Run("NormalizeTerminalSettings canonicalizes CIDRs and validates limits", func(t *testing.T) {
		in := TerminalSettings{
			Enabled:          true,
			HostEnabled:      false,
			ContainerEnabled: true,
			AllowedCIDRs:     []string{" 10.1.2.3/16 ", "192.168.1.9", "10.1.9.9/16"},
			IdleTimeoutMin:   20,
			GraceSec:         10,
			MaxPerNode:       4,
			MaxGlobal:        16,
		}
		got, err := NormalizeTerminalSettings(in)
		if err != nil {
			t.Fatalf("NormalizeTerminalSettings: %v", err)
		}
		wantCIDRs := []string{"10.1.0.0/16", "192.168.1.9/32"}
		if !slices.Equal(got.AllowedCIDRs, wantCIDRs) {
			t.Fatalf("AllowedCIDRs = %v, want %v", got.AllowedCIDRs, wantCIDRs)
		}
		if !got.Allows("container", "10.1.50.6") || got.Allows("host", "10.1.50.6") || got.Allows("container", "203.0.113.1") {
			t.Fatalf("Allows verdicts unexpected for %+v", got)
		}
		badLimits := in
		badLimits.IdleTimeoutMin = 0
		if _, err := NormalizeTerminalSettings(badLimits); err == nil {
			t.Fatal("expected error for zero idle_timeout_min")
		}
		badCIDR := in
		badCIDR.AllowedCIDRs = []string{"not-an-ip"}
		if _, err := NormalizeTerminalSettings(badCIDR); err == nil {
			t.Fatal("expected error for malformed CIDR")
		}
	})
}
