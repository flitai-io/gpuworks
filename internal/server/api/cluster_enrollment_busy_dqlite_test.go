//go:build linux && dqlite

package api

import (
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/cluster"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// databaseHelperChild is the pid of this test process's own database helper.
func databaseHelperChild(t *testing.T) int {
	t.Helper()
	stats, _ := filepath.Glob("/proc/[0-9]*/stat")
	found := 0
	for _, path := range stats {
		b, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		pid, rest, _ := strings.Cut(string(b), " (")
		name, rest, _ := strings.Cut(rest, ") ")
		fields := strings.Fields(rest)
		if len(fields) < 2 || fields[1] != strconv.Itoa(os.Getpid()) || !strings.HasPrefix(name, "gpuworks-dqlit") {
			continue
		}
		if found != 0 {
			t.Fatal("more than one database helper")
		}
		found, _ = strconv.Atoi(pid)
	}
	if found == 0 {
		t.Fatal("no database helper")
	}
	return found
}

// On the replicated store the invitation and the certificate routes say
// what became of the request. The five-second limit of a cluster transaction
// ends before the admission wait does, and used to be answered as 500
// CLUSTER_UNAVAILABLE in both cases: a wait for the writer is a retryable
// CLUSTER_DATABASE_BUSY that wrote nothing, and a COMMIT the database did
// not answer in time is CLUSTER_WRITE_OUTCOME_UNKNOWN.
//
// GPUWORKS_DQLITE_BIN=<helper> GPUWORKS_TEST_STRICT=1 GPUWORKS_DQLITE_CLIENT=upstream CGO_ENABLED=0 go test -tags dqlite,nosqlite3 -run TestNativeEnrollmentSaysWhatBecameOfAWrite ./internal/server/api/
func TestNativeEnrollmentSaysWhatBecameOfAWrite(t *testing.T) {
	st, err := store.OpenRuntimeWith(t.Context(), filepath.Join(t.TempDir(), "gpuworks.db"), bus.New(), store.OpenOptions{Backend: store.ReplicatedBackend()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	signer, err := auth.NewTokenSigner("0123456789abcdef0123456789abcdef", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	session, err := managementSessionTestToken(t, st, signer, auth.Claims{Username: "admin", Role: auth.RoleAdmin})
	if err != nil {
		t.Fatal(err)
	}
	rig := newEnrollmentRig(t, st, signer, nil)
	invitation := rig.invite(t, session)
	count := func(model any) (n int64) {
		t.Helper()
		if err := st.DB().Model(model).Count(&n).Error; err != nil {
			t.Fatal(err)
		}
		return n
	}
	pool, err := st.DB().DB()
	if err != nil {
		t.Fatal(err)
	}
	whileWriterHeld := func(t *testing.T, do func()) {
		t.Helper()
		held, err := cluster.BeginWriterTransaction(t.Context(), pool, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = held.Rollback() }()
		do()
	}

	t.Run("invitation while the writer is held", func(t *testing.T) {
		before := count(&store.ClusterInvitation{})
		whileWriterHeld(t, func() { assertDatabaseBusyResponse(t, rig.post(invitationsPath, session, `{}`), 4000) })
		if got := count(&store.ClusterInvitation{}); got != before {
			t.Fatalf("a refused invitation was stored: %d rows, want %d", got, before)
		}
	})
	t.Run("certificate while the writer is held", func(t *testing.T) {
		whileWriterHeld(t, func() { assertDatabaseBusyResponse(t, rig.claim(t, invitation), 4000) })
		if rec := rig.claim(t, invitation); rec.Code != http.StatusCreated {
			t.Fatalf("the same claim once the writer is free: %d %s", rec.Code, rec.Body)
		}
	})
	t.Run("recovery does not wait for the writer", func(t *testing.T) {
		whileWriterHeld(t, func() {
			if rec := rig.recover(t); rec.Code != http.StatusOK {
				t.Fatalf("%d %s", rec.Code, rec.Body)
			}
		})
	})
	t.Run("invitation whose COMMIT is not answered", func(t *testing.T) {
		pid := databaseHelperChild(t)
		resume := func() { _ = syscall.Kill(pid, syscall.SIGCONT) }
		t.Cleanup(resume)
		var armed atomic.Bool
		resumed := make(chan struct{})
		if err := st.DB().Callback().Create().After("gorm:create").Register("test:stall", func(tx *gorm.DB) {
			if tx.Statement.Table == "cluster_invitations" && armed.CompareAndSwap(true, false) {
				_ = syscall.Kill(pid, syscall.SIGSTOP)
				time.AfterFunc(6*time.Second, func() { resume(); close(resumed) })
			}
		}); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = st.DB().Callback().Create().Remove("test:stall") })
		armed.Store(true)
		rec := rig.post(invitationsPath, session, `{}`)
		if got, want := codeOf(t, rec), (enrollmentAnswer{http.StatusInternalServerError, messages.ErrorClusterWriteOutcomeUnknown, "", false}); got != want {
			t.Fatalf("%+v, want %+v", got, want)
		}
		if got := rec.Header().Get("Retry-After"); got != "" {
			t.Fatalf("Retry-After %q on an unknown outcome", got)
		}
		<-resumed
	})
}
