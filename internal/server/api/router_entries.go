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

// RouterWithAppInference is Router and, over the same dependencies and
// router, the built-in inference side the platform API for apps reaches
// (ADR 0151). The inference side has handlers of its own: it calls the
// console's create and read handlers, which keep no state of their own, and
// re-enters the router for anything else.
func RouterWithAppInference(d Deps, policies ...auth.SessionPolicy) (http.Handler, *AppInference) {
	h := routerAt(d, time.Now, policies...)
	policy := auth.SessionPolicy{}.Normalized()
	if len(policies) > 0 {
		policy = policies[0].Normalized()
	}
	return h, &AppInference{a: &apiHandlers{d: d, sessionPolicy: policy, mux: h.(*chi.Mux)}}
}
