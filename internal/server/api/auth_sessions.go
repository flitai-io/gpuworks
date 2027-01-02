package api

import (
	"net/http"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/server/usagereport"
)

// createSession makes the session of u, whose sign-in is complete. A commit
// whose outcome is unknown is recorded here: no middleware stands before the
// sign-in routes.
func (a *apiHandlers) createSession(r *http.Request, u *store.User, action string) (string, *store.ManagementSession, error) {
	policy, by := a.currentSessionPolicy(), a.signInAudit(r, u, action)
	credential, session, err := a.d.Store.CreateManagementSession(r.Context(), by, u, policy.IdleTimeout, policy.MaxLifetime)
	if err != nil {
		a.d.Store.AppendUnknownOutcome(r.Context(), by, store.UserAuditObject(u), err)
	}
	return credential, session, err
}

// startSession makes the management session of u, whose sign-in is
// complete, and answers it: the opaque cookie for the browser and a Bearer
// token for other clients, bound to the same revocable session. action names
// the sign-in in the audit events: by password alone, or with a second factor.
func (a *apiHandlers) startSession(w http.ResponseWriter, r *http.Request, u *store.User, action string) {
	credential, session, err := a.createSession(r, u, action)
	if err != nil {
		// Disabled or locked between the password check and the session.
		if writeAccountRefusal(w, err) {
			a.usageCounters().Inc(usagereport.KindLogin, "failed")
			a.auditRefusedSignIn(r, action, u, accountRefusalCode(err))
			return
		}
		a.writeManagementAuthError(w, err)
		return
	}
	a.finishSessionResponse(w, r, u, action, credential, session, nil)
}

// finishSessionResponse signs the session-bound JWT, sets the opaque session
// cookie, and writes the typed dto.LoginResponse for an already-committed
// management session.
func (a *apiHandlers) finishSessionResponse(w http.ResponseWriter, r *http.Request, u *store.User, action, credential string, session *store.ManagementSession, recoveryCodes []string) {
	// A refusal of an earlier sign-in through an identity source has
	// nothing left to say once a session exists.
	a.clearSignInRefusal(w, r)
	// Preserve the Bearer response for non-browser clients, bound to the same
	// revocable session. The browser receives only an opaque cookie.
	token, err := a.d.AuthSigner.Sign(auth.Claims{UserID: u.ID, Username: u.Username, Role: u.Role, SessionID: session.TokenHash})
	if err != nil {
		_ = a.d.Store.DeleteManagementSession(a.signInAudit(r, u, auth.AuditSignOut), session.TokenHash)
		writeErr(w, http.StatusInternalServerError, err)
		a.recordSignIn(r, action, u, store.AuditResultFailed, messages.ErrorInternal)
		return
	}
	a.setManagementCookie(w, r, credential, session.AbsoluteExpiresAt)
	noteCredential(w, auth.SessionRef(session.TokenHash), true)
	a.usageCounters().Inc(usagereport.KindLogin, "ok")
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, dto.LoginResponse{
		Token:         token,
		User:          dto.LoginUserSummary{ID: u.ID, Username: u.Username, Role: u.Role},
		RecoveryCodes: recoveryCodes,
	})
}

func (a *apiHandlers) logout(w http.ResponseWriter, r *http.Request) {
	if !a.requireManagementOrigin(w, r) {
		return
	}
	if a.d.Store == nil {
		writeUnavailable(w, ErrorAuthNotConfigured, "management auth is not configured", nil)
		return
	}
	// Revoke every presented credential, even if a stale Authorization header
	// would otherwise hide the browser cookie under normal Bearer precedence.
	hashes := []string{}
	if cookie, err := r.Cookie(a.sessionCookie()); err == nil && len(cookie.Value) == 64 {
		hashes = append(hashes, store.HashToken(cookie.Value))
	}
	if hash, err := a.managementSessionHash(r); err == nil && (len(hashes) == 0 || hashes[0] != hash) {
		hashes = append(hashes, hash)
	}
	if len(hashes) > 0 {
		noteCredential(w, auth.SessionRef(hashes[0]), false)
	} else {
		MarkAuditUnchanged(r.Context())
	}
	for _, hash := range hashes {
		if a.d.Store == nil {
			break
		}
		if err := a.d.Store.DeleteManagementSession(a.signInAudit(r, &store.User{}, auth.AuditSignOut), hash); err != nil {
			// An earlier credential may already be revoked: not a 503
			// (ADR 0147 decision 2).
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
	}
	http.SetCookie(w, &http.Cookie{Name: a.sessionCookie(), Value: "", Path: "/", HttpOnly: true, MaxAge: -1, SameSite: http.SameSiteLaxMode, Secure: a.managementCookieSecure(r)})
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]string{"status": "logged_out"})
}
