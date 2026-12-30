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
