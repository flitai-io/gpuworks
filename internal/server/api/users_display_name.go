package api

import (
	"errors"
	"net/http"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// Display names (ADR 0135). An administrator names any account of the tenant
// (users.manage); identity connectors write display names on account creation
// and directory sync. The name is not unique and never used to find an account.

// displayNameRequest decodes the body of a display-name write and answers the
// value, or writes 400 DISPLAY_NAME_INVALID when display_name is missing.
func displayNameRequest(w http.ResponseWriter, r *http.Request) (string, bool) {
	var req dto.DisplayNameRequest
	if !decodeJSONBody(w, r, &req) {
		return "", false
	}
	if req.DisplayName == nil {
		writeDisplayNameInvalid(w)
		return "", false
	}
	return *req.DisplayName, true
}

func writeDisplayNameInvalid(w http.ResponseWriter) {
	writeProductError(w, http.StatusBadRequest, ErrorDisplayNameInvalid,
		"display_name is required: text of at most 128 characters without control characters, \"\" to clear it",
		map[string]any{"max": store.MaxDisplayName})
}

// setUserDisplayName sets an account's display name: {display_name}.
func (a *apiHandlers) setUserDisplayName(w http.ResponseWriter, r *http.Request) {
	id, ok := a.userIDFromPath(w, r)
	if !ok {
		return
	}
	tenant, ok := a.accountTenant(w, r, auth.ActionUsersManage)
	if !ok {
		return
	}
	value, ok := displayNameRequest(w, r)
	if !ok {
		return
	}
	u, err := tenant.SetUserDisplayName(a.audit(r), id, value)
	if errors.Is(err, store.ErrDisplayNameInvalid) {
		writeDisplayNameInvalid(w)
		return
	}
	if writeAccountWriteError(w, id, err) {
		return
	}
	a.logAccountChange(r, tenant, "display_name", id, "")
	writeUser(w, tenant, u)
}

// meOf is the caller's own account as /auth/me answers it. session says the
// caller holds a login session, not a platform token: second factors are read
// only for a session.
func (a *apiHandlers) meOf(r *http.Request, claims auth.Claims, session bool) (dto.Me, error) {
	methods := []string{}
	if session {
		have, err := a.callerTenant(r).MFAMethods(claims.UserID)
		if err != nil {
			return dto.Me{}, err
		}
		methods = mfaMethodNames(have)
	}
	tenant, err := a.d.Store.TenantByID(r.Context(), claimsTenant(claims))
	if err != nil {
		return dto.Me{}, err
	}
	return dto.Me{ID: claims.UserID, Username: claims.Username, DisplayName: claims.DisplayName, Role: claims.Role,
		TemplateMarketLocal:  hasLocalCatalog(a.d.Outside.Marketplace),
		TemplateMarketOnline: a.d.Outside.Marketplace != nil && a.d.Outside.Marketplace.OnlineEnabled(),
		LocalAdmin:           claims.LocalAdmin, PasswordPolicy: passwordPolicy(), MFAMethods: methods,
		Tenant: dto.MeTenant{ID: uint64(tenant.ID), Slug: tenant.Slug, Name: tenant.Name, SignInPath: tenantSignInPath(tenant)}}, nil
}
