//go:build linux

package liveexpand

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"runtime"
	"syscall"
	"time"
)

const (
	defaultProbeTimeout   = 5 * time.Second
	defaultAdoptTimeout   = 2 * time.Minute
	defaultPromoteTimeout = 30 * time.Second
)

// DialAdminSocket opens dataDir and returns an HTTP client configured to dial
// <dataDir>/<socketName> via /proc/self/fd/<fd>/<socketName>, plus a cleanup
// function that closes idle connections and the directory descriptor.
func DialAdminSocket(dataDir, socketName string, timeout time.Duration) (*http.Client, func(), error) {
	if socketName == "" {
		socketName = SocketName
	}
	dirFile, err := os.Open(dataDir)
	if err != nil {
		return nil, nil, err
	}
	sockPath := fmt.Sprintf("/proc/self/fd/%d/%s", dirFile.Fd(), socketName)
	transport := &http.Transport{
		DialContext: func(dialCtx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(dialCtx, "unix", sockPath)
		},
		DisableKeepAlives: true,
	}
	client := &http.Client{Transport: transport, Timeout: timeout}
	cleanup := func() {
		transport.CloseIdleConnections()
		_ = dirFile.Close()
		runtime.KeepAlive(dirFile)
	}
	return client, cleanup, nil
}

// ProbeCapabilities queries GET /expand/capabilities on <dataDir>/admin-session.sock.
// When the socket is absent, refused, or the running server is an older binary
// that returns 404 Not Found, it returns (Capabilities{}, false, nil) so callers
// can gracefully fall back to the offline expansion path.
func ProbeCapabilities(ctx context.Context, dataDir string) (Capabilities, bool, error) {
	client, cleanup, err := DialAdminSocket(dataDir, SocketName, defaultProbeTimeout)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOENT) {
			return Capabilities{}, false, nil
		}
		return Capabilities{}, false, err
	}
	defer cleanup()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://local/expand/capabilities", nil)
	if err != nil {
		return Capabilities{}, false, err
	}
	resp, err := client.Do(req)
	if err != nil {
		if isSocketAbsent(err) {
			return Capabilities{}, false, nil
		}
		return Capabilities{}, false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed {
		return Capabilities{}, false, nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return Capabilities{}, false, err
	}
	if resp.StatusCode != http.StatusOK {
		return Capabilities{}, false, parseErrorBody(resp.StatusCode, body)
	}
	var caps Capabilities
	if err := json.Unmarshal(body, &caps); err != nil {
		return Capabilities{}, false, fmt.Errorf("decode expand capabilities: %w", err)
	}
	return caps, true, nil
}

// Adopt calls POST /expand/adopt over <dataDir>/admin-session.sock.
func Adopt(ctx context.Context, dataDir string, reqBody AdoptRequest) (AdoptResponse, error) {
	var out AdoptResponse
	if err := postJSON(ctx, dataDir, "/expand/adopt", defaultAdoptTimeout, reqBody, &out); err != nil {
		return AdoptResponse{}, err
	}
	return out, nil
}

// Promote calls POST /expand/promote over <dataDir>/admin-session.sock.
func Promote(ctx context.Context, dataDir string, reqBody PromoteRequest) (PromoteResponse, error) {
	var out PromoteResponse
	if err := postJSON(ctx, dataDir, "/expand/promote", defaultPromoteTimeout, reqBody, &out); err != nil {
		return PromoteResponse{}, err
	}
	return out, nil
}

// PostAdminSocketJSON sends a JSON POST to path over <dataDir>/<socketName> and
// returns the HTTP status code, raw response body, and whether the socket was
// absent/unreachable.
func PostAdminSocketJSON(ctx context.Context, dataDir, socketName, path string, timeout time.Duration, reqBody any) (status int, body []byte, absent bool, err error) {
	client, cleanup, err := DialAdminSocket(dataDir, socketName, timeout)
	if err != nil {
		return 0, nil, true, err
	}
	defer cleanup()
	payload, err := json.Marshal(reqBody)
	if err != nil {
		return 0, nil, false, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://local"+path, bytes.NewReader(payload))
	if err != nil {
		return 0, nil, false, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, isSocketAbsent(err), err
	}
	defer resp.Body.Close()
	body, err = io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	return resp.StatusCode, body, false, err
}

func postJSON(ctx context.Context, dataDir, path string, timeout time.Duration, reqBody, out any) error {
	return PostJSON(ctx, dataDir, path, timeout, reqBody, out)
}

// PostJSON sends a JSON POST to <dataDir>/admin-session.sock and decodes the
// 200 OK JSON body into out, returning *StatusError on non-200 HTTP responses.
func PostJSON(ctx context.Context, dataDir, path string, timeout time.Duration, reqBody, out any) error {
	status, body, _, err := PostAdminSocketJSON(ctx, dataDir, SocketName, path, timeout, reqBody)
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return parseErrorBody(status, body)
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("decode %s response: %w", path, err)
	}
	return nil
}

// IsSocketAbsent reports whether err indicates the admin socket is absent or
// not listening.
func IsSocketAbsent(err error) bool { return isSocketAbsent(err) }

func isSocketAbsent(err error) bool {
	return errors.Is(err, syscall.ENOENT) ||
		errors.Is(err, syscall.ECONNREFUSED) ||
		errors.Is(err, os.ErrNotExist) ||
		errors.Is(err, io.EOF)
}

func parseErrorBody(status int, body []byte) error {
	var eb ErrorBody
	if json.Unmarshal(body, &eb) == nil && (eb.Error != "" || eb.Code != "") {
		err := errors.New(eb.Error)
		if eb.Code == "LIVE_EXPAND_UNAVAILABLE" {
			err = fmt.Errorf("%w: %s", ErrUnavailable, eb.Error)
		}
		return &StatusError{Status: status, Code: eb.Code, Params: eb.Params, Err: err}
	}
	return &StatusError{Status: status, Err: fmt.Errorf("admin socket returned HTTP %d", status)}
}
