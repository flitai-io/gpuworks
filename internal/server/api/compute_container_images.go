package api

import (
	"net/http"
	"slices"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// The images saved from compute containers are rows of the platform's image
// catalog, but a user's own: whoever does not manage the catalog reads only
// theirs there, an administrator of the tenant the tenant's.

// readableImages are the images the caller may read.
func (a *apiHandlers) readableImages(r *http.Request, images []store.Image) ([]store.Image, error) {
	claims, _ := a.claimsFromRequest(r)
	saved := func(i store.Image) bool { return proto.IsComputeContainerImage(i.ImageRef) }
	if claims.May(auth.ActionImagesManage) || !slices.ContainsFunc(images, saved) {
		return images, nil
	}
	list, err := a.d.Store.InTenant(requestTenant(r)).SavedImages()
	if err != nil {
		return nil, err
	}
	own := map[uint]bool{}
	for _, i := range list {
		own[i.ImageID] = i.UserID == claims.UserID || claims.May(auth.ActionComputeContainersManageAll)
	}
	return slices.DeleteFunc(images, func(i store.Image) bool { return saved(i) && !own[i.ID] }), nil
}

// readsSeries reports whether the caller may read a series as a whole.
func (a *apiHandlers) readsSeries(r *http.Request, series *store.ImageSeries) bool {
	claims, _ := a.claimsFromRequest(r)
	return series.Purpose != store.ImagePurposeComputeContainer || claims.May(auth.ActionImagesManage)
}
