package liveexpand_test

import (
	"context"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/liveexpand"
)

// Pin the exported liveexpand client surface imported by external cluster
// command modules.
func TestClusterCommandsReachLiveExpand(t *testing.T) {
	var (
		_ func(context.Context, string) (liveexpand.Capabilities, bool, error)                         = liveexpand.ProbeCapabilities
		_ func(context.Context, string, liveexpand.AdoptRequest) (liveexpand.AdoptResponse, error)     = liveexpand.Adopt
		_ func(context.Context, string, liveexpand.PromoteRequest) (liveexpand.PromoteResponse, error) = liveexpand.Promote
		_ *liveexpand.StatusError                                                                      = (*liveexpand.StatusError)(nil)
	)
	if liveexpand.SocketName != "admin-session.sock" {
		t.Fatalf("SocketName = %q", liveexpand.SocketName)
	}
	if liveexpand.ErrUnavailable == nil {
		t.Fatal("ErrUnavailable is nil")
	}
}
