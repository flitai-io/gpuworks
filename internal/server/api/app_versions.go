package api

import (
	"context"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
)

// App versions, available apps and repositories (docs/how-to/run-apps.md
// "Versions" and "Available apps and repositories"). Package apps does the
// work; the official repository's "check for updates" reads its bundle from
// the distribution channel here, as the catalogs do.

// AppVersionsService is the part of apps behind these routes.
type AppVersionsService interface {
	Versions(ctx context.Context, name string) ([]dto.AppVersionEntry, error)
	Rollback(ctx context.Context, name string, req dto.AppRollbackRequest) (dto.AppImportResult, []dto.AppProblem, error)
	Install(ctx context.Context, req dto.AppInstallRequest) (dto.AppImportResult, []dto.AppProblem, error)
	Available(ctx context.Context) (dto.AppAvailableList, error)
	Repositories(ctx context.Context) ([]dto.AppRepository, error)
	AddRepository(ctx context.Context, req dto.AppRepositoryCreateRequest) (dto.AppRepository, error)
	DeleteRepository(ctx context.Context, name string) error
	RefreshRepository(ctx context.Context, name string) (dto.AppRepository, error)
	ApplyRepositoryBundle(ctx context.Context, name string, raw []byte) (dto.AppRepository, error)
}

// officialAppRepository is the official repository's name.
const officialAppRepository = "official"

// maxAppBundleBodyBytes bounds an uploaded app index bundle's request: a
// 64 MiB bundle, base64-encoded, in its JSON envelope; the bundle's own
// limits bound what it unpacks to.
const maxAppBundleBodyBytes = 64<<20*4/3 + 4096

func (a *apiHandlers) actorName(r *http.Request) string {
	claims, _ := a.claimsFromRequest(r)
	return claims.Username
}

// listAppVersions: GET /api/v1/app-catalog/{name}/versions.
func (a *apiHandlers) listAppVersions(w http.ResponseWriter, r *http.Request) {
	if !a.appsReady(w) {
		return
	}
	items, err := a.d.Apps.Versions(r.Context(), chi.URLParam(r, "name"))
	if err != nil {
		writeAppErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, dto.NewList(items))
}

// rollbackApp: POST /api/v1/app-catalog/{name}/rollback {id|version,
// force?, instance?, grants?}; answers as an import does.
func (a *apiHandlers) rollbackApp(w http.ResponseWriter, r *http.Request) {
	if !a.appsReady(w) {
		return
	}
	var req dto.AppRollbackRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	if req.ID == 0 && strings.TrimSpace(req.Version) == "" {
		writeFieldInvalid(w, "version", "is required (or id)")
		return
	}
	req.Actor = a.actorName(r)
	result, problems, err := a.d.Apps.Rollback(r.Context(), chi.URLParam(r, "name"), req)
	writeImportOutcome(w, result, problems, err)
}

// installApp: POST /api/v1/app-catalog/install {repository, app, version,
// grants, force?, instance?}; answers as an import does.
func (a *apiHandlers) installApp(w http.ResponseWriter, r *http.Request) {
	if !a.appsReady(w) {
		return
	}
	var req dto.AppInstallRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	switch {
	case strings.TrimSpace(req.Repository) == "":
		writeFieldInvalid(w, "repository", "is required")
		return
	case strings.TrimSpace(req.App) == "":
		writeFieldInvalid(w, "app", "is required")
		return
	case req.Grants == nil:
		writeFieldInvalid(w, "grants", "is required")
		return
	}
	req.Actor = a.actorName(r)
	result, problems, err := a.d.Apps.Install(r.Context(), req)
	writeImportOutcome(w, result, problems, err)
}

// listAvailableApps: GET /api/v1/app-catalog/available.
func (a *apiHandlers) listAvailableApps(w http.ResponseWriter, r *http.Request) {
	if !a.appsReady(w) {
		return
	}
	out, err := a.d.Apps.Available(r.Context())
	if err != nil {
		writeAppErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// listAppRepositories: GET /api/v1/app-repositories.
func (a *apiHandlers) listAppRepositories(w http.ResponseWriter, r *http.Request) {
	if !a.appsReady(w) {
		return
	}
	items, err := a.d.Apps.Repositories(r.Context())
	if err != nil {
		writeAppErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, dto.NewList(items))
}

// addAppRepository: POST /api/v1/app-repositories {name, url}; 201 with
// the repository after its first read (a failed read is on the
// repository's error, not the response's).
func (a *apiHandlers) addAppRepository(w http.ResponseWriter, r *http.Request) {
	if !a.appsReady(w) {
		return
	}
	var req dto.AppRepositoryCreateRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), updatesTimeout)
	defer cancel()
	repo, err := a.d.Apps.AddRepository(ctx, req)
	if err != nil {
		writeAppErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, repo)
}

// deleteAppRepository: DELETE /api/v1/app-repositories/{name}; 204.
func (a *apiHandlers) deleteAppRepository(w http.ResponseWriter, r *http.Request) {
	if !a.appsReady(w) {
		return
	}
	if err := a.d.Apps.DeleteRepository(r.Context(), chi.URLParam(r, "name")); err != nil {
		writeAppErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// refreshAppRepository: POST /api/v1/app-repositories/{name}/refresh. The
// official repository is read from the distribution channel ("check for
// updates", the bundle its index names as app_index); an added one from
// its URL. Nothing is installed or upgraded.
func (a *apiHandlers) refreshAppRepository(w http.ResponseWriter, r *http.Request) {
	if !a.appsReady(w) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), updatesTimeout)
	defer cancel()
	name := chi.URLParam(r, "name")
	if name != officialAppRepository {
		repo, err := a.d.Apps.RefreshRepository(ctx, name)
		if err != nil {
			writeAppErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, repo)
		return
	}
	fetched, ok := a.channelIndex(ctx, w)
	if !ok {
		return
	}
	if fetched.Index.AppIndex == nil {
		writeNotPublished(w, "app_index")
		return
	}
	raw, ok := a.channelFile(ctx, w, fetched, fetched.Index.AppIndex.File)
	if !ok {
		return
	}
	a.applyAppBundle(w, r.Context(), raw)
}

// uploadAppRepositoryBundle: POST /api/v1/app-repositories/official/upload
// {bundle}: a bundle (tar or tar.gz of index.json and its files),
// base64-encoded, taken as the official repository's index for a site that
// cannot reach the channel. The body is read as JSON by the request body
// rules, like every management write.
func (a *apiHandlers) uploadAppRepositoryBundle(w http.ResponseWriter, r *http.Request) {
	if !a.appsReady(w) {
		return
	}
	var req dto.AppBundleUploadRequest
	if !decodeJSONBodyAs(w, r, &req, jsonBody{Limit: maxAppBundleBodyBytes}) {
		return
	}
	if len(req.Bundle) == 0 {
		writeFieldInvalid(w, "bundle", "is required: an app index bundle, base64-encoded")
		return
	}
	a.applyAppBundle(w, r.Context(), req.Bundle)
}

func (a *apiHandlers) applyAppBundle(w http.ResponseWriter, ctx context.Context, raw []byte) {
	repo, err := a.d.Apps.ApplyRepositoryBundle(ctx, officialAppRepository, raw)
	if err != nil {
		writeAppErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, repo)
}

// appVersionRoutes registers the routes of versions and repositories,
// administrators only (appRoutes' group).
func (a *apiHandlers) appVersionRoutes(r chi.Router) {
	r.Get("/app-catalog/available", a.listAvailableApps)
	r.Post("/app-catalog/install", a.installApp)
	r.Get("/app-catalog/{name}/versions", a.listAppVersions)
	r.Post("/app-catalog/{name}/rollback", a.rollbackApp)
	r.Get("/app-repositories", a.listAppRepositories)
	r.Post("/app-repositories", a.addAppRepository)
	r.Delete("/app-repositories/{name}", a.deleteAppRepository)
	r.Post("/app-repositories/{name}/refresh", a.refreshAppRepository)
	r.Post("/app-repositories/official/upload", a.uploadAppRepositoryBundle)
}
