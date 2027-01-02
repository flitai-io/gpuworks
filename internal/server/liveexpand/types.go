// Package liveexpand implements the root-only local admin-socket protocol and
// reusable Unix-socket / live-listener primitives for zero-stop single-node to
// HA cluster expansion.
package liveexpand

import (
	"context"
	"errors"
	"net/http"
)

// SocketName is the member-local Unix socket under the data directory that
// serves both local admin-session requests and live cluster expansion hooks.
const SocketName = "admin-session.sock"

// ErrUnavailable reports that the running server or platform does not support
// live in-process expansion.
var ErrUnavailable = errors.New("live cluster expansion is unavailable")

// Capabilities describes what live expansion steps the running server supports
// right now.
type Capabilities struct {
	OnlineExpand       bool   `json:"online_expand"`
	HasClusterIdentity bool   `json:"has_cluster_identity"`
	RuntimeActive      bool   `json:"runtime_active,omitempty"`
	Promoted           bool   `json:"promoted"`
	MemberID           uint64 `json:"member_id,omitempty"`
	DatabaseAddress    string `json:"database_address,omitempty"`
}

// AdoptRequest configures online single-member adoption (online enrollment
// initialization + in-process Raft loopback-to-mTLS transport hot-swap).
type AdoptRequest struct {
	Listen          string `json:"listen"`
	PublicURL       string `json:"public_url"`
	DatabaseAddress string `json:"database_address"`
	StorageTier     string `json:"storage_tier,omitempty"`
	BackupImagePath string `json:"backup_image_path,omitempty"`
}

// AdoptResponse reports the initialized cluster identity and swapped database
// member after an online adoption succeeds.
type AdoptResponse struct {
	ClusterID     string `json:"cluster_id"`
	CAFingerprint string `json:"ca_fingerprint"`
	MemberID      uint64 `json:"member_id"`
	Address       string `json:"address"`
	SwapMS        int64  `json:"swap_ms"`
	BackupBytes   int64  `json:"backup_bytes,omitempty"`
}

// PromoteRequest triggers live in-process promotion from an adopted single
// member to full multi-member cluster mode after peer voters have joined.
type PromoteRequest struct {
	ListenConsole []string `json:"listen_console,omitempty"`
}

// PromoteResponse reports the live multi-member promotion outcome.
type PromoteResponse struct {
	Promoted     bool     `json:"promoted"`
	MemberCount  int      `json:"member_count"`
	BoundConsole []string `json:"bound_console,omitempty"`
}

// ErrorBody is the JSON error payload returned by admin-socket endpoints.
type ErrorBody struct {
	Code   string         `json:"code,omitempty"`
	Error  string         `json:"error"`
	Params map[string]any `json:"params,omitempty"`
}

// StatusError attaches an explicit HTTP status code to an error returned by
// Hooks implementations.
type StatusError struct {
	Status int
	Code   string
	Params map[string]any
	Err    error
}

func (e *StatusError) Error() string {
	if e == nil || e.Err == nil {
		return ""
	}
	return e.Err.Error()
}

func (e *StatusError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// Hooks connects the live-expand HTTP handlers to the running server app
// without creating a package dependency on store or app.
type Hooks interface {
	Capabilities(ctx context.Context) Capabilities
	Adopt(ctx context.Context, req AdoptRequest) (AdoptResponse, error)
	Promote(ctx context.Context, req PromoteRequest) (PromoteResponse, error)
}

// PeerCredServer owns a root-only Unix socket HTTP server.
type PeerCredServer interface {
	Close() error
}

// RouteRegistrar is the minimal HTTP router interface accepted by
// RegisterHandlers (satisfied by chi.Router).
type RouteRegistrar interface {
	Get(pattern string, h http.HandlerFunc)
	Post(pattern string, h http.HandlerFunc)
}

// HandlerFunc is a convenience alias for callers mounting onto an http.ServeMux.
type HandlerFunc = http.HandlerFunc
