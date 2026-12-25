package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/rpccontext"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func storeDatabaseBusy() *messages.Refusal {
	return messages.Retryable(messages.ErrorClusterDatabaseBusy, 2*time.Second, map[string]any{"waited_ms": int64(5000)},
		"the cluster database is busy; nothing was written, try again").Wrapping(context.DeadlineExceeded)
}

func storeOutcomeUnknown() error {
	return messages.WrapProductError(messages.ErrorClusterWriteOutcomeUnknown, "the answer was lost", nil, context.DeadlineExceeded)
}

// failTableReads makes every read of table fail with the error fail
// returns, as a member's store answers it, until fail returns nil.
func failTableReads(t *testing.T, db *gorm.DB, table string, fail func() error) {
	t.Helper()
	name := "test:" + t.Name()
	if err := db.Callback().Query().Before("gorm:query").Register(name, func(tx *gorm.DB) {
		if tx.Statement.Table != table {
			return
		}
		if err := fail(); err != nil {
			_ = tx.AddError(err)
		}
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Callback().Query().Remove(name) })
}

// A certificate request and a recovery that waited in vain for the database
// have sent nothing: the refusal stands, and the same request succeeds once
// the database takes it (ADR 0147 decisions 2 and 3 B).
func TestABusyDatabaseIsARefusalBeforeWorkOfTheCertificateRoutes(t *testing.T) {
	tokens := newTokenRig(t)
	rig := newEnrollmentRig(t, tokens.st, tokens.signer, nil)
	invitation := rig.invite(t, tokens.session)
	busy := true
	failTableReads(t, tokens.st.DB(), "cluster_invitations", func() error {
		if busy {
			return storeDatabaseBusy()
		}
		return nil
	})
	want := enrollmentAnswer{http.StatusServiceUnavailable, messages.ErrorClusterDatabaseBusy, "", true}
	watch := watchLedgers(t)
	rec := rig.claim(t, invitation)
	if got := codeOf(t, rec); got != want || rec.Header().Get("Retry-After") != "2" {
		t.Fatalf("claim: %+v, want %+v", got, want)
	}
	expectRefusalBeforeWork(t, watch, "POST "+certificatePath, messages.ErrorClusterDatabaseBusy)
	busy = false
	if rec := rig.claim(t, invitation); rec.Code != http.StatusCreated {
		t.Fatalf("the same claim once the database took it: %d %s", rec.Code, rec.Body)
	}
	busy = true
	watch.reset()
	if got := codeOf(t, rig.recover(t)); got != want {
		t.Fatalf("recover: %+v, want %+v", got, want)
	}
	expectRefusalBeforeWork(t, watch, "POST "+recoverPath, messages.ErrorClusterDatabaseBusy)
	busy = false
	if rec := rig.recover(t); rec.Code != http.StatusOK {
		t.Fatalf("recover: %d %s", rec.Code, rec.Body)
	}
}

// Releasing the expired admission at the address comes before the claim.
// A release the database did not take says nothing about the invitation, so
// it is never 403, which a joining member takes as final; it is a retryable
// 503 only while no revocation went out.
func TestAReleaseThatCouldNotBeMadeDoesNotRejectTheEnrollment(t *testing.T) {
	var release func(context.Context) error
	tokens := newTokenRig(t)
	rig := newEnrollmentRig(t, tokens.st, tokens.signer, func(d *ClusterEnrollmentDeps) {
		d.ReleaseExpiredAtAddress = func(ctx context.Context, _ string, _ time.Time) error { return release(ctx) }
	})
	invitation := rig.invite(t, tokens.session)
	unavailable := messages.WrapProductError(messages.ErrorClusterMembershipUnavailable, "not read", nil, storeLeaderChanging())
	notAdmitted := messages.Retryable(messages.ErrorClusterMemberNotReady, 2*time.Second, nil, "closed").
		Wrapping(errors.Join(store.ErrBusinessWritesClosed, store.ErrClusterAdmissionRejected))
	retry := enrollmentAnswer{http.StatusServiceUnavailable, ErrorClusterUnavailable, "", true}
	unknown := enrollmentAnswer{http.StatusInternalServerError, messages.ErrorClusterWriteOutcomeUnknown, ErrorClusterUnavailable, false}
	for _, tc := range []struct {
		name string
		err  error
		sent bool
		want enrollmentAnswer
	}{
		{"membership not read", unavailable, false, retry},
		{"database busy", storeDatabaseBusy(), false, retry},
		{"a busy answer the store did not classify", messages.NewProductError(messages.ErrorClusterDatabaseBusy, "busy", nil), false, retry},
		{"this member is not admitted", notAdmitted, false, retry},
		{"unclassified", errors.New("database is locked"), false, retry},
		{"leader changed under the revocation", fmt.Errorf("revoke: %w", storeLeaderChanging()), true, unknown},
		{"busy under the revocation", storeDatabaseBusy(), true, unknown},
		{"unclassified under the revocation", errors.New("connection reset"), true, unknown},
		{"the member to remove is this one", messages.NewProductError(messages.ErrorClusterMemberRemovalSelf, "self", nil), true, unknown},
		{"the revocation's COMMIT lost its answer", storeOutcomeUnknown(), true,
			enrollmentAnswer{http.StatusInternalServerError, messages.ErrorClusterWriteOutcomeUnknown, "", false}},
		{"a verdict", store.ErrClusterAdmissionRejected, false,
			enrollmentAnswer{http.StatusForbidden, ErrorClusterAdmissionRejected, "", false}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			release = func(ctx context.Context) error {
				if tc.sent {
					rpccontext.Sending(ctx, rpccontext.CallSend)
				}
				return tc.err
			}
			if got := codeOf(t, rig.claim(t, invitation)); got != tc.want {
				t.Fatalf("%+v, want %+v", got, tc.want)
			}
		})
	}
	release = func(context.Context) error { return nil }
	if rec := rig.claim(t, invitation); rec.Code != http.StatusCreated {
		t.Fatalf("the invitation no longer claims: %d %s", rec.Code, rec.Body)
	}
}

// Live members that cannot be read after a revocation went out leave the
// request's outcome unknown; before it, the request can be sent again.
func TestLiveMembersUnreadableAfterARevocationIsAnUnknownOutcome(t *testing.T) {
	sent := false
	tokens := newTokenRig(t)
	seed := strings.Repeat("a", 64)
	rig := newEnrollmentRig(t, tokens.st, tokens.signer, func(d *ClusterEnrollmentDeps) {
		d.ReleaseExpiredAtAddress = func(ctx context.Context, _ string, _ time.Time) error {
			if sent {
				rpccontext.Sending(ctx, rpccontext.CallSend)
			}
			return nil
		}
		d.LiveMembers = func(context.Context) ([]store.ClusterLiveMember, error) {
			return nil, errors.New("no member answered")
		}
	})
	invitation := rig.invite(t, tokens.session)
	if err := tokens.st.DB().Model(&store.ClusterInvitation{}).Where("cluster_id = ?", rig.clusterID).
		UpdateColumn("replaces_key_fingerprint", seed).Error; err != nil {
		t.Fatal(err)
	}
	if got, want := codeOf(t, rig.claim(t, invitation)), (enrollmentAnswer{http.StatusServiceUnavailable, ErrorClusterUnavailable, "", true}); got != want {
		t.Fatalf("before a revocation: %+v, want %+v", got, want)
	}
	sent = true
	if got, want := codeOf(t, rig.claim(t, invitation)), (enrollmentAnswer{http.StatusInternalServerError, messages.ErrorClusterWriteOutcomeUnknown, ErrorClusterUnavailable, false}); got != want {
		t.Fatalf("after a revocation: %+v, want %+v", got, want)
	}
}

// A certificate goes out only with the key it replaces read: without it the
// joining member would join beside the member it replaces.
func TestNoCertificateWithoutTheKeyItReplaces(t *testing.T) {
	tokens := newTokenRig(t)
	rig := newEnrollmentRig(t, tokens.st, tokens.signer, nil)
	if rec := rig.claim(t, rig.invite(t, tokens.session)); rec.Code != http.StatusCreated {
		t.Fatalf("claim: %d %s", rec.Code, rec.Body)
	}
	// The recovery reads the invitation twice: the approved host, then the
	// replaced key.
	reads := 0
	failTableReads(t, tokens.st.DB(), "cluster_invitations", func() error {
		if reads++; reads == 2 {
			return storeDatabaseBusy()
		}
		return nil
	})
	rec := rig.recover(t)
	if got, want := codeOf(t, rec), (enrollmentAnswer{http.StatusServiceUnavailable, messages.ErrorClusterDatabaseBusy, "", true}); got != want {
		t.Fatalf("%+v, want %+v", got, want)
	}
	if strings.Contains(rec.Body.String(), "CERTIFICATE") {
		t.Fatal("a certificate went out without the key it replaces")
	}
	if rec := rig.recover(t); rec.Code != http.StatusOK {
		t.Fatalf("recover: %d %s", rec.Code, rec.Body)
	}
}
