package api

import (
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"gpuworks.ai/gpuworks/internal/server/auth"
)

// Router builds the top-level HTTP handler.
func Router(d Deps, policies ...auth.SessionPolicy) http.Handler {
	return routerAt(d, time.Now, policies...)
}

// RouterWithAppInference is Router and, over the same handlers, the
// built-in inference side the platform API for apps reaches (ADR 0151).
func RouterWithAppInference(d Deps, policies ...auth.SessionPolicy) (http.Handler, *AppInference) {
	h := routerAt(d, time.Now, policies...)
	return h, &AppInference{a: h.(builtRouter).a}
}

// builtRouter is the router routerAt builds, holding the handlers behind
// it for RouterWithAppInference; it serves and walks as the router does.
type builtRouter struct {
	*chi.Mux
	a *apiHandlers
}
