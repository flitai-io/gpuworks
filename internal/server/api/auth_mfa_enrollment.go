package api

import (
	"errors"
	"net/http"
	"time"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/mfa"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/server/usagereport"
)

// Mandatory MFA policy evaluation, forced login-time TOTP enrollment, and
// recovery-code regeneration (ADR 0160, Issue #824).

// mfaRequiredByPolicy reports whether the platform security policy currently
// requires claims to hold a primary second factor. Storage errors fail closed
// by propagating the error to the caller.
func (a *apiHandlers) mfaRequiredByPolicy(claims auth.Claims) (bool, error) {
	if a.d.Store == nil {
		return false, nil
	}
	policy, err := a.d.Store.ReadSecurityPolicy()
	if err != nil {
		return false, err
	}
	if !policy.RequireMFAForPrivileged {
		return false, nil
	}
	return auth.RequiresPrivilegedMFA(claims), nil
}

// userClaimsForPolicy constructs the effective claims of u for policy checks
// during sign-in (before a session exists), including current action
// restrictions.
func (a *apiHandlers) userClaimsForPolicy(u *store.User) auth.Claims {
	return auth.Claims{
		UserID:       u.ID,
		Username:     u.Username,
		DisplayName:  u.DisplayName,
		Role:         u.Role,
		LocalAdmin:   u.IsLocalAdmin(),
		TenantID:     uint(u.TenantID),
		Restrictions: a.actionRestrictions(),
	}
}

// beginForcedMFAEnrollment runs when an account passed its password check and
// has no enrolled factors: if the platform policy requires MFA for this
// account, it issues a short-lived forced-enrollment ticket instead of a
// session (next_step: "mfa_enroll"). Returns true if it answered the request.
func (a *apiHandlers) beginForcedMFAEnrollment(w http.ResponseWriter, r *http.Request, tenant *store.TenantStore, u *store.User, by store.Audit, finish func(store.CheckOutcome, time.Time)) bool {
	required, err := a.mfaRequiredByPolicy(a.userClaimsForPolicy(u))
	if err != nil {
		finish(store.CheckUnchecked, time.Now().UTC())
		writeErr(w, http.StatusInternalServerError, err)
		return true
	}
	if !required {
		return false
	}
	finish(store.CheckUnchecked, time.Now().UTC())
	ticket, expires, err := tenant.BeginMFAEnrollmentChallenge(by, u, a.clock())
	if err != nil {
		a.d.Store.AppendUnknownOutcome(r.Context(), by, store.UserAuditObject(u), err)
		writeErr(w, http.StatusInternalServerError, err)
		return true
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, dto.LoginNextStep{
		NextStep:  dto.LoginStepMFAEnroll,
		Methods:   []string{string(mfa.MethodTOTP)},
		Ticket:    ticket,
		ExpiresAt: expires,
	})
	return true
}

// loginMFABeginTOTPEnrollment starts TOTP setup using a forced-enrollment
// sign-in ticket (no session yet).
func (a *apiHandlers) loginMFABeginTOTPEnrollment(w http.ResponseWriter, r *http.Request) {
	if !a.requireManagementOrigin(w, r) {
		return
	}
	if a.d.AuthSigner == nil || a.d.Store == nil {
		writeUnavailable(w, ErrorAuthNotConfigured, "management auth is not configured", nil)
		return
	}
	var req dto.LoginMFAEnrollStartRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	challengeInvalid := func() {
		writeProductError(w, http.StatusUnauthorized, ErrorMFAChallengeInvalid, "the sign-in expired; sign in again", nil)
	}
	summary, found, err := a.signInTenant(r.Context(), req.Tenant)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if !found {
		challengeInvalid()
		return
	}
	tenant := a.d.Store.InTenant(summary.ID)
	u, e, err := tenant.BeginTOTPEnrollmentForChallenge(req.Ticket, a.clock())
	switch {
	case errors.Is(err, store.ErrMFAChallengeInvalid), errors.Is(err, store.ErrNotFound):
		challengeInvalid()
		return
	case writeAccountRefusal(w, err):
		if account, lookupErr := tenant.MFAChallengeAccountForPurpose(req.Ticket, store.MFAChallengePurposeEnroll, a.clock()); lookupErr == nil {
			a.auditRefusedSignIn(r, auth.AuditMFAEnrollStart, account, accountRefusalCode(err))
		}
		return
	case writeMFAError(w, mfa.MethodTOTP, err):
		return
	case err != nil:
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	by := a.signInAudit(r, u, auth.AuditMFAEnrollStart)
	_ = a.d.Store.AppendAudit(r.Context(), by, store.UserAuditObject(u), store.AuditResultOK, "")
	issuer := a.d.Store.Branding().ProductName
	if issuer == "" {
		issuer = defaultMFAIssuer
	}
	writeJSON(w, http.StatusOK, dto.TOTPEnrollment{
		Secret:        e.Secret,
		OTPAuthURI:    mfa.TOTPURI(issuer, u.Username, e.Secret),
		Token:         e.Token,
		ExpiresAt:     e.ExpiresAt,
		Digits:        mfa.TOTPDigits,
		PeriodSeconds: int(mfa.TOTPPeriod / time.Second),
	})
}

// loginMFAEnableTOTP finishes forced TOTP enrollment on sign-in: verifies the
// enrollment token and first TOTP code under the login throttle, stores TOTP +
// one-time recovery codes, consumes the ticket, and establishes the session.
func (a *apiHandlers) loginMFAEnableTOTP(w http.ResponseWriter, r *http.Request) {
	if !a.requireManagementOrigin(w, r) {
		return
	}
	if a.d.AuthSigner == nil || a.d.Store == nil {
		writeUnavailable(w, ErrorAuthNotConfigured, "management auth is not configured", nil)
		return
	}
	var req dto.LoginMFAEnrollConfirmRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	challengeInvalid := func() {
		writeProductError(w, http.StatusUnauthorized, ErrorMFAChallengeInvalid, "the sign-in expired; sign in again", nil)
	}
	summary, found, err := a.signInTenant(r.Context(), req.Tenant)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if !found {
		challengeInvalid()
		return
	}
	tenant := a.d.Store.InTenant(summary.ID)
	account, err := tenant.MFAChallengeAccountForPurpose(req.Ticket, store.MFAChallengePurposeEnroll, a.clock())
	if errors.Is(err, store.ErrMFAChallengeInvalid) || errors.Is(err, store.ErrNotFound) {
		challengeInvalid()
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	finish, wait := a.loginThrottle.begin(time.Now().UTC(), a.loginClientIP(r), tenantAccount(summary.ID, account.Username))
	if wait > 0 {
		loginThrottled(w, wait)
		a.auditRefusedSignIn(r, auth.AuditMFAEnrollConfirm, account, ErrorLoginThrottled)
		return
	}
	policy := a.currentSessionPolicy()
	by := a.signInAudit(r, account, auth.AuditMFAEnrollConfirm)
	u, credential, session, recoveryCodes, err := tenant.CompleteTOTPEnrollmentAndCreateSession(r.Context(), by, req.Ticket, req.Token, req.Code, a.clock(), policy.IdleTimeout, policy.MaxLifetime)
	switch {
	case err == nil:
		finish(store.CheckAccepted, time.Now().UTC())
		a.logOwnMFAChange(r, a.userClaimsForPolicy(u), "mfa_enroll", mfa.MethodTOTP)
		a.finishSessionResponse(w, r, u, auth.AuditMFAEnrollConfirm, credential, session, recoveryCodes)
	case errors.Is(err, store.ErrMFAChallengeInvalid):
		finish(store.CheckUnchecked, time.Now().UTC())
		challengeInvalid()
	case writeAccountRefusal(w, err):
		finish(store.CheckUnchecked, time.Now().UTC())
		a.usageCounters().Inc(usagereport.KindLogin, "failed")
		a.auditRefusedSignIn(r, auth.AuditMFAEnrollConfirm, account, accountRefusalCode(err))
	case errors.Is(err, store.ErrMFACodeInvalid):
		finish(store.CheckRefused, time.Now().UTC())
		a.usageCounters().Inc(usagereport.KindLogin, "failed")
		writeProductError(w, http.StatusBadRequest, ErrorMFACodeInvalid, "the second factor code is wrong", map[string]any{"method": string(mfa.MethodTOTP)})
		a.auditRefusedSignIn(r, auth.AuditMFAEnrollConfirm, account, ErrorMFACodeInvalid)
	case errors.Is(err, store.ErrMFAEnrollmentInvalid):
		finish(store.CheckUnchecked, time.Now().UTC())
		writeProductError(w, http.StatusBadRequest, ErrorMFAEnrollmentInvalid, "the enrollment expired; start it again", map[string]any{"method": string(mfa.MethodTOTP)})
		a.auditRefusedSignIn(r, auth.AuditMFAEnrollConfirm, account, ErrorMFAEnrollmentInvalid)
	case errors.Is(err, store.ErrMFAAlreadyEnrolled):
		finish(store.CheckUnchecked, time.Now().UTC())
		writeProductError(w, http.StatusConflict, ErrorMFAAlreadyEnrolled, "the account already has a second factor of this method", map[string]any{"method": string(mfa.MethodTOTP)})
		a.auditRefusedSignIn(r, auth.AuditMFAEnrollConfirm, account, ErrorMFAAlreadyEnrolled)
	case errors.Is(err, store.ErrMFAUnavailable):
		finish(store.CheckUnchecked, time.Now().UTC())
		writeUnavailable(w, ErrorMFAUnavailable, "the server cannot seal second factors", nil)
	default:
		finish(store.CheckUnchecked, time.Now().UTC())
		a.d.Store.AppendUnknownOutcome(r.Context(), by, store.UserAuditObject(account), err)
		writeErr(w, http.StatusInternalServerError, err)
	}
}

// regenerateRecoveryCodes replaces the caller's one-time recovery codes after
// checking their current password and a current TOTP code under the login
// throttle, returning the new recovery codes once.
func (a *apiHandlers) regenerateRecoveryCodes(w http.ResponseWriter, r *http.Request) {
	if !a.requireManagementOrigin(w, r) {
		return
	}
	claims, ok := a.claimsFromRequest(r)
	if !ok {
		writeProductError(w, http.StatusUnauthorized, ErrorAuthenticationRequired, "authentication required", nil)
		return
	}
	var req dto.RegenerateRecoveryCodesRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	done, ok := a.checkCurrentPassword(w, r, claims, req.CurrentPassword)
	if !ok {
		return
	}
	codes, err := a.callerTenant(r).RegenerateRecoveryCodes(a.audit(r), claims.UserID, req.Code, a.clock().UTC())
	done(err)
	if writeMFAError(w, mfa.MethodTOTP, err) {
		return
	}
	if err != nil {
		a.writeManagementAuthError(w, err)
		return
	}
	a.logOwnMFAChange(r, claims, "mfa_recovery_codes_regenerate", mfa.MethodRecoveryCode)
	a.writeMFAStatus(w, r, codes)
}
