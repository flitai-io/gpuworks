package api

import (
	"context"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
)

// AppPlacementService answers where an instance of an app can go, by the
// rules its creation applies. The apps service implements it beside
// AppsService; a server whose apps do not is answered 503.
type AppPlacementService interface {
	Placement(ctx context.Context, app string, storageID uint) (dto.AppPlacement, error)
}

// appPlacement is the create dialog's dictionary of an app:
// ?storage_id= names the storage the nodes are weighed with.
func (a *apiHandlers) appPlacement(w http.ResponseWriter, r *http.Request) {
	if !a.appsReady(w) {
		return
	}
	svc, ok := a.d.Apps.(AppPlacementService)
	if !ok {
		writeProductError(w, http.StatusServiceUnavailable, ErrorAppsNotConfigured, "app placement is not available on this server", nil)
		return
	}
	var storageID uint
	if raw := r.URL.Query().Get("storage_id"); raw != "" {
		n, err := strconv.ParseUint(raw, 10, 32)
		if err != nil {
			writeFieldInvalid(w, "storage_id", "must be a storage ID")
			return
		}
		storageID = uint(n)
	}
	out, err := svc.Placement(r.Context(), chi.URLParam(r, "name"), storageID)
	if err != nil {
		writeAppErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}
