//go:build linux && dqlite

package cluster

import (
	"database/sql"
	"testing"

	dqlitedriver "github.com/canonical/go-dqlite/v3/driver"
)

// What the package's external tests (cluster_test) use to put a Store on
// the production pools and have the gateway refuse its statements for a
// checkpoint (checkpointRefusals).

// RequireDatabaseHelper is requireDatabaseHelper.
func RequireDatabaseHelper(t testing.TB) { requireDatabaseHelper(t) }

// CheckpointRefusals arms the fixture between a Store's pools and the node.
type CheckpointRefusals struct{ r *checkpointRefusals }

// Arm refuses the next times ExecSQL or QuerySQL requests whose text starts
// with prefix (negative: all of them).
func (c CheckpointRefusals) Arm(prefix string, times int) { c.r.arm(sqlPrefix(prefix), times) }

// ArmWALRecovery answers the next times such requests with SQLite's
// SQLITE_BUSY_RECOVERY instead.
func (c CheckpointRefusals) ArmWALRecovery(prefix string, times int) {
	c.r.armWith(sqlPrefix(prefix), times, dqlitedriver.ErrBusyRecovery, "database is locked")
}

// Disarm forwards everything again.
func (c CheckpointRefusals) Disarm() { c.r.disarm() }

// Refused is how many requests were refused since the last Arm.
func (c CheckpointRefusals) Refused() int { return c.r.refusedCount() }

// CheckpointRefusingPools are the ordinary (with writer admission) and the
// scheduling pool openTransactionSQL builds, on the database name of db,
// both dialled through one fixture.
func CheckpointRefusingPools(t testing.TB, db *Database, name string) (normal, scheduling *sql.DB, refusals CheckpointRefusals) {
	t.Helper()
	r := newCheckpointRefusals()
	return checkpointRefusingPool(t, db, name, r, true), checkpointRefusingPool(t, db, name, r, false), CheckpointRefusals{r}
}
