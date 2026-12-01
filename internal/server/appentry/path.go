package appentry

import (
	"net/http"
	"strings"

	"gpuworks.ai/gpuworks/internal/server/apps"
)

// PathPrefix starts every path entry: /app/<instance name>/. It is apart
// from the console's /apps page and from /api/.
const PathPrefix = "/app/"

// pathFramePolicy replaces the console's framing denial on an app's pages:
// the console may frame them, nobody else. The rest is the console's own
// policy.
const pathFramePolicy = "frame-ancestors 'self'; base-uri 'self'; object-src 'none'"

// InstanceName is the instance a path entry request is for and whether the
// path is just /app/<name> (without the slash the app's relative links
// would resolve one level up). ok is false for a path that names none.
func InstanceName(path string) (name string, bare bool, ok bool) {
	rest, found := strings.CutPrefix(path, PathPrefix)
	if !found {
		return "", false, false
	}
	name, _, hasSlash := strings.Cut(rest, "/")
	if !apps.ValidInstanceName(name) {
		return "", false, false
	}
	return name, !hasSlash, true
}

// ServePath serves a request below /app/<name>/ for user, whom the caller
// has authenticated as a signed-in administrator. The request goes to the
// instance's web port with its path unchanged: the app was started with
// GPUWORKS_BASE_PATH=/app/<name> and serves below it.
//
// It answers 404 for a name no instance in entry mode path has, 503 for one
// not running, 308 from /app/<name> to /app/<name>/.
func (s *Service) ServePath(w http.ResponseWriter, r *http.Request, user User) {
	name, bare, ok := InstanceName(r.URL.Path)
	var inst apps.EntryTarget
	if ok {
		inst, ok = s.instances.EntryByName(name)
	}
	if !ok || inst.Mode != apps.EntryPath {
		writePage(w, http.StatusNotFound, pageNoPathApp)
		return
	}
	prefix := PathPrefix + name + "/"
	if bare {
		target := prefix
		if r.URL.RawQuery != "" {
			target += "?" + r.URL.RawQuery
		}
		http.Redirect(w, r, target, http.StatusPermanentRedirect)
		return
	}
	if !inst.Running {
		w.Header().Set("Retry-After", "5")
		writePage(w, http.StatusServiceUnavailable, pageNotRunning)
		return
	}
	h := w.Header()
	h.Del("X-Frame-Options")
	h.Set("Content-Security-Policy", pathFramePolicy)
	s.proxy.serve(w, r, target{
		inst: inst, prefix: prefix,
		identity: s.identityFor(user, inst.ID, inst.Name), platformCookie: s.isPlatformCookie,
	})
}
