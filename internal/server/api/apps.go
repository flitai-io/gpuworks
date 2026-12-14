package api

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/go-chi/chi/v5"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// Apps (docs/how-to/run-apps.md): the installed apps and their instances.
// Every route is for administrators; package apps does the work, and this
// file only decodes, calls and maps the product errors to statuses.

// AppsService is apps as the management API sees it, in DTOs. Errors are
// product errors (messages.ErrorApp*).
type AppsService interface {
	// The parts each route group calls, declared beside their routes; one
	// interface so that every method is classified on its own toward the
	// agent sessions (deps_sessions.go), never the service as a whole.
	AppJobRunCounter
	AppJobRunLister
	AppPlacementService
	AppInstanceLogsService
	AppJobsService
	AppWorkspacesService
	Catalog(ctx context.Context) ([]dto.AppCatalogEntry, error)
	// Import installs or replaces an app; a file with problems installs
	// nothing and returns them.
	Import(ctx context.Context, req dto.AppImportRequest) (dto.AppImportResult, []dto.AppProblem, error)
	// Preview says what importing a file, or installing a version a
	// repository offers, would do, changing nothing.
	Preview(ctx context.Context, req dto.AppImportPreviewRequest) (dto.AppImportPreview, error)
	// SetGrants changes an installed imported app's grants: the import of
	// its stored file with these grants, through the import's checks.
	SetGrants(ctx context.Context, name string, grants []string, mounts *[]dto.AppStorageMountGrant) (dto.AppImportResult, []dto.AppProblem, error)
	DeleteApp(ctx context.Context, name string) error

	List(ctx context.Context) ([]dto.AppInstance, error)
	Get(ctx context.Context, id string) (dto.AppInstanceDetail, error)
	Create(ctx context.Context, req dto.AppInstanceCreateRequest, userID uint) (dto.AppInstance, error)
	Start(ctx context.Context, id string) error
	Stop(ctx context.Context, id string) error
	Restart(ctx context.Context, id string) error
	Delete(ctx context.Context, id string) error
	RevealKey(ctx context.Context, id string) (string, error)
	ResetKey(ctx context.Context, id string, userID uint) error

	// Ticket signs the one-time URL opening an instance in entry mode port
	// from the console at consoleOrigin, for the session sessionHash of
	// user userID.
	Ticket(ctx context.Context, id, consoleOrigin, sessionHash string, userID uint) (dto.AppTicket, error)
	// ServeAppPath serves a request below /app/<name>/ for user, an
	// authenticated administrator.
	ServeAppPath(w http.ResponseWriter, r *http.Request, user auth.Claims)
	// ServeAppCall forwards /api/v1/apps<rest> (rest escaped) to the API an
	// instance declares, for user, an authenticated administrator
	// (app_calls.go).
	ServeAppCall(w http.ResponseWriter, r *http.Request, user auth.Claims, rest string)
	// ServeAppDirectory answers /api/v1/apps for user, an authenticated
	// administrator: what may be called, from the store (app_calls.go).
	ServeAppDirectory(w http.ResponseWriter, r *http.Request, user auth.Claims)
	// OpenPage resolves where the console opens page key ("" for the
	// default view) of the instance named name with params; parameters
	// that do not fit are returned as problems beside the error.
	OpenPage(ctx context.Context, name, key string, params map[string]string) (dto.AppPageOpen, []dto.AppProblem, error)

	AppVersionsService
}

// appErrorStatus is the HTTP status of each app product error; any other
// is a conflict with the platform's state.
var appErrorStatus = map[string]int{
	messages.ErrorAppInstanceNotFound:    http.StatusNotFound,
	messages.ErrorAppNotInstalled:        http.StatusNotFound,
	messages.ErrorAppFileInvalid:         http.StatusUnprocessableEntity,
	messages.ErrorAppInstanceNameInvalid: http.StatusBadRequest,
	messages.ErrorAppStorageUnavailable:  http.StatusBadRequest,
	messages.ErrorAppEntryBusy:           http.StatusServiceUnavailable,
	messages.ErrorAppInstanceNameUnknown: http.StatusNotFound,
	messages.ErrorAppPageNotFound:        http.StatusNotFound,
	messages.ErrorAppPageParamsInvalid:   http.StatusUnprocessableEntity,
	messages.ErrorAppGrantInvalid:        http.StatusBadRequest,
	messages.ErrorAppStorageGrantInvalid: http.StatusBadRequest,
	messages.ErrorAppGrantMissing:        http.StatusForbidden,
	messages.ErrorNotFound:               http.StatusNotFound,
	// Versions, indexes and repositories (app_versions.go); an index that
	// does not verify (APP_INDEX_*) is a conflict unless listed.
	messages.ErrorAppVersionNotKept:        http.StatusNotFound,
	messages.ErrorAppRepositoryNotFound:    http.StatusNotFound,
	messages.ErrorAppIndexVersionNotFound:  http.StatusNotFound,
	messages.ErrorAppRepositoryInvalid:     http.StatusBadRequest,
	messages.ErrorAppRepositoryUnreachable: http.StatusBadGateway,
	messages.ErrorAppIndexBundle:           http.StatusBadRequest,
	messages.ErrorAppIndexPath:             http.StatusBadRequest,
	messages.ErrorAppIndexLimit:            http.StatusRequestEntityTooLarge,
}

// appsReady answers 503 when no apps service is wired.
func (a *apiHandlers) appsReady(w http.ResponseWriter) bool {
	if a.d.Apps == nil {
		writeProductError(w, http.StatusServiceUnavailable, ErrorAppsNotConfigured, "apps are not available on this server", nil)
		return false
	}
	return true
}

// storageMountsRefused is a refusal of storage mount grants
// (APP_STORAGE_GRANT_INVALID): the response lists every field at fault
// under "problems", each with its row, field and reason.
type storageMountsRefused interface {
	StorageMountProblems() []dto.ProductMessage
}

func writeAppErr(w http.ResponseWriter, err error) {
	var refused storageMountsRefused
	if errors.As(err, &refused) {
		writeErrWith(w, http.StatusBadRequest, err, map[string]any{"problems": refused.StorageMountProblems()})
		return
	}
	var product *messages.ProductError
	if errors.As(err, &product) && strings.HasPrefix(product.Code(), "APP_") {
		status, ok := appErrorStatus[product.Code()]
		if !ok {
			status = http.StatusConflict
		}
		writeErr(w, status, err)
		return
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		writeErr(w, http.StatusServiceUnavailable, err)
		return
	}
	writeErr(w, http.StatusInternalServerError, err)
}

func (a *apiHandlers) listApps(w http.ResponseWriter, r *http.Request) {
	if !a.appsReady(w) {
		return
	}
	items, err := a.d.Apps.Catalog(r.Context())
	if err != nil {
		writeAppErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, dto.NewList(items))
}

// appImportLimit bounds an imported compose file with its JSON envelope.
const appImportLimit = 256 << 10

// instancesLacking is an import refused because existing instances lack
// what the new content needs and the platform cannot supply
// (APP_INSTANCES_LACK_STORAGE): the response lists them.
type instancesLacking interface {
	LackingInstances() []dto.AppInstanceLack
}

// grantsLacking is an import refused because the request did not grant
// risky capabilities the file declares (APP_GRANTS_MISSING): the response
// lists them.
type grantsLacking interface {
	MissingGrants() []string
}

// importApp installs an app from its compose file. A file with problems is
// answered 422 APP_FILE_INVALID with every problem under "problems"; content
// existing instances cannot run is 409 with each under "instances"; risky
// capabilities the request did not grant are 409 with each under
// "missing".
func (a *apiHandlers) importApp(w http.ResponseWriter, r *http.Request) {
	if !a.appsReady(w) {
		return
	}
	var req dto.AppImportRequest
	if !decodeJSONBodyAs(w, r, &req, jsonBody{Limit: appImportLimit}) {
		return
	}
	if strings.TrimSpace(req.Compose) == "" {
		writeFieldInvalid(w, "compose", "is required")
		return
	}
	result, problems, err := a.d.Apps.Import(r.Context(), req)
	writeImportOutcome(w, result, problems, err)
}

// writeImportOutcome answers an import (or a change of grants, which is
// the import of the stored file): the refusals that list what they are
// about beside the error, the file's problems, or the app installed.
func writeImportOutcome(w http.ResponseWriter, result dto.AppImportResult, problems []dto.AppProblem, err error) {
	var lacking instancesLacking
	if errors.As(err, &lacking) {
		writeErrWith(w, http.StatusConflict, err, map[string]any{"instances": lacking.LackingInstances()})
		return
	}
	var ungranted grantsLacking
	if errors.As(err, &ungranted) {
		writeErrWith(w, http.StatusConflict, err, map[string]any{"missing": ungranted.MissingGrants()})
		return
	}
	if err != nil {
		writeAppErr(w, err)
		return
	}
	if len(problems) > 0 {
		writeErrWith(w, http.StatusUnprocessableEntity,
			productError(messages.ErrorAppFileInvalid, "the app file has problems", map[string]any{"count": len(problems)}),
			map[string]any{"problems": problems})
		return
	}
	status := http.StatusOK
	if result.Created {
		status = http.StatusCreated
	}
	writeJSON(w, status, result)
}

// setAppGrants changes what an installed app is granted without uploading
// its file again: PUT /api/v1/app-catalog/{name}/grants with {grants,
// storage_mounts?}. It answers as an import of the stored file does. A
// built-in app keeps the risky capabilities it holds (grants naming
// anything else is 409 APP_BUILTIN_GRANTS_FIXED); its storage mounts
// change as an imported app's do. Every part is checked before anything is
// written. An app not installed is 404 APP_NOT_INSTALLED.
func (a *apiHandlers) setAppGrants(w http.ResponseWriter, r *http.Request) {
	if !a.appsReady(w) {
		return
	}
	var req dto.AppGrantsRequest
	if !decodeJSONBodyAs(w, r, &req, jsonBody{}) {
		return
	}
	if req.Grants == nil {
		writeFieldInvalid(w, "grants", "is required")
		return
	}
	result, problems, err := a.d.Apps.SetGrants(r.Context(), chi.URLParam(r, "name"), req.Grants, req.StorageMounts)
	writeImportOutcome(w, result, problems, err)
}

// previewAppImport says what importing a compose file would do: its
// problems, the capabilities it declares with their grants, and the changes
// to the installed app and its instances. It changes nothing; a file with
// problems is answered 200 with valid false.
func (a *apiHandlers) previewAppImport(w http.ResponseWriter, r *http.Request) {
	if !a.appsReady(w) {
		return
	}
	var req dto.AppImportPreviewRequest
	if !decodeJSONBodyAs(w, r, &req, jsonBody{Limit: appImportLimit}) {
		return
	}
	if strings.TrimSpace(req.Compose) == "" && strings.TrimSpace(req.Repository) == "" {
		writeFieldInvalid(w, "compose", "is required (or repository and app)")
		return
	}
	if strings.TrimSpace(req.Repository) != "" && strings.TrimSpace(req.App) == "" {
		writeFieldInvalid(w, "app", "is required with repository")
		return
	}
	preview, err := a.d.Apps.Preview(r.Context(), req)
	if err != nil {
		writeAppErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, preview)
}

func (a *apiHandlers) deleteApp(w http.ResponseWriter, r *http.Request) {
	if !a.appsReady(w) {
		return
	}
	if err := a.d.Apps.DeleteApp(r.Context(), chi.URLParam(r, "name")); err != nil {
		writeAppErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *apiHandlers) listAppInstances(w http.ResponseWriter, r *http.Request) {
	if !a.appsReady(w) {
		return
	}
	items, err := a.d.Apps.List(r.Context())
	if err != nil {
		writeAppErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, dto.NewList(items))
}

func (a *apiHandlers) createAppInstance(w http.ResponseWriter, r *http.Request) {
	if !a.appsReady(w) {
		return
	}
	var req dto.AppInstanceCreateRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.App) == "" {
		writeFieldInvalid(w, "app", "is required")
		return
	}
	claims, _ := a.claimsFromRequest(r)
	created, err := a.d.Apps.Create(r.Context(), req, claims.UserID)
	if err != nil {
		writeAppErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, created)
}

func (a *apiHandlers) getAppInstance(w http.ResponseWriter, r *http.Request) {
	if !a.appsReady(w) {
		return
	}
	detail, err := a.d.Apps.Get(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeAppErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

// appAction runs a lifecycle action and answers 204.
func (a *apiHandlers) appAction(action func(context.Context, string) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !a.appsReady(w) {
			return
		}
		if err := action(r.Context(), chi.URLParam(r, "id")); err != nil {
			writeAppErr(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

func (a *apiHandlers) revealAppKey(w http.ResponseWriter, r *http.Request) {
	if !a.appsReady(w) {
		return
	}
	key, err := a.d.Apps.RevealKey(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeAppErr(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, dto.AppGatewayKey{Key: key})
}

func (a *apiHandlers) resetAppKey(w http.ResponseWriter, r *http.Request) {
	if !a.appsReady(w) {
		return
	}
	claims, _ := a.claimsFromRequest(r)
	if err := a.d.Apps.ResetKey(r.Context(), chi.URLParam(r, "id"), claims.UserID); err != nil {
		writeAppErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// appTicket signs the URL the console opens an instance in entry mode port
// with. The ticket is bound to the login session that asked for it (the
// entry checks it is still valid and still its user's) and to the console
// origin the request was checked against.
func (a *apiHandlers) appTicket(w http.ResponseWriter, r *http.Request) {
	if !a.appsReady(w) {
		return
	}
	claims, ok := a.claimsFromRequest(r)
	if !ok || claims.SessionID == "" {
		writeProductError(w, http.StatusUnauthorized, ErrorAuthenticationRequired, "authentication required", nil)
		return
	}
	ticket, err := a.d.Apps.Ticket(r.Context(), chi.URLParam(r, "id"), a.managementRequestOrigin(r), claims.SessionID, claims.UserID)
	if err != nil {
		writeAppErr(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, ticket)
}

// appPath serves /app/<instance name>/... (ADR 0145) for a signed-in
// administrator, by the session cookie only: the page is the app's, and
// whatever Authorization it sends is its own. A browser without a session
// is sent to sign in and come back; anything else is answered 401.
func (a *apiHandlers) appPath(w http.ResponseWriter, r *http.Request) {
	if a.d.Apps == nil {
		http.NotFound(w, r)
		return
	}
	claims, err := a.cookieSessionClaims(r)
	switch {
	case err == nil:
	case (r.Method == http.MethodGet || r.Method == http.MethodHead) && strings.Contains(r.Header.Get("Accept"), "text/html") &&
		(errors.Is(err, store.ErrNotFound) || errors.Is(err, store.ErrUserDisabled) || errors.Is(err, auth.ErrInvalidToken) || errors.Is(err, auth.ErrExpiredToken)):
		w.Header().Set("Cache-Control", "no-store")
		http.Redirect(w, r, "/login?next="+url.QueryEscape(r.URL.RequestURI()), http.StatusFound)
		return
	default:
		a.writeManagementAuthError(w, err)
		return
	}
	switch claims.Decide(auth.ActionAppsManage) {
	case auth.CeilingAllows:
	case auth.CeilingAdministratorRequired:
		writeErr(w, http.StatusForbidden, administratorRequired)
		return
	default:
		writeErr(w, http.StatusForbidden, actionNotAllowed(auth.ActionAppsManage.Name(), ""))
		return
	}
	a.d.Apps.ServeAppPath(w, r, claims)
}

// appPathRoutes registers /app/* for the app instances in entry mode path,
// below the console's origin. It is registered before the SPA fallback,
// which would otherwise answer every /app/ path with the console. The
// methods a web page uses; CONNECT and TRACE are not passed to an app.
func (a *apiHandlers) appPathRoutes(r chi.Router) {
	r.Get("/app/*", a.appPath)
	r.Head("/app/*", a.appPath)
	r.Post("/app/*", a.appPath)
	r.Put("/app/*", a.appPath)
	r.Patch("/app/*", a.appPath)
	r.Delete("/app/*", a.appPath)
	r.Options("/app/*", a.appPath)
}

// appRoutes registers the apps routes, administrators only.
func (a *apiHandlers) appRoutes(r chi.Router) {
	r.Get("/app-catalog", a.listApps)
	r.Post("/app-catalog", a.importApp)
	r.Post("/app-catalog/preview", a.previewAppImport)
	r.Delete("/app-catalog/{name}", a.deleteApp)
	r.Put("/app-catalog/{name}/grants", a.setAppGrants)
	r.Get("/app-catalog/{name}/placement", a.appPlacement)
	a.appVersionRoutes(r)
	r.Get("/app-instances", a.listAppInstances)
	r.Post("/app-instances", a.createAppInstance)
	r.Get("/app-instances/{id}", a.getAppInstance)
	r.Delete("/app-instances/{id}", a.appAction(func(ctx context.Context, id string) error { return a.d.Apps.Delete(ctx, id) }))
	r.Post("/app-instances/{id}/start", a.appAction(func(ctx context.Context, id string) error { return a.d.Apps.Start(ctx, id) }))
	r.Post("/app-instances/{id}/stop", a.appAction(func(ctx context.Context, id string) error { return a.d.Apps.Stop(ctx, id) }))
	r.Post("/app-instances/{id}/restart", a.appAction(func(ctx context.Context, id string) error { return a.d.Apps.Restart(ctx, id) }))
	r.Post("/app-instances/{id}/gateway-key/reveal", a.revealAppKey)
	r.Post("/app-instances/{id}/gateway-key/reset", a.resetAppKey)
	r.Get("/app-instances/{id}/logs", a.appInstanceLogs) // SSE
	r.With(sessionOnly).Post("/app-instances/{id}/ticket", a.appTicket)
	r.Get("/app-instances/open/{name}", a.openAppPage)
	r.Get("/app-instances/open/{name}/{page}", a.openAppPage)
	a.appJobRoutes(r)
	a.workspaceRoutes(r)
}
