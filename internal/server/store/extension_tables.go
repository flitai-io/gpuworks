package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"gorm.io/gorm"
)

// ErrUnknownNamespace is returned for a namespace the Store was not opened
// with: its tables may not exist, so no handle is handed out for them.
var ErrUnknownNamespace = errors.New("no migration set with this namespace was opened with the store")

// ExtensionTables is how an extension reaches its own tables, the ones its
// MigrationSet created; like CloudLedger, it is the named door to them, and
// the raw handle DB() returns stays for tests.
//
// The contract, which callers keep and the handle does not police: read and
// write only tables whose names start with TablePrefix; reach core data only
// through Store's methods. Write runs on the single writer connection, so a
// function given to Write must not call the Store, Read or another Write (it
// would wait on the connection it holds), and nothing is published on the
// bus for these tables.
type ExtensionTables struct {
	s      *Store
	set    MigrationSet
	writer *gorm.DB
	reader *gorm.DB
}

// ExtensionTables is the handle to the tables of namespace, which must be
// one of the sets the Store was opened with (OpenOptions.Extensions).
func (s *Store) ExtensionTables(namespace string) (*ExtensionTables, error) {
	for _, set := range s.extensions {
		if set.Namespace == namespace {
			return &ExtensionTables{s: s, set: set, writer: s.db, reader: s.reader()}, nil
		}
	}
	return nil, fmt.Errorf("%w: %q", ErrUnknownNamespace, namespace)
}

// Namespace is the set the handle belongs to.
func (t *ExtensionTables) Namespace() string { return t.set.Namespace }

// TablePrefix starts the name of every table the handle may use.
func (t *ExtensionTables) TablePrefix() string { return t.set.TablePrefix }

// Write runs fn in one transaction on the writer: it commits when fn returns
// nil and rolls back otherwise.
func (t *ExtensionTables) Write(fn func(tx *gorm.DB) error) error {
	return t.writer.Transaction(fn)
}

// WriteAudited runs fn in one transaction on the writer and records one ok
// audit event for each ModuleObject fn returns (ADR 0104 decision 5): in the
// same transaction on the main storage (so both commit or roll back together),
// or in one attempt after the commit on a separate storage. Returning no
// objects marks the request unchanged and leaves no event.
//
// Action and object-kind ownership (AUDIT_ACTION_NOT_OWNED,
// AUDIT_OBJECT_KIND_NOT_OWNED) and named tenant existence (TENANT_NOT_FOUND)
// are checked whether audit is enabled or not; an invalid action is refused
// before fn runs, and an invalid object or unknown tenant rolls back fn's
// transaction.
func (t *ExtensionTables) WriteAudited(ctx context.Context, by ModuleAudit, fn func(tx *gorm.DB) ([]ModuleObject, error)) error {
	if by.module != t.set.Namespace {
		return messagesAuditActionNotOwned(t.set.Namespace, by.audit.Action)
	}
	if err := checkModuleAction(by.module, by.audit.Action); err != nil {
		return err
	}
	return t.s.auditedTx(ctx, by.audit, txOn(t.writer), func(tx *gorm.DB, rec *auditTx) error {
		objs, err := fn(tx)
		if err != nil {
			return err
		}
		if len(objs) == 0 {
			rec.unchanged()
			return nil
		}
		for _, mo := range objs {
			obj, err := checkModuleObject(tx, by.module, mo)
			if err != nil {
				return err
			}
			if err := rec.ok(obj); err != nil {
				return err
			}
		}
		return nil
	})
}

// Read runs fn in one read transaction on the read pool, so its queries see
// one snapshot and never wait on a write in flight. An in-memory database
// has no read pool and reads on the writer.
func (t *ExtensionTables) Read(fn func(db *gorm.DB) error) error {
	return t.reader.Transaction(fn, &sql.TxOptions{ReadOnly: true})
}
