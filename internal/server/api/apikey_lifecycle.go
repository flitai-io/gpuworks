package api

import (
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/auth"
)

func validateAPIKeyName(w http.ResponseWriter, name string) bool {
	if name == "" {
		writeProductError(w, http.StatusBadRequest, ErrorAPIKeyNameRequired, "API key name is required", nil)
		return false
	}
	return validateName(w, name)
}

func (a *apiHandlers) renameAPIKey(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	if !decodeJSONBody(w, r, &req) {
		return
	}
	name := strings.TrimSpace(req.Name)
	prefix := chi.URLParam(r, "prefix")
	if !validateAPIKeyName(w, name) || !a.requireAPIKeyOwner(w, r, prefix) {
		return
	}
	if err := a.inTenant(r).RenameAPIKey(a.audit(r), prefix, name); err != nil {
		writeAPIKeyError(w, err)
		return
	}
	a.writeAPIKey(w, r, prefix)
}

func (a *apiHandlers) enableAPIKey(w http.ResponseWriter, r *http.Request) {
	var req struct {
		RevokedAt *time.Time `json:"revoked_at"`
	}
	if !decodeJSONBody(w, r, &req) {
		return
	}
	if req.RevokedAt == nil {
		writeProductError(w, http.StatusBadRequest, ErrorAPIKeyRevocationRequired, "revoked_at is required", nil)
		return
	}
	prefix := chi.URLParam(r, "prefix")
	claims, _ := a.claimsFromRequest(r)
	if err := a.inTenant(r).EnableAPIKey(a.audit(r), prefix, *req.RevokedAt, claims.May(auth.ActionAPIKeysManageAll)); err != nil {
		writeAPIKeyError(w, err)
		return
	}
	a.writeAPIKey(w, r, prefix)
}

func (a *apiHandlers) rotateAPIKey(w http.ResponseWriter, r *http.Request) {
	if !decodeJSONBodyAs(w, r, &struct{}{}, jsonBody{Optional: true}) {
		return
	}
	id, full, err := a.inTenant(r).RotateAPIKey(a.audit(r), chi.URLParam(r, "prefix"))
	if err != nil {
		writeAPIKeyError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, dto.RotatedAPIKey{ID: id, Prefix: auth.PrefixOf(full), Key: full})
}
