//go:build tenantguard && !dqlite

package store

import "os"

// replayEmptyFiles makes a test process open an empty file database from the
// record of migration_snapshot.go too. The chain takes over a second on a
// file, longer on a loaded runner's disk, and the suite creates hundreds of
// them. Only the Go test lanes compile with tenantguard (Makefile,
// TEST_TAGS): a server binary runs the real chain on its new file, and so do
// the L2 and L3 suites, which start such binaries.
const replayEmptyFiles = true

// fileSynchronous is the main database's PRAGMA synchronous in a test process.
// A flush only guards against the machine losing power, which no test can see,
// and on a runner's shared disk it was most of what a file database cost. The
// load cases (GPUWORKS_TEST_PERF=1) measure real writes and keep the server's.
func fileSynchronous() string {
	if os.Getenv("GPUWORKS_TEST_PERF") == "1" {
		return "NORMAL"
	}
	return "OFF"
}
