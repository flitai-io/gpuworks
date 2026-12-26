package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/server/auditlog"
	"gpuworks.ai/gpuworks/internal/server/auditlog/auditlogtest"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

func moduleMigrationSet(name string) MigrationSet {
	return MigrationSet{
		Namespace:   name,
		TablePrefix: name + "_",
		Migrations: []Migration{{
			Version: 1,
			Name:    "init",
			Apply: func(tx *gorm.DB) error {
				return tx.Exec("CREATE TABLE " + name + "_items (id TEXT PRIMARY KEY, val TEXT NOT NULL)").Error
			},
		}},
	}
}

func openModuleStore(t *testing.T, audit bool, storage auditlog.Storage) (*Store, *ExtensionTables) {
	t.Helper()
	s, err := OpenWith(filepath.Join(t.TempDir(), "test.db"), bus.New(), OpenOptions{
		Audit:        audit,
		AuditStorage: storage,
		Extensions:   []MigrationSet{moduleMigrationSet("acme")},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	tables, err := s.ExtensionTables("acme")
	if err != nil {
		t.Fatal(err)
	}
	return s, tables
}

func itemCount(t *testing.T, s *Store) int64 {
	t.Helper()
	var n int64
	if err := s.DB().Raw("SELECT COUNT(*) FROM acme_items").Scan(&n).Error; err != nil {
		t.Fatal(err)
	}
	return n
}

func productCode(err error) string {
	var pe *messages.ProductError
	if errors.As(err, &pe) {
		return pe.Code()
	}
	return ""
}

// Prefix ownership (AUDIT_ACTION_NOT_OWNED, AUDIT_OBJECT_KIND_NOT_OWNED) and
// named tenant existence (TENANT_NOT_FOUND) are enforced for both WriteAudited
// and AppendModuleAudit whether audit is enabled or disabled.
func TestModuleAuditPrefixAndTenantChecks(t *testing.T) {
	for _, auditOn := range []bool{true, false} {
		name := "audit-off"
		if auditOn {
			name = "audit-on"
		}
		t.Run(name, func(t *testing.T) {
			s, tables := openModuleStore(t, auditOn, nil)
			if err := s.DB().Create(&Tenant{ID: 2, Slug: "second", Name: "Second"}).Error; err != nil {
				t.Fatal(err)
			}
			base := Audit{Tenant: DefaultTenantID, ActorKind: AuditActorExtension, ActorName: "acme"}

			// Invalid actions: refused before fn runs.
			for _, bad := range []string{"", "users.create", "other.save", "acme.", "acme.Save", "acme"} {
				ran := false
				by := NewModuleAudit("acme", Audit{Tenant: DefaultTenantID, ActorKind: AuditActorExtension, ActorName: "acme", Action: bad})
				err := tables.WriteAudited(t.Context(), by, func(tx *gorm.DB) ([]ModuleObject, error) {
					ran = true
					return nil, nil
				})
				if productCode(err) != messages.ErrorAuditActionNotOwned || ran {
					t.Errorf("WriteAudited bad action %q: err=%v ran=%v", bad, err, ran)
				}
				err = s.AppendModuleAudit(t.Context(), by, ModuleEvent{Action: bad, Result: AuditResultOK})
				if productCode(err) != messages.ErrorAuditActionNotOwned {
					t.Errorf("AppendModuleAudit bad action %q: err=%v", bad, err)
				}
			}

			// Zero ModuleAudit or another module's ModuleAudit on acme's tables.
			for _, by := range []ModuleAudit{
				{},
				NewModuleAudit("other", Audit{Tenant: DefaultTenantID, ActorKind: AuditActorExtension, ActorName: "other", Action: "other.save"}),
			} {
				if err := tables.WriteAudited(t.Context(), by, func(tx *gorm.DB) ([]ModuleObject, error) { return nil, nil }); productCode(err) != messages.ErrorAuditActionNotOwned {
					t.Errorf("WriteAudited wrong module %+v: err=%v", by, err)
				}
			}

			// Invalid object kinds: WriteAudited rolls back its table write even with audit off.
			goodBy := NewModuleAudit("acme", Audit{Tenant: DefaultTenantID, ActorKind: AuditActorExtension, ActorName: "acme", Action: "acme.save"})
			for _, badObj := range []ModuleObject{
				{Kind: "user", ID: "1"},
				{Kind: "other.item", ID: "1"},
				{Kind: "acme.", ID: "1"},
				{Kind: "acme.Bad", ID: "1"},
				{Kind: "acme.a.b", ID: "1"},
				{Kind: "", ID: "1"},
			} {
				err := tables.WriteAudited(t.Context(), goodBy, func(tx *gorm.DB) ([]ModuleObject, error) {
					if err := tx.Exec("INSERT INTO acme_items (id, val) VALUES ('bad-kind', 'x')").Error; err != nil {
						return nil, err
					}
					return []ModuleObject{badObj}, nil
				})
				if productCode(err) != messages.ErrorAuditObjectKindNotOwned {
					t.Errorf("WriteAudited bad object %+v: err=%v", badObj, err)
				}
				if itemCount(t, s) != 0 {
					t.Fatalf("WriteAudited did not roll back after bad object %+v", badObj)
				}
				err = s.AppendModuleAudit(t.Context(), NewModuleAudit("acme", base), ModuleEvent{Action: "acme.save", Object: badObj, Result: AuditResultOK})
				if productCode(err) != messages.ErrorAuditObjectKindNotOwned {
					t.Errorf("AppendModuleAudit bad object %+v: err=%v", badObj, err)
				}
			}

			// Unknown named tenant: TENANT_NOT_FOUND with audit on and off, and rollback on WriteAudited.
			unknownTenantObj := ModuleObject{Kind: "acme.item", ID: "1", Name: "one", TenantID: 999}
			err := tables.WriteAudited(t.Context(), goodBy, func(tx *gorm.DB) ([]ModuleObject, error) {
				if err := tx.Exec("INSERT INTO acme_items (id, val) VALUES ('bad-tenant', 'x')").Error; err != nil {
					return nil, err
				}
				return []ModuleObject{unknownTenantObj}, nil
			})
			if productCode(err) != messages.ErrorTenantNotFound || itemCount(t, s) != 0 {
				t.Errorf("WriteAudited unknown tenant: err=%v count=%d", err, itemCount(t, s))
			}
			err = s.AppendModuleAudit(t.Context(), NewModuleAudit("acme", base), ModuleEvent{Action: "acme.save", Object: unknownTenantObj, Result: AuditResultOK})
			if productCode(err) != messages.ErrorTenantNotFound {
				t.Errorf("AppendModuleAudit unknown tenant: err=%v", err)
			}

			// Valid named tenant (2): succeeds with audit on and off.
			validObj := ModuleObject{Kind: "acme.item", ID: "1", Name: "one", TenantID: 2}
			if err := tables.WriteAudited(t.Context(), goodBy, func(tx *gorm.DB) ([]ModuleObject, error) {
				return []ModuleObject{validObj}, tx.Exec("INSERT INTO acme_items (id, val) VALUES ('ok-1', 'v')").Error
			}); err != nil {
				t.Fatalf("valid WriteAudited: %v", err)
			}
			if itemCount(t, s) != 1 {
				t.Fatalf("itemCount = %d, want 1", itemCount(t, s))
			}
			if err := s.AppendModuleAudit(t.Context(), NewModuleAudit("acme", base), ModuleEvent{Action: "acme.ping", Object: validObj, Result: AuditResultOK}); err != nil {
				t.Fatalf("valid AppendModuleAudit: %v", err)
			}
			if !auditOn && s.DB().Migrator().HasTable("audit_events") {
				t.Fatal("audit-off store created audit_events table")
			}
		})
	}
}

// WriteAudited runs in the same transaction on the main storage (rollback
// leaves neither the module row nor the event), marks unchanged when fn
// returns no objects, and appends once after commit on a separate storage.
func TestWriteAuditedSameTxRollbackAndSeparateStorage(t *testing.T) {
	t.Run("main storage rollback and unchanged", func(t *testing.T) {
		s, tables := openModuleStore(t, true, nil)
		mark := &AuditMark{}
		by := NewModuleAudit("acme", Audit{Tenant: DefaultTenantID, ActorKind: AuditActorExtension, ActorName: "acme", Action: "acme.save", Mark: mark})

		// Empty objects => unchanged, no audit row.
		if err := tables.WriteAudited(t.Context(), by, func(tx *gorm.DB) ([]ModuleObject, error) {
			return nil, tx.Exec("INSERT INTO acme_items (id, val) VALUES ('noop', 'v')").Error
		}); err != nil {
			t.Fatal(err)
		}
		if !mark.Unchanged() || mark.Recorded() {
			t.Fatalf("empty objects: unchanged=%v recorded=%v", mark.Unchanged(), mark.Recorded())
		}
		reader, err := s.AuditReader()
		if err != nil {
			t.Fatal(err)
		}
		page, err := reader.Query(t.Context(), auditlog.Query{Scope: auditlog.AllTenants()})
		if err != nil || len(page.Events) != 0 {
			t.Fatalf("empty objects left events: %+v %v", page.Events, err)
		}

		// Inject audit insert failure => module row also rolls back!
		if err := s.DB().Exec(`CREATE TRIGGER fail_mod_audit AFTER INSERT ON audit_events BEGIN SELECT RAISE(ABORT, 'injected'); END`).Error; err != nil {
			t.Fatal(err)
		}
		mark2 := &AuditMark{}
		by2 := NewModuleAudit("acme", Audit{Tenant: DefaultTenantID, ActorKind: AuditActorExtension, ActorName: "acme", Action: "acme.save", Mark: mark2})
		err = tables.WriteAudited(t.Context(), by2, func(tx *gorm.DB) ([]ModuleObject, error) {
			return []ModuleObject{{Kind: "acme.item", ID: "rb", Name: "rb"}},
				tx.Exec("INSERT INTO acme_items (id, val) VALUES ('rb', 'v')").Error
		})
		if err == nil {
			t.Fatal("WriteAudited succeeded though audit insert failed")
		}
		if itemCount(t, s) != 1 || mark2.Recorded() {
			t.Fatalf("rollback failed: itemCount=%d recorded=%v", itemCount(t, s), mark2.Recorded())
		}
	})

	t.Run("separate storage working and failing", func(t *testing.T) {
		memory := &auditlogtest.Memory{}
		s, tables := openModuleStore(t, true, memory)
		by := NewModuleAudit("acme", Audit{Tenant: DefaultTenantID, ActorKind: AuditActorExtension, ActorName: "acme", Action: "acme.save", Mark: &AuditMark{}})

		// Working memory storage receives the event after commit.
		if err := tables.WriteAudited(t.Context(), by, func(tx *gorm.DB) ([]ModuleObject, error) {
			return []ModuleObject{{Kind: "acme.item", ID: "m1", Name: "M1"}},
				tx.Exec("INSERT INTO acme_items (id, val) VALUES ('m1', 'v')").Error
		}); err != nil {
			t.Fatal(err)
		}
		if got := memory.Events(); len(got) != 1 || got[0].ObjectKind != "acme.item" || got[0].ObjectID != "m1" {
			t.Fatalf("memory events = %+v", got)
		}

		// Failing memory storage: module write stands, loss is counted.
		memory.Fail(auditlogtest.OpAppend, errors.New("storage down"))
		if err := tables.WriteAudited(t.Context(), by, func(tx *gorm.DB) ([]ModuleObject, error) {
			return []ModuleObject{{Kind: "acme.item", ID: "m2", Name: "M2"}},
				tx.Exec("INSERT INTO acme_items (id, val) VALUES ('m2', 'v')").Error
		}); err != nil {
			t.Fatalf("WriteAudited with failing separate storage = %v, want nil (write stands)", err)
		}
		if itemCount(t, s) != 2 {
			t.Fatalf("itemCount = %d, want 2", itemCount(t, s))
		}
		counters, ok := s.AuditCounters()
		if !ok || counters.Dropped[AuditDropFailed] != 1 {
			t.Fatalf("counters = %+v ok=%v, want append_failed=1", counters, ok)
		}
	})
}

// AppendModuleAudit returns within auditAppendLimit (2s) on a blocked storage,
// counts the timeout loss, and sets both Recorded and NotOK for refused/failed.
func TestAppendModuleAuditBlockedStorageAndMark(t *testing.T) {
	memory := &auditlogtest.Memory{}
	s, _ := openModuleStore(t, true, memory)
	release := memory.Block(auditlogtest.OpAppend)
	defer release()

	mark := &AuditMark{}
	by := NewModuleAudit("acme", Audit{Tenant: DefaultTenantID, ActorKind: AuditActorExtension, ActorName: "acme", Mark: mark})
	start := time.Now()
	err := s.AppendModuleAudit(context.Background(), by, ModuleEvent{
		Action: "acme.check",
		Object: ModuleObject{Kind: "acme.item", ID: "1", Name: "one"},
		Result: AuditResultRefused,
		Code:   "ACME_DENIED",
	})
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("AppendModuleAudit succeeded on blocked storage")
	}
	if elapsed < auditAppendLimit-100*time.Millisecond || elapsed > auditAppendLimit+2*time.Second {
		t.Errorf("elapsed = %v, want ~%v", elapsed, auditAppendLimit)
	}
	if !mark.Recorded() || !mark.NotOK() {
		t.Errorf("mark: recorded=%v notOK=%v, want both true", mark.Recorded(), mark.NotOK())
	}
	counters, ok := s.AuditCounters()
	if !ok || counters.Dropped[AuditDropTimeout] != 1 {
		t.Fatalf("counters = %+v ok=%v, want append_timeout=1", counters, ok)
	}
}
