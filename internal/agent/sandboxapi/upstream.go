package sandboxapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
)

// upstream talks to the local Docker daemon over its unix socket.
type upstream struct {
	socket    string
	transport *http.Transport
	client    *http.Client
}

// upstreamHost is the Host the daemon sees; it ignores it on a unix socket.
const upstreamHost = "docker"

func newUpstream(socket string) *upstream {
	u := &upstream{socket: socket}
	u.transport = &http.Transport{
		DialContext:         func(ctx context.Context, _, _ string) (net.Conn, error) { return u.dial(ctx) },
		MaxIdleConnsPerHost: 8,
		IdleConnTimeout:     90 * time.Second,
	}
	u.client = &http.Client{Transport: u.transport}
	return u
}

func (u *upstream) dial(ctx context.Context) (net.Conn, error) {
	var d net.Dialer
	return d.DialContext(ctx, "unix", u.socket)
}

// apiError is a non-2xx answer from the daemon, kept so the endpoint can pass
// the daemon's own status and message back to the app.
type apiError struct {
	Status  int
	Message string
}

func (e *apiError) Error() string { return fmt.Sprintf("docker: %d %s", e.Status, e.Message) }

func statusOf(err error) int {
	var ae *apiError
	if errors.As(err, &ae) {
		return ae.Status
	}
	return 0
}

// do sends one request to the daemon and decodes a JSON answer into out (when
// not nil). A non-2xx answer becomes an *apiError carrying Docker's message.
func (u *upstream) do(ctx context.Context, method, path string, query url.Values, body any, out any) error {
	var rd io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(raw)
	}
	target := url.URL{Scheme: "http", Host: upstreamHost, Path: path, RawQuery: query.Encode()}
	req, err := http.NewRequestWithContext(ctx, method, target.String(), rd)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := u.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode/100 != 2 {
		var m struct {
			Message string `json:"message"`
		}
		if json.Unmarshal(raw, &m) != nil || m.Message == "" {
			m.Message = string(bytes.TrimSpace(raw))
		}
		return &apiError{Status: resp.StatusCode, Message: m.Message}
	}
	if out != nil && len(raw) > 0 {
		return json.Unmarshal(raw, out)
	}
	return nil
}

// containerSummary is the part of a /containers/json entry the endpoint reads.
type containerSummary struct {
	ID     string            `json:"Id"`
	State  string            `json:"State"`
	Labels map[string]string `json:"Labels"`
}

// listSandbox lists every sandbox container (running or not), only the
// instance's when id is set.
func (u *upstream) listSandbox(ctx context.Context, id string) ([]containerSummary, error) {
	label := proto.SandboxLabel
	if id != "" {
		label += "=" + id
	}
	filters, _ := json.Marshal(map[string][]string{"label": {label}})
	var out []containerSummary
	err := u.do(ctx, http.MethodGet, "/containers/json", url.Values{"all": {"1"}, "filters": {string(filters)}}, nil, &out)
	return out, err
}

// containerOwner inspects a container (by ID or name) and returns its full ID
// and the instance its sandbox label names ("" for any other container).
func (u *upstream) containerOwner(ctx context.Context, ref string) (fullID, owner string, err error) {
	var c struct {
		ID     string `json:"Id"`
		Config struct {
			Labels map[string]string `json:"Labels"`
		} `json:"Config"`
	}
	if err := u.do(ctx, http.MethodGet, "/containers/"+ref+"/json", nil, nil, &c); err != nil {
		return "", "", err
	}
	return c.ID, c.Config.Labels[proto.SandboxLabel], nil
}

// execContainer asks the daemon which container an exec belongs to.
func (u *upstream) execContainer(ctx context.Context, execID string) (string, error) {
	var e struct {
		ContainerID string `json:"ContainerID"`
	}
	if err := u.do(ctx, http.MethodGet, "/exec/"+execID+"/json", nil, nil, &e); err != nil {
		return "", err
	}
	return e.ContainerID, nil
}

func (u *upstream) remove(ctx context.Context, id string) error {
	err := u.do(ctx, http.MethodDelete, "/containers/"+id, url.Values{"force": {"1"}, "v": {"1"}}, nil, nil)
	if statusOf(err) == http.StatusNotFound {
		return nil
	}
	return err
}

// memoryUsage reads a container's memory use the way `docker stats` shows it:
// usage less the inactive page cache.
func (u *upstream) memoryUsage(ctx context.Context, id string) (int64, error) {
	var s struct {
		MemoryStats struct {
			Usage int64            `json:"usage"`
			Stats map[string]int64 `json:"stats"`
		} `json:"memory_stats"`
	}
	q := url.Values{"stream": {"false"}, "one-shot": {"true"}}
	if err := u.do(ctx, http.MethodGet, "/containers/"+id+"/stats", q, nil, &s); err != nil {
		return 0, err
	}
	usage := s.MemoryStats.Usage
	if v, ok := s.MemoryStats.Stats["inactive_file"]; ok && v < usage {
		usage -= v
	} else if v, ok := s.MemoryStats.Stats["total_inactive_file"]; ok && v < usage {
		usage -= v
	}
	return usage, nil
}

// writeError answers in Docker's error shape.
func writeError(w http.ResponseWriter, status int, format string, args ...any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"message": fmt.Sprintf(format, args...)})
}

// writeUpstreamError passes a failed endpoint-side daemon call back to the app:
// the daemon's own status and message, or 502 when it could not be reached.
func writeUpstreamError(w http.ResponseWriter, err error) {
	var ae *apiError
	if errors.As(err, &ae) {
		writeError(w, ae.Status, "%s", ae.Message)
		return
	}
	writeError(w, http.StatusBadGateway, "gpuworks sandbox: docker daemon unavailable: %v", err)
}
