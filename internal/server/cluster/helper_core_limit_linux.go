//go:build linux && dqlite

package cluster

import (
	"log/slog"
	"sync"
	"syscall"
)

// coreDumpLimit makes limitCoreDumps act once per process.
var coreDumpLimit sync.Once

// limitCoreDumps lowers this process's soft RLIMIT_CORE to 0 before the
// first database helper starts. Every helper inherits it, and a helper that
// crashes then writes no core file holding the replicated database; the
// server process, which holds the secret key and session hashes, writes none
// either. Only the soft limit is lowered: the hard limit stays, so an
// operator can raise the soft limit of a running server while debugging
// (ADR 0146 decision 5). A failure is logged and the helper starts anyway.
func limitCoreDumps() {
	coreDumpLimit.Do(func() {
		var limit syscall.Rlimit
		if err := syscall.Getrlimit(syscall.RLIMIT_CORE, &limit); err != nil {
			slog.Warn("could not read the core file size limit before starting the database helper", "error", err)
			return
		}
		if limit.Cur == 0 {
			return
		}
		limit.Cur = 0
		if err := syscall.Setrlimit(syscall.RLIMIT_CORE, &limit); err != nil {
			slog.Warn("could not lower the core file size limit before starting the database helper", "error", err)
		}
	})
}
