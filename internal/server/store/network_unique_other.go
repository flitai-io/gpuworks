//go:build !linux || !dqlite

package store

func isDqliteUniqueConstraint(error) bool { return false }
