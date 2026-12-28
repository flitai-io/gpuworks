package store

import (
	"context"
	"errors"
	"maps"
	"testing"
	"time"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/server/auditlog"
	"gpuworks.ai/gpuworks/internal/server/auditlog/auditlogtest"
	"gpuworks.ai/gpuworks/internal/server/auth"
)

// eastWithAdmin is a tenant to create with its first administrator.
func eastWithAdmin() NewTenant {
	return NewTenant{Slug: "east", Name: "East", Admin: &NewTenantAdmin{Username: "ops", Password: "gpuworks-test-password-2026"}}
}

// tenantWrite is one thing a platform administrator does to a tenant. off are
// the statements it runs without audit events, as it did before there were any.
type tenantWrite struct {
	name string
	do   func(Audit) error
	off  map[string]int
}

// tenantWrites are the changes of the tenant 2, each of which changes nothing
// when it is made again.
func tenantWrites(t *testing.T, s *Store) []tenantWrite {
	ctx := t.Context()
	return []tenantWrite{
		{name: "rename", off: map[string]int{"update": 1},
			do: func(a Audit) error { _, err := s.RenameTenant(ctx, a, 2, "Eastern"); return err }},
		{name: "disable", off: map[string]int{"query": 1, "update": 1, "delete": 1},
			do: func(a Audit) error { _, err := s.DisableTenant(ctx, a, 2, LockReasonPolicy); return err }},
		{name: "enable", off: map[string]int{"update": 1},
			do: func(a Audit) error { _, err := s.EnableTenant(ctx, a, 2); return err }},
	}
}

// Creating a tenant leaves an event on it in the default tenant's record and,
// for its first administrator, the first one of its own. Each change of it
// leaves one, and none when it is made again.
func TestTenantAdministrationRecordsItsEvents(t *testing.T) {
	for _, k := range everyAuditStore(t) {
		t.Run(k.name, func(t *testing.T) {
			had := len(k.events())
			a := testAudit()
			a.Mark = &AuditMark{}
			created, err := k.s.CreateTenant(t.Context(), a, eastWithAdmin(), noLimit)
			if err != nil || created.Tenant.ID != 2 || !a.Mark.Recorded() {
				t.Fatalf("create = %+v, %v, recorded %v", created, err, a.Mark.Recorded())
			}
			got := k.events()[had:]
			if len(got) != 2 {
				t.Fatalf("events = %+v, want two", got)
			}
			about := func(e auditlog.Event) AuditObject {
				return AuditObject{kind: e.ObjectKind, id: e.ObjectID, name: e.ObjectName, tenant: TenantID(e.TenantID)}
			}
			if tenant, admin := about(got[0]), about(got[1]); tenant != (AuditObject{kind: auditObjectTenant, id: "2", name: "east", tenant: DefaultTenantID}) ||
				admin != UserAuditObject(created.Admin) || admin.tenant != 2 {
				t.Errorf("events on %+v and %+v", tenant, admin)
			}
			for _, w := range tenantWrites(t, k.s) {
				a, had := testAudit(), len(k.events())
				a.Mark = &AuditMark{}
				if err := w.do(a); err != nil || !a.Mark.Recorded() {
					t.Fatalf("%s = %v, recorded %v", w.name, err, a.Mark.Recorded())
				}
				got = append(got, k.events()[had:]...)
				if len(k.events()) != had+1 || about(got[len(got)-1]) != about(got[0]) {
					t.Errorf("%s left %+v", w.name, k.events()[had:])
				}
				a.Mark = &AuditMark{}
				if err := w.do(a); err != nil || !a.Mark.Unchanged() || len(k.events()) != had+1 {
					t.Errorf("%s again = %v, unchanged %v, %d events more", w.name, err, a.Mark.Unchanged(), len(k.events())-had-1)
				}
			}
			for _, e := range got {
				if e.Result != auditlog.ResultOK || e.ActorUserID != 1 {
					t.Errorf("event %+v", e)
				}
			}
		})
	}
}

// countingStorage counts the appends that reach it.
type countingStorage struct {
	*auditlogtest.Memory
	appends []int // events of each
}

func (c *countingStorage) Append(ctx context.Context, events []auditlog.Event) error {
	c.appends = append(c.appends, len(events))
	return c.Memory.Append(ctx, events)
}

// Another storage is asked once for a tenant and its first administrator, so a
// slow one delays the creation once, and it never has one without the other.
func TestATenantAndItsAdministratorAreOneAppend(t *testing.T) {
	storage := &countingStorage{Memory: &auditlogtest.Memory{}}
	s := auditStoreOn(t, storage)
	storage.appends = nil
	if _, err := s.CreateTenant(t.Context(), testAudit(), eastWithAdmin(), noLimit); err != nil {
		t.Fatal(err)
	}
	if len(storage.appends) != 1 || storage.appends[0] != 2 {
		t.Errorf("appends of %v events, want one of two", storage.appends)
	}
}

// A creation that is refused, or fails after the tenant's row is written, leaves
// neither a tenant nor an event, wherever the events are.
func TestARefusedTenantLeavesNoEvent(t *testing.T) {
	boom := errors.New("the users insert failed")
	for _, k := range everyAuditStore(t) {
		t.Run(k.name, func(t *testing.T) {
			badName, badPassword := eastWithAdmin(), eastWithAdmin()
			badName.Admin.Username, badPassword.Admin.Password = " ", "short"
			had := len(k.events())
			refused := func(name string, n NewTenant, limit func() *TenantLimit, want error) {
				t.Helper()
				a := testAudit()
				a.Mark = &AuditMark{}
				if _, err := k.s.CreateTenant(t.Context(), a, n, limit); !errors.Is(err, want) || a.Mark.Recorded() || a.Mark.Unchanged() {
					t.Errorf("%s = %v (mark %+v), want %v", name, err, a.Mark, want)
				}
			}
			refused("an administrator without a name", badName, noLimit, ErrUsernameInvalid)
			refused("an administrator with a short password", badPassword, noLimit, auth.ErrPasswordPolicy)
			refused("past the capacity", eastWithAdmin(), limitOf(1), ErrTenantCapacityReached)
			refused("a slug that is taken", NewTenant{Slug: "default", Name: "East"}, noLimit, ErrTenantSlugTaken)
			cb := k.s.DB().Callback().Create()
			if err := cb.Before("gorm:create").Register("test:fail_users", func(db *gorm.DB) {
				if db.Statement.Table == "users" {
					_ = db.AddError(boom)
				}
			}); err != nil {
				t.Fatal(err)
			}
			refused("an administrator that cannot be stored", eastWithAdmin(), noLimit, boom)
			if err := cb.Remove("test:fail_users"); err != nil {
				t.Fatal(err)
			}
			if n := tenantCount(t, k.s); n != 1 || len(k.events()) != had {
				t.Errorf("%d tenants and %d events more, want the default tenant alone", n, len(k.events())-had)
			}
		})
	}
}

// Without audit events the writes run the statements they always ran; with
// them, one read more, and one insert for each record that gets an event.
func TestTenantAdministrationAddsNoStatementWhenOff(t *testing.T) {
	off := newTestStore(t)
	defer off.Close()
	for name, s := range map[string]*Store{"off": off, "on": newAuditStore(t)} {
		counts := countStatements(t, s)
		check := func(what string, base map[string]int, records int, do func() error) {
			t.Helper()
			want := maps.Clone(base)
			if s != off {
				want["query"]++
				want["create"] += records
			}
			clear(counts)
			if err := do(); err != nil {
				t.Fatalf("%s, audit %s: %v", what, name, err)
			}
			got := map[string]int{}
			for _, kind := range []string{"query", "create", "update", "delete"} { // the rest reads tenants, and the guard's
				if counts[kind] > 0 {
					got[kind] = counts[kind]
				}
			}
			if !maps.Equal(got, want) {
				t.Errorf("%s, audit %s ran %v, want %v", what, name, got, want)
			}
		}
		check("create", map[string]int{"query": 2, "create": 2, "update": 1}, 2, func() error {
			_, err := s.CreateTenant(t.Context(), testAudit(), eastWithAdmin(), noLimit)
			return err
		})
		for _, w := range tenantWrites(t, s) {
			check(w.name, w.off, 1, func() error { return w.do(testAudit()) })
		}
	}
}

// Disabling a tenant does not wait for another storage of the events: its
// sessions are gone and it is refused while the append waits.
func TestATenantIsDisabledBeforeABlockedAuditStorageIsAsked(t *testing.T) {
	memory := &auditlogtest.Memory{}
	s := auditStoreOn(t, memory)
	_, u, session := administeredAccount(t, s)
	if err := s.TenantRefusal(u.TenantID); err != nil {
		t.Fatal(err)
	}
	had := len(memory.Events())
	release := memory.Block(auditlogtest.OpAppend)
	defer release()
	sub := s.Bus.Subscribe(4, TenantStateTopic)
	defer sub.Close()
	done := make(chan error, 1)
	go func() {
		_, err := s.DisableTenant(context.Background(), testAudit(), u.TenantID, LockReasonSecurity)
		done <- err
	}()
	select {
	case <-sub.C():
	case err := <-done:
		t.Fatalf("returned before its event was taken: %v", err)
	case <-time.After(auditAppendLimit):
		t.Fatal("the change was not announced while the append waits")
	}
	if err := s.TenantRefusal(u.TenantID); !errors.Is(err, ErrTenantDisabled) {
		t.Errorf("the tenant = %v, want it refused", err)
	}
	if _, _, err := s.ManagementSessionByHash(session.TokenHash); !errors.Is(err, ErrNotFound) {
		t.Errorf("the session = %v, want it gone", err)
	}
	release()
	if err := <-done; err != nil || len(memory.Events()) != had+1 {
		t.Errorf("the write = %v, %d events more", err, len(memory.Events())-had)
	}
}

// When nobody knows whether a disable was committed, this process does not go
// on serving the tenant from what it had read before.
func TestATenantIsRefusedAfterAnUnknownCommitOfItsDisable(t *testing.T) {
	for _, kept := range []bool{true, false} {
		name := "rolled back"
		if kept {
			name = "committed"
		}
		t.Run(name, func(t *testing.T) {
			s := newAuditStore(t)
			_, u, _ := administeredAccount(t, s)
			if err := s.TenantRefusal(u.TenantID); err != nil { // now read
				t.Fatal(err)
			}
			failure, repair := failCommits(t, s, kept)
			_, err := s.DisableTenant(t.Context(), testAudit(), u.TenantID, LockReasonSecurity)
			repair()
			if !errors.Is(err, failure) {
				t.Fatalf("the write = %v", err)
			}
			if err := s.TenantRefusal(u.TenantID); errors.Is(err, ErrTenantDisabled) != kept {
				t.Errorf("committed %v: the tenant = %v", kept, err)
			}
		})
	}
}
