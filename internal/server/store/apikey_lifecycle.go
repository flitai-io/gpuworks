package store

import (
	"context"
	"crypto/sha256"
	"errors"
	"time"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/server/auth"
)

var (
	ErrAPIKeyStateChanged = errors.New("API key state changed")
	errAPIKeyPrefixTaken  = errors.New("API key prefix already used")
)

// issueAPIKey hashes outside the write transaction. Retry only known prefix
// collisions, never an uncertain commit. No secret escapes a failed write.
func issueAPIKey(write func(prefix, hash string) error) (string, error) {
	for range 4 {
		full, prefix := auth.NewAPIKey()
		hash, err := auth.HashPassword(full)
		if err != nil {
			return "", err
		}
		if err = write(prefix, hash); errors.Is(err, errAPIKeyPrefixTaken) {
			continue
		}
		if err != nil {
			return "", err
		}
		return full, nil
	}
	return "", errAPIKeyPrefixTaken
}

func insertFreshAPIKey(tx *gorm.DB, k *APIKey) error {
	return checkAPIKeyPrefix(tx, k.Prefix, tx.Create(k).Error)
}

// Check retirement after the INSERT or UPDATE has acquired the writer.
// The unique index covers current prefixes. The enclosing transaction rolls
// back a collision with a retired prefix before it becomes visible.
func checkAPIKeyPrefix(tx *gorm.DB, prefix string, writeErr error) error {
	if isUniqueConstraint(writeErr) {
		return errAPIKeyPrefixTaken
	}
	if writeErr != nil {
		return writeErr
	}
	sum := sha256.Sum256([]byte(prefix))
	var n int64
	if err := tx.Model(&RetiredAPIKeyPrefix{}).Where("digest = ?", sum[:]).Count(&n).Error; err != nil {
		return err
	}
	if n != 0 {
		return errAPIKeyPrefixTaken
	}
	return nil
}

// CanEnable covers ownership and revocation provenance. The API also
// requires the caller's management action for this and CanRotate.
func (k APIKey) CanEnable(userID uint, manageAll bool) bool {
	return k.RevokedAt != nil && (manageAll || (k.RevokedByOwner && k.UserID != 0 && k.UserID == userID))
}

// CanRotate limits a one-time credential response to its recorded owner.
func (k APIKey) CanRotate(userID uint) bool {
	return k.RevokedAt == nil && k.UserID != 0 && k.UserID == userID
}

// keyByPrefix reads only metadata, scoped to the current prefix and tenant.
func (t *TenantStore) keyByPrefix(db *gorm.DB, prefix string) (APIKey, error) {
	var k APIKey
	err := t.keys(db).Omit("Hash").Where("prefix = ?", prefix).First(&k).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return APIKey{}, ErrNotFound
	}
	return k, err
}

// APIKeyByPrefix returns the tenant's metadata, including a revoked key,
// without loading other keys or the credential hash.
func (t *TenantStore) APIKeyByPrefix(prefix string) (APIKey, error) {
	return t.keyByPrefix(t.reader(), prefix)
}

// RenameAPIKey updates a live or revoked key without touching its credential.
func (t *TenantStore) RenameAPIKey(a Audit, prefix, name string) error {
	return t.s.auditedTx(context.Background(), a, txOn(t.db()), func(tx *gorm.DB, rec *auditTx) error {
		k, err := t.keyByPrefix(tx, prefix)
		if err != nil {
			return err
		}
		if k.Name == name {
			rec.unchanged()
			return nil
		}
		if err := t.keys(tx).Where("id = ? AND prefix = ?", k.ID, prefix).Update("name", name).Error; err != nil {
			return err
		}
		k.Name = name
		rec.afterCommit(func() { t.s.publishOwned(t.id, "apikey", prefix, "updated") })
		return rec.ok(APIKeyAuditObject(&k))
	})
}

// EnableAPIKey only reverses the revocation the caller actually saw. An
// intervening revoke must survive a delayed request from an older page.
func (t *TenantStore) EnableAPIKey(a Audit, prefix string, revokedAt time.Time, manageAll bool) error {
	return t.s.auditedTx(context.Background(), a, txOn(t.db()), func(tx *gorm.DB, rec *auditTx) error {
		k, err := t.keyByPrefix(tx, prefix)
		if err != nil {
			return err
		}
		if !manageAll && (k.UserID == 0 || k.UserID != a.ActorUserID) {
			return ErrNotFound
		}
		if k.RevokedAt == nil {
			rec.unchanged()
			return nil
		}
		if !k.CanEnable(a.ActorUserID, manageAll) {
			return ErrNotFound
		}
		if !k.RevokedAt.Equal(revokedAt) {
			return ErrAPIKeyStateChanged
		}
		// SQLite can store the same instant in several text formats. Compare
		// the time above in this transaction, and guard recovery rights here.
		q := t.keys(tx).Where("id = ? AND prefix = ? AND revoked_at IS NOT NULL", k.ID, prefix)
		if !manageAll {
			q = q.Where("user_id = ? AND revoked_by_owner = ?", a.ActorUserID, true)
		}
		result := q.Updates(map[string]any{"revoked_at": nil, "revoked_by_owner": false})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrAPIKeyStateChanged
		}
		rec.afterCommit(func() {
			t.s.apiKeys.forget(prefix)
			t.s.publishOwned(t.id, "apikey", prefix, "enabled")
		})
		return rec.ok(APIKeyAuditObject(&k))
	})
}

// RotateAPIKey replaces only the credential. The old prefix is the write
// precondition and the cache key to invalidate, including on uncertain commit.
func (t *TenantStore) RotateAPIKey(a Audit, prefix string) (uint, string, error) {
	k, err := t.keyByPrefix(t.reader(), prefix)
	if err != nil {
		return 0, "", err
	}
	if k.UserID == 0 || k.UserID != a.ActorUserID {
		return 0, "", ErrNotFound
	}
	if k.RevokedAt != nil {
		return 0, "", ErrAPIKeyStateChanged
	}
	full, err := issueAPIKey(func(next, hash string) error {
		if next == prefix {
			return errAPIKeyPrefixTaken
		}
		return t.s.auditedTx(context.Background(), a, txOn(t.db()), func(tx *gorm.DB, rec *auditTx) error {
			result := t.keys(tx).Where("id = ? AND prefix = ? AND user_id = ? AND revoked_at IS NULL", k.ID, prefix, k.UserID).
				Updates(map[string]any{
					"prefix": next, "hash": hash,
					"secret_version": gorm.Expr("secret_version + 1"),
				})
			if result.Error == nil && result.RowsAffected != 1 {
				if _, err := t.keyByPrefix(tx, prefix); err != nil {
					return err
				}
				return ErrAPIKeyStateChanged
			}
			if err := checkAPIKeyPrefix(tx, next, result.Error); err != nil {
				return err
			}
			prior := sha256.Sum256([]byte(prefix))
			if err := tx.Create(&RetiredAPIKeyPrefix{Digest: prior[:]}).Error; err != nil {
				return err
			}
			rec.afterCommit(func() {
				t.s.apiKeys.forget(prefix)
				t.s.publishOwned(t.id, "apikey", next, "rotated")
			})
			// A rename can commit while the hash is being computed. Audit
			// the name as of this write, not the preflight read.
			if !t.s.keepsAudit() {
				return rec.ok()
			}
			row, err := t.keyByPrefix(tx, next)
			if err != nil {
				return err
			}
			// Join the two public prefixes by request ID, old first. Keep the
			// existing audit identifier and never create a credential alias.
			previous := row
			previous.Prefix = prefix
			return rec.ok(APIKeyAuditObject(&previous), APIKeyAuditObject(&row))
		})
	})
	if err != nil {
		t.s.apiKeys.forget(prefix)
		return 0, "", err
	}
	return k.ID, full, nil
}
