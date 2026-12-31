//go:build !linux || !dqlite

package store

import (
	"context"
	"crypto/x509"

	"gpuworks.ai/gpuworks/internal/server/cluster"
	"gpuworks.ai/gpuworks/internal/server/cluster/identity"
	"gpuworks.ai/gpuworks/internal/server/cluster/storagetier"
)

// SingleMemberDatabaseState describes a live single-member dqlite store's
// expansion eligibility.
type SingleMemberDatabaseState struct {
	Present            bool
	HasClusterIdentity bool
	Promoted           bool
	ID                 uint64
	Address            string
	RaftDir            string
}

// SingleMemberDatabaseState reports whether this store owns a live single-
// member dqlite database and its current expansion stage.
func (s *Store) SingleMemberDatabaseState() SingleMemberDatabaseState {
	return SingleMemberDatabaseState{}
}

// SetSingleMemberUpgradePostMigrate is a no-op without the dqlite build tag.
func (s *Store) SetSingleMemberUpgradePostMigrate(func(context.Context, *Store) error, func(context.Context, *Store) error) {
}

// SnapshotSingleMemberImage requires a Linux build with the dqlite build tag.
func (s *Store) SnapshotSingleMemberImage(context.Context) ([]byte, error) {
	return nil, cluster.ErrUnavailable
}

// AdoptSingleMemberTransport requires a Linux build with the dqlite build tag.
func (s *Store) AdoptSingleMemberTransport(context.Context, string, string, string, string, ClusterIdentity, []byte, *x509.Certificate, *identity.Trust, storagetier.Tier) (cluster.Member, error) {
	return cluster.Member{}, cluster.ErrUnavailable
}

// HotSwapSingleMemberTransport requires a Linux build with the dqlite build tag.
func (s *Store) HotSwapSingleMemberTransport(context.Context, cluster.HotSwapTransportParams, ClusterIdentity, string) (cluster.Member, error) {
	return cluster.Member{}, cluster.ErrUnavailable
}

// PromoteSingleMemberToCluster requires a Linux build with the dqlite build tag.
func (s *Store) PromoteSingleMemberToCluster(context.Context, []MigrationSet) ([]cluster.Member, error) {
	return nil, cluster.ErrUnavailable
}

// RefreshConfirmedClusterMembership is a no-op without the dqlite build tag.
func (s *Store) RefreshConfirmedClusterMembership(context.Context) error { return nil }
