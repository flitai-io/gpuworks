//go:build linux && dqlite

package store

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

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
	if s == nil {
		return SingleMemberDatabaseState{}
	}
	value, ok := singleMemberDatabases.Load(s.storeState)
	if !ok {
		return SingleMemberDatabaseState{}
	}
	single := value.(*singleMemberDatabase)
	return SingleMemberDatabaseState{
		Present:            true,
		HasClusterIdentity: single.hasClusterIdentity.Load(),
		Promoted:           single.promoted.Load(),
		ID:                 single.db.ID,
		Address:            single.db.Address,
		RaftDir:            single.raftDir,
	}
}

// SnapshotSingleMemberImage takes a live, consistent SQLite image from this
// running single-member dqlite database without stopping the server.
func (s *Store) SnapshotSingleMemberImage(ctx context.Context) ([]byte, error) {
	if s == nil {
		return nil, cluster.ErrUnavailable
	}
	value, ok := singleMemberDatabases.Load(s.storeState)
	if !ok {
		return nil, cluster.ErrUnavailable
	}
	single := value.(*singleMemberDatabase)
	dbName := filepath.Base(strings.TrimSuffix(single.raftDir, ".dqlite"))
	if dbName == "" || dbName == "." || dbName == "/" {
		dbName = "gpuworks.db"
	}
	return cluster.ReadSingleDatabaseImage(ctx, single.raftDir, dbName)
}

// HotSwapSingleMemberTransport replaces the running loopback single-member
// dqlite helper in place with an authenticated mTLS cluster transport, records
// the seed member admission, and binds cluster identity callbacks on this live
// Store without restarting the server process.
func (s *Store) HotSwapSingleMemberTransport(ctx context.Context, params cluster.HotSwapTransportParams, expected ClusterIdentity) (cluster.Member, error) {
	if s == nil {
		return cluster.Member{}, cluster.ErrUnavailable
	}
	value, ok := singleMemberDatabases.Load(s.storeState)
	if !ok {
		return cluster.Member{}, cluster.ErrUnavailable
	}
	single := value.(*singleMemberDatabase)
	if single.hasClusterIdentity.Load() {
		return cluster.Member{}, errors.New("single-member database already has a cluster transport")
	}
	if err := s.CheckClusterCompatibility(ctx, expected); err != nil {
		return cluster.Member{}, err
	}
	member, err := single.db.HotSwapSingleMemberTransport(ctx, params)
	if err != nil {
		return cluster.Member{}, err
	}
	key := single.db.TransportMemberKey()
	if _, err := s.InitializeClusterSeedAdmission(ctx, expected.ClusterID, key, params.Address); err != nil {
		return cluster.Member{}, fmt.Errorf("record initial cluster seed admission: %w", err)
	}
	bindNativeClusterIdentity(s, single.db, expected, ctx)
	s.SetDatabaseHandoverNode(single.db.HandoverNode())
	single.hasClusterIdentity.Store(true)
	return member, nil
}

// PromoteSingleMemberToCluster promotes a cluster-initialized single-member
// store into full multi-member cluster mode in place once peer voters have
// joined Raft. It refreshes cluster session routing, marks upgrade actions
// eligible, and reports this member's upgrade capability.
func (s *Store) PromoteSingleMemberToCluster(ctx context.Context, sets []MigrationSet) ([]cluster.Member, error) {
	if s == nil {
		return nil, cluster.ErrUnavailable
	}
	value, ok := singleMemberDatabases.Load(s.storeState)
	if !ok {
		return nil, cluster.ErrUnavailable
	}
	single := value.(*singleMemberDatabase)
	if !single.hasClusterIdentity.Load() {
		return nil, errors.New("cannot promote before cluster transport is active")
	}
	members, err := single.db.Members(ctx)
	if err != nil {
		return nil, fmt.Errorf("read live Raft membership: %w", err)
	}
	if len(members) < 2 {
		return nil, fmt.Errorf("cluster promotion requires at least 2 live Raft members, found %d", len(members))
	}
	foundSelf := false
	for _, m := range members {
		if m.ID == single.db.ID && m.Address == single.db.Address {
			foundSelf = true
			break
		}
	}
	if !foundSelf {
		return nil, fmt.Errorf("local member %d (%s) not found in live Raft membership", single.db.ID, single.db.Address)
	}
	s.NoteClusterSessionRoute(sessionRouteFromMembers(single.db.ID, single.db.Address, members))
	single.promoted.Store(true)
	if key := single.db.TransportMemberKey(); key != "" {
		if err := s.ClusterUpgradeFor(sets).Report(ctx, key); err != nil {
			return nil, fmt.Errorf("report member upgrade capability: %w", err)
		}
	}
	_ = s.RefreshTransportAuthorization(ctx)
	return members, nil
}
