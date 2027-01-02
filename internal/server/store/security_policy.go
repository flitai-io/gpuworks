package store

import (
	"context"
	"encoding/json"
	"errors"

	"gorm.io/gorm"
)

// Step-up authentication modes for high-risk console operations.
const (
	HighRiskVerificationOff             = "off"
	HighRiskVerificationPassword        = "password"
	HighRiskVerificationTOTP            = "totp"
	HighRiskVerificationPasswordAndTOTP = "password_and_totp"
)

// Web terminal runtime command guard modes.
const (
	WebTermGuardModeEnforce = "enforce"
	WebTermGuardModeObserve = "observe"
	WebTermGuardModeOff     = "off"
)

// Web terminal command guard challenge authentication modes.
const (
	WebTermGuardAuthModeAuto            = "auto"
	WebTermGuardAuthModePassword        = "password"
	WebTermGuardAuthModeTOTP            = "totp"
	WebTermGuardAuthModePasswordAndTOTP = "password_and_totp"
)

// SecurityPolicy holds the platform-wide security switches an administrator
// sets. Every field defaults to the restrictive choice, so a missing row is
// the safe policy.
type SecurityPolicy struct {
	// PlaygroundPreviewNetwork lets the playground's HTML preview make network
	// requests: fetch/XHR/WebSocket and plain-http subresources. The preview
	// runs model output inside the user's browser, which can reach the
	// intranet, so it stays off unless an administrator turns it on. The
	// preview sandbox itself does not change either way (ADR 0037).
	PlaygroundPreviewNetwork bool `json:"playground_preview_network"`
	// InferenceOpenAccess lets the /v1 gateway accept a request that presents
	// no API key. Off by default, so the gateway authenticates every request
	// unless an administrator says otherwise: how many keys exist is no
	// longer what decides it.
	InferenceOpenAccess bool `json:"inference_open_access"`
	// ContainerHostAccess lets a deployment's own container options take host
	// access: the docker args and protected host mounts of ADR 0129. Off by
	// default, so they are refused unless an administrator allows them; a
	// value written before the field existed reads as off.
	ContainerHostAccess bool `json:"container_host_access"`
	// HighRiskActionVerificationMode requires fresh password and/or TOTP verification before
	// high-risk operations (off | password | totp | password_and_totp).
	// Empty defaults to off so existing deployments experience no friction.
	// The stored key keeps the name earlier releases read: under another name a
	// server rolled back to one would find no mode and stop asking.
	HighRiskActionVerificationMode string `json:"step_up_mode,omitempty"`
	// WebTermGuardMode controls live command risk detection in web terminals
	// (enforce | observe | off). Empty defaults to enforce.
	WebTermGuardMode string `json:"webterm_guard_mode,omitempty"`
	// WebTermGuardAuthMode chooses which factors verify a held high-risk
	// terminal command (auto | password | totp | password_and_totp). Empty
	// defaults to auto (follows HighRiskActionVerificationMode if enabled, otherwise TOTP when
	// enrolled or local password).
	WebTermGuardAuthMode string `json:"webterm_guard_auth_mode,omitempty"`
	// RequireMFAForPrivileged requires accounts holding high-sensitivity
	// platform permissions (nodes.terminal, nodes.access) to enroll a primary
	// second factor; unenrolled accounts must enroll on sign-in before
	// receiving a session and cannot remove their last primary factor (ADR 0160).
	RequireMFAForPrivileged bool `json:"require_mfa_for_privileged,omitempty"`
}

// AtLeast returns the policy in effect under server.yaml's floors: a stored
// command guard mode below guardMin reads as guardMin, and high-risk actions
// and held commands ask for the factors of verificationMin as well as the
// stored ones. The
// result is for judging and showing, never for storing.
func (p SecurityPolicy) AtLeast(guardMin, verificationMin string) SecurityPolicy {
	if WebTermGuardModeLoosened(guardMin, p.EffectiveWebTermGuardMode()) {
		p.WebTermGuardMode = guardMin
	}
	password, totp := HighRiskVerificationRequires(p.EffectiveHighRiskVerificationMode())
	minPassword, minTOTP := HighRiskVerificationRequires(verificationMin)
	p.HighRiskActionVerificationMode = highRiskVerificationMode(password || minPassword, totp || minTOTP)
	if auth := p.EffectiveWebTermGuardAuthMode(); auth != WebTermGuardAuthModeAuto {
		password, totp := HighRiskVerificationRequires(auth)
		p.WebTermGuardAuthMode = highRiskVerificationMode(password || minPassword, totp || minTOTP)
	}
	return p
}

// highRiskVerificationMode is the mode that demands exactly these factors.
func highRiskVerificationMode(password, totp bool) string {
	switch {
	case password && totp:
		return HighRiskVerificationPasswordAndTOTP
	case password:
		return HighRiskVerificationPassword
	case totp:
		return HighRiskVerificationTOTP
	default:
		return HighRiskVerificationOff
	}
}

// WebTermGuardModesFrom lists the command guard modes an administrator may
// choose under the floor min, strictest first.
func WebTermGuardModesFrom(min string) []string {
	out := []string{}
	for _, mode := range []string{WebTermGuardModeEnforce, WebTermGuardModeObserve, WebTermGuardModeOff} {
		if !WebTermGuardModeLoosened(min, mode) {
			out = append(out, mode)
		}
	}
	return out
}

// HighRiskVerificationModesFrom lists the verification modes an administrator
// may choose under the floor min: those that drop none of its factors.
func HighRiskVerificationModesFrom(min string) []string {
	out := []string{}
	for _, mode := range []string{HighRiskVerificationOff, HighRiskVerificationPassword, HighRiskVerificationTOTP, HighRiskVerificationPasswordAndTOTP} {
		if !HighRiskVerificationLoosened(min, mode) {
			out = append(out, mode)
		}
	}
	return out
}

// WebTermGuardAuthModesFrom lists how an administrator may have held commands
// verified under the verification floor min. Auto keeps to it by itself.
func WebTermGuardAuthModesFrom(min string) []string {
	out := []string{WebTermGuardAuthModeAuto}
	for _, mode := range HighRiskVerificationModesFrom(min) {
		if mode != HighRiskVerificationOff {
			out = append(out, mode)
		}
	}
	return out
}

// EffectiveWebTermGuardMode returns the normalized command guard mode,
// defaulting to enforce.
func (p SecurityPolicy) EffectiveWebTermGuardMode() string {
	switch p.WebTermGuardMode {
	case WebTermGuardModeEnforce, WebTermGuardModeObserve, WebTermGuardModeOff:
		return p.WebTermGuardMode
	default:
		return WebTermGuardModeEnforce
	}
}

// ValidWebTermGuardMode reports whether mode is an accepted guard mode.
func ValidWebTermGuardMode(mode string) bool {
	switch mode {
	case WebTermGuardModeEnforce, WebTermGuardModeObserve, WebTermGuardModeOff:
		return true
	default:
		return false
	}
}

// WebTermGuardModeLoosened reports whether changing from cur to next weakens
// web terminal command protection.
func WebTermGuardModeLoosened(cur, next string) bool {
	rank := func(m string) int {
		switch m {
		case WebTermGuardModeEnforce:
			return 2
		case WebTermGuardModeObserve:
			return 1
		default:
			return 0
		}
	}
	return rank(next) < rank(cur)
}

// EffectiveWebTermGuardAuthMode returns the normalized challenge auth mode,
// defaulting to auto.
func (p SecurityPolicy) EffectiveWebTermGuardAuthMode() string {
	switch p.WebTermGuardAuthMode {
	case WebTermGuardAuthModeAuto, WebTermGuardAuthModePassword, WebTermGuardAuthModeTOTP, WebTermGuardAuthModePasswordAndTOTP:
		return p.WebTermGuardAuthMode
	default:
		return WebTermGuardAuthModeAuto
	}
}

// ValidWebTermGuardAuthMode reports whether mode is accepted for guard auth.
func ValidWebTermGuardAuthMode(mode string) bool {
	switch mode {
	case WebTermGuardAuthModeAuto, WebTermGuardAuthModePassword, WebTermGuardAuthModeTOTP, WebTermGuardAuthModePasswordAndTOTP:
		return true
	default:
		return false
	}
}

// WebTermGuardAuthModeLoosened reports whether setting next drops a factor
// that held commands ask for now. Auto asks for those of high-risk actions.
func (p SecurityPolicy) WebTermGuardAuthModeLoosened(next string) bool {
	cur := p.EffectiveWebTermGuardAuthMode()
	if cur == WebTermGuardAuthModeAuto {
		return next != WebTermGuardAuthModeAuto && HighRiskVerificationLoosened(p.EffectiveHighRiskVerificationMode(), next)
	}
	if next == WebTermGuardAuthModeAuto {
		return true
	}
	return HighRiskVerificationLoosened(cur, next)
}

// EffectiveHighRiskVerificationMode returns the normalized step-up policy, defaulting to off.
func (p SecurityPolicy) EffectiveHighRiskVerificationMode() string {
	switch p.HighRiskActionVerificationMode {
	case HighRiskVerificationPassword, HighRiskVerificationTOTP, HighRiskVerificationPasswordAndTOTP:
		return p.HighRiskActionVerificationMode
	default:
		return HighRiskVerificationOff
	}
}

// ValidHighRiskVerificationMode reports whether mode is an accepted step-up policy value.
func ValidHighRiskVerificationMode(mode string) bool {
	switch mode {
	case HighRiskVerificationOff, HighRiskVerificationPassword, HighRiskVerificationTOTP, HighRiskVerificationPasswordAndTOTP:
		return true
	default:
		return false
	}
}

// HighRiskVerificationRequires returns which factors mode demands.
func HighRiskVerificationRequires(mode string) (needPassword, needTOTP bool) {
	switch mode {
	case HighRiskVerificationPassword:
		return true, false
	case HighRiskVerificationTOTP:
		return false, true
	case HighRiskVerificationPasswordAndTOTP:
		return true, true
	default:
		return false, false
	}
}

// HighRiskVerificationLoosened reports whether changing from cur to next drops a factor
// that cur required.
func HighRiskVerificationLoosened(cur, next string) bool {
	curP, curT := HighRiskVerificationRequires(cur)
	nextP, nextT := HighRiskVerificationRequires(next)
	return (curP && !nextP) || (curT && !nextT)
}

// SecurityPolicy returns restrictive defaults when the setting is absent,
// corrupt or unreadable. Display and read-modify-write paths must instead use
// ReadSecurityPolicy so storage failures cannot masquerade as saved defaults.
func (s *Store) SecurityPolicy() SecurityPolicy {
	policy, _ := s.ReadSecurityPolicy()
	return policy
}

// InferenceOpenAccess reports whether /v1 accepts a request that presents no
// API key. An error means the setting could not be read; the caller must then
// require a key, never treat the failure as permission to open the gateway.
//
// A missing row and a corrupt value are not errors: both are the default,
// which is closed.
func (s *Store) InferenceOpenAccess() (bool, error) {
	policy, err := s.ReadSecurityPolicy()
	if err != nil {
		return false, err
	}
	return policy.InferenceOpenAccess, nil
}

// ReadSecurityPolicy preserves storage failures for callers that display or
// update the policy. They must not replace an unreadable policy with defaults.
// Missing and corrupt values retain the existing restrictive-default behavior.
func (s *Store) ReadSecurityPolicy() (SecurityPolicy, error) {
	return readSecurityPolicyTx(s.ReadDB())
}

// readSecurityPolicyTx reads SecurityPolicy on tx so transactional guards
// (such as RemoveMFAWithPolicy) observe the policy atomically without TOCTOU.
func readSecurityPolicyTx(tx *gorm.DB) (SecurityPolicy, error) {
	var row Setting
	err := tx.First(&row, "key = ?", string(SettingSecurityPolicy)).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return SecurityPolicy{}, nil
	}
	if err != nil {
		return SecurityPolicy{}, err
	}
	if row.Value == "" {
		return SecurityPolicy{}, nil
	}
	policy, _ := decodeSecurityPolicy(row.Value)
	return policy, nil
}

// decodeSecurityPolicy reads a security value: a JSON object of the
// security switches. What it refuses reads as the zero policy.
func decodeSecurityPolicy(raw string) (SecurityPolicy, error) {
	var policy SecurityPolicy
	if err := json.Unmarshal([]byte(raw), &policy); err != nil {
		return SecurityPolicy{}, errors.New("security must be a JSON object of the security switches")
	}
	return policy, nil
}

// SetSecurityPolicy replaces the policy.
func (s *Store) SetSecurityPolicy(policy SecurityPolicy) error {
	b, err := json.Marshal(policy)
	if err != nil {
		return err
	}
	return s.SetSetting(SettingSecurityPolicy, string(b))
}

// SetSecurityPolicyAudited replaces the platform security policy in an audited
// business write transaction, marking a unchanged when no switch changed.
func (s *Store) SetSecurityPolicyAudited(ctx context.Context, a Audit, policy SecurityPolicy) error {
	b, err := json.Marshal(policy)
	if err != nil {
		return err
	}
	return s.auditedTx(ctx, a, s.withBusinessWriteTx, func(tx *gorm.DB, rec *auditTx) error {
		var row Setting
		if err := tx.First(&row, "key = ?", string(SettingSecurityPolicy)).Error; err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		unchanged := false
		if row.Value == "" {
			unchanged = policy == (SecurityPolicy{})
		} else if current, err := decodeSecurityPolicy(row.Value); err == nil {
			unchanged = current == policy
		}
		if unchanged {
			rec.unchanged()
			return nil
		}
		rec.afterCommit(func() {
			if s.Bus != nil {
				s.Bus.PublishChange("setting", string(SettingSecurityPolicy), "updated")
			}
		})
		if err := saveBusinessSetting(tx, SettingSecurityPolicy, string(b)); err != nil {
			return err
		}
		return rec.ok(SettingAuditObject(SettingSecurityPolicy))
	})
}
