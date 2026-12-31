package store

import (
	"context"

	"gorm.io/gorm"
)

// insertAPIKey writes k, a key without an owner and so the default tenant's
// (ADR 0099 decision 1), through that tenant's handle.
func insertAPIKey(tx *gorm.DB, k *APIKey) error {
	if err := insertFreshAPIKey(markTenant(tx, k.TenantID), k); err != nil {
		return err
	}
	return saveUnpublishedNotification(tx, CommittedNotification{RequestKey: apiKeyNotifyKey(k.Prefix), ResourceID: k.Prefix, Topic: "apikey", Reason: "created"})
}

// EnsureDefaultAPIKey creates a default only when the serialized transaction
// still observes an empty key set, in every tenant. Existing configuration is
// a read-only no-op and leaves no audit event.
// Unknown commit outcomes return no creation fact and must not be blindly replayed.
func (s *Store) EnsureDefaultAPIKey(a Audit) (bool, error) {
	has, err := s.HasAnyAPIKeyContext(context.Background())
	if err != nil || has {
		if err == nil {
			a.Mark.NoteUnchanged()
		}
		return false, err
	}
	created := false
	_, err = issueAPIKey(func(prefix, hash string) error {
		return s.auditedTx(context.Background(), a, s.withBusinessWriteTx, func(tx *gorm.DB, rec *auditTx) error {
			var count int64
			if err := acrossTenants(tx).db.Model(&APIKey{}).Count(&count).Error; err != nil {
				return err
			}
			if count != 0 {
				rec.unchanged()
				return nil
			}
			row := APIKey{TenantID: DefaultTenantID, Name: "default", Prefix: prefix, Hash: hash}
			if err := insertAPIKey(tx, &row); err != nil {
				return err
			}
			created = true
			rec.afterCommit(func() {
				if s.Bus != nil {
					_ = s.publishOwnedNotification(apiKeyNotifyKey(row.Prefix), row.TenantID)
				}
			})
			return rec.ok(APIKeyAuditObject(&row))
		})
	})
	if err != nil {
		return false, err
	}
	return created, nil
}
