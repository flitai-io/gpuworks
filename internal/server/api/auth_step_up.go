package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/mfa"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/server/webterm"
)

const stepUpTTL = 5 * time.Minute

type stepUpRecord struct {
	passwordUntil time.Time
	totpUntil     time.Time
}

// stepUpTracker keeps short-lived (5-minute), session-bound step-up
// verifications in memory. Each factor carries its own expiry so verifying one
// factor never stretches another factor's TTL. Revoking the login session
// (sign-out or password change) invalidates the session ID itself.
type stepUpTracker struct {
	mu      sync.Mutex
	records map[string]stepUpRecord
}

func (s *stepUpTracker) mark(sessionID string, password, totp bool, until time.Time, now time.Time) {
	if sessionID == "" || (!password && !totp) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.records == nil {
		s.records = map[string]stepUpRecord{}
	}
	if len(s.records) > 256 {
		for k, v := range s.records {
			if !now.Before(v.passwordUntil) && !now.Before(v.totpUntil) {
				delete(s.records, k)
			}
		}
	}
	rec := s.records[sessionID]
	if !now.Before(rec.passwordUntil) {
		rec.passwordUntil = time.Time{}
	}
	if !now.Before(rec.totpUntil) {
		rec.totpUntil = time.Time{}
	}
	if password && until.After(rec.passwordUntil) {
		rec.passwordUntil = until
	}
	if totp && until.After(rec.totpUntil) {
		rec.totpUntil = until
	}
	s.records[sessionID] = rec
}

func (s *stepUpTracker) satisfies(sessionID string, needPassword, needTOTP bool, now time.Time) bool {
	if !needPassword && !needTOTP {
		return true
	}
	if sessionID == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.records[sessionID]
	if !ok {
		return false
	}
	if needPassword && !now.Before(rec.passwordUntil) {
		return false
	}
	if needTOTP && !now.Before(rec.totpUntil) {
		return false
	}
	return true
}

func (s *stepUpTracker) clear(sessionID string) {
	if sessionID == "" {
		return
	}
	s.mu.Lock()
	delete(s.records, sessionID)
	s.mu.Unlock()
}

// verifiedSince reports whether every needed factor was verified at or after
// since. A factor's expiry is its verification time plus stepUpTTL.
func (s *stepUpTracker) verifiedSince(sessionID string, needPassword, needTOTP bool, since time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.records[sessionID]
	return ok &&
		(!needPassword || !rec.passwordUntil.Add(-stepUpTTL).Before(since)) &&
		(!needTOTP || !rec.totpUntil.Add(-stepUpTTL).Before(since))
}

func (a *apiHandlers) stepUpNow() time.Time {
	if a.clock != nil {
		return a.clock().UTC()
	}
	return time.Now().UTC()
}

func stepUpMethodsList(mode string) []string {
	needPassword, needTOTP := store.HighRiskVerificationRequires(mode)
	var out []string
	if needPassword {
		out = append(out, "password")
	}
	if needTOTP {
		out = append(out, "totp")
	}
	return out
}

func (a *apiHandlers) userHasTOTP(r *http.Request, claims auth.Claims) (bool, error) {
	tenant := a.callerTenant(r)
	if tenant == nil {
		return false, nil
	}
	factors, err := tenant.MFAFactors(claims.UserID)
	if err != nil {
		return false, err
	}
	for _, f := range factors {
		if mfa.Method(f.Method) == mfa.MethodTOTP {
			return true, nil
		}
	}
	return false, nil
}

func (a *apiHandlers) userHasLocalPassword(r *http.Request, claims auth.Claims) (bool, error) {
	tenant := a.callerTenant(r)
	if tenant == nil {
		return false, nil
	}
	u, err := tenant.UserByID(claims.UserID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return false, nil
		}
		return false, err
	}
	return strings.TrimSpace(u.PasswordHash) != "", nil
}

type stepUpVerifyRequest struct {
	Password string `json:"password,omitempty"`
	TOTPCode string `json:"totp_code,omitempty"`
}

// verifyStepUp verifies the caller's password and/or TOTP code for the active
// login session and grants a 5-minute step-up window on that session.
func (a *apiHandlers) verifyStepUp(w http.ResponseWriter, r *http.Request) {
	if !a.requireManagementOrigin(w, r) {
		return
	}
	claims, ok := a.claimsFromRequest(r)
	if !ok || claims.SessionID == "" {
		writeProductError(w, http.StatusUnauthorized, ErrorAuthenticationRequired, "an interactive login session is required for step-up authentication", nil)
		return
	}
	var req stepUpVerifyRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	policy, err := a.effectiveSecurityPolicy()
	if err != nil {
		a.securitySettingsReadError(w, err)
		return
	}
	mode := policy.EffectiveHighRiskVerificationMode()
	needPassword, needTOTP := store.HighRiskVerificationRequires(mode)
	if !needPassword && !needTOTP {
		if strings.TrimSpace(req.Password) != "" {
			needPassword = true
		}
		if strings.TrimSpace(req.TOTPCode) != "" {
			needTOTP = true
		}
	}
	if !needPassword && !needTOTP {
		const detail = "password or totp_code is required to complete step-up verification"
		writeProductError(w, http.StatusBadRequest, ErrorFieldInvalid, detail, map[string]any{"field": "password", "detail": detail})
		return
	}

	tenant := a.callerTenant(r)
	now := a.stepUpNow()

	if needPassword {
		hasPassword, err := a.userHasLocalPassword(r, claims)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		if !hasPassword {
			writeProductError(w, http.StatusForbidden, messages.ErrorStepUpPasswordNotSet,
				"step-up authentication requires a local password, which is not set on this account; set a local password or ask an administrator to change high_risk_action_verification_mode in the console, or high_risk_action_verification_min_mode in server.yaml",
				map[string]any{"action": "step_up"})
			return
		}
	}

	finish, wait := a.loginThrottle.begin(now, a.loginClientIP(r), throttledAccount(claims))
	if wait > 0 {
		loginThrottled(w, wait)
		return
	}
	outcome := store.CheckUnchecked
	defer func() { finish(outcome, a.stepUpNow()) }()

	if needPassword {
		if _, err := tenant.AuthenticateUser(claims.Username, req.Password); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				outcome = store.CheckRefused
				writeProductError(w, http.StatusBadRequest, ErrorCurrentPasswordInvalid, "the current password is wrong", nil)
				return
			}
			a.writeManagementAuthError(w, err)
			return
		}
	}
	if needTOTP {
		if err := tenant.VerifyMFA(claims.UserID, mfa.MethodTOTP, strings.TrimSpace(req.TOTPCode), now); err != nil {
			switch {
			case errors.Is(err, store.ErrMFANotEnrolled):
				writeProductError(w, http.StatusForbidden, messages.ErrorStepUpMFANotEnrolled,
					"step-up authentication requires two-factor authentication (TOTP), which is not enrolled on this account; enroll TOTP under Account → Two-factor authentication first",
					map[string]any{"action": "step_up"})
				return
			case errors.Is(err, store.ErrMFACodeInvalid):
				outcome = store.CheckRefused
				writeProductError(w, http.StatusBadRequest, ErrorMFACodeInvalid, "the second factor code is wrong", map[string]any{"method": string(mfa.MethodTOTP)})
				return
			case errors.Is(err, store.ErrMFAUnavailable):
				writeUnavailable(w, ErrorMFAUnavailable, "the server cannot check second factors", nil)
				return
			default:
				writeErr(w, http.StatusInternalServerError, err)
				return
			}
		}
	}
	outcome = store.CheckAccepted

	obj := store.UserAuditObject(&store.User{ID: claims.UserID, TenantID: claimsTenant(claims), Username: claims.Username})
	if err := a.d.Store.AppendAudit(r.Context(), a.audit(r), obj, store.AuditResultOK, ""); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	until := now.Add(stepUpTTL)
	a.stepUp.mark(claims.SessionID, needPassword, needTOTP, until, now)
	writeJSON(w, http.StatusOK, dto.StepUpVerifyResponse{
		VerifiedUntil: until.UTC().Format(time.RFC3339),
		TTLSeconds:    int(stepUpTTL.Seconds()),
		Mode:          mode,
	})
}

// requireStepUp enforces the configured step-up policy for a high-risk action.
// When high_risk_action_verification_mode is "off" (default), it immediately returns true.
func (a *apiHandlers) requireStepUp(w http.ResponseWriter, r *http.Request, action string) bool {
	return a.requireStepUpSince(w, r, action, time.Time{})
}

// requireStepUpSince is requireStepUp that also refuses a verification made
// before since (zero for none).
func (a *apiHandlers) requireStepUpSince(w http.ResponseWriter, r *http.Request, action string, since time.Time) bool {
	if a.d.Store == nil {
		return true
	}
	policy, err := a.effectiveSecurityPolicy()
	if err != nil {
		a.securitySettingsReadError(w, err)
		return false
	}
	mode := policy.EffectiveHighRiskVerificationMode()
	needPassword, needTOTP := store.HighRiskVerificationRequires(mode)
	if !needPassword && !needTOTP {
		return true
	}
	claims, ok := a.claimsFromRequest(r)
	if !ok {
		writeProductError(w, http.StatusUnauthorized, ErrorAuthenticationRequired, "authentication required", nil)
		return false
	}
	if a.stepUp.satisfies(claims.SessionID, needPassword, needTOTP, a.stepUpNow()) &&
		a.stepUp.verifiedSince(claims.SessionID, needPassword, needTOTP, since) {
		return true
	}
	if needPassword && claims.SessionID != "" {
		hasPassword, err := a.userHasLocalPassword(r, claims)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return false
		}
		if !hasPassword {
			writeProductError(w, http.StatusForbidden, messages.ErrorStepUpPasswordNotSet,
				"step-up policy requires a local password, which is not set on this account; set a local password or ask an administrator to change high_risk_action_verification_mode in the console, or high_risk_action_verification_min_mode in server.yaml before performing "+action,
				map[string]any{"action": action})
			return false
		}
	}
	if needTOTP && claims.SessionID != "" {
		enrolled, err := a.userHasTOTP(r, claims)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return false
		}
		if !enrolled {
			writeProductError(w, http.StatusForbidden, messages.ErrorStepUpMFANotEnrolled,
				"step-up policy requires two-factor authentication (TOTP), which is not enrolled on this account; enroll TOTP under Account → Two-factor authentication before performing "+action,
				map[string]any{"action": action})
			return false
		}
	}
	methods := stepUpMethodsList(mode)
	writeProductError(w, http.StatusForbidden, messages.ErrorStepUpRequired,
		"this high-risk action ("+action+") requires step-up authentication ("+strings.Join(methods, " + ")+"); complete POST /api/v1/auth/step-up from an interactive login session and retry",
		map[string]any{"methods": methods, "action": action})
	return false
}

// applyTerminalStepUpPreflight annotates GET /api/v1/nodes/{uuid}/terminal/settings
// so the console can prompt for step-up authentication before dialing a host
// terminal WebSocket.
//
// since is when the caller's cross-node fan-out began, zero for none; an older
// verification does not count, as at admission.
func (a *apiHandlers) applyTerminalStepUpPreflight(r *http.Request, since time.Time, out *dto.TerminalPreflight) {
	if a.d.Store == nil {
		return
	}
	policy, err := a.effectiveSecurityPolicy()
	if err != nil {
		return
	}
	mode := policy.EffectiveHighRiskVerificationMode()
	needPassword, needTOTP := store.HighRiskVerificationRequires(mode)
	if !needPassword && !needTOTP {
		return
	}
	claims, ok := a.claimsFromRequest(r)
	if !ok || (a.stepUp.satisfies(claims.SessionID, needPassword, needTOTP, a.stepUpNow()) &&
		a.stepUp.verifiedSince(claims.SessionID, needPassword, needTOTP, since)) {
		return
	}
	out.HostStepUpRequired = true
	out.StepUpMethods = stepUpMethodsList(mode)
	if needPassword && claims.SessionID != "" {
		if hasPassword, err := a.userHasLocalPassword(r, claims); err == nil && !hasPassword {
			f := false
			out.StepUpPasswordSet = &f
		}
	}
	if needTOTP && claims.SessionID != "" {
		if enrolled, err := a.userHasTOTP(r, claims); err == nil && !enrolled {
			f := false
			out.StepUpMFAEnrolled = &f
		}
	}
}

func (a *apiHandlers) currentAuthPolicySetting() (auth.PolicySetting, error) {
	if settings, ok := a.d.Server.(AuthSessionSettings); ok {
		return (auth.PolicySetting{
			LocalPassword:     settings.AuthLocalPassword(),
			ExternalProvision: settings.AuthExternalProvision(),
		}).Normalized(), nil
	}
	return a.d.Store.ReadAuthPolicy()
}

func (a *apiHandlers) currentSessionPolicySetting() (auth.SessionPolicySetting, error) {
	if settings, ok := a.d.Server.(AuthSessionSettings); ok {
		idle, maxLife := settings.SessionDurations()
		return (auth.SessionPolicySetting{IdleTimeout: idle, MaxLifetime: maxLife}).Normalized(), nil
	}
	p, ok, err := a.d.Store.ReadSessionPolicy()
	if err != nil {
		return auth.SessionPolicySetting{}, err
	}
	if !ok {
		cur := a.currentSessionPolicy()
		return auth.SessionPolicySetting{IdleTimeout: cur.IdleTimeout, MaxLifetime: cur.MaxLifetime}, nil
	}
	return p, nil
}

// checkSettingStepUp enforces step-up when PUT /api/v1/settings/{key} loosens
// terminal, MCP, auth_policy, or session_policy; tightening never requires
// step-up. Current values are read through typed store readers so DB errors
// fail closed.
func (a *apiHandlers) checkSettingStepUp(w http.ResponseWriter, r *http.Request, key string, body []byte) bool {
	switch key {
	case store.SettingTerminalPolicy.String():
		next := store.DefaultTerminalSettings()
		if json.Unmarshal(body, &next) != nil {
			return true
		}
		prev, err := a.d.Store.ReadTerminalSettings()
		if err != nil {
			if errors.Is(err, store.ErrTerminalSettingsInvalid) {
				// Repairing a corrupt terminal row: shutting it off never
				// loosens access; enabling it still requires step-up if configured.
				if !next.Enabled {
					return true
				}
				return a.requireStepUp(w, r, "terminal_enable")
			}
			writeErr(w, http.StatusInternalServerError, err)
			return false
		}
		enabledLoosened := (!prev.Enabled && next.Enabled) ||
			(!prev.HostEnabled && next.HostEnabled) ||
			(!prev.ContainerEnabled && next.ContainerEnabled)
		cidrsLoosened := webterm.CIDRsLoosened(prev.AllowedCIDRs, next.AllowedCIDRs)
		if enabledLoosened || cidrsLoosened {
			return a.requireStepUp(w, r, "terminal_enable")
		}
	case store.SettingMCPEnabled.String():
		var next bool
		if json.Unmarshal(body, &next) != nil || !next {
			return true
		}
		prev, err := a.d.Store.ReadMCPEnabled()
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return false
		}
		if !prev {
			return a.requireStepUp(w, r, "mcp_enable")
		}
	case store.SettingAuthPolicy.String():
		next, err := auth.DecodePolicySetting(string(body))
		if err != nil {
			return true
		}
		cur, err := a.currentAuthPolicySetting()
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return false
		}
		loosened := (cur.LocalPassword == auth.LocalPasswordLocalAdmin && next.LocalPassword == auth.LocalPasswordAll) ||
			(cur.ExternalProvision == auth.ExternalProvisionExisting && next.ExternalProvision == auth.ExternalProvisionAuto)
		if loosened {
			return a.requireStepUp(w, r, "auth_policy")
		}
	case store.SettingSessionPolicy.String():
		next, err := auth.DecodeSessionPolicySetting(string(body))
		if err != nil {
			return true
		}
		cur, err := a.currentSessionPolicySetting()
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return false
		}
		if next.IdleTimeout > cur.IdleTimeout || next.MaxLifetime > cur.MaxLifetime {
			return a.requireStepUp(w, r, "session_policy")
		}
	}
	return true
}

// checkOutboundPolicyStepUp enforces step-up when PUT /api/v1/server/outbound-policy
// disables private-host restriction or adds new private-host allowlist entries.
// Tightening restriction or removing allowlist entries never requires step-up.
func (a *apiHandlers) checkOutboundPolicyStepUp(w http.ResponseWriter, r *http.Request, manager OutboundPolicyManager, update dto.ServerOutboundPolicyUpdate) bool {
	cur, err := manager.OutboundPolicy()
	if err != nil {
		// Let UpdateOutboundPolicy report the read error uniformly.
		return true
	}
	loosening := false
	if cur.RestrictPrivateHosts && update.RestrictPrivateHosts != nil && !*update.RestrictPrivateHosts {
		loosening = true
	}
	if !loosening {
		for _, entry := range update.AllowPrivateHosts {
			trimmed := strings.TrimSpace(entry)
			if trimmed != "" && !slices.Contains(cur.AllowPrivateHosts, trimmed) {
				loosening = true
				break
			}
		}
	}
	if loosening {
		return a.requireStepUp(w, r, "outbound_policy")
	}
	return true
}
