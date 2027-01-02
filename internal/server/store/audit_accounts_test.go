package store

import (
	"errors"
	"maps"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/auditlog"
	"gpuworks.ai/gpuworks/internal/server/auditlog/auditlogtest"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/mfa"
)

// administeredAccount is an account of tenant 2 of s with a session, an API
// key, a second factor and an external identity.
func administeredAccount(t *testing.T, s *Store) (in *TenantStore, u *User, session *ManagementSession) {
	t.Helper()
	box, err := auth.NewSecretbox("audit-accounts")
	if err != nil {
		t.Fatal(err)
	}
	s.SetSecretbox(box)
	if err := s.DB().Create(&Tenant{ID: 2, Slug: "second", Name: "Second"}).Error; err != nil {
		t.Fatal(err)
	}
	by := SystemAudit(AuditSourceSeed, "tests.prepare")
	in = s.InTenant(2)
	if u, err = in.CreateLocalUser(by, "ann", "", "gpuworks-test-password-2026"); err != nil {
		t.Fatal(err)
	}
	if _, session, err = s.CreateManagementSession(t.Context(), by, u, time.Hour, time.Hour); err != nil {
		t.Fatal(err)
	}
	if _, err := in.CreateAPIKey(SystemAudit(AuditSourceSeed, "tests.prepare"), "ann-key", u.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := in.LinkIdentity(by, u.ID, "acme", "subject-1"); err != nil {
		t.Fatal(err)
	}
	at := time.Now().Add(-time.Hour)
	e, err := in.BeginTOTPEnrollment(u.ID, at)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := in.EnableTOTP(by, u.ID, e.Token, totpCodeAt(t, e.Secret, at), at); err != nil {
		t.Fatal(err)
	}
	return in, u, session
}

// accountWrite is one thing an administrator does to an account. off are the
// statements it runs without audit events, as it did before there were any.
type accountWrite struct {
	name string
	do   func(Audit) error
	off  map[string]int
	// reads is one more read with audit events, of the account's name.
	reads bool
	// repeats says that doing it again changes nothing.
	repeats bool
}

func accountWrites(in *TenantStore, id uint) []accountWrite {
	return []accountWrite{
		{name: "display name", repeats: true, off: map[string]int{"query": 1, "update": 1},
			do: func(a Audit) error { _, err := in.SetUserDisplayName(a, id, "Ann"); return err }},
		{name: "link", off: map[string]int{"query": 2, "create": 1},
			do: func(a Audit) error { _, err := in.LinkIdentity(a, id, "other", "subject-2"); return err }},
		{name: "unlink", reads: true, off: map[string]int{"query": 1, "delete": 1},
			do: func(a Audit) error { _, err := in.UnlinkIdentity(a, id, 1); return err }},
		{name: "revoke keys", repeats: true, off: map[string]int{"query": 2, "update": 1},
			do: func(a Audit) error { _, _, err := in.RevokeUserAPIKeys(a, id); return err }},
		{name: "reset second factor", repeats: true, off: map[string]int{"query": 2, "delete": 5},
			do: func(a Audit) error { _, err := in.ResetUserMFA(a, 99, id); return err }},
		{name: "grant", repeats: true, off: map[string]int{"query": 1, "update": 1},
			do: func(a Audit) error { _, err := in.GrantAdmin(a, id); return err }},
		{name: "revoke", repeats: true, off: map[string]int{"query": 1, "update": 1},
			do: func(a Audit) error { _, err := in.RevokeAdmin(a, id); return err }},
		{name: "lock", repeats: true, off: map[string]int{"query": 2, "update": 1, "delete": 2},
			do: func(a Audit) error { _, err := in.LockUser(a, id, LockReasonPolicy, nil); return err }},
		{name: "unlock", repeats: true, off: map[string]int{"query": 1, "update": 1},
			do: func(a Audit) error { _, err := in.UnlockUser(a, id); return err }},
		{name: "disable", repeats: true, off: map[string]int{"query": 2, "update": 1, "delete": 2},
			do: func(a Audit) error { _, err := in.DisableUser(a, id); return err }},
		{name: "enable", repeats: true, off: map[string]int{"query": 1, "update": 1},
			do: func(a Audit) error { _, err := in.EnableUser(a, id); return err }},
		{name: "reset password", off: map[string]int{"query": 2, "update": 1, "delete": 2},
			do: func(a Audit) error {
				_, err := in.ResetUserPassword(a, 99, id, "gpuworks-other-password-2026")
				return err
			}},
		{name: "create", off: map[string]int{"query": 2, "create": 1},
			do: func(a Audit) error { _, err := in.CreateLocalUser(a, "bob", "", ""); return err }},
	}
}

// Each write of an administrator to an account leaves one event on it, in its
// tenant and not the administrator's, wherever the events are. Doing it again
// leaves none.
func TestAccountAdministrationRecordsItsEvents(t *testing.T) {
	for _, k := range everyAuditStore(t) {
		t.Run(k.name, func(t *testing.T) {
			in, u, _ := administeredAccount(t, k.s)
			for _, w := range accountWrites(in, u.ID) {
				a, had := testAudit(), len(k.events())
				a.Mark = &AuditMark{}
				if err := w.do(a); err != nil || !a.Mark.Recorded() {
					t.Fatalf("%s = %v, recorded %v", w.name, err, a.Mark.Recorded())
				}
				id, name := u.ID, "ann"
				if w.name == "create" {
					id, name = u.ID+1, "bob"
				}
				got := k.events()[had:]
				if len(got) != 1 || got[0].TenantID != 2 || got[0].ObjectKind != auditObjectUser || got[0].ObjectID != auditID(id) ||
					got[0].ObjectName != name || got[0].Result != auditlog.ResultOK || got[0].ActorUserID != 1 {
					t.Errorf("%s left %+v", w.name, got)
				}
				if !w.repeats {
					continue
				}
				a.Mark = &AuditMark{}
				if err := w.do(a); err != nil || !a.Mark.Unchanged() || len(k.events()) != had+1 {
					t.Errorf("%s again = %v, unchanged %v, %d events more", w.name, err, a.Mark.Unchanged(), len(k.events())-had-1)
				}
			}
		})
	}
}

// Unlocking an account whose lock has expired clears what is stored of it: that
// is recorded, though the account's state is the same and nothing is announced.
func TestUnlockingAnExpiredLockIsRecorded(t *testing.T) {
	for _, k := range everyAuditStore(t) {
		t.Run(k.name, func(t *testing.T) {
			in, u, _ := administeredAccount(t, k.s)
			past := time.Now().UTC().Add(-time.Hour)
			if err := k.s.DB().Model(&User{}).Where("id = ?", u.ID).Updates(map[string]any{
				"locked_at": past, "locked_until": past.Add(time.Minute), "lock_reason": LockReasonPolicy}).Error; err != nil {
				t.Fatal(err)
			}
			sub := k.s.Bus.Subscribe(4, AccountStateTopic)
			defer sub.Close()
			had := len(k.events())
			if _, err := in.UnlockUser(testAudit(), u.ID); err != nil {
				t.Fatal(err)
			}
			if n := len(k.events()) - had; n != 1 {
				t.Errorf("%d events, want one", n)
			}
			select {
			case e := <-sub.C():
				t.Errorf("announced %+v", e)
			default:
			}
		})
	}
}

// Locking again for another reason, or an account that has a session again, is
// a change.
func TestLockingAgainIsRecordedOnlyWhenItChangesSomething(t *testing.T) {
	s := newAuditStore(t)
	in, u, _ := administeredAccount(t, s)
	until := time.Now().Add(time.Hour)
	later := until.Add(time.Hour)
	for i, c := range []struct {
		reason   string
		until    *time.Time
		recorded bool
	}{
		{LockReasonPolicy, nil, true}, {LockReasonPolicy, nil, false}, {LockReasonSecurity, nil, true}, {LockReasonSecurity, &until, true},
		{LockReasonSecurity, &until, false}, {LockReasonSecurity, &later, true}, {LockReasonSecurity, nil, true},
	} {
		a := testAudit()
		a.Mark = &AuditMark{}
		if _, err := in.LockUser(a, u.ID, c.reason, c.until); err != nil || a.Mark.Recorded() != c.recorded || a.Mark.Unchanged() == c.recorded {
			t.Errorf("lock %d = %v, recorded %v, unchanged %v, want recorded %v", i, err, a.Mark.Recorded(), a.Mark.Unchanged(), c.recorded)
		}
	}
}

// Without audit events the writes run the statements they always ran; with
// them, one read and one insert more, and the account's name where the write
// has not read it.
func TestAccountAdministrationAddsNoStatementWhenOff(t *testing.T) {
	off := newTestStore(t)
	defer off.Close()
	for name, s := range map[string]*Store{"off": off, "on": newAuditStore(t)} {
		in, u, _ := administeredAccount(t, s)
		counts := countStatements(t, s)
		for _, w := range accountWrites(in, u.ID) {
			want := maps.Clone(w.off)
			if s != off {
				want["query"]++
				want["create"]++
				if w.reads {
					want["query"]++
				}
			}
			clear(counts)
			if err := w.do(testAudit()); err != nil {
				t.Fatalf("%s, audit %s: %v", w.name, name, err)
			}
			delete(counts, "row") // of the tenant guard, in builds with its tag
			if !maps.Equal(counts, want) {
				t.Errorf("%s, audit %s ran %v, want %v", w.name, name, counts, want)
			}
		}
	}
}

// Taking access away does not wait for another storage of the events: the
// session is gone and its streams are told while the append waits.
func TestSessionsEndBeforeABlockedAuditStorageIsAsked(t *testing.T) {
	for name, do := range map[string]func(*TenantStore, uint) error{
		"disable": func(in *TenantStore, id uint) error { _, err := in.DisableUser(testAudit(), id); return err },
		"lock": func(in *TenantStore, id uint) error {
			_, err := in.LockUser(testAudit(), id, LockReasonSecurity, nil)
			return err
		},
		"reset password": func(in *TenantStore, id uint) error {
			_, err := in.ResetUserPassword(testAudit(), 99, id, "gpuworks-other-password-2026")
			return err
		},
		"reset second factor": func(in *TenantStore, id uint) error { _, err := in.ResetUserMFA(testAudit(), 99, id); return err },
	} {
		t.Run(name, func(t *testing.T) {
			memory := &auditlogtest.Memory{}
			s := auditStoreOn(t, memory)
			in, u, session := administeredAccount(t, s)
			had := len(memory.Events())
			release := memory.Block(auditlogtest.OpAppend)
			defer release()
			sub := s.Bus.Subscribe(4, "management-session")
			defer sub.Close()
			done := make(chan error, 1)
			go func() { done <- do(in, u.ID) }()
			select {
			case <-sub.C():
			case err := <-done:
				t.Fatalf("returned before its event was taken: %v", err)
			case <-time.After(auditAppendLimit):
				t.Fatal("the streams were not told while the append waits")
			}
			if _, _, err := s.ManagementSessionByHash(session.TokenHash); !errors.Is(err, ErrNotFound) {
				t.Errorf("the session = %v, want it gone", err)
			}
			release()
			if err := <-done; err != nil || len(memory.Events()) != had+1 {
				t.Errorf("the write = %v, %d events more", err, len(memory.Events())-had)
			}
		})
	}
}

// When nobody knows whether a write was committed, this process does not go on
// serving credentials it had cached.
func TestCachedCredentialsAreDroppedAfterAnUnknownCommit(t *testing.T) {
	for _, name := range []string{"disable", "lock", "grant", "revoke keys"} {
		t.Run(name, func(t *testing.T) {
			s := newAuditStore(t)
			in, u, _ := administeredAccount(t, s)
			token, _, err := in.CreatePlatformToken(SystemAudit(AuditSourceSeed, "tests.prepare"), u.ID, "ci", PlatformTokenRead, nil)
			if err != nil {
				t.Fatal(err)
			}
			key, err := in.CreateAPIKey(SystemAudit(AuditSourceSeed, "tests.prepare"), "cached", u.ID)
			if err != nil {
				t.Fatal(err)
			}
			tokenRole := func() string {
				_, owner, err := s.VerifyPlatformToken(token)
				if err != nil {
					return "refused"
				}
				return owner.Role
			}
			keyRole := func() string {
				id, err := s.ResolveAPIKey(key)
				if err != nil {
					return "refused"
				}
				return id.Role
			}
			if tokenRole() != memberRole || keyRole() != memberRole { // now cached
				t.Fatalf("token %s, key %s", tokenRole(), keyRole())
			}
			had := len(storedAudit(t, s))
			failure, repair := failCommits(t, s, true)
			for _, w := range accountWrites(in, u.ID) {
				if w.name == name {
					err = w.do(testAudit())
				}
			}
			repair()
			if !errors.Is(err, failure) {
				t.Fatalf("the write = %v", err)
			}
			want := map[string][2]string{"disable": {"refused", "refused"}, "lock": {"refused", memberRole},
				"grant": {auth.RoleAdmin, auth.RoleAdmin}, "revoke keys": {memberRole, "refused"}}[name]
			if got := [2]string{tokenRole(), keyRole()}; got != want {
				t.Errorf("token and key = %v, want %v", got, want)
			}
			if n := len(storedAudit(t, s)); n != had+1 { // in the transaction that was kept
				t.Errorf("%d events, want one more than %d", n, had)
			}
		})
	}
}

// A refused write of an account leaves neither a change nor an event, and marks
// nothing.
func TestRefusedAccountAdministrationRecordsNothing(t *testing.T) {
	s := newAuditStore(t)
	admin := signInTestUser(t, s)
	in, u, _ := administeredAccount(t, s)
	had := len(storedAudit(t, s))
	first := s.InTenant(DefaultTenantID)
	for name, c := range map[string]struct {
		do   func(Audit) error
		want error
	}{
		"the last administrator":          {func(a Audit) error { _, err := first.DisableUser(a, admin.ID); return err }, ErrLastLocalAdmin},
		"a platform administrator's role": {func(a Audit) error { _, err := first.RevokeAdmin(a, admin.ID); return err }, ErrPlatformAdminRoleFixed},
		"another tenant's account":        {func(a Audit) error { _, err := first.UnlockUser(a, u.ID); return err }, ErrNotFound},
		"a name that is taken":            {func(a Audit) error { _, err := in.CreateLocalUser(a, "ann", "", ""); return err }, ErrUsernameTaken},
		"an identity that is linked":      {func(a Audit) error { _, err := in.LinkIdentity(a, u.ID, "acme", "subject-1"); return err }, ErrIdentityTaken},
		"another account's identity":      {func(a Audit) error { _, err := in.UnlinkIdentity(a, u.ID+1, 1); return err }, ErrNotFound},
		"one's own second factor":         {func(a Audit) error { _, err := first.ResetUserMFA(a, admin.ID, admin.ID); return err }, ErrOwnMFAReset},
	} {
		a := testAudit()
		a.Mark = &AuditMark{}
		if err := c.do(a); !errors.Is(err, c.want) || a.Mark.Recorded() || a.Mark.Unchanged() {
			t.Errorf("%s = %v (mark %+v), want %v", name, err, a.Mark, c.want)
		}
	}
	if n := len(storedAudit(t, s)); n != had {
		t.Errorf("%d events after refusals, want %d", n, had)
	}
	if methods, err := in.MFAMethods(u.ID); err != nil || len(methods) != 2 || methods[0] != mfa.MethodTOTP || methods[1] != mfa.MethodRecoveryCode {
		t.Errorf("ann's second factors = %v, %v", methods, err)
	}
}
