package appentry

import (
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"gpuworks.ai/gpuworks/internal/server/apps"
)

// Handler serves every entry port. The instance is the one assigned to the
// local port the request arrived on, so it is served alone on the
// apps_listen sockets (Serve), without the console's middleware: the
// console's framing denial and cookies do not belong to the app's origin.
func (s *Service) Handler() http.Handler {
	return s.accessLog(http.HandlerFunc(s.servePort))
}

func (s *Service) servePort(w http.ResponseWriter, r *http.Request) {
	port := localPort(r)
	inst, ok := s.instances.EntryByPort(port)
	if port == 0 || !ok || !inst.Running || inst.Mode != apps.EntryPort {
		writePage(w, http.StatusNotFound, pageNoPortApp)
		return
	}
	setInstance(r, inst.ID)
	now := s.now()
	if hasTicket(r.URL.RawQuery) {
		s.redeem(w, r, inst, port, now)
		return
	}
	g, user, ok := s.admit(r, inst, now)
	if !ok {
		writePage(w, http.StatusUnauthorized, pageReopen)
		return
	}
	if inst.Workspace && s.workspaces != nil {
		s.workspaces.TouchWorkspace(inst.ID, apps.ActivityHTTP)
	}
	// A workspace's port serves arbitrary user content: an identity header
	// signed with the owning instance's secret would let that content act
	// as the browsing administrator toward the owning app (replaying it to
	// the app's own pages and API, or forwarding it as on-behalf-of). A
	// workspace receives no platform identity (ADR 0153).
	identity := ""
	if !inst.Workspace {
		identity = s.identityFor(user, inst.ID, inst.Name)
	}
	s.proxy.serve(w, r, target{
		inst: inst, consoleOrigin: g.ConsoleOrigin,
		identity: identity, platformCookie: s.isPlatformCookie,
	})
}

// redeem trades a ticket for the entry cookie and redirects to the same path
// without it, so the ticket leaves the address bar, the history and any
// Referer. A spent ticket with a valid cookie still redirects: that is a
// reload of the URL the console handed out.
func (s *Service) redeem(w http.ResponseWriter, r *http.Request, inst apps.EntryTarget, port int, now time.Time) {
	req, ok := s.tickets.redeem(ticketOf(r.URL.RawQuery), now)
	if ok = ok && req.InstanceID == inst.ID && req.EntryPort == port; ok {
		user, valid := s.grantUser(req.SessionHash, req.UserID)
		ok = valid && user.ID == req.UserID && user.admin()
	}
	switch {
	case ok:
		expires := now.Add(s.cookieTTL)
		http.SetCookie(w, &http.Cookie{
			Name: cookieName(inst.ID),
			Value: s.sign(grant{InstanceID: inst.ID, Generation: inst.Generation, SessionHash: req.SessionHash,
				UserID: req.UserID, ConsoleOrigin: req.ConsoleOrigin, Expires: expires.Unix()}),
			Path: "/", Expires: expires, MaxAge: int(s.cookieTTL / time.Second),
			HttpOnly: true, Secure: r.TLS != nil, SameSite: http.SameSiteLaxMode,
		})
	default:
		if _, _, admitted := s.admit(r, inst, now); !admitted {
			writePage(w, http.StatusUnauthorized, pageReopen)
			return
		}
	}
	h := w.Header()
	h.Set("Location", withoutTicket(r.URL))
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusFound)
}

// admit finds a valid entry cookie for this instance: signed by this server,
// unexpired, of the instance's current generation, from a management session
// that is still valid, still the same user's, and that user still an
// administrator.
func (s *Service) admit(r *http.Request, inst apps.EntryTarget, now time.Time) (grant, User, bool) {
	name := cookieName(inst.ID)
	for _, c := range r.Cookies() {
		if c.Name != name {
			continue
		}
		g, ok := s.verify(c.Value, now)
		if !ok || g.InstanceID != inst.ID || g.Generation != inst.Generation {
			continue
		}
		if user, valid := s.grantUser(g.SessionHash, g.UserID); valid && user.ID == g.UserID && user.admin() {
			return g, user, true
		}
	}
	return grant{}, User{}, false
}

func localPort(r *http.Request) int {
	if addr, ok := r.Context().Value(http.LocalAddrContextKey).(net.Addr); ok {
		if tcp, ok := addr.(*net.TCPAddr); ok {
			return tcp.Port
		}
	}
	return 0
}

// queryParts splits a raw query into its pairs without re-encoding them, so
// the redirect keeps the app's own parameters byte for byte.
func queryParts(raw string) []string {
	if raw == "" {
		return nil
	}
	return strings.Split(raw, "&")
}

func partKey(part string) string {
	k, _, _ := strings.Cut(part, "=")
	if u, err := url.QueryUnescape(k); err == nil {
		return u
	}
	return k
}

func hasTicket(raw string) bool {
	for _, p := range queryParts(raw) {
		if partKey(p) == TicketParam {
			return true
		}
	}
	return false
}

func ticketOf(raw string) string {
	for _, p := range queryParts(raw) {
		if partKey(p) == TicketParam {
			_, v, _ := strings.Cut(p, "=")
			if u, err := url.QueryUnescape(v); err == nil {
				return u
			}
			return v
		}
	}
	return ""
}

// withoutTicket is the request's own path and query minus the ticket, as a
// path-absolute reference. A path starting with two slashes would read as
// another host, so leading slashes and backslashes collapse to one.
func withoutTicket(u *url.URL) string {
	path := u.EscapedPath()
	path = "/" + strings.TrimLeft(path, "/\\")
	var keep []string
	for _, p := range queryParts(u.RawQuery) {
		if partKey(p) != TicketParam {
			keep = append(keep, p)
		}
	}
	if len(keep) > 0 {
		path += "?" + strings.Join(keep, "&")
	}
	return path
}
