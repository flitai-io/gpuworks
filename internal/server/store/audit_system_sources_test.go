package store

import (
	"errors"
	"maps"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/auditlog"
	"gpuworks.ai/gpuworks/internal/server/auth"
)

// First-start seeding (EnsureAdmin and EnsureDefaultAPIKey) leaves one event
// when it creates the row and none on a later start; RecoverUserPassword leaves
// one with source reset_password. No secret appears in any column.
func TestSystemSourcesRecordTheirEvents(t *testing.T) {
	const (
		bootstrapPassword = "bootstrap-Password-2026-x"
		recoveredPassword = "recovered-Password-2026-y"
	)
	for _, k := range everyAuditStore(t) {
		t.Run(k.name, func(t *testing.T) {
			a := SystemAudit(AuditSourceSeed, auth.AuditUserCreate)
			a.Mark = &AuditMark{}
			if _, _, created, err := k.s.EnsureAdmin(a, "admin", bootstrapPassword); err != nil || !created || !a.Mark.Recorded() {
				t.Fatalf("first EnsureAdmin = created=%v err=%v recorded=%v", created, err, a.Mark.Recorded())
			}
			// Second start creates nothing and leaves no event.
			a.Mark = &AuditMark{}
			if _, _, created, err := k.s.EnsureAdmin(a, "admin", bootstrapPassword); err != nil || created || !a.Mark.Unchanged() {
				t.Fatalf("second EnsureAdmin = created=%v err=%v unchanged=%v", created, err, a.Mark.Unchanged())
			}

			keyAudit := SystemAudit(AuditSourceSeed, auth.ActionAPIKeysManage.Name())
			keyAudit.Mark = &AuditMark{}
			if created, err := k.s.EnsureDefaultAPIKey(keyAudit); err != nil || !created || !keyAudit.Mark.Recorded() {
				t.Fatalf("first EnsureDefaultAPIKey = created=%v err=%v recorded=%v", created, err, keyAudit.Mark.Recorded())
			}
			keyAudit.Mark = &AuditMark{}
			if created, err := k.s.EnsureDefaultAPIKey(keyAudit); err != nil || created || !keyAudit.Mark.Unchanged() {
				t.Fatalf("second EnsureDefaultAPIKey = created=%v err=%v unchanged=%v", created, err, keyAudit.Mark.Unchanged())
			}

			resetAudit := SystemAudit(AuditSourceResetPassword, auth.AuditPassword)
			resetAudit.Mark = &AuditMark{}
			if err := k.s.RecoverUserPassword(resetAudit, "admin", recoveredPassword); err != nil || !resetAudit.Mark.Recorded() {
				t.Fatalf("RecoverUserPassword = %v recorded=%v", err, resetAudit.Mark.Recorded())
			}

			got := k.events()
			if len(got) != 3 {
				t.Fatalf("events = %+v, want three", got)
			}
			keys, err := k.s.InTenant(DefaultTenantID).ListAPIKeys()
			if err != nil || len(keys) != 1 {
				t.Fatalf("keys = %+v, %v", keys, err)
			}
			want := []auditlog.Event{
				{TenantID: 1, ActorKind: auditlog.ActorSystem, ActorName: AuditSourceSeed, Action: auth.AuditUserCreate, ObjectKind: auditObjectUser, ObjectID: "1", ObjectName: "admin", Result: auditlog.ResultOK},
				{TenantID: 1, ActorKind: auditlog.ActorSystem, ActorName: AuditSourceSeed, Action: auth.ActionAPIKeysManage.Name(), ObjectKind: auditObjectAPIKey, ObjectID: keys[0].Prefix, ObjectName: "default", Result: auditlog.ResultOK},
				{TenantID: 1, ActorKind: auditlog.ActorSystem, ActorName: AuditSourceResetPassword, Action: auth.AuditPassword, ObjectKind: auditObjectUser, ObjectID: "1", ObjectName: "admin", Result: auditlog.ResultOK},
			}
			for i, w := range want {
				e := got[i]
				e.At = 0
				if e != w {
					t.Errorf("event %d = %+v, want %+v", i, e, w)
				}
			}

			u, err := k.s.InTenant(DefaultTenantID).UserByUsernameContext(t.Context(), "admin")
			if err != nil {
				t.Fatal(err)
			}
			secrets := []string{bootstrapPassword, recoveredPassword, u.PasswordHash, keys[0].Hash}
			for _, e := range got {
				for _, field := range []string{e.ActorName, e.OnBehalfOf, e.Action, e.ObjectKind, e.ObjectID, e.ObjectName, e.Code, e.RequestID, e.ClientAddr, e.PeerAddr, e.CredentialRef} {
					for _, secret := range secrets {
						if secret != "" && strings.Contains(field, secret) {
							t.Errorf("event %s leaked secret into %q", e.Action, field)
						}
					}
				}
			}
		})
	}
}

// On the main storage, failing to store the audit event rolls back EnsureAdmin,
// EnsureDefaultAPIKey and RecoverUserPassword alike.
func TestSystemSourcesRollBackOnMainStorage(t *testing.T) {
	t.Run("EnsureAdmin", func(t *testing.T) {
		s := newAuditStore(t)
		if err := s.DB().Exec(`CREATE TRIGGER fail_events AFTER INSERT ON audit_events BEGIN SELECT RAISE(ABORT, 'injected'); END`).Error; err != nil {
			t.Fatal(err)
		}
		if _, _, created, err := s.EnsureAdmin(SystemAudit(AuditSourceSeed, auth.AuditUserCreate), "admin", "bootstrap-Password-2026-x"); err == nil || created {
			t.Fatalf("EnsureAdmin = created=%v err=%v, want error", created, err)
		}
		if _, err := s.InTenant(DefaultTenantID).UserByUsernameContext(t.Context(), "admin"); !errors.Is(err, ErrNotFound) {
			t.Errorf("user after rollback = %v, want ErrNotFound", err)
		}
		if rows := storedAudit(t, s); len(rows) != 0 {
			t.Errorf("stored events = %d, want 0", len(rows))
		}
	})

	t.Run("EnsureDefaultAPIKey", func(t *testing.T) {
		s := newAuditStore(t)
		if err := s.DB().Exec(`CREATE TRIGGER fail_events AFTER INSERT ON audit_events BEGIN SELECT RAISE(ABORT, 'injected'); END`).Error; err != nil {
			t.Fatal(err)
		}
		if created, err := s.EnsureDefaultAPIKey(SystemAudit(AuditSourceSeed, auth.ActionAPIKeysManage.Name())); err == nil || created {
			t.Fatalf("EnsureDefaultAPIKey = created=%v err=%v, want error", created, err)
		}
		if has, err := s.HasAnyAPIKeyContext(t.Context()); err != nil || has {
			t.Errorf("HasAnyAPIKey after rollback = %v, %v", has, err)
		}
		if rows := storedAudit(t, s); len(rows) != 0 {
			t.Errorf("stored events = %d, want 0", len(rows))
		}
	})

	t.Run("RecoverUserPassword", func(t *testing.T) {
		s := newAuditStore(t)
		const oldPass, newPass = "old-Password-2026-a", "new-Password-2026-b"
		if _, _, _, err := s.EnsureAdmin(SystemAudit(AuditSourceSeed, auth.AuditUserCreate), "admin", oldPass); err != nil {
			t.Fatal(err)
		}
		had := len(storedAudit(t, s))
		if err := s.DB().Exec(`CREATE TRIGGER fail_events AFTER INSERT ON audit_events BEGIN SELECT RAISE(ABORT, 'injected'); END`).Error; err != nil {
			t.Fatal(err)
		}
		if err := s.RecoverUserPassword(SystemAudit(AuditSourceResetPassword, auth.AuditPassword), "admin", newPass); err == nil {
			t.Fatal("RecoverUserPassword succeeded although audit insert failed")
		}
		if _, err := s.AuthenticateUser("admin", oldPass); err != nil {
			t.Errorf("old password rejected after rollback: %v", err)
		}
		if _, err := s.AuthenticateUser("admin", newPass); err == nil {
			t.Errorf("new password accepted after rollback")
		}
		if rows := storedAudit(t, s); len(rows) != had {
			t.Errorf("stored events = %d, want %d", len(rows), had)
		}
	})
}

// Without audit events, the system source writes add no statements; with audit
// events on the main storage, each adds only the chain-head read and the event
// insert.
func TestSystemSourcesAddNoStatementWhenOff(t *testing.T) {
	off := newTestStore(t)
	defer off.Close()
	on := newAuditStore(t)
	measure := func(s *Store) map[string]map[string]int {
		counts := countStatements(t, s)
		run := func(what string, do func() error) map[string]int {
			t.Helper()
			clear(counts)
			if err := do(); err != nil {
				t.Fatalf("%s: %v", what, err)
			}
			got := map[string]int{}
			for _, kind := range []string{"query", "create", "update", "delete"} {
				if counts[kind] > 0 {
					got[kind] = counts[kind]
				}
			}
			return got
		}
		return map[string]map[string]int{
			"EnsureAdmin": run("EnsureAdmin", func() error {
				_, _, _, err := s.EnsureAdmin(SystemAudit(AuditSourceSeed, auth.AuditUserCreate), "admin", "bootstrap-Password-2026-x")
				return err
			}),
			"EnsureDefaultAPIKey": run("EnsureDefaultAPIKey", func() error {
				_, err := s.EnsureDefaultAPIKey(SystemAudit(AuditSourceSeed, auth.ActionAPIKeysManage.Name()))
				return err
			}),
			"RecoverUserPassword": run("RecoverUserPassword", func() error {
				return s.RecoverUserPassword(SystemAudit(AuditSourceResetPassword, auth.AuditPassword), "admin", "recovered-Password-2026-y")
			}),
		}
	}
	gotOff, gotOn := measure(off), measure(on)
	if want := map[string]int{"query": 1, "create": 1}; !maps.Equal(gotOff["EnsureAdmin"], want) {
		t.Errorf("EnsureAdmin off ran %v, want %v", gotOff["EnsureAdmin"], want)
	}
	if want := map[string]int{"query": 2, "update": 2, "delete": 2}; !maps.Equal(gotOff["RecoverUserPassword"], want) {
		t.Errorf("RecoverUserPassword off ran %v, want %v", gotOff["RecoverUserPassword"], want)
	}
	for what, base := range gotOff {
		want := maps.Clone(base)
		want["query"]++
		want["create"]++
		if !maps.Equal(gotOn[what], want) {
			t.Errorf("%s on ran %v, want %v (off was %v)", what, gotOn[what], want, base)
		}
	}
}
