//go:build !linux || !dqlite

package store

import (
	"context"

	"gpuworks.ai/gpuworks/internal/server/cluster"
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

// SnapshotSingleMemberImage requires a Linux build with the dqlite build tag.
func (s *Store) SnapshotSingleMemberImage(context.Context) ([]byte, error) {
	return nil, cluster.ErrUnavailable
}

// HotSwapSingleMemberTransport requires a Linux build with the dqlite build tag.
func (s *Store) HotSwapSingleMemberTransport(context.Context, cluster.HotSwapTransportParams, ClusterIdentity) (cluster.Member, error) {
	return cluster.Member{}, cluster.ErrUnavailable
}

// PromoteSingleMemberToCluster requires a Linux build with the dqlite build tag.
func (s *Store) PromoteSingleMemberToCluster(context.Context, []MigrationSet) ([]cluster.Member, error) {
	return nil, cluster.ErrUnavailable
}
