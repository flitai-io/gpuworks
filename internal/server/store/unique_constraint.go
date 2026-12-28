package store

import (
	"errors"

	"gorm.io/gorm"
)

// sqliteConstraintUnique is SQLite's extended result code SQLITE_CONSTRAINT_UNIQUE.
const sqliteConstraintUnique = 2067

// isUniqueConstraint reports whether err is a unique-index violation from GORM,
// SQLite (extended result code 2067), or dqlite (strictly 2067). Non-unique
// constraint codes (PRIMARY KEY 1555, NOT NULL 1299, CHECK 275, FOREIGN KEY
// 787, or generic 19) are intentionally not matched.
func isUniqueConstraint(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, gorm.ErrDuplicatedKey) || isDqliteUniqueConstraint(err) {
		return true
	}
	var coded interface{ Code() int }
	return errors.As(err, &coded) && coded.Code() == sqliteConstraintUnique
}
