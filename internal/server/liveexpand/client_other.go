//go:build !linux

package liveexpand

import (
	"context"
	"net/http"
	"time"
)

// DialAdminSocket is only supported on Linux.
func DialAdminSocket(string, string, time.Duration) (*http.Client, func(), error) {
	return nil, nil, ErrUnavailable
}

// ProbeCapabilities reports live expansion as unsupported on non-Linux hosts.
func ProbeCapabilities(context.Context, string) (Capabilities, bool, error) {
	return Capabilities{}, false, nil
}

// Adopt is only supported on Linux.
func Adopt(context.Context, string, AdoptRequest) (AdoptResponse, error) {
	return AdoptResponse{}, ErrUnavailable
}

// Promote is only supported on Linux.
func Promote(context.Context, string, PromoteRequest) (PromoteResponse, error) {
	return PromoteResponse{}, ErrUnavailable
}

// PostAdminSocketJSON is only supported on Linux.
func PostAdminSocketJSON(context.Context, string, string, string, time.Duration, any) (int, []byte, bool, error) {
	return 0, nil, true, ErrUnavailable
}
