package api

import (
	"net/http"
	"time"

	"gpuworks.ai/gpuworks/internal/server/auth"
)

// Router builds the top-level HTTP handler.
func Router(d Deps, policies ...auth.SessionPolicy) http.Handler {
	return routerAt(d, time.Now, policies...)
}

// RouterWithAppInference is Router and, over the same handlers, the
// built-in inference side the platform API for apps reaches (ADR 0151).
func RouterWithAppInference(d Deps, policies ...auth.SessionPolicy) (http.Handler, *AppInference) {
	h, a := newRouter(d, time.Now, policies...)
	return h, &AppInference{a: a}
}

// routerAt is Router whose public route limits read the time from now.
func routerAt(d Deps, now func() time.Time, policies ...auth.SessionPolicy) http.Handler {
	h, _ := newRouter(d, now, policies...)
	return h
}
