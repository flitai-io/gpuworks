//go:build !tenantguard || dqlite

package store

// replayEmptyFiles: a new file database runs the real migration chain.
const replayEmptyFiles = false

// fileSynchronous is the main database's PRAGMA synchronous: see database_open.go.
func fileSynchronous() string { return "NORMAL" }
