package store

import (
	"errors"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/accounts"
	"gpuworks.ai/gpuworks/internal/server/auditlog"
	"gpuworks.ai/gpuworks/internal/server/auditlog/auditlogtest"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// The store's account errors become the codes a connector reads; the taken
// username is named, and an unknown error passes through.
func TestAccountStoreErrorsBecomeProductCodes(t *testing.T) {
	for err, want := range map[error]string{
		ErrNotFound:         messages.ErrorExternalIdentityNotFound,
		ErrProtectedAccount: messages.ErrorIdentityProtectedUser,
		ErrUsernameTaken:    messages.ErrorIdentityUsernameTaken,
		ErrIdentityTaken:    messages.ErrorExternalIdentityTaken,
		ErrInvalidIdentity:  messages.ErrorExternalIdentityInvalid,
	} {
		var pe *messages.ProductError
		if got := accountError(err, "alice"); !errors.As(got, &pe) || pe.Code() != want {
			t.Fatalf("%v = %v, want %s", err, got, want)
		}
	}
	var pe *messages.ProductError
	if !errors.As(accountError(ErrUsernameTaken, "alice"), &pe) || pe.Params()["username"] != "alice" {
		t.Fatalf("a taken username names no username: %v", pe)
	}
	other := errors.New("database is locked")
	if got := accountError(other, ""); got != other {
		t.Fatalf("an unknown error became %v", got)
	}
	if accountError(nil, "") != nil {
		t.Fatal("nil became an error")
	}
}

// Every linked-account operation records one extension audit event in the
// account's tenant, raises the request's mark, never leaks the external
// subject, and writes nothing when repeated as a no-op directory sync.
func TestLinkedAccountOperationsAuditAndNoOpSync(t *testing.T) {
	const subjectSentinel = "sub-secret-sentinel-987654"
	for _, k := range everyAuditStore(t) {
		t.Run(k.name, func(t *testing.T) {
			if err := k.s.DB().Create(&Tenant{ID: 2, Slug: "second", Name: "Second"}).Error; err != nil {
				t.Fatal(err)
			}
			reg := accounts.NewRegistry(k.s.AccountsStore(), "", nil)
			if err := reg.Declare("corp_dir", "corp"); err != nil {
				t.Fatal(err)
			}
			mark := &AuditMark{}
			origin := accounts.Origin{RequestID: "req-dir-1", ClientAddr: "198.51.100.7", PeerAddr: "192.0.2.10", Mark: mark}
			// Order of In and ForRequest must not matter.
			a := reg.For("corp_dir").ForRequest(origin).In(2)
			b := reg.For("corp_dir").In(2).ForRequest(origin)

			had := len(k.events())
			acct, err := a.Upsert("corp", subjectSentinel, accounts.Profile{Username: "carol", DisplayName: "Carol"})
			if err != nil {
				t.Fatal(err)
			}
			if !mark.Recorded() {
				t.Fatal("Upsert create did not raise mark")
			}
			got := k.events()[had:]
			if len(got) != 1 || got[0].TenantID != 2 || got[0].ActorKind != AuditActorExtension || got[0].ActorName != "corp_dir" ||
				got[0].Action != auth.AuditUserCreate || got[0].ObjectKind != auditObjectUser || got[0].ObjectID != auditID(acct.UserID) ||
				got[0].ObjectName != "carol" || got[0].Result != auditlog.ResultOK ||
				got[0].RequestID != "req-dir-1" || got[0].ClientAddr != "198.51.100.7" || got[0].PeerAddr != "192.0.2.10" {
				t.Fatalf("create event = %+v", got)
			}

			// No-op sync: Upsert with identical username and display name writes nothing.
			noOpMark := &AuditMark{}
			noOp := reg.For("corp_dir").In(2).ForRequest(accounts.Origin{RequestID: "req-noop", Mark: noOpMark})
			had = len(k.events())
			if _, err := noOp.Upsert("corp", subjectSentinel, accounts.Profile{Username: "carol", DisplayName: "Carol"}); err != nil {
				t.Fatal(err)
			}
			if len(k.events()) != had || !noOpMark.Unchanged() || noOpMark.Recorded() {
				t.Fatalf("no-op upsert left %d events, unchanged=%v recorded=%v", len(k.events())-had, noOpMark.Unchanged(), noOpMark.Recorded())
			}

			// Upsert changing both username and display name leaves two events.
			had = len(k.events())
			if _, err := b.Upsert("corp", subjectSentinel, accounts.Profile{Username: "carol.new", DisplayName: "Carol New"}); err != nil {
				t.Fatal(err)
			}
			got = k.events()[had:]
			if len(got) != 2 || got[0].Action != auth.AuditUserRename || got[0].ObjectName != "carol.new" ||
				got[1].Action != auth.AuditUserSetDisplayName || got[1].ObjectName != "carol.new" {
				t.Fatalf("rename + display name events = %+v", got)
			}

			// Disable, repeat disable (no-op), enable, repeat enable (no-op).
			for _, step := range []struct {
				name   string
				do     func() error
				action string
				want   int
			}{
				{"disable", func() error { return a.Disable("corp", subjectSentinel) }, auth.AuditUserDisable, 1},
				{"disable again", func() error { return a.Disable("corp", subjectSentinel) }, "", 0},
				{"enable", func() error { return a.Enable("corp", subjectSentinel) }, auth.AuditUserEnable, 1},
				{"enable again", func() error { return a.Enable("corp", subjectSentinel) }, "", 0},
				{"lock", func() error { return a.Lock("corp", subjectSentinel, nil, LockReasonPolicy) }, auth.AuditUserLock, 1},
				{"lock again", func() error { return a.Lock("corp", subjectSentinel, nil, LockReasonPolicy) }, "", 0},
				{"unlock", func() error { return a.Unlock("corp", subjectSentinel) }, auth.AuditUserUnlock, 1},
				{"unlock again", func() error { return a.Unlock("corp", subjectSentinel) }, "", 0},
			} {
				stepMark := &AuditMark{}
				a = reg.For("corp_dir").In(2).ForRequest(accounts.Origin{RequestID: "req-" + step.name, Mark: stepMark})
				had = len(k.events())
				if err := step.do(); err != nil {
					t.Fatalf("%s: %v", step.name, err)
				}
				ev := k.events()[had:]
				if len(ev) != step.want {
					t.Fatalf("%s left %d events, want %d: %+v", step.name, len(ev), step.want, ev)
				}
				if step.want == 0 && (!stepMark.Unchanged() || stepMark.Recorded()) {
					t.Errorf("%s: unchanged=%v recorded=%v", step.name, stepMark.Unchanged(), stepMark.Recorded())
				}
				if step.want == 1 && (!stepMark.Recorded() || ev[0].Action != step.action || ev[0].TenantID != 2 || ev[0].ActorKind != AuditActorExtension || ev[0].ActorName != "corp_dir") {
					t.Errorf("%s: event=%+v recorded=%v", step.name, ev[0], stepMark.Recorded())
				}
			}

			// Revoke sessions: 0 sessions = unchanged, >0 sessions = one auth.sign_out event.
			had = len(k.events())
			if n, err := a.RevokeSessions("corp", subjectSentinel); err != nil || n != 0 || len(k.events()) != had {
				t.Fatalf("revoke with no sessions = %d %v, %d events", n, err, len(k.events())-had)
			}
			u, err := k.s.InTenant(2).UserByID(acct.UserID)
			if err != nil {
				t.Fatal(err)
			}
			if _, _, err := k.s.CreateManagementSession(t.Context(), SystemAudit(AuditSourceSeed, "tests.prepare"), u, time.Hour, time.Hour); err != nil {
				t.Fatal(err)
			}
			had = len(k.events())
			if n, err := a.RevokeSessions("corp", subjectSentinel); err != nil || n != 1 {
				t.Fatalf("revoke with one session = %d %v", n, err)
			}
			got = k.events()[had:]
			if len(got) != 1 || got[0].Action != auth.AuditSignOut || got[0].ObjectKind != auditObjectUser || got[0].ObjectID != auditID(acct.UserID) || got[0].TenantID != 2 {
				t.Fatalf("revoke event = %+v", got)
			}

			// Sentinel check: external subject must not appear in any column of any event.
			for _, ev := range k.events() {
				for _, col := range []string{ev.ActorName, ev.OnBehalfOf, ev.Action, ev.ObjectKind, ev.ObjectID, ev.ObjectName, ev.Code, ev.RequestID, ev.ClientAddr, ev.PeerAddr, ev.CredentialRef} {
					if strings.Contains(col, subjectSentinel) {
						t.Errorf("subject sentinel leaked into audit column %q of %+v", col, ev)
					}
				}
			}
		})
	}
}

// On the main storage, a failure while inserting the audit event rolls back
// the linked-account write as well.
func TestLinkedAccountWriteRollsBackWhenAuditInsertFails(t *testing.T) {
	s := newAuditStore(t)
	reg := accounts.NewRegistry(s.AccountsStore(), "", nil)
	if err := reg.Declare("corp_dir", "corp"); err != nil {
		t.Fatal(err)
	}
	a := reg.For("corp_dir")
	if err := s.DB().Exec(`CREATE TRIGGER fail_audit AFTER INSERT ON audit_events BEGIN SELECT RAISE(ABORT, 'injected'); END`).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := a.Upsert("corp", "sub-1", accounts.Profile{Username: "carol"}); err == nil {
		t.Fatal("Upsert succeeded though audit insert failed")
	}
	if _, _, err := s.InTenant(DefaultTenantID).LinkedAccount("corp", "sub-1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("rolled-back account left link: %v", err)
	}
}

// Unknown commit outcomes on accountStore append one failed event with
// CLUSTER_WRITE_OUTCOME_UNKNOWN: naming the account when known before the
// write, or the identity source for a create, and never the subject.
func TestAccountStoreUnknownOutcomeAppendsFailedEvent(t *testing.T) {
	const subjectSentinel = "sub-unknown-commit-secret"
	memory := &auditlogtest.Memory{}
	s := auditStoreOn(t, memory)
	u, _, err := s.InTenant(DefaultTenantID).CreateExternalUser(SystemAudit(AuditSourceSeed, "tests.prepare"), "bob", "corp", subjectSentinel)
	if err != nil {
		t.Fatal(err)
	}
	as := s.AccountsStore().As("corp_dir", accounts.Origin{RequestID: "req-unk", ClientAddr: "198.51.100.9"}).(accountStore)

	had := len(memory.Events())
	as.unknownOutcome(as.audit(auth.AuditUserCreate), "corp", subjectSentinel, false, ErrStopWriteOutcomeUnknown)
	as.unknownOutcome(as.audit(auth.AuditUserDisable), "corp", subjectSentinel, true, ErrStopWriteOutcomeUnknown)
	// Non-unknown errors append nothing.
	as.unknownOutcome(as.audit(auth.AuditUserDisable), "corp", subjectSentinel, true, errors.New("boom"))

	got := memory.Events()[had:]
	if len(got) != 2 {
		t.Fatalf("got %d unknown-outcome events, want 2: %+v", len(got), got)
	}
	if got[0].Action != auth.AuditUserCreate || got[0].ObjectKind != auditObjectIdentitySource || got[0].ObjectID != "corp" ||
		got[0].Result != AuditResultFailed || got[0].Code != messages.ErrorClusterWriteOutcomeUnknown || got[0].ActorName != "corp_dir" {
		t.Errorf("create unknown outcome = %+v", got[0])
	}
	if got[1].Action != auth.AuditUserDisable || got[1].ObjectKind != auditObjectUser || got[1].ObjectID != auditID(u.ID) || got[1].ObjectName != "bob" ||
		got[1].Result != AuditResultFailed || got[1].Code != messages.ErrorClusterWriteOutcomeUnknown {
		t.Errorf("disable unknown outcome = %+v", got[1])
	}
	for _, ev := range got {
		if strings.Contains(ev.ObjectID, subjectSentinel) || strings.Contains(ev.ObjectName, subjectSentinel) {
			t.Errorf("subject leaked: %+v", ev)
		}
	}
}
