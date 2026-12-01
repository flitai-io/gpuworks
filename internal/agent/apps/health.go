package apps

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"syscall"
	"time"

	"gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/internal/proto"
)

const probeTimeout = 3 * time.Second

// probeClient asks the app directly: never through the agent's own proxy,
// and a redirect (to a login page, say) is an answer, not something to follow.
var probeClient = &http.Client{
	Timeout:   probeTimeout,
	Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true},
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

// probe reports whether the app answers: its health path with a status below
// 400, or its web port accepting a connection when it names no path. An app
// without a web port is healthy while its container runs.
func probe(ctx context.Context, spec proto.AppDesiredState) bool {
	if spec.WebPort <= 0 {
		return true
	}
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(spec.WebPort))
	if spec.HealthPath == "" {
		dialer := net.Dialer{Timeout: probeTimeout}
		conn, err := dialer.DialContext(ctx, "tcp", addr)
		if err != nil {
			return false
		}
		_ = conn.Close()
		return true
	}
	path := spec.HealthPath
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+path, nil)
	if err != nil {
		return false
	}
	resp, err := probeClient.Do(req)
	if err != nil {
		return false
	}
	_ = resp.Body.Close()
	return resp.StatusCode < 400
}

// portFree makes sure the web port the server allocated is still free before
// the container is created: a port someone else took would make the app fail
// in its own terms, or worse, the probe would find the other listener. A
// runtime that binds host ports in its own terms answers the bind itself.
func (m *Manager) portFree(driver runtime.Driver, port int) error {
	if port <= 0 {
		return nil
	}
	listen := func(port int) (interface{ Close() error }, error) {
		return net.Listen("tcp", net.JoinHostPort("", strconv.Itoa(port)))
	}
	if binder, ok := driver.(runtime.HostPortBinder); ok {
		listen = func(port int) (interface{ Close() error }, error) { return binder.BindHostPort(port) }
	}
	ln, err := listen(port)
	if err == nil {
		_ = ln.Close()
		return nil
	}
	if errors.Is(err, syscall.EADDRINUSE) {
		return fmt.Errorf("port %d is already in use on this node", port)
	}
	// Anything else (a port the agent may not bind) says nothing about
	// another listener; the probe finds out.
	return nil
}
