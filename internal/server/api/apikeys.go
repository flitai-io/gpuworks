package api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// apiKeyScopeRequest is the scope part of creating or editing a key.
// AllDeployments left out means "every deployment" exactly when no
// deployment is named, so a client that predates scopes keeps working.
type apiKeyScopeRequest struct {
	AllDeployments *bool  `json:"all_deployments"`
	DeploymentIDs  []uint `json:"deployment_ids"`
}

// scope validates the request's shape; whether the deployments exist is the
// store's to check, in the same transaction as the write.
func (req apiKeyScopeRequest) scope(w http.ResponseWriter) (store.APIKeyScope, bool) {
	all := len(req.DeploymentIDs) == 0
	if req.AllDeployments != nil {
		all = *req.AllDeployments
	}
	if all == (len(req.DeploymentIDs) > 0) {
		writeProductError(w, http.StatusBadRequest, ErrorAPIKeyScopeInvalid,
			"name deployment_ids for a key limited to some deployments, or none with all_deployments", nil)
		return store.APIKeyScope{}, false
	}
	for _, id := range req.DeploymentIDs {
		if id == 0 {
			writeProductError(w, http.StatusBadRequest, ErrorAPIKeyScopeInvalid, "deployment IDs must be positive", nil)
			return store.APIKeyScope{}, false
		}
	}
	return store.APIKeyScope{Restricted: !all, DeploymentIDs: req.DeploymentIDs}, true
}

// writeAPIKeyError maps errors from key management, including deployment grants.
func writeAPIKeyError(w http.ResponseWriter, err error) {
	var unknown *store.UnknownDeploymentsError
	switch {
	case errors.As(err, &unknown):
		writeProductError(w, http.StatusBadRequest, ErrorAPIKeyDeploymentUnknown, err.Error(), map[string]any{"ids": unknown.IDs})
	case errors.Is(err, store.ErrAPIKeyScopeEmpty):
		writeProductError(w, http.StatusBadRequest, ErrorAPIKeyScopeInvalid, err.Error(), nil)
	case errors.Is(err, store.ErrAPIKeyStateChanged):
		writeProductError(w, http.StatusConflict, ErrorAPIKeyStateChanged, err.Error(), nil)
	case errors.Is(err, store.ErrNotFound):
		writeProductError(w, http.StatusNotFound, ErrorAPIKeyNotFound, "no live API key has this prefix", nil)
	default:
		writeErr(w, http.StatusInternalServerError, err)
	}
}

func (a *apiHandlers) listAPIKeys(w http.ResponseWriter, r *http.Request) {
	claims, _ := a.claimsFromRequest(r)
	var keys []store.APIKey
	var err error
	if claims.May(auth.ActionAPIKeysManageAll) {
		keys, err = a.inTenant(r).ListAPIKeys()
	} else {
		keys, err = a.inTenant(r).UserAPIKeys(claims.UserID)
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	out, err := a.apiKeyDTOs(r, keys)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, dto.NewList(out))
}

// apiKeyDTOs projects the same metadata and permissions for lists and writes.
func (a *apiHandlers) apiKeyDTOs(r *http.Request, keys []store.APIKey) ([]dto.APIKey, error) {
	claims, _ := a.claimsFromRequest(r)
	manage := canRequest(r, auth.ActionAPIKeysManage)
	manageAll := claims.May(auth.ActionAPIKeysManageAll)
	var keyIDs []uint
	if len(keys) == 1 {
		keyIDs = []uint{keys[0].ID}
	}
	grants, err := a.inTenant(r).APIKeyGrants(keyIDs...)
	if err != nil {
		return nil, err
	}
	var names map[uint]string
	out := make([]dto.APIKey, 0, len(keys))
	for _, k := range keys {
		if names == nil && (k.PriorityClassID != nil || k.PriorityCeilingClassID != nil) {
			classes, err := a.d.Store.PriorityClasses()
			if err != nil {
				return nil, err
			}
			names = make(map[uint]string, len(classes))
			for _, c := range classes {
				names[c.ID] = c.Name
			}
		}
		deployments := make([]dto.APIKeyDeployment, 0, len(grants[k.ID]))
		for _, g := range grants[k.ID] {
			deployments = append(deployments, dto.APIKeyDeployment{ID: g.DeploymentID, Name: g.Name, ServedName: g.ServedName})
		}
		out = append(out, dto.APIKey{
			ID:        k.ID,
			UserID:    k.UserID,
			CanRotate: manage && k.CanRotate(claims.UserID),
			CanEnable: manage && k.CanEnable(claims.UserID, manageAll),
			Name:      k.Name, Prefix: k.Prefix, LastUsed: utcTimePtr(k.LastUsed), Created: utcTime(k.CreatedAt), Revoked: utcTimePtr(k.RevokedAt),
			AllDeployments: !k.Restricted, Deployments: deployments, Priority: apiKeyPriorityDTO(k, names),
			SecretVersion: k.SecretVersion,
		})
	}
	return out, nil
}

func (a *apiHandlers) createAPIKey(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
		apiKeyScopeRequest
		// Priority binds the new key's requests to a class; only an
		// administrator may state it.
		Priority *dto.APIKeyPriority `json:"priority"`
	}
	if !decodeJSONBody(w, r, &req) {
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if !validateAPIKeyName(w, req.Name) {
		return
	}
	scope, ok := req.scope(w)
	if !ok {
		return
	}
	var binding *store.APIKeyPriority
	if req.Priority != nil {
		if !a.requireAction(w, r, auth.ActionPriorityClassesAssign) {
			return
		}
		parsed, ok := apiKeyPriority(w, *req.Priority)
		if !ok {
			return
		}
		// Refuse an unknown class before the key exists; the store checks
		// again when it binds.
		table, err := a.d.Store.PriorityClassTable()
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		for _, name := range []string{parsed.Class, parsed.Ceiling} {
			if _, known := table.ByName(name); name != "" && !known {
				writeProductError(w, http.StatusBadRequest, messages.ErrorPriorityClassInvalid, "no priority class "+name, map[string]any{"field": "priority", "class": name})
				return
			}
		}
		// A ceiling below the key's own class (the default's when it binds
		// none) is refused before the key exists, as the store refuses it.
		own := table.Default
		if c, ok := table.ByName(parsed.Class); ok {
			own = c
		}
		if c, ok := table.ByName(parsed.Ceiling); ok && store.PriorityPolicyTakesCeiling(parsed.Policy) && c.Value < own.Value {
			writeProductError(w, http.StatusBadRequest, messages.ErrorPriorityClassInvalid, "the ceiling is below the key's class", map[string]any{"field": "priority", "class": parsed.Ceiling})
			return
		}
		binding = &parsed
	}
	claims, _ := a.claimsFromRequest(r)
	full, err := a.inTenant(r).CreateScopedAPIKey(a.audit(r), req.Name, claims.UserID, scope, binding)
	if err != nil {
		if errors.Is(err, store.ErrPriorityClassInvalid) {
			writeAPIKeyPriorityError(w, err)
			return
		}
		writeAPIKeyError(w, err)
		return
	}
	// The full key is returned exactly once.
	writeJSON(w, http.StatusCreated, map[string]string{"name": req.Name, "key": full})
}

// setAPIKeyScope replaces which deployments a live key may call; the
// gateway applies it from the key's next request.
func (a *apiHandlers) setAPIKeyScope(w http.ResponseWriter, r *http.Request) {
	var req apiKeyScopeRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	if req.AllDeployments == nil {
		writeProductError(w, http.StatusBadRequest, ErrorAPIKeyScopeInvalid, "all_deployments is required", nil)
		return
	}
	scope, ok := req.scope(w)
	if !ok {
		return
	}
	prefix := chi.URLParam(r, "prefix")
	if !a.requireAPIKeyOwner(w, r, prefix) {
		return
	}
	if err := a.inTenant(r).SetAPIKeyScope(a.audit(r), prefix, scope); err != nil {
		writeAPIKeyError(w, err)
		return
	}
	a.writeAPIKey(w, r, prefix)
}

func (a *apiHandlers) writeAPIKey(w http.ResponseWriter, r *http.Request, prefix string) {
	k, err := a.inTenant(r).APIKeyByPrefix(prefix)
	if err != nil {
		writeAPIKeyError(w, err)
		return
	}
	claims, _ := a.claimsFromRequest(r)
	if !claims.May(auth.ActionAPIKeysManageAll) && (k.UserID == 0 || k.UserID != claims.UserID) {
		writeAPIKeyError(w, store.ErrNotFound)
		return
	}
	out, err := a.apiKeyDTOs(r, []store.APIKey{k})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, out[0])
}

func (a *apiHandlers) deleteAPIKey(w http.ResponseWriter, r *http.Request) {
	prefix := chi.URLParam(r, "prefix")
	if !a.requireAPIKeyOwner(w, r, prefix) {
		return
	}
	if err := a.inTenant(r).RevokeAPIKey(a.audit(r), prefix); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeProductError(w, http.StatusNotFound, ErrorAPIKeyNotFound, "no API key has this prefix", nil)
			return
		}
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "revoked"})
}

// requireAPIKeyOwner checks management access. Ownership never changes, so
// the following scope/revoke transaction can safely recheck the key's state.
func (a *apiHandlers) requireAPIKeyOwner(w http.ResponseWriter, r *http.Request, prefix string) bool {
	claims, _ := a.claimsFromRequest(r)
	if claims.May(auth.ActionAPIKeysManageAll) {
		return true
	}
	owner, err := a.inTenant(r).APIKeyOwner(prefix)
	if err == nil && (owner == 0 || owner != claims.UserID) {
		err = store.ErrNotFound
	}
	if err != nil {
		writeAPIKeyError(w, err)
		return false
	}
	return true
}
