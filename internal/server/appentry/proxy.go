package appentry

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"strings"

	"gpuworks.ai/gpuworks/internal/server/apps"
	"gpuworks.ai/gpuworks/internal/server/tunnelerr"
)

type targetKey struct{}

// target is where one request goes and what the entry it came through
// requires of it.
type target struct {
	inst apps.EntryTarget
	// identity is the signed X-GPUWorks-Identity value; "" (a workspace's
	// port) forwards none, and a client's own is stripped either way.
	identity string
	// platformCookie reports a cookie name the app must neither receive nor
	// set.
	platformCookie func(name string) bool
	// consoleOrigin (entry mode port) is the only page allowed to frame the
	// entry.
	consoleOrigin string
	// prefix (entry mode path) is /app/<name>/: the app shares the
	// console's origin and keeps below it.
	prefix string
}

// reverseProxy forwards a request to the instance's web port through the
// node tunnel. No response timeout and no buffering: apps stream (SSE),
// upgrade (WebSocket) and keep long requests open.
type reverseProxy struct {
	rp  *httputil.ReverseProxy
	log *slog.Logger
}

func newReverseProxy(tun Tunneler, log *slog.Logger) *reverseProxy {
	transport := &http.Transport{
		// Proxy is left nil on purpose: the environment's HTTP proxy must not
		// see traffic that goes through the node tunnel.
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			t, ok := ctx.Value(targetKey{}).(target)
			if !ok {
				return nil, errors.New("appentry: no target in context")
			}
			return tun.OpenTunnel(ctx, t.inst.NodeUUID, fmt.Sprintf("127.0.0.1:%d", t.inst.WebPort))
		},
		// Pooled connections are keyed by address, and the same web port on
		// two nodes is the same address: one tunnel stream per request.
		DisableKeepAlives: true,
	}
	p := &reverseProxy{log: log}
	p.rp = &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			t := pr.In.Context().Value(targetKey{}).(target)
			pr.Out.URL.Scheme = "http"
			pr.Out.URL.Host = fmt.Sprintf("127.0.0.1:%d", t.inst.WebPort)
			// The browser's Host stays: the app builds its links and checks
			// WebSocket origins against the address the user sees. The path
			// stays too: an app in entry mode path serves below its prefix.
			pr.Out.Host = pr.In.Host
			pr.SetXForwarded()
			stripPlatformCookies(pr.Out.Header, t.platformCookie)
			if t.prefix != "" {
				// The console's credentials are the console's.
				pr.Out.Header.Del("Authorization")
				pr.Out.Header.Del("Proxy-Authorization")
			}
			for name := range pr.Out.Header {
				if strings.EqualFold(name, IdentityHeader) {
					delete(pr.Out.Header, name)
				}
			}
			if t.identity != "" {
				pr.Out.Header.Set(IdentityHeader, t.identity)
			}
		},
		Transport:     transport,
		FlushInterval: -1,
		ErrorLog:      slog.NewLogLogger(log.Handler(), slog.LevelDebug),
		ModifyResponse: func(resp *http.Response) error {
			t, _ := resp.Request.Context().Value(targetKey{}).(target)
			if t.prefix != "" {
				filterPathResponse(resp.Header, t.prefix, t.platformCookie)
			} else {
				filterPortResponse(resp.Header, t.consoleOrigin, t.platformCookie)
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			t, _ := r.Context().Value(targetKey{}).(target)
			switch {
			case r.Context().Err() != nil:
				log.Debug("app entry client gone", "instance", t.inst.ID, "path", r.URL.Path, "err", err)
				return
			case errors.Is(err, tunnelerr.ErrDataLaneUnavailable):
				// The node is online and reconnecting its data lane; a retry
				// will likely get through.
				log.Info("app entry data lane unavailable", "instance", t.inst.ID, "node", t.inst.NodeUUID, "err", err)
				w.Header().Set("Retry-After", "2")
				writePage(w, http.StatusServiceUnavailable, pageRetry)
				return
			}
			log.Warn("app entry upstream error", "instance", t.inst.ID, "node", t.inst.NodeUUID, "path", r.URL.Path, "err", err)
			writePage(w, http.StatusBadGateway, pageBadGate)
		},
	}
	return p
}

func (p *reverseProxy) serve(w http.ResponseWriter, r *http.Request, t target) {
	p.rp.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), targetKey{}, t)))
}

// isPlatformCookie reports a cookie the platform owns: every gpuworks_
// cookie (the console session, the entries' own) and the session cookie
// under whatever name the server gives it.
func (s *Service) isPlatformCookie(name string) bool {
	name = strings.TrimSpace(name)
	if s.sessionCookie != "" && strings.EqualFold(name, s.sessionCookie) {
		return true
	}
	return len(name) >= len(CookiePrefix) && strings.EqualFold(name[:len(CookiePrefix)], CookiePrefix)
}

// stripPlatformCookies removes every platform cookie — the console session
// the browser sends to every port of the host and every path of its origin,
// and the entries' own — while passing the app's cookies through untouched.
func stripPlatformCookies(h http.Header, platform func(string) bool) {
	lines := h.Values("Cookie")
	if len(lines) == 0 {
		return
	}
	var keep []string
	for _, line := range lines {
		for _, pair := range strings.Split(line, ";") {
			name, _, _ := strings.Cut(pair, "=")
			if strings.TrimSpace(pair) == "" || platform(name) {
				continue
			}
			keep = append(keep, strings.TrimSpace(pair))
		}
	}
	h.Del("Cookie")
	if len(keep) > 0 {
		h.Set("Cookie", strings.Join(keep, "; "))
	}
}

// filterPortResponse keeps the app from setting platform cookies, and
// replaces its framing policy with the platform's: only the console that
// asked for the ticket, and the app's own pages on its entry origin, may
// frame the entry. A browser checks frame-ancestors against every ancestor,
// so a page the app frames inside itself (a report, a chart) has the app's
// page and the console above it; without 'self' it could not be shown.
func filterPortResponse(h http.Header, consoleOrigin string, platform func(string) bool) {
	if cookies := h.Values("Set-Cookie"); len(cookies) > 0 {
		h.Del("Set-Cookie")
		for _, c := range cookies {
			name, _, _ := strings.Cut(c, "=")
			if !platform(name) {
				h.Add("Set-Cookie", c)
			}
		}
	}
	h.Del("X-Frame-Options")
	policies := h.Values("Content-Security-Policy")
	h.Del("Content-Security-Policy")
	for _, policy := range policies {
		if rest := withoutFrameAncestors(policy); rest != "" {
			h.Add("Content-Security-Policy", rest)
		}
	}
	ancestors := "'self'"
	if consoleOrigin != "" {
		ancestors += " " + consoleOrigin
	}
	h.Add("Content-Security-Policy", "frame-ancestors "+ancestors)
}

// withoutFrameAncestors drops frame-ancestors directives from a policy. Every
// Content-Security-Policy header is enforced, so leaving the app's own
// would let it deny (or, joined with ours, narrow) the console's framing.
func withoutFrameAncestors(policy string) string {
	var keep []string
	for _, d := range strings.Split(policy, ";") {
		d = strings.TrimSpace(d)
		name, _, _ := strings.Cut(d, " ")
		if d == "" || strings.EqualFold(name, "frame-ancestors") {
			continue
		}
		keep = append(keep, d)
	}
	return strings.Join(keep, "; ")
}

// filterPathResponse keeps an app below the console's origin to its own
// prefix: a cookie only for a path within it (one without a path is given
// the prefix), none for another domain, none under a platform cookie's
// name; no header that reaches past the prefix (a service worker scope
// wider than it, clearing the origin's site data).
func filterPathResponse(h http.Header, prefix string, platform func(string) bool) {
	if lines := h.Values("Set-Cookie"); len(lines) > 0 {
		h.Del("Set-Cookie")
		for _, line := range lines {
			if kept, ok := pathCookie(line, prefix, platform); ok {
				h.Add("Set-Cookie", kept)
			}
		}
	}
	h.Del("Service-Worker-Allowed")
	h.Del("Clear-Site-Data")
}

// pathCookie is line as an app below prefix may set it, or false.
func pathCookie(line, prefix string, platform func(string) bool) (string, bool) {
	c, err := http.ParseSetCookie(line)
	if err != nil || platform(c.Name) || c.Domain != "" {
		return "", false
	}
	switch {
	case c.Path == "":
		c.Path = prefix
	case c.Path == strings.TrimSuffix(prefix, "/") || strings.HasPrefix(c.Path, prefix):
	default:
		return "", false
	}
	out := c.String()
	return out, out != ""
}
