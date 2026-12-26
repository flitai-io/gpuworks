package api

import (
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"

	"gpuworks.ai/gpuworks/internal/server/provider"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func (a *apiHandlers) deleteProvider(w http.ResponseWriter, r *http.Request) {
	if a.d.Providers == nil {
		writeErr(w, http.StatusServiceUnavailable, unavailable(errNoProviders))
		return
	}
	id := parseUint(chi.URLParam(r, "id"))
	if err := a.d.Providers.PreDeleteCheck(r.Context(), id); err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, provider.ErrProviderInUse) {
			status = http.StatusConflict
		}
		writeErr(w, status, err)
		return
	}
	if err := a.d.Store.DeleteProviderAudited(r.Context(), a.audit(r), id); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	a.d.Providers.ForgetAccount(id)
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

// appendProviderAudit records an after-effect audit event for a remote cloud
// operation on provider id without revealing credentials or vendor payloads.
func (a *apiHandlers) appendProviderAudit(r *http.Request, id uint) {
	if a.d.Store == nil {
		return
	}
	var obj store.AuditObject
	if p, err := a.d.Store.GetProvider(id); err == nil {
		obj = store.ProviderAuditObject(p)
	}
	_ = a.d.Store.AppendAudit(r.Context(), a.audit(r), obj, store.AuditResultOK, "")
}
