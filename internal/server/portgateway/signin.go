package portgateway

import (
	"maps"
	"net/http"
	"strings"
	"time"
)

// platformPrefix is what the names of the platform's own cookies start with.
const platformPrefix = "gpuworks_"

// platformName is the platform's part of a cookie name, whatever separates it
// from the rest: the experience console's session has a hyphen.
const platformName = "gpuworks"

// hostOnly makes a browser take a cookie over TLS and for its own host alone,
// so that a page under another host name of the domain cannot plant one.
const hostOnly = "__Host-"

// cookieName is the sign-in to t. Browsers send cookies to every port of a
// host, so the name tells the ports of a pool apart.
func (g *Gateway) cookieName(t Target) string {
	name := platformPrefix + "port_" + t.Label()
	if g.cfg.HTTPS {
		return hostOnly + name
	}
	return name
}

// platformCookie reports a cookie that is not the container's to read or set:
// the console's session among them, which a browser sends to every port of the
// console's host.
func platformCookie(name string) bool {
	name = strings.TrimSpace(name)
	if len(name) >= len(hostOnly) && strings.EqualFold(name[:len(hostOnly)], hostOnly) {
		name = name[len(hostOnly):]
	}
	n := len(platformName)
	return len(name) > n && strings.EqualFold(name[:n], platformName) && (name[n] == '_' || name[n] == '-')
}

// login is who r's browser signed in to t as.
func (g *Gateway) login(r *http.Request, t Target) (string, bool) {
	for _, c := range r.CookiesNamed(g.cookieName(t)) {
		if got, ok := g.cfg.Keys.open(forCookie, c.Value); ok && got.Target == t {
			return got.Login, true
		}
	}
	return "", false
}

// enter takes a ticket and signs the browser in. The ticket comes in the body
// of a request the console's page makes, so it is in no history and no log.
func (g *Gateway) enter(w http.ResponseWriter, r *http.Request, t Target) {
	if r.Method != http.MethodPost {
		writePage(w, http.StatusMethodNotAllowed, pageSignIn)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxTicketForm)
	ticket, ok := g.cfg.Keys.open(forTicket, r.PostFormValue(TicketField))
	if !ok || ticket.Target != t || !g.take(ticket) {
		writePage(w, http.StatusForbidden, pageSignIn)
		return
	}
	if err := g.cfg.Access.Admit(r.Context(), ticket.Login, t); err != nil {
		g.refused(w, r, t, err)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: g.cookieName(t), Value: g.cfg.Keys.seal(forCookie, grant{Target: t, Login: ticket.Login}, cookieLife),
		Path: "/", MaxAge: int(cookieLife / time.Second), HttpOnly: true, Secure: g.cfg.HTTPS, SameSite: http.SameSiteLaxMode})
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// take uses a ticket up; false when it was. Each member of a cluster remembers
// its own: a ticket lives a minute and travels only in a request body.
func (g *Gateway) take(ticket grant) bool {
	now := g.cfg.Keys.now()
	g.mu.Lock()
	defer g.mu.Unlock()
	maps.DeleteFunc(g.used, func(_ string, until time.Time) bool { return !now.Before(until) })
	if _, taken := g.used[ticket.Nonce]; taken {
		return false
	}
	g.used[ticket.Nonce] = time.Unix(ticket.Expires, 0)
	return true
}
