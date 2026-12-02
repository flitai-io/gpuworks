package apps

import (
	"context"
	"errors"
	"fmt"
	"io"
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

// probe reports whether the app answers, and what the probe saw: its health
// path with a status below 400, or its web port accepting a connection when
// it names no path. The path is asked at the root of the web port, never
// below the instance's base path, and without an identity. An app without a
// web port is healthy while its container runs.
func probe(ctx context.Context, spec proto.AppDesiredState) (bool, proto.AppProbe) {
	if spec.WebPort <= 0 {
		return true, proto.AppProbe{}
	}
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(spec.WebPort))
	if spec.HealthPath == "" {
		dialer := net.Dialer{Timeout: probeTimeout}
		conn, err := dialer.DialContext(ctx, "tcp", addr)
		if err != nil {
			return false, proto.AppProbe{Error: probeErrorClass(err)}
		}
		_ = conn.Close()
		return true, proto.AppProbe{}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+healthPath(spec), nil)
	if err != nil {
		return false, proto.AppProbe{Error: proto.AppProbeOther}
	}
	resp, err := probeClient.Do(req)
	if err != nil {
		return false, proto.AppProbe{Error: probeErrorClass(err)}
	}
	_ = resp.Body.Close()
	return resp.StatusCode < 400, proto.AppProbe{Status: resp.StatusCode}
}

// healthPath is the path the probe asks, absolute.
func healthPath(spec proto.AppDesiredState) string {
	if spec.HealthPath == "" || strings.HasPrefix(spec.HealthPath, "/") {
		return spec.HealthPath
	}
	return "/" + spec.HealthPath
}

// probeErrorClass sorts a probe's connection error into the classes a
// developer acts on (proto.AppProbe*), told by the error's type, never by
// its text.
func probeErrorClass(err error) string {
	var netErr net.Error
	switch {
	case errors.Is(err, syscall.ECONNREFUSED):
		return proto.AppProbeRefused
	case errors.Is(err, syscall.ECONNRESET), errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return proto.AppProbeReset
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &netErr) && netErr.Timeout():
		return proto.AppProbeTimeout
	default:
		return proto.AppProbeOther
	}
}

// probeText is what the probe saw, in English, for a status message.
func probeText(p proto.AppProbe) string {
	switch {
	case p.Status > 0:
		return "HTTP " + strconv.Itoa(p.Status)
	case p.Error != "":
		return strings.ReplaceAll(p.Error, "_", " ")
	default:
		return "not probed yet"
	}
}

// probeTarget names what the probe asks, in English.
func probeTarget(spec proto.AppDesiredState) string {
	if path := healthPath(spec); path != "" {
		return fmt.Sprintf("%s on port %d", path, spec.WebPort)
	}
	return fmt.Sprintf("port %d", spec.WebPort)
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
