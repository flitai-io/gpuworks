package api

import (
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
)

// Apps calling apps and opening an app's page (docs/how-to/run-apps.md):
// /api/v1/apps/<instance name>/<path> forwards an administrator's or a
// tool's request to an instance's declared API, as apps call each other on
// their node-local endpoint; /api/v1/app-instances/open/<name>[/<page>]
// resolves where the console opens a declared page. Package apps and the
// web entry do the work; this file decodes, calls and maps errors.

// appCallsPrefix is the path the forwarded calls are below.
const appCallsPrefix = "/api/v1/apps"

// appCallRoutes registers the forwarded calls: administrators only, the
// methods an app's API may declare (the API says which it takes), and not
// compressed, since the response is the app's and may stream. /apps alone
// lists what may be called, from the store: it reaches no node.
func (a *apiHandlers) appCallRoutes(r chi.Router) {
	r.Use(a.managementAuth, tokensWithinScope)
	r.Get("/apps", a.appDirectory)
	// One registration per method of appCallMethods, written out so the
	// route checks read each one (scripts/sessionreach).
	r.Get("/apps/*", a.appCall)
	r.Head("/apps/*", a.appCall)
	r.Post("/apps/*", a.appCall)
	r.Put("/apps/*", a.appCall)
	r.Patch("/apps/*", a.appCall)
	r.Delete("/apps/*", a.appCall)
	r.Options("/apps/*", a.appCall)
}

// appCallMethods are the methods an app's API may declare
// (appspec.APIMethods, pinned by a test); the web entry refuses a method
// the API does not take.
var appCallMethods = []string{http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut,
	http.MethodPatch, http.MethodDelete, http.MethodOptions}

// appCall hands /api/v1/apps/... to the web entry with the authenticated
// user; the path is passed escaped, as the client sent it.
func (a *apiHandlers) appCall(w http.ResponseWriter, r *http.Request) {
	if !a.appsReady(w) {
		return
	}
	claims, ok := a.claimsFromRequest(r)
	if !ok {
		writeProductError(w, http.StatusUnauthorized, ErrorAuthenticationRequired, "authentication required", nil)
		return
	}
	rest := strings.TrimPrefix(r.URL.EscapedPath(), appCallsPrefix)
	a.d.Apps.ServeAppCall(w, r, claims, rest)
}

// appDirectory answers /api/v1/apps: what the authenticated user may call.
func (a *apiHandlers) appDirectory(w http.ResponseWriter, r *http.Request) {
	if !a.appsReady(w) {
		return
	}
	claims, ok := a.claimsFromRequest(r)
	if !ok {
		writeProductError(w, http.StatusUnauthorized, ErrorAuthenticationRequired, "authentication required", nil)
		return
	}
	a.d.Apps.ServeAppDirectory(w, r, claims)
}

// openAppPage resolves where the console opens a declared page of an
// instance by name; the page's parameters are the query. Without a page
// it opens the instance's default view.
func (a *apiHandlers) openAppPage(w http.ResponseWriter, r *http.Request) {
	if !a.appsReady(w) {
		return
	}
	params := map[string]string{}
	for name, values := range r.URL.Query() {
		if len(values) > 0 {
			params[name] = values[0]
		}
	}
	out, problems, err := a.d.Apps.OpenPage(r.Context(), chi.URLParam(r, "name"), chi.URLParam(r, "page"), params)
	if err != nil {
		if len(problems) > 0 {
			writeErrWith(w, http.StatusUnprocessableEntity, err, map[string]any{"problems": problems})
			return
		}
		writeAppErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}
