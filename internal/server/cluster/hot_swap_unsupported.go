//go:build !linux || !dqlite

package cluster

import (
	"context"

	"gpuworks.ai/gpuworks/internal/server/cluster/identity"
	"gpuworks.ai/gpuworks/internal/server/cluster/storagetier"
)

// HotSwapTransportParams describes the authenticated cluster transport that
// replaces a running single-member loopback transport in place.
type HotSwapTransportParams struct {
	Address       string
	ClusterID     string
	CAFingerprint string
	CA            []byte
	Certificate   []byte
	Key           []byte
	Policy        identity.TransportPolicy
	StorageTier   storagetier.Tier
}

// HotSwapSingleMemberTransport requires a Linux build with the dqlite build tag.
func (d *Database) HotSwapSingleMemberTransport(context.Context, HotSwapTransportParams) (Member, error) {
	return Member{}, ErrUnavailable
}
