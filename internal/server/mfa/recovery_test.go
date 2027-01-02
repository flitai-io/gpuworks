package mfa

import (
	"strings"
	"testing"
)

func TestGenerateRecoveryCodesFormatAndUniqueness(t *testing.T) {
	codes, err := NewRecoveryCodes()
	if err != nil {
		t.Fatal(err)
	}
	if len(codes) != RecoveryCodeCount {
		t.Fatalf("got %d codes, want %d", len(codes), RecoveryCodeCount)
	}
	seen := map[string]bool{}
	for _, code := range codes {
		if len(code) != 11 || code[5] != '-' {
			t.Fatalf("unexpected recovery code format %q", code)
		}
		if seen[code] {
			t.Fatalf("duplicate code %q", code)
		}
		seen[code] = true
		norm := NormalizeRecoveryCode(code)
		if len(norm) != recoveryCodeChars {
			t.Fatalf("NormalizeRecoveryCode(%q) = %q", code, norm)
		}
		lower := strings.ToLower(strings.ReplaceAll(code, "-", " "))
		if HashRecoveryCode("  "+lower+"  ") != HashRecoveryCode(code) {
			t.Fatalf("hash mismatch for normalized input %q vs %q", lower, code)
		}
	}
}

func TestNormalizeAndHashRecoveryCodeRejectsInvalidInput(t *testing.T) {
	for _, bad := range []string{"", "123456", "ABCDE-FGHIJ", "OOOOO-OOOOO", "LLLLL-LLLLL", "UUUUU-UUUUU", "12345-67890-1"} {
		if got := NormalizeRecoveryCode(bad); got != "" {
			t.Errorf("NormalizeRecoveryCode(%q) = %q, want empty", bad, got)
		}
		if got := HashRecoveryCode(bad); got != "" {
			t.Errorf("HashRecoveryCode(%q) = %q, want empty", bad, got)
		}
	}
}

func TestMethodsOrderAndPrimaryClassification(t *testing.T) {
	ms := Methods()
	if len(ms) != 2 || ms[0] != MethodTOTP || ms[1] != MethodRecoveryCode {
		t.Fatalf("Methods() = %v, want [totp recovery_code]", ms)
	}
	if !IsPrimary(MethodTOTP) {
		t.Fatal("MethodTOTP must be primary")
	}
	if IsPrimary(MethodRecoveryCode) {
		t.Fatal("MethodRecoveryCode must not be primary")
	}
	got := Ordered([]Method{MethodRecoveryCode, MethodTOTP, Method("unknown"), MethodTOTP})
	if len(got) != 2 || got[0] != MethodTOTP || got[1] != MethodRecoveryCode {
		t.Fatalf("Ordered() = %v, want [totp recovery_code]", got)
	}
}
