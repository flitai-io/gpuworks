//go:build linux && dqlite

package store

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"

	"gpuworks.ai/gpuworks/internal/server/cluster"
)

// A store that opened a cluster's database as a single member serves
// without a session: the first member's process until its next start after
// others joined, and every process of a cluster that still has one member.
// Other members and the cluster's commands ask each member the same
// observation questions, so such a store answers them too.
// singleMemberDatabases holds its database handle, keyed by the store's
// state, which its views share.
var singleMemberDatabases sync.Map

type singleMemberDatabase struct {
	db                      *cluster.Database
	raftDir                 string
	hasClusterIdentity      atomic.Bool
	promoted                atomic.Bool
	migration               *clusterMigrationRun
	postMigrateMu           sync.RWMutex
	upgradePostMigrate      func(context.Context, *Store) error
	upgradePostMigrateCheck func(context.Context, *Store) error
}

// ErrClusterUpgradeSingleMember refuses an upgrade step that changes the
// cluster on a member that runs as a single member: such a step belongs to
// an established member's session, which owns the migration.
var ErrClusterUpgradeSingleMember = refuseClusterUpgrade("this member runs as a single member: with more members in the cluster, restart it once before it takes part in an upgrade; a cluster of one member applies its migrations when its new program starts and needs no upgrade step")

// SingleMemberObservation answers the observation questions an established
// member's session answers (the quorum facts, the discovery of the members,
// the upgrade status) for a store that opened the cluster's database as a
// single member. It reads through the same functions and changes nothing.
type SingleMemberObservation struct {
	st      *Store
	single  *singleMemberDatabase
	db      *cluster.Database
	raftDir string
	sets    []MigrationSet
}

// SingleMemberObservation is the store's observation when the store opened
// a database with a cluster identity itself. sets are the executable's
// extension migration sets, for the upgrade status.
func (s *Store) SingleMemberObservation(sets []MigrationSet) (*SingleMemberObservation, bool) {
	value, ok := singleMemberDatabases.Load(s.storeState)
	if !ok {
		return nil, false
	}
	single := value.(*singleMemberDatabase)
	if !single.hasClusterIdentity.Load() {
		return nil, false
	}
	return &SingleMemberObservation{st: s, single: single, db: single.db, raftDir: single.raftDir, sets: append([]MigrationSet(nil), sets...)}, true
}

// DatabaseCatchUp reports whether this single member's database process has
// caught up after starting (ADR 0109 decision 20) and its last catch-up error
// while it has not.
func (o *SingleMemberObservation) DatabaseCatchUp() (caughtUp bool, lastErr string, ok bool) {
	if o == nil || o.db == nil {
		return false, "", false
	}
	n := o.db.NodeLeader()
	return !n.CatchingUp(), n.CatchUpError, true
}

// Close satisfies the session's shape; the store owns the database.
func (o *SingleMemberObservation) Close() error { return nil }

// ReadLocalQuorumFactsForCluster observes the cluster for a member that
// names this database's cluster.
func (o *SingleMemberObservation) ReadLocalQuorumFactsForCluster(ctx context.Context, expected ClusterIdentity, requesterKey string) (bool, MaintenancePhaseState, []ClusterAdmission, cluster.QuorumProof, error) {
	if err := observedClusterIdentity(o.db, expected); err != nil {
		return false, MaintenancePhaseState{}, nil, cluster.QuorumProof{}, err
	}
	return readLocalQuorumFacts(ctx, o.db, o.db.CurrentAddress(), o.raftDir, requesterKey, o.st.keepsAudit())
}

// ReadQuorumDiscoveryForCluster reads the members' public dial hints.
func (o *SingleMemberObservation) ReadQuorumDiscoveryForCluster(ctx context.Context, expected ClusterIdentity, requesterKey string) (ClusterAdmission, []ClusterTransportMember, error) {
	return readQuorumDiscovery(ctx, o.db, expected, requesterKey, o.st.keepsAudit())
}

// ClusterUpgrade answers the upgrade status for an admitted member. Before
// live multi-member promotion it refuses every step that changes the cluster
// with ErrClusterUpgradeSingleMember; once promoted to a multi-member cluster
// it executes the same leader-gated upgrade steps as an established member.
func (o *SingleMemberObservation) ClusterUpgrade(ctx context.Context, expected ClusterIdentity, requesterKey, action string) (status ClusterUpgradeStatus, leader, migrating bool, err error) {
	current, err := o.db.Leader(ctx)
	if err != nil {
		return status, false, false, err
	}
	leader = current.ID == o.db.ID
	callerAddr, err := admitClusterUpgradeCaller(ctx, o.st, expected, requesterKey)
	if err != nil {
		return status, leader, false, err
	}
	steps := o.st.ClusterUpgradeFor(o.sets)
	if o.single != nil {
		o.single.postMigrateMu.RLock()
		apply, check := o.single.upgradePostMigrate, o.single.upgradePostMigrateCheck
		o.single.postMigrateMu.RUnlock()
		steps = steps.WithPostMigrate(apply, check)
	}
	if o.single == nil || !o.single.promoted.Load() {
		status, err = steps.Status(ctx)
		if err == nil && action != "status" {
			err = ErrClusterUpgradeSingleMember
		}
		return status, leader, false, err
	}
	if action == "status" {
		o.single.migration.mu.Lock()
		migrating = o.single.migration.done != nil
		o.single.migration.mu.Unlock()
	}
	if action == "lead" {
		wasLeader := leader
		status, leader, err = leadClusterUpgradeStep(ctx, steps.Status, leader, func(ctx context.Context) error {
			return TakeDatabaseLeadership(ctx, o.db)
		})
		if err == nil && !wasLeader && leader {
			_ = o.st.AppendClusterUpgradeAudit(ctx, callerAddr, expected.ClusterID)
		}
		return status, leader, false, err
	}
	if action != "status" && !leader {
		status, err = steps.Status(ctx)
		if err == nil {
			err = refuseClusterUpgrade("this member is not the database leader")
		}
		return status, leader, false, err
	}
	var before ClusterUpgradeStatus
	if action != "status" {
		before, _ = steps.Status(ctx)
	}
	changed := false
	switch action {
	case "status":
		status, err = steps.Status(ctx)
	case "begin":
		status, err = steps.Begin(ctx)
		changed = err == nil && before.Phase.Phase != MaintenanceUpgrading && status.Phase.Phase == MaintenanceUpgrading
	case "finish":
		status, err = steps.Finish(ctx)
		changed = err == nil && before.Phase.Phase != MaintenanceServing && status.Phase.Phase == MaintenanceServing
	case "abort":
		status, err = steps.Abort(ctx)
		changed = err == nil && before.Phase.Phase != MaintenanceServing && status.Phase.Phase == MaintenanceServing
	case "migrate":
		migrating, err = runClusterMigrationRun(ctx, o.single.migration, steps)
		if observed, statusErr := steps.Status(ctx); statusErr == nil {
			status = observed
		} else if err == nil && !migrating {
			err = statusErr
		}
		changed = err == nil && !migrating && (status.Applied != before.Applied || status.AppliedExtensions != before.AppliedExtensions)
	default:
		err = errors.New("unknown cluster upgrade step")
	}
	if changed {
		_ = o.st.AppendClusterUpgradeAudit(ctx, callerAddr, expected.ClusterID)
	}
	return status, leader, migrating, err
}

// bindSingleMemberDatabase records the handle of a database this store
// opened as a single member, until the store closes it.
func bindSingleMemberDatabase(st *Store, db *cluster.Database, raftDir string, hasClusterIdentity bool) {
	entry := &singleMemberDatabase{db: db, raftDir: raftDir, migration: &clusterMigrationRun{}}
	entry.hasClusterIdentity.Store(hasClusterIdentity)
	singleMemberDatabases.Store(st.storeState, entry)
	closeDatabase := st.closeBackend
	st.closeBackend = func() error {
		singleMemberDatabases.Delete(st.storeState)
		return closeDatabase()
	}
}
