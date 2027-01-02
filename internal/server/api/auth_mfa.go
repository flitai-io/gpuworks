package api

import (
	"errors"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/mfa"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/server/usagereport"
)

// The second factors of a password sign-in (ADR 0143). The handlers here
// decode, call the store and map its errors to codes; which methods exist
// is mfa.Methods, what each does is the store's.

// The codes of the second factors.
const (
	ErrorMFAChallengeInvalid   = messages.ErrorMFAChallengeInvalid
	ErrorMFACodeInvalid        = messages.ErrorMFACodeInvalid
	ErrorMFAMethodUnknown      = messages.ErrorMFAMethodUnknown
	ErrorMFAAlreadyEnrolled    = messages.ErrorMFAAlreadyEnrolled
	ErrorMFANotEnrolled        = messages.ErrorMFANotEnrolled
	ErrorMFAEnrollmentInvalid  = messages.ErrorMFAEnrollmentInvalid
	ErrorMFAUnavailable        = messages.ErrorMFAUnavailable
	ErrorOwnMFAReset           = messages.ErrorOwnMFAReset
	ErrorLocalAdminMFAReset    = messages.ErrorLocalAdminMFAReset
	ErrorMFARequiredByPolicy   = messages.ErrorMFARequiredByPolicy
	ErrorMFAMethodNotRemovable = messages.ErrorMFAMethodNotRemovable
)

// defaultMFAIssuer names the server in an authenticator app when the
// branding sets no product name.
const defaultMFAIssuer = "GPUWorks"

// mfaRoutes mounts the second-factor routes on the core router r. The
// sign-in's second step is open like the first; the caller's own factors
// and an administrator's reset (users.manage, route_actions_table.go) take
// a login session.
func (a *apiHandlers) mfaRoutes(r chi.Router) {
	r.Post("/auth/login/mfa", a.loginMFA)
	r.Post("/auth/login/mfa/totp/enrollment", a.loginMFABeginTOTPEnrollment)
	r.Post("/auth/login/mfa/totp", a.loginMFAEnableTOTP)
	own := r.With(a.managementAuth, sessionOnly)
	own.Get("/auth/mfa", a.mfaStatus)
	own.Post("/auth/mfa/totp/enrollment", a.beginTOTPEnrollment)
	own.Post("/auth/mfa/totp", a.enableTOTP)
	own.Post("/auth/mfa/recovery-codes/regenerate", a.regenerateRecoveryCodes)
	own.Post("/auth/mfa/{method}/remove", a.removeMFA)
	own.Post("/auth/step-up", a.verifyStepUp)
	own.Post("/users/{id}/mfa/reset", a.resetUserMFA)
}

func mfaMethodNames(ms []mfa.Method) []string {
	out := make([]string, len(ms))
	for i, m := range ms {
		out[i] = string(m)
	}
	return out
}

// beginSecondStep starts the second step of a password sign-in of u, whose
// password was right (ADR 0143 decision 4). An account without factors has
// none: false, and the caller makes the session. Otherwise it answers 200
// with the next step, a ticket and the account's methods, and no session;
// the attempt ends with nothing judged, so a right password alone never
// clears the account's failures. It answers a store failure too; true
// whenever it answered.
func (a *apiHandlers) beginSecondStep(w http.ResponseWriter, r *http.Request, tenant *store.TenantStore, u *store.User, finish func(store.CheckOutcome, time.Time)) bool {
	by := a.signInAudit(r, u, auth.AuditPasswordAccepted)
	ticket, expires, methods, err := tenant.BeginMFAChallenge(by, u, a.clock())
	if err == nil && ticket == "" {
		return a.beginForcedMFAEnrollment(w, r, tenant, u, by, finish)
	}
	finish(store.CheckUnchecked, time.Now().UTC())
	if err != nil {
		a.d.Store.AppendUnknownOutcome(r.Context(), by, store.UserAuditObject(u), err)
		writeErr(w, http.StatusInternalServerError, err)
		return true
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, dto.LoginNextStep{NextStep: dto.LoginStepMFA, Methods: mfaMethodNames(methods), Ticket: ticket, ExpiresAt: expires})
	return true
}

// loginMFA finishes a password sign-in with its ticket and a current code
// of one of the account's factors, and answers as a sign-in without a
// second step does. A wrong code counts as a failed sign-in of the account
// and against the ticket. The ticket names the account, so its refusals are
// recorded; a ticket nobody knows leaves nothing.
func (a *apiHandlers) loginMFA(w http.ResponseWriter, r *http.Request) {
	if !a.requireManagementOrigin(w, r) {
		return
	}
	if a.d.AuthSigner == nil || a.d.Store == nil {
		writeUnavailable(w, ErrorAuthNotConfigured, "management auth is not configured", nil)
		return
	}
	var req dto.LoginMFARequest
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
	account, err := tenant.MFAChallengeAccount(req.Ticket, a.clock())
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
		a.auditRefusedSignIn(r, auth.AuditMFASignIn, account, ErrorLoginThrottled)
		return
	}
	u, method, err := tenant.CompleteMFAChallenge(req.Ticket, mfa.Method(req.Method), req.Code, a.clock())
	switch {
	case err == nil:
		finish(store.CheckAccepted, time.Now().UTC())
		a.startSession(w, r, u, auth.AuditMFASignIn)
	case errors.Is(err, store.ErrMFAChallengeInvalid):
		finish(store.CheckUnchecked, time.Now().UTC())
		challengeInvalid()
	case errors.Is(err, store.ErrMFACodeInvalid), errors.Is(err, store.ErrMFANotEnrolled), errors.Is(err, store.ErrMFAMethodUnknown):
		finish(store.CheckRefused, time.Now().UTC())
		a.usageCounters().Inc(usagereport.KindLogin, "failed")
		writeProductError(w, http.StatusUnauthorized, ErrorMFACodeInvalid, "the second factor code is wrong", map[string]any{"method": string(method)})
		a.auditRefusedSignIn(r, auth.AuditMFASignIn, account, ErrorMFACodeInvalid)
	case errors.Is(err, store.ErrMFAUnavailable):
		finish(store.CheckUnchecked, time.Now().UTC())
		// The check rolled back with nothing written: a refusal before
		// work, until the server is configured (ADR 0147 decision 2).
		writeUnavailable(w, ErrorMFAUnavailable, "the server cannot check second factors", nil)
	default:
		finish(store.CheckUnchecked, time.Now().UTC())
		a.d.Store.AppendUnknownOutcome(r.Context(), a.signInAudit(r, account, auth.AuditMFASignIn), store.UserAuditObject(account), err)
		writeErr(w, http.StatusInternalServerError, err)
	}
}

// writeMFAError answers the store's refusals of a second-factor change; false
// for an error that is none of them.
func writeMFAError(w http.ResponseWriter, method mfa.Method, err error) bool {
	params := map[string]any{"method": string(method)}
	switch {
	case errors.Is(err, store.ErrMFAMethodUnknown):
		writeProductError(w, http.StatusBadRequest, ErrorMFAMethodUnknown, "unknown second factor method", params)
	case errors.Is(err, store.ErrMFACodeInvalid):
		writeProductError(w, http.StatusBadRequest, ErrorMFACodeInvalid, "the second factor code is wrong", params)
	case errors.Is(err, store.ErrMFAAlreadyEnrolled):
		writeProductError(w, http.StatusConflict, ErrorMFAAlreadyEnrolled, "the account already has a second factor of this method", params)
	case errors.Is(err, store.ErrMFANotEnrolled):
		writeProductError(w, http.StatusConflict, ErrorMFANotEnrolled, "the account has no second factor of this method", params)
	case errors.Is(err, store.ErrMFARequiredByPolicy):
		writeProductError(w, http.StatusConflict, ErrorMFARequiredByPolicy, "the platform security policy requires a second factor on this account", params)
	case errors.Is(err, store.ErrMFAMethodNotRemovable):
		writeProductError(w, http.StatusConflict, ErrorMFAMethodNotRemovable, "recovery codes are managed with your authenticator app and cannot be removed on their own", params)
	case errors.Is(err, store.ErrMFAEnrollmentInvalid):
		writeProductError(w, http.StatusBadRequest, ErrorMFAEnrollmentInvalid, "the enrollment expired; start it again", params)
	case errors.Is(err, store.ErrMFAUnavailable):
		// The store has no key to seal or open factors with and refuses
		// before it writes anything; it lasts until the server is
		// configured, so it is not retried (ADR 0147 decision 2).
		writeUnavailable(w, ErrorMFAUnavailable, "the server cannot seal second factors", nil)
	default:
		return false
	}
	return true
}

// mfaStatus answers the caller's second factors: every method the server
// supports, with the caller's factor of it and the actions open.
func (a *apiHandlers) mfaStatus(w http.ResponseWriter, r *http.Request) {
	a.writeMFAStatus(w, r, nil)
}

func (a *apiHandlers) writeMFAStatus(w http.ResponseWriter, r *http.Request, recoveryCodes []string) {
	claims, ok := a.claimsFromRequest(r)
	if !ok {
		writeProductError(w, http.StatusUnauthorized, ErrorAuthenticationRequired, "authentication required", nil)
		return
	}
	tenant := a.callerTenant(r)
	factors, err := tenant.MFAFactors(claims.UserID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	remaining, err := tenant.RecoveryCodesRemaining(claims.UserID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	required, err := a.mfaRequiredByPolicy(claims)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	status := mfaStatusDTO(factors, remaining, required)
	status.RecoveryCodes = recoveryCodes
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, status)
}

func mfaStatusDTO(factors []store.MFAFactor, remainingCodes int, requiredByPolicy bool) dto.MFAStatus {
	primaryCount := 0
	for _, f := range factors {
		if mfa.IsPrimary(mfa.Method(f.Method)) {
			primaryCount++
		}
	}
	out := dto.MFAStatus{
		Methods:          []dto.MFAMethodStatus{},
		RequiredByPolicy: requiredByPolicy,
	}
	for _, m := range mfa.Methods() {
		var factor *store.MFAFactor
		for i := range factors {
			if mfa.Method(factors[i].Method) == m {
				factor = &factors[i]
				break
			}
		}
		if m == mfa.MethodRecoveryCode {
			s := dto.MFAMethodStatus{
				Method:        string(m),
				CanEnroll:     false,
				CanRemove:     false,
				CanRegenerate: primaryCount > 0,
			}
			if factor != nil {
				at := factor.CreatedAt
				rem := remainingCodes
				s.Enrolled = true
				s.EnrolledAt = &at
				s.LastUsedAt = factor.LastUsedAt
				s.RemainingCodes = &rem
			}
			out.Methods = append(out.Methods, s)
			continue
		}
		s := dto.MFAMethodStatus{Method: string(m), CanEnroll: true}
		if factor != nil {
			at := factor.CreatedAt
			canRemove := true
			if mfa.IsPrimary(m) && requiredByPolicy && primaryCount <= 1 {
				canRemove = false
			}
			s = dto.MFAMethodStatus{
				Method:     string(m),
				Enrolled:   true,
				EnrolledAt: &at,
				LastUsedAt: factor.LastUsedAt,
				CanRemove:  canRemove,
			}
		}
		out.Methods = append(out.Methods, s)
	}
	return out
}

// beginTOTPEnrollment starts adding an authenticator app: the answer holds
// the new secret, which nothing stores until enableTOTP finishes it.
func (a *apiHandlers) beginTOTPEnrollment(w http.ResponseWriter, r *http.Request) {
	if !a.requireManagementOrigin(w, r) {
		return
	}
	claims, ok := a.claimsFromRequest(r)
	if !ok {
		writeProductError(w, http.StatusUnauthorized, ErrorAuthenticationRequired, "authentication required", nil)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	e, err := a.callerTenant(r).BeginTOTPEnrollment(claims.UserID, a.clock().UTC())
	if writeMFAError(w, mfa.MethodTOTP, err) {
		return
	}
	if err != nil {
		a.writeManagementAuthError(w, err)
		return
	}
	// Nothing is stored of the secret, so the event is recorded before the
	// answer gives it away. It says nothing of the secret.
	by := a.audit(r)
	_ = a.d.Store.AppendAudit(r.Context(), by, // logged and counted there
		store.UserAuditObject(&store.User{TenantID: by.Tenant, ID: claims.UserID, Username: claims.Username}), store.AuditResultOK, "")
	issuer := a.d.Store.Branding().ProductName
	if issuer == "" {
		issuer = defaultMFAIssuer
	}
	writeJSON(w, http.StatusOK, dto.TOTPEnrollment{
		Secret: e.Secret, OTPAuthURI: mfa.TOTPURI(issuer, claims.Username, e.Secret), Token: e.Token, ExpiresAt: e.ExpiresAt,
		Digits: mfa.TOTPDigits, PeriodSeconds: int(mfa.TOTPPeriod / time.Second),
	})
}

// checkCurrentPassword checks the caller's password under the login
// throttle, as a password change does, so a borrowed session can neither
// add a factor that locks its owner out nor remove one without it. It
// answers the request itself when the password is not right, and false.
//
// A right password does not end the throttle attempt: the change it
// guards also judges a code, and done ends the attempt with the change's
// outcome (codeOutcome), exactly once. A right password with a wrong code
// is then a failure of the account, as at the second step of a sign-in, so
// a session holder who knows the password cannot guess the code of a
// factor to remove at will, nor clear the failures that guesses built up.
func (a *apiHandlers) checkCurrentPassword(w http.ResponseWriter, r *http.Request, claims auth.Claims, password string) (done func(error), ok bool) {
	finish, wait := a.loginThrottle.begin(time.Now().UTC(), a.loginClientIP(r), throttledAccount(claims))
	if wait > 0 {
		loginThrottled(w, wait)
		return nil, false
	}
	_, err := a.callerTenant(r).AuthenticateUser(claims.Username, password)
	if err != nil {
		finish(store.PasswordCheckOutcome(err), time.Now().UTC())
		if errors.Is(err, store.ErrNotFound) {
			writeProductError(w, http.StatusBadRequest, ErrorCurrentPasswordInvalid, "the current password is wrong", nil)
		} else {
			a.writeManagementAuthError(w, err)
		}
		return nil, false
	}
	return func(changeErr error) { finish(codeOutcome(changeErr), time.Now().UTC()) }, true
}

// codeOutcome is the throttle outcome of a change that a right password
// let through to its code: accepted only when the change was made, refused
// for a wrong code, and nothing for any other refusal (an expired
// enrollment, a factor already there or not there) or a store error.
func codeOutcome(err error) store.CheckOutcome {
	switch {
	case err == nil:
		return store.CheckAccepted
	case errors.Is(err, store.ErrMFACodeInvalid):
		return store.CheckRefused
	}
	return store.CheckUnchecked
}

// enableTOTP finishes an enrollment with a current code of its secret and the
// caller's password, and answers the caller's second factors.
func (a *apiHandlers) enableTOTP(w http.ResponseWriter, r *http.Request) {
	if !a.requireManagementOrigin(w, r) {
		return
	}
	claims, ok := a.claimsFromRequest(r)
	if !ok {
		writeProductError(w, http.StatusUnauthorized, ErrorAuthenticationRequired, "authentication required", nil)
		return
	}
	var req dto.EnableTOTPRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	done, ok := a.checkCurrentPassword(w, r, claims, req.CurrentPassword)
	if !ok {
		return
	}
	tenant := a.callerTenant(r)
	recoveryCodes, err := tenant.EnableTOTP(a.audit(r), claims.UserID, req.Token, req.Code, a.clock().UTC())
	done(err)
	if writeMFAError(w, mfa.MethodTOTP, err) {
		return
	}
	if err != nil {
		a.writeManagementAuthError(w, err)
		return
	}
	a.logOwnMFAChange(r, claims, "mfa_enroll", mfa.MethodTOTP)
	a.writeMFAStatus(w, r, recoveryCodes)
}

// removeMFA removes the caller's factor of the path's method with a current
// code of it and the caller's password, and answers the caller's second
// factors.
func (a *apiHandlers) removeMFA(w http.ResponseWriter, r *http.Request) {
	if !a.requireManagementOrigin(w, r) {
		return
	}
	claims, ok := a.claimsFromRequest(r)
	if !ok {
		writeProductError(w, http.StatusUnauthorized, ErrorAuthenticationRequired, "authentication required", nil)
		return
	}
	method := mfa.Method(chi.URLParam(r, "method"))
	var req dto.RemoveMFARequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if !mfa.Known(method) {
		writeMFAError(w, method, store.ErrMFAMethodUnknown)
		return
	}
	if method == mfa.MethodRecoveryCode {
		writeMFAError(w, method, store.ErrMFAMethodNotRemovable)
		return
	}
	if mfa.IsPrimary(method) {
		required, err := a.mfaRequiredByPolicy(claims)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		if required {
			factors, err := a.callerTenant(r).MFAFactors(claims.UserID)
			if err != nil {
				writeErr(w, http.StatusInternalServerError, err)
				return
			}
			primaryCount := 0
			for _, f := range factors {
				if mfa.IsPrimary(mfa.Method(f.Method)) {
					primaryCount++
				}
			}
			if primaryCount == 1 {
				writeMFAError(w, method, store.ErrMFARequiredByPolicy)
				return
			}
		}
	}
	done, ok := a.checkCurrentPassword(w, r, claims, req.CurrentPassword)
	if !ok {
		return
	}
	err := a.callerTenant(r).RemoveMFAWithPolicy(a.audit(r), claims.UserID, method, req.Code, a.clock().UTC(), auth.RequiresPrivilegedMFA(claims))
	done(err)
	if writeMFAError(w, method, err) {
		return
	}
	if err != nil {
		a.writeManagementAuthError(w, err)
		return
	}
	a.logOwnMFAChange(r, claims, "mfa_remove", method)
	a.mfaStatus(w, r)
}

// logOwnMFAChange records a change of the caller's own second factors.
func (a *apiHandlers) logOwnMFAChange(r *http.Request, claims auth.Claims, action string, method mfa.Method) {
	if a.d.Log != nil {
		a.d.Log.Info("account second factor changed", "action", action, "method", string(method),
			"user_id", claims.UserID, "tenant_id", claims.TenantID, "client_ip", a.loginClientIP(r))
	}
}

// resetUserMFA removes every second factor of an account, for an
// administrator, when its owner lost them; its sessions end.
func (a *apiHandlers) resetUserMFA(w http.ResponseWriter, r *http.Request) {
	id, ok := a.userIDFromPath(w, r)
	if !ok {
		return
	}
	tenant, ok := a.accountTenant(w, r, auth.ActionUsersManage)
	if !ok {
		return
	}
	if !a.requireStepUp(w, r, "reset_user_mfa") {
		return
	}
	actor, _ := a.claimsFromRequest(r)
	u, err := tenant.ResetUserMFA(a.audit(r), actor.UserID, id)
	switch {
	case errors.Is(err, store.ErrOwnMFAReset):
		writeProductError(w, http.StatusConflict, ErrorOwnMFAReset,
			"remove your own second factor with a current code (POST /api/v1/auth/mfa/{method}/remove)", nil)
		return
	case errors.Is(err, store.ErrLocalAdminMFAReset):
		writeProductError(w, http.StatusConflict, ErrorLocalAdminMFAReset,
			"a local administrator's second factors are reset with gpuworks reset-password", map[string]any{"id": id})
		return
	}
	if writeAccountWriteError(w, id, err) {
		return
	}
	a.logAccountChange(r, tenant, "reset_mfa", id, "")
	writeUser(w, tenant, u)
}
