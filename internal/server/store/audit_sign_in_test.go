package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/server/auditlog"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/mfa"
)

func signInTestUser(t *testing.T, s *Store) *User {
	t.Helper()
	const password = "gpuworks-test-password-2026"
	if _, _, _, err := s.EnsureAdmin(SystemAudit(AuditSourceSeed, "tests.prepare"), "admin", password); err != nil {
		t.Fatal(err)
	}
	u, err := s.AuthenticateUser("admin", password)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

// A refusal that knows its account answers every question the plain one did.
func TestRefusedAccountKeepsErrorsIs(t *testing.T) {
	u := &User{ID: 7, TenantID: 3, Username: "ann"}
	lock := &AccountLockedError{Lock: AccountLock{Reason: LockReasonAdmin}}
	for _, plain := range []error{ErrNotFound, ErrUserDisabled, ErrTenantDisabled, lock} {
		err := refusedAccount(u, plain)
		for _, target := range []error{ErrNotFound, ErrUserDisabled, ErrTenantDisabled, ErrAccountLocked, ErrSignInTicketInvalid} {
			if errors.Is(err, target) != errors.Is(plain, target) {
				t.Errorf("%v: errors.Is(%v) = %v, not as before", plain, target, errors.Is(err, target))
			}
		}
		if PasswordCheckOutcome(err) != CheckRefused || err.Error() != plain.Error() {
			t.Errorf("%v: outcome %v, text %q", plain, PasswordCheckOutcome(err), err)
		}
		was, before := AccountRefusalError(plain)
		is, now := AccountRefusalError(err)
		if before != now || now && (is.Code() != was.Code() || len(is.Params()) != len(was.Params())) {
			t.Errorf("%v: the product error is %v, want %v", plain, is, was)
		}
		var known *RefusedAccount
		if !errors.As(err, &known) || known.ID != 7 || known.Tenant != 3 || known.Username != "ann" {
			t.Errorf("%v: account %+v", plain, known)
		}
	}
}

// The store knows the account only of a refusal: neither an unknown name nor a
// store that failed names one.
func TestAuthenticateUserNamesTheAccountItRefuses(t *testing.T) {
	s := newTestStore(t)
	u := signInTestUser(t, s)
	var known *RefusedAccount
	if got, err := s.AuthenticateUser("admin", "wrong"); got != nil || !errors.Is(err, ErrNotFound) || !errors.As(err, &known) || known.ID != u.ID {
		t.Errorf("a wrong password = %v, %v", got, err)
	}
	if got, err := s.AuthenticateUser("nobody", "wrong"); got != nil || !errors.Is(err, ErrNotFound) || errors.As(err, &known) {
		t.Errorf("an unknown name = %v, %v", got, err)
	}
}

// Opening and ending a session record the account and the session's reference
// wherever the events are; ending one that is gone is no change.
func TestSessionsRecordTheirEvents(t *testing.T) {
	for _, k := range everyAuditStore(t) {
		t.Run(k.name, func(t *testing.T) {
			u := signInTestUser(t, k.s)
			had := len(k.events())
			a := Audit{Tenant: u.TenantID, ActorKind: AuditActorSession, ActorUserID: u.ID, ActorName: u.Username, Action: auth.AuditSignIn}
			_, session, err := k.s.CreateManagementSession(t.Context(), a, u, time.Hour, time.Hour)
			if err != nil {
				t.Fatal(err)
			}
			out := Audit{ActorKind: AuditActorSession, Action: auth.AuditSignOut, Mark: &AuditMark{}}
			if err := k.s.DeleteManagementSession(out, session.TokenHash); err != nil || !out.Mark.Recorded() {
				t.Fatalf("sign out = %v, recorded %v", err, out.Mark.Recorded())
			}
			out.Mark = &AuditMark{}
			if err := k.s.DeleteManagementSession(out, session.TokenHash); err != nil || !out.Mark.Unchanged() {
				t.Fatalf("again = %v, unchanged %v", err, out.Mark.Unchanged())
			}
			// The socket on a member's host opens one for its caller.
			if _, _, err := k.s.CreateManagementSession(t.Context(), SystemAudit(AuditSourceAdminSession, auth.AuditSignIn), u, time.Hour, time.Hour); err != nil {
				t.Fatal(err)
			}
			got := k.events()[had:]
			if len(got) != 3 {
				t.Fatalf("events = %+v, want three", got)
			}
			ref := auth.SessionRef(session.TokenHash)
			for i, e := range got {
				if e.ObjectKind != auditObjectUser || e.ObjectID != auditID(u.ID) || e.ObjectName != "admin" || e.TenantID != 1 || e.Result != auditlog.ResultOK {
					t.Errorf("event %d = %+v", i, e)
				}
				if i < 2 && (e.CredentialRef != ref || e.ActorUserID != u.ID || e.ActorName != "admin") {
					t.Errorf("event %d = %+v, want the session %s", i, e, ref)
				}
			}
			if e := got[2]; e.ActorKind != auditlog.ActorSystem || e.ActorName != AuditSourceAdminSession || e.CredentialRef == "" || e.CredentialRef == ref {
				t.Errorf("the local administrator's session = %+v", e)
			}
		})
	}
}

// In the main database a session and its event exist together or not at all.
func TestASessionIsRolledBackWithItsEvent(t *testing.T) {
	s := newAuditStore(t)
	u := signInTestUser(t, s)
	_, session, err := s.CreateManagementSession(t.Context(), SystemAudit(AuditSourceSeed, "tests.prepare"), u, time.Hour, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DB().Exec(`CREATE TRIGGER fail_events AFTER INSERT ON audit_events BEGIN SELECT RAISE(ABORT, 'injected'); END`).Error; err != nil {
		t.Fatal(err)
	}
	sub := s.Bus.Subscribe(4, "management-session")
	defer sub.Close()
	a := SystemAudit(AuditSourceSeed, "tests.write")
	if raw, _, err := s.CreateManagementSession(t.Context(), a, u, time.Hour, time.Hour); err == nil || raw != "" {
		t.Errorf("a session without its event = %v", err)
	}
	if err := s.DeleteManagementSession(a, session.TokenHash); err == nil {
		t.Error("a sign-out without its event succeeded")
	}
	if _, _, err := s.ManagementSessionByHash(session.TokenHash); err != nil {
		t.Errorf("the session is gone: %v", err)
	}
	var n int64
	if err := s.DB().Model(&ManagementSession{}).Count(&n).Error; err != nil || n != 1 {
		t.Errorf("%d sessions, %v, want the first", n, err)
	}
	select {
	case e := <-sub.C():
		t.Errorf("a sign-out that did not happen was published: %+v", e)
	default:
	}
}

// Without audit events a sign-out reads nothing, and a throttled sign-in finds
// nobody.
func TestSignInsWithoutAuditReadNothingMore(t *testing.T) {
	s := newTestStore(t)
	u := signInTestUser(t, s)
	_, session, err := s.CreateManagementSession(t.Context(), Audit{}, u, time.Hour, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	reads := 0
	for _, db := range []*gorm.DB{s.db, s.reader()} {
		_ = db.Callback().Query().After("gorm:query").Replace("test:reads", func(*gorm.DB) { reads++ })
	}
	if err := s.DeleteManagementSession(Audit{}, session.TokenHash); err != nil {
		t.Fatal(err)
	}
	if got := s.InTenant(DefaultTenantID).ThrottledAccount(context.Background(), "admin", "192.0.2.1"); got != nil || reads != 0 {
		t.Errorf("found %+v after %d reads", got, reads)
	}
}

// What people do to their own account is recorded with the write, wherever the
// events are, and rolled back with it in the main database.
func TestOwnAccountWritesRecordTheirEvents(t *testing.T) {
	const next = "gpuworks-new-test-password-2026"
	at := time.Now().Add(-time.Hour)
	writes := func(t *testing.T, s *Store) []struct {
		action string
		do     func(Audit) error
	} {
		box, err := auth.NewSecretbox("audit-own-account")
		if err != nil {
			t.Fatal(err)
		}
		s.SetSecretbox(box)
		u := signInTestUser(t, s)
		in := s.InTenant(u.TenantID)
		e, err := in.BeginTOTPEnrollment(u.ID, at)
		if err != nil {
			t.Fatal(err)
		}
		return []struct {
			action string
			do     func(Audit) error
		}{
			{auth.AuditNoticesRead, func(a Audit) error { return in.MarkNoticesRead(a, u.ID, []string{"cve-1"}, at) }},
			{auth.AuditDisplayName, func(a Audit) error { _, err := in.SetOwnDisplayName(a, u.ID, "Ann"); return err }},
			{auth.AuditMFAEnrollConfirm, func(a Audit) error {
				return in.EnableTOTP(a, u.ID, e.Token, totpCodeAt(t, e.Secret, at), at)
			}},
			{auth.AuditPasswordAccepted, func(a Audit) error { _, _, _, err := in.BeginMFAChallenge(a, u, at); return err }},
			{auth.AuditMFARemove, func(a Audit) error {
				later := at.Add(5 * time.Minute)
				return in.RemoveMFA(a, u.ID, mfa.MethodTOTP, totpCodeAt(t, e.Secret, later), later)
			}},
			{auth.AuditPassword, func(a Audit) error { return in.SetUserPassword(a, u.Username, next) }},
		}
	}
	for _, k := range everyAuditStore(t) {
		t.Run(k.name, func(t *testing.T) {
			all := writes(t, k.s)
			had := len(k.events())
			for _, w := range all {
				a := SystemAudit(AuditSourceSeed, w.action)
				a.Mark = &AuditMark{}
				if err := w.do(a); err != nil || !a.Mark.Recorded() {
					t.Fatalf("%s = %v, recorded %v", w.action, err, a.Mark.Recorded())
				}
			}
			got := k.events()[had:]
			if len(got) != len(all) {
				t.Fatalf("%d events, want %d: %+v", len(got), len(all), got)
			}
			for i, e := range got {
				if e.Action != all[i].action || e.ObjectKind != auditObjectUser || e.ObjectID != "1" || e.ObjectName != "admin" || e.Result != auditlog.ResultOK {
					t.Errorf("event %d = %+v, want %s", i, e, all[i].action)
				}
			}
			for _, again := range all[:2] { // the same notices, the same name
				a := SystemAudit(AuditSourceSeed, again.action)
				a.Mark = &AuditMark{}
				if err := again.do(a); err != nil || !a.Mark.Unchanged() {
					t.Errorf("%s again = %v, unchanged %v", again.action, err, a.Mark.Unchanged())
				}
			}
			if n := len(k.events()) - had; n != len(all) {
				t.Errorf("%d events after writes that changed nothing", n)
			}
		})
	}
	t.Run("without audit events", func(t *testing.T) {
		for _, w := range writes(t, newTestStore(t)) {
			if err := w.do(Audit{}); err != nil {
				t.Errorf("%s = %v", w.action, err)
			}
		}
	})
}
