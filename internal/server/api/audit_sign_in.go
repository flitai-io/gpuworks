package api

import (
	"errors"
	"net/http"

	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// The audit events of signing in and out (ADR 0104 decision 4). These routes
// are not behind managementAuth, so no middleware records their refusals: the
// handlers do, after the answer is written, and only for an account that
// exists. An unknown username leaves nothing, since people type passwords into
// that field, and neither does a tenant or a ticket nobody knows.

// signInAudit is audit for a request that signs u in or out. Nobody is signed
// in yet, so the actor is the account itself: of a refusal it says that
// somebody at this address tried to sign in as it. The store adds the
// reference of the session.
func (a *apiHandlers) signInAudit(r *http.Request, u *store.User, action string) store.Audit {
	id := identity{claims: auth.Claims{UserID: u.ID, Username: u.Username, TenantID: uint(u.TenantID)}}
	by := auditOf(r, id, a.requestOrigin(r), action)
	by.CredentialRef = ""
	return by
}

// recordSignIn records that the sign-in of u was refused or failed with code.
func (a *apiHandlers) recordSignIn(r *http.Request, action string, u *store.User, result, code string) {
	if !a.d.Store.KeepsAudit() {
		return
	}
	a.d.Store.RecordRefusal(a.signInAudit(r, u, action), store.UserAuditObject(u), result, code, store.RefusalOfAccount(u.TenantID, u.ID))
}

func (a *apiHandlers) auditRefusedSignIn(r *http.Request, action string, u *store.User, code string) {
	a.recordSignIn(r, action, u, store.AuditResultRefused, code)
}

// auditRefusedAccount records a sign-in the store refused with err, when err
// knows the account.
func (a *apiHandlers) auditRefusedAccount(r *http.Request, action string, err error) {
	var refused *store.RefusedAccount
	if errors.As(err, &refused) {
		u := &store.User{TenantID: refused.Tenant, ID: refused.ID, Username: refused.Username}
		a.auditRefusedSignIn(r, action, u, accountRefusalCode(err))
	}
}

// accountRefusalCode is the code a refused sign-in is answered with: that of
// the account's state, or of a wrong password.
func accountRefusalCode(err error) string {
	if pe, ok := store.AccountRefusalError(err); ok {
		return pe.Code()
	}
	return ErrorInvalidCredentials
}

// auditThrottledSignIn records a password sign-in that was refused before its
// account was read. tenant is zero for a slug no tenant has; it is looked up
// all the same, so that the time of the answer tells neither the tenant nor
// the name (store.TenantStore.ThrottledAccount).
func (a *apiHandlers) auditThrottledSignIn(r *http.Request, tenant store.TenantID, username string) {
	if u := a.d.Store.InTenant(tenant).ThrottledAccount(r.Context(), username, clientGroup(a.loginClientIP(r))); u != nil {
		a.auditRefusedSignIn(r, auth.AuditSignIn, u, ErrorLoginThrottled)
	}
}
