package runtime

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"gpuworks.ai/gpuworks/pkg/httpproxy"
)

type pullProxyContextKey struct{}

// WithPullProxy carries a deployment-scoped proxy to a runtime pull without
// changing the Driver interface used by every runtime and test double. An empty
// proxy explicitly selects direct access; an untouched context inherits policy.
func WithPullProxy(ctx context.Context, proxy string) context.Context {
	return context.WithValue(ctx, pullProxyContextKey{}, strings.TrimSpace(proxy))
}

// PullProxy returns the proxy attached by WithPullProxy.
func PullProxy(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	proxy, _ := ctx.Value(pullProxyContextKey{}).(string)
	return strings.TrimSpace(proxy)
}

type pullNoProxyContextKey struct{}

// WithPullNoProxy carries the hosts a proxied pull reaches without the proxy
// (NO_PROXY syntax), alongside WithPullProxy. Without it an explicit proxy
// carries every request, as the environment's NO_PROXY never applies to an
// explicit choice.
func WithPullNoProxy(ctx context.Context, noProxy string) context.Context {
	return context.WithValue(ctx, pullNoProxyContextKey{}, strings.TrimSpace(noProxy))
}

// PullNoProxy returns the list attached by WithPullNoProxy.
func PullNoProxy(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	noProxy, _ := ctx.Value(pullNoProxyContextKey{}).(string)
	return noProxy
}

// PullRoute is the proxy choice a Go registry client applies to a pull.
func PullRoute(ctx context.Context) httpproxy.Config {
	proxy := PullProxy(ctx)
	return httpproxy.Config{HTTPProxy: proxy, HTTPSProxy: proxy, NoProxy: PullNoProxy(ctx)}
}

// PullDirect reports an explicit direct choice, distinct from no pull policy.
func PullDirect(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	proxy, explicit := ctx.Value(pullProxyContextKey{}).(string)
	return explicit && proxy == ""
}

// ValidatePullProxy rejects invalid scoped proxy configuration before a CLI can
// echo it into logs. Unspecified policy remains the runtime's responsibility.
func ValidatePullProxy(ctx context.Context) error {
	proxy := PullProxy(ctx)
	if proxy == "" {
		return nil
	}
	req, _ := http.NewRequest(http.MethodGet, "https://registry.example/", nil)
	_, err := httpproxy.Proxy(req, httpproxy.Config{HTTPProxy: proxy, HTTPSProxy: proxy}, false)
	if err != nil {
		return fmt.Errorf("invalid image pull proxy: %w", err)
	}
	return nil
}

// PullProxyEnv applies the scoped choice to CLI registry clients. Direct clears
// inherited proxies; an explicit proxy replaces ambient bypass rules with its
// own (WithPullNoProxy). An unspecified policy preserves the caller's normal
// environment.
func PullProxyEnv(ctx context.Context, base []string) []string {
	proxy := PullProxy(ctx)
	if proxy == "" && !PullDirect(ctx) {
		return base
	}
	out := make([]string, 0, len(base)+4)
	for _, entry := range base {
		key, _, _ := strings.Cut(entry, "=")
		if strings.EqualFold(key, "HTTP_PROXY") || strings.EqualFold(key, "HTTPS_PROXY") || strings.EqualFold(key, "ALL_PROXY") || strings.EqualFold(key, "NO_PROXY") {
			continue
		}
		out = append(out, entry)
	}
	if proxy == "" {
		return out
	}
	out = append(out,
		"HTTP_PROXY="+proxy, "HTTPS_PROXY="+proxy,
		"http_proxy="+proxy, "https_proxy="+proxy,
	)
	if noProxy := PullNoProxy(ctx); noProxy != "" {
		out = append(out, "NO_PROXY="+noProxy, "no_proxy="+noProxy)
	}
	return out
}
