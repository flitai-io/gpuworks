package auth

// HighSensitivityMFAActions returns the platform actions whose holders must
// enroll a primary second factor when the platform's mandatory MFA policy is
// enabled (ADR 0160, Issue #824). At minimum this covers interactive node
// terminal access and node access/credential management.
func HighSensitivityMFAActions() []Action {
	return []Action{ActionNodesTerminal, ActionNodesAccess}
}

// RequiresPrivilegedMFA reports whether claims holds any high-sensitivity
// action covered by the platform's mandatory MFA policy. Because it evaluates
// through Claims.May, it automatically respects tenant scope (non-default
// tenant accounts never hold ScopePlatform actions), role ceiling, extension
// ActionRestrictions, and the LocalAdmin floor (ADR 0071 decision 11).
func RequiresPrivilegedMFA(claims Claims) bool {
	for _, act := range HighSensitivityMFAActions() {
		if claims.May(act) {
			return true
		}
	}
	return false
}
