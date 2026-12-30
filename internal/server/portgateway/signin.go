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

// shown is the pass r's browser was given for t, empty for none.
func (g *Gateway) shown(r *http.Request, t Target) pass {
	for _, c := range r.CookiesNamed(g.cookieName(t)) {
		if got, ok := g.cfg.Keys.open(forCookie, c.Value); ok && got.Target == t {
			return got.pass
		}
	}
	return pass{}
}

// enter takes a ticket or the port's password and signs the browser in. Both
// come in the body of a request, so they are in no history and no log.
func (g *Gateway) enter(w http.ResponseWriter, r *http.Request, t Target, guard Guard) {
	if r.Method != http.MethodPost {
		writePage(w, http.StatusMethodNotAllowed, pageSignIn)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxEnterForm)
	if password := r.PostFormValue(passwordField); password != "" && guard.PasswordHash != "" {
		switch g.guesses.check(r, t, password, guard.PasswordHash) {
		case guessRight:
			g.signIn(w, r, t, pass{Password: fingerprint(guard.PasswordHash)})
		case guessWrong:
			writePasswordPage(w, http.StatusForbidden, pageWrongPassword)
		case guessLater:
			writePasswordPage(w, http.StatusTooManyRequests, pageTooManyGuesses)
		}
		return
	}
	ticket, ok := g.cfg.Keys.open(forTicket, r.PostFormValue(TicketField))
	if !ok || ticket.Target != t || !g.take(ticket) {
		writePage(w, http.StatusForbidden, pageSignIn)
		return
	}
	if err := g.cfg.Access.Admit(r.Context(), ticket.Login, t); err != nil {
		g.refused(w, r, t, guard, err)
		return
	}
	g.signIn(w, r, t, ticket.pass)
}

func (g *Gateway) signIn(w http.ResponseWriter, r *http.Request, t Target, p pass) {
	http.SetCookie(w, &http.Cookie{Name: g.cookieName(t), Value: g.cfg.Keys.seal(forCookie, grant{Target: t, pass: p}, cookieLife),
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
