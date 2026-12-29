package store

import (
	"context"

	"gorm.io/gorm"
)

// A compute container write is made once, for a request and for the platform
// alike: its transaction body says what it changed and what to announce, and
// only a request's write (by) records an audit event (ADR 0104).

// written is what a write's body says of itself.
type written struct {
	objects  []AuditObject
	announce []func()
}

// changed names what the write changed; a write that names nothing found
// nothing to change.
func (w *written) changed(o AuditObject) { w.objects = append(w.objects, o) }

// then adds a step that runs once the write has committed.
func (w *written) then(step func()) { w.announce = append(w.announce, step) }

// computeContainerWrite runs body in one transaction on db. With by, the events of
// what it changed are part of that transaction.
func (s *Store) computeContainerWrite(by *Audit, db *gorm.DB, body func(tx *gorm.DB, w *written) error) error {
	if by != nil {
		return s.auditedTx(context.Background(), *by, txOn(db), func(tx *gorm.DB, rec *auditTx) error {
			var w written
			if err := body(tx, &w); err != nil {
				return err
			}
			for _, step := range w.announce {
				rec.afterCommit(step)
			}
			if len(w.objects) == 0 {
				rec.unchanged()
				return nil
			}
			return rec.ok(w.objects...)
		})
	}
	var w written
	err := db.Transaction(func(tx *gorm.DB) error {
		w = written{} // each attempt says it anew
		return body(tx, &w)
	})
	if err != nil {
		return err
	}
	for _, step := range w.announce {
		step()
	}
	return nil
}
