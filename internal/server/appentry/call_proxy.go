package appentry

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"

	"gpuworks.ai/gpuworks/internal/server/apps"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/tunnelerr"
)

type callTargetKey struct{}

// callTarget is where one call goes: the target instance, the escaped
// path at its web port (below its base path), the signed identity of the
// caller, the depth the call reaches it with, and whether it came over the
// console's origin.
type callTarget struct {
	party    apps.CallParty
	path     string
	identity string
	depth    int
	admin    bool
}

// adminCallPolicy is the policy of every response an administrator's call
// gets over the console's origin: the app's answer is data, never a page
// that runs as the console.
const adminCallPolicy = "sandbox; default-src 'none'; frame-ancestors 'none'"

// callProxy forwards calls through the node tunnel as the entry's proxy
// does (streamed both ways, never buffered, upgrades passed through), with
// a call's own header rules: no credential of the caller reaches the
// target, the target sets no cookie, and the response header must come
// within callHeaderTimeout.
type callProxy struct {
	rp *httputil.ReverseProxy
}

func newCallProxy(tun Tunneler, log *slog.Logger) *callProxy {
	transport := &http.Transport{
		// Proxy is nil on purpose: calls go through the node tunnel only.
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			t, ok := ctx.Value(callTargetKey{}).(callTarget)
			if !ok {
				return nil, errors.New("appentry: no call target in context")
			}
			return tun.OpenTunnel(ctx, t.party.NodeUUID, fmt.Sprintf("127.0.0.1:%d", t.party.WebPort))
		},
		// The same web port on two nodes is the same address to a pool.
		DisableKeepAlives:     true,
		ResponseHeaderTimeout: callHeaderTimeout,
	}
	p := &callProxy{}
	p.rp = &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			t := pr.In.Context().Value(callTargetKey{}).(callTarget)
			out := pr.Out
			out.URL.Scheme = "http"
			out.URL.Host = fmt.Sprintf("127.0.0.1:%d", t.party.WebPort)
			out.URL.RawPath = t.path
			out.URL.Path, _ = url.PathUnescape(t.path)
			out.Host = out.URL.Host
			// The caller's credentials (the apps token, a console session) are
			// the platform's; who is calling is the identity header.
			for _, name := range []string{"Authorization", "Proxy-Authorization", "Cookie"} {
				out.Header.Del(name)
			}
			for name := range out.Header {
				if strings.EqualFold(name, IdentityHeader) || strings.EqualFold(name, CallDepthHeader) {
					delete(out.Header, name)
				}
			}
			out.Header.Set(IdentityHeader, t.identity)
			out.Header.Set(CallDepthHeader, strconv.Itoa(t.depth))
		},
		Transport:     transport,
		FlushInterval: -1,
		ErrorLog:      slog.NewLogLogger(log.Handler(), slog.LevelDebug),
		ModifyResponse: func(resp *http.Response) error {
			t, _ := resp.Request.Context().Value(callTargetKey{}).(callTarget)
			h := resp.Header
			h.Del("Set-Cookie")
			if t.admin {
				h.Del("Content-Security-Policy")
				h.Set("Content-Security-Policy", adminCallPolicy)
				h.Set("X-Content-Type-Options", "nosniff")
				h.Del("Service-Worker-Allowed")
				h.Del("Clear-Site-Data")
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			t, _ := r.Context().Value(callTargetKey{}).(callTarget)
			name := t.party.Name
			var tooLarge *http.MaxBytesError
			var netErr net.Error
			switch {
			case r.Context().Err() != nil:
				log.Debug("app call client gone", "target", name, "err", err)
			case errors.As(err, &tooLarge):
				writeCallError(w, http.StatusRequestEntityTooLarge, messages.ErrorAppCallBodyTooLarge, "the request body is too large",
					map[string]any{"limit": tooLarge.Limit})
			case errors.Is(err, tunnelerr.ErrDataLaneUnavailable):
				log.Info("app call data lane unavailable", "target", name, "node", t.party.NodeUUID, "err", err)
				w.Header().Set("Retry-After", "2")
				writeCallError(w, http.StatusServiceUnavailable, messages.ErrorAppCallUnavailable, "the target's node is reconnecting", nil)
			case errors.As(err, &netErr) && netErr.Timeout():
				writeCallError(w, http.StatusGatewayTimeout, messages.ErrorAppCallUpstreamTimeout, "instance "+name+" sent no response in time",
					map[string]any{"name": name, "seconds": int(callHeaderTimeout.Seconds())})
			default:
				log.Warn("app call upstream error", "target", name, "node", t.party.NodeUUID, "err", err)
				writeCallError(w, http.StatusBadGateway, messages.ErrorAppCallUpstreamFailed, "instance "+name+" did not answer",
					map[string]any{"name": name})
			}
		},
	}
	return p
}

func (p *callProxy) serve(w http.ResponseWriter, r *http.Request, t callTarget) {
	p.rp.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), callTargetKey{}, t)))
}
