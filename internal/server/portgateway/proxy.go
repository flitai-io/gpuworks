package portgateway

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"strings"
)

type targetKey struct{}

// newProxy forwards a request into its container. There is no response timeout
// and no buffering: programs stream, upgrade and keep requests open.
func (g *Gateway) newProxy() *httputil.ReverseProxy {
	return &httputil.ReverseProxy{
		Transport: &http.Transport{
			// No Proxy: the environment's must not see this traffic.
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				t, _ := ctx.Value(targetKey{}).(Target)
				return g.cfg.Access.Open(ctx, t)
			},
			// A kept connection would outlive the check that let it be made.
			DisableKeepAlives: true,
			// The container's answer is passed on as it is.
			DisableCompression: true,
		},
		FlushInterval: -1,
		ErrorLog:      slog.NewLogLogger(g.cfg.Log.Handler(), slog.LevelDebug),
		Rewrite: func(pr *httputil.ProxyRequest) {
			t, _ := pr.In.Context().Value(targetKey{}).(Target)
			pr.Out.URL.Scheme, pr.Out.URL.Host = "http", t.Label()
			// The browser's Host stays: programs build links and check
			// WebSocket origins with it.
			pr.Out.Host = pr.In.Host
			pr.SetXForwarded()
			if g.cfg.HTTPS {
				pr.Out.Header.Set("X-Forwarded-Proto", "https")
			}
			dropPlatformCookies(pr.Out.Header)
		},
		ModifyResponse: func(resp *http.Response) error {
			keepToItself(resp.Header)
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			t, _ := r.Context().Value(targetKey{}).(Target)
			switch {
			case r.Context().Err() != nil: // gone, or no longer allowed
				w.WriteHeader(http.StatusBadGateway)
			case errors.Is(err, ErrNothingListens):
				writePage(w, http.StatusBadGateway, pageNothingListens)
			case errors.Is(err, ErrRetry):
				writePage(w, http.StatusServiceUnavailable, pageRetry)
			default:
				g.cfg.Log.Info("container port: not reached", "container", t.Container, "port", t.Port, "err", err)
				writePage(w, http.StatusBadGateway, pageNotReached)
			}
		},
	}
}

// dropPlatformCookies keeps the container's own cookies only.
func dropPlatformCookies(h http.Header) {
	var keep []string
	for _, line := range h.Values("Cookie") {
		for pair := range strings.SplitSeq(line, ";") {
			name, _, _ := strings.Cut(pair, "=")
			if pair = strings.TrimSpace(pair); pair != "" && !platformCookie(name) {
				keep = append(keep, pair)
			}
		}
	}
	h.Del("Cookie")
	if len(keep) > 0 {
		h.Set("Cookie", strings.Join(keep, "; "))
	}
}

// keepToItself takes out of an answer what reaches past the port it came from:
// the platform's cookies, and headers a browser applies to the whole host, on
// which the console may be.
func keepToItself(h http.Header) {
	cookies := h.Values("Set-Cookie")
	h.Del("Set-Cookie")
	for _, c := range cookies {
		if name, _, _ := strings.Cut(c, "="); !platformCookie(name) {
			h.Add("Set-Cookie", c)
		}
	}
	h.Del("Strict-Transport-Security")
	h.Del("Clear-Site-Data")
}
