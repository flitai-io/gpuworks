//go:build linux && dqlite

package store

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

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
		Address:            single.db.CurrentAddress(),
		RaftDir:            single.raftDir,
	}
}

// SetSingleMemberUpgradePostMigrate registers the ADR 0151 post-migrate apply
// and check callbacks on a single-member database so a live-promoted member
// enforces launch-configuration normalization during rolling cluster upgrades.
func (s *Store) SetSingleMemberUpgradePostMigrate(apply, check func(context.Context, *Store) error) {
	if s == nil {
		return
	}
	value, ok := singleMemberDatabases.Load(s.storeState)
	if !ok {
		return
	}
	single := value.(*singleMemberDatabase)
	single.postMigrateMu.Lock()
	single.upgradePostMigrate = apply
	single.upgradePostMigrateCheck = check
	single.postMigrateMu.Unlock()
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

// AdoptSingleMemberTransport validates the generated member certificate against
// dbHost, loads server.pem/server.key from enrollDir, and executes
// HotSwapSingleMemberTransport with an initial single-key policy and optional
// enrollmentOrigin.
func (s *Store) AdoptSingleMemberTransport(ctx context.Context, enrollDir, dbAddr, dbHost, enrollmentOrigin string, expected ClusterIdentity, ca []byte, leaf *x509.Certificate, trust *identity.Trust, tier storagetier.Tier) (cluster.Member, error) {
	if err := leaf.VerifyHostname(dbHost); err != nil {
		return cluster.Member{}, fmt.Errorf("database address must match member certificate: %w", err)
	}
	keyFP, err := trust.VerifyMember(leaf, time.Now().UTC())
	if err != nil {
		return cluster.Member{}, err
	}
	certPEM, err := os.ReadFile(filepath.Join(enrollDir, "server.pem"))
	if err != nil {
		return cluster.Member{}, err
	}
	keyPEM, err := os.ReadFile(filepath.Join(enrollDir, "server.key"))
	if err != nil {
		return cluster.Member{}, err
	}
	policy := identity.TransportPolicy{ClusterID: expected.ClusterID, CAFingerprint: expected.CAFingerprint, Revision: 1, AllowedKeys: []string{keyFP}}
	return s.HotSwapSingleMemberTransport(ctx, cluster.HotSwapTransportParams{
		Address: dbAddr, ClusterID: expected.ClusterID, CAFingerprint: expected.CAFingerprint,
		CA: ca, Certificate: certPEM, Key: keyPEM, Policy: policy, StorageTier: tier,
	}, expected, enrollmentOrigin)
}

// HotSwapSingleMemberTransport replaces the running loopback single-member
// dqlite helper in place with an authenticated mTLS cluster transport, records
// the seed member admission (and optional enrollment origin), and binds
// cluster identity callbacks on this live Store without restarting the server
// process. It is safely resumable if a previous attempt swapped transport
// before seed admission completed.
func (s *Store) HotSwapSingleMemberTransport(ctx context.Context, params cluster.HotSwapTransportParams, expected ClusterIdentity, enrollmentOrigin string) (cluster.Member, error) {
	if s == nil {
		return cluster.Member{}, cluster.ErrUnavailable
	}
	value, ok := singleMemberDatabases.Load(s.storeState)
	if !ok {
		return cluster.Member{}, cluster.ErrUnavailable
	}
	single := value.(*singleMemberDatabase)
	if single.hasClusterIdentity.Load() {
		if curID, curPin := single.db.TransportIdentity(); curID == expected.ClusterID && curPin == expected.CAFingerprint && single.db.CurrentAddress() == params.Address {
			return cluster.Member{ID: single.db.ID, Address: params.Address, Role: "voter"}, nil
		}
		return cluster.Member{}, errors.New("single-member database already has a different cluster transport")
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
	if enrollmentOrigin != "" {
		// Record the member's own HTTPS origin before the synchronous initial
		// transport-authorization refresh so background material replication
		// does not immediately advance cluster_authorizations.revision ahead
		// of the helper's applied policy and stall /v1/* inference requests.
		if err := s.SetClusterEnrollmentOriginForVerifiedKey(ctx, expected, key, enrollmentOrigin); err != nil {
			return cluster.Member{}, fmt.Errorf("record initial cluster enrollment origin: %w", err)
		}
	}
	if err := bindNativeClusterIdentityAtomic(s, single.db, expected, ctx, true); err != nil {
		return cluster.Member{}, err
	}
	s.SetDatabaseHandoverNode(single.db.HandoverNode())
	single.hasClusterIdentity.Store(true)
	return member, nil
}

// PromoteSingleMemberToCluster promotes a cluster-initialized single-member
// store into full multi-member cluster mode in place once peer voters have
// joined Raft. It refreshes cluster session routing, transport authorization,
// and confirmed membership, marks upgrade actions eligible, and reports this
// member's upgrade capability.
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
	selfAddr := single.db.CurrentAddress()
	foundSelf := false
	for _, m := range members {
		if m.ID == single.db.ID && m.Address == selfAddr {
			foundSelf = true
			break
		}
	}
	if !foundSelf {
		return nil, fmt.Errorf("local member %d (%s) not found in live Raft membership", single.db.ID, selfAddr)
	}
	if err := s.RefreshTransportAuthorization(ctx); err != nil {
		return nil, fmt.Errorf("refresh transport authorization: %w", err)
	}
	clusterID, pin := single.db.TransportIdentity()
	key := single.db.TransportMemberKey()
	if clusterID != "" && key != "" {
		expected := ClusterIdentity{ClusterID: clusterID, CAFingerprint: pin, Protocol: ClusterProtocolVersion}
		if _, _, err := s.GrantClusterMembership(ctx, expected, key); err != nil {
			return nil, fmt.Errorf("confirm cluster membership: %w", err)
		}
	}
	s.NoteClusterSessionRoute(sessionRouteFromMembers(single.db.ID, selfAddr, members))
	if key != "" {
		if err := s.ClusterUpgradeFor(sets).Report(ctx, key); err != nil {
			return nil, fmt.Errorf("report member upgrade capability: %w", err)
		}
	}
	single.promoted.Store(true)
	return members, nil
}

// RefreshConfirmedClusterMembership refreshes this store's confirmed
// membership cache for a live-promoted single member so memberForward routes
// never expire between material replication passes.
func (s *Store) RefreshConfirmedClusterMembership(ctx context.Context) error {
	if s == nil {
		return nil
	}
	value, ok := singleMemberDatabases.Load(s.storeState)
	if !ok {
		return nil
	}
	single := value.(*singleMemberDatabase)
	if !single.hasClusterIdentity.Load() {
		return nil
	}
	clusterID, pin := single.db.TransportIdentity()
	key := single.db.TransportMemberKey()
	if clusterID == "" || key == "" {
		return nil
	}
	expected := ClusterIdentity{ClusterID: clusterID, CAFingerprint: pin, Protocol: ClusterProtocolVersion}
	_, _, err := s.GrantClusterMembership(ctx, expected, key)
	return err
}
