package serverconfig

import (
	"fmt"
	"strings"
)

// WebTermMaxMode values: machine-level ceiling in server.yaml that Web API
// settings cannot raise.
const (
	WebTermModeOff       = "off"
	WebTermModeContainer = "container"
	WebTermModeHost      = "host"
)

// ConsoleUpgrade values: machine-level ceiling in server.yaml controlling
// whether the console may upgrade the server.
const (
	ConsoleUpgradeOff        = "off"
	ConsoleUpgradeSignedOnly = "signed_only"
	ConsoleUpgradeAll        = "all"
)

// WebTermGuardMinMode values: machine-level floor in server.yaml below which
// Web API settings cannot loosen the web terminal command guard.
const (
	WebTermGuardOff     = "off"
	WebTermGuardObserve = "observe"
	WebTermGuardEnforce = "enforce"
)

// HighRiskActionVerificationMinMode values: machine-level floor in server.yaml
// of the verification asked for before high-risk console actions.
const (
	HighRiskVerificationOff             = "off"
	HighRiskVerificationPassword        = "password"
	HighRiskVerificationTOTP            = "totp"
	HighRiskVerificationPasswordAndTOTP = "password_and_totp"
)

// EffectiveWebTermGuardMinMode returns the configured floor or the default
// ("enforce") when unset.
func EffectiveWebTermGuardMinMode(raw string) string {
	if trimmed := strings.TrimSpace(raw); trimmed != "" {
		return trimmed
	}
	return WebTermGuardEnforce
}

// ValidateWebTermGuardMinMode accepts empty or one of enforce, observe, off.
func ValidateWebTermGuardMinMode(raw string) error {
	switch strings.TrimSpace(raw) {
	case "", WebTermGuardEnforce, WebTermGuardObserve, WebTermGuardOff:
		return nil
	default:
		return fmt.Errorf("webterm_guard_min_mode %q is not one of %s, %s, %s",
			raw, WebTermGuardEnforce, WebTermGuardObserve, WebTermGuardOff)
	}
}

// EffectiveHighRiskActionVerificationMinMode returns the configured floor or
// the default ("off") when unset.
func EffectiveHighRiskActionVerificationMinMode(raw string) string {
	if trimmed := strings.TrimSpace(raw); trimmed != "" {
		return trimmed
	}
	return HighRiskVerificationOff
}

// ValidateHighRiskActionVerificationMinMode accepts empty or one of off,
// password, totp, password_and_totp.
func ValidateHighRiskActionVerificationMinMode(raw string) error {
	switch strings.TrimSpace(raw) {
	case "", HighRiskVerificationOff, HighRiskVerificationPassword, HighRiskVerificationTOTP, HighRiskVerificationPasswordAndTOTP:
		return nil
	default:
		return fmt.Errorf("high_risk_action_verification_min_mode %q is not one of %s, %s, %s, %s", raw,
			HighRiskVerificationOff, HighRiskVerificationPassword, HighRiskVerificationTOTP, HighRiskVerificationPasswordAndTOTP)
	}
}

// EffectiveWebTermMaxMode returns the configured mode or the default ("host")
// when unset.
func EffectiveWebTermMaxMode(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return WebTermModeHost
	}
	return trimmed
}

// ValidateWebTermMaxMode accepts empty or one of off, container, host.
func ValidateWebTermMaxMode(raw string) error {
	switch strings.TrimSpace(raw) {
	case "", WebTermModeOff, WebTermModeContainer, WebTermModeHost:
		return nil
	default:
		return fmt.Errorf("webterm_max_mode %q is not one of %s, %s, %s",
			raw, WebTermModeOff, WebTermModeContainer, WebTermModeHost)
	}
}

// WebTermModeAllows reports whether maxMode allows opening a terminal for
// target ("host" or "container"). Unknown modes fail closed.
func WebTermModeAllows(maxMode, target string) bool {
	switch EffectiveWebTermMaxMode(maxMode) {
	case WebTermModeHost:
		return target == WebTermModeHost || target == WebTermModeContainer
	case WebTermModeContainer:
		return target == WebTermModeContainer
	default:
		return false
	}
}

// EffectiveConsoleUpgrade returns the configured mode or the default
// ("signed_only") when unset.
func EffectiveConsoleUpgrade(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ConsoleUpgradeSignedOnly
	}
	return trimmed
}

// ValidateConsoleUpgrade accepts empty or one of off, signed_only, all.
func ValidateConsoleUpgrade(raw string) error {
	switch strings.TrimSpace(raw) {
	case "", ConsoleUpgradeOff, ConsoleUpgradeSignedOnly, ConsoleUpgradeAll:
		return nil
	default:
		return fmt.Errorf("console_upgrade %q is not one of %s, %s, %s",
			raw, ConsoleUpgradeOff, ConsoleUpgradeSignedOnly, ConsoleUpgradeAll)
	}
}
