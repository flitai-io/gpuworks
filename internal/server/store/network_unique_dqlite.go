//go:build linux && dqlite

package store

import (
	"errors"

	dqlitedriver "github.com/canonical/go-dqlite/v3/driver"
)

// isDqliteUniqueConstraint reports dqlite's extended SQLITE_CONSTRAINT_UNIQUE
// result code (2067). Non-unique constraint codes (PRIMARY KEY, NOT NULL,
// CHECK, FOREIGN KEY, or generic 19) are intentionally left untouched.
func isDqliteUniqueConstraint(err error) bool {
	var native dqlitedriver.Error
	return errors.As(err, &native) && native.Code == sqliteConstraintUnique
}
