package store

import (
	"context"
	"time"

	"gorm.io/gorm"
)

// LockUser locks the tenant's account id for reason (admin, policy or
// security), until until or, when nil, until it is unlocked (ADR 0100
// decisions 1, 2 and 6): its sessions end at once, its sign-in and platform
// tokens are refused with ACCOUNT_LOCKED, and its inference API keys keep
// working. The input is checked before the account is read: a reason
// outside the set is ErrStateReasonInvalid, an end not after now
// ErrLockUntilInvalid; a missing account is ErrNotFound, and the last local
// administrator who can sign in is ErrLastLocalAdmin. Locking a locked
// account replaces its reason and end; a disable stays as it is.
func (t *TenantStore) LockUser(a Audit, id uint, reason string, until *time.Time) (*User, error) {
	until = utcTime(until)
	if err := checkLock(reason, until, time.Now().UTC()); err != nil {
		return nil, err
	}
	// Checked again against the time the write takes place: an end that
	// passed while the write waited for the writer is refused, not written.
	return t.changeUser(a, id, func(tx *gorm.DB, u *User) (accountChange, error) {
		return t.lockUserTx(tx, u, reason, until, time.Now().UTC())
	})
}

// UnlockUser unlocks the tenant's account id; an account that is not
// locked is left as it is, and a disable stays. A missing account is
// ErrNotFound.
func (t *TenantStore) UnlockUser(a Audit, id uint) (*User, error) {
	return t.changeUser(a, id, func(tx *gorm.DB, u *User) (accountChange, error) {
		return t.unlockUserTx(tx, u, time.Now().UTC())
	})
}

// The account view and the bulk write must agree on which keys can change.
const bulkRevocableAPIKeys = "(revoked_at IS NULL OR revoked_by_owner)"

// RevokeUserAPIKeys revokes active keys and withdraws owner recovery from
// self-revoked keys. It returns the account and only the newly revoked count
// (ADR 0100 decision 6). After the commit each key is forgotten by this
// process's cache and announced, as RevokeAPIKey does for one; other
// processes stop serving them within their caches' TTL. A missing account
// is ErrNotFound. The account's state does not change. All the keys are one
// audit event, on the account.
func (t *TenantStore) RevokeUserAPIKeys(a Audit, id uint) (*User, int, error) {
	var out User
	var prefixes []string
	var revoked int
	err := t.s.auditedTx(context.Background(), a, txOn(t.db()), func(tx *gorm.DB, rec *auditTx) error {
		if err := t.users(tx).First(&out, id).Error; err != nil {
			return sessionLookupError(err)
		}
		// A bulk revocation also withdraws the right to undo an earlier
		// self-revocation. Announce both changes, count only newly revoked keys.
		const affected = "user_id = ? AND " + bulkRevocableAPIKeys
		var rows []APIKey
		if err := t.keys(tx).Where(affected, out.ID).Select("prefix", "revoked_at").Find(&rows).Error; err != nil {
			return err
		}
		prefixes, revoked = nil, 0
		if len(rows) == 0 {
			rec.unchanged()
			return nil
		}
		for _, k := range rows {
			prefixes = append(prefixes, k.Prefix)
			if k.RevokedAt == nil {
				revoked++
			}
		}
		if err := t.keys(tx).Where(affected, out.ID).Updates(map[string]any{"revoked_at": gorm.Expr("COALESCE(revoked_at, ?)", time.Now().UTC()), "revoked_by_owner": false}).Error; err != nil {
			return err
		}
		rec.afterCommit(func() {
			for _, prefix := range prefixes {
				t.s.apiKeys.forget(prefix)
				t.s.publishOwned(t.id, "apikey", prefix, "revoked")
			}
		})
		return rec.ok(UserAuditObject(&out))
	})
	if err != nil {
		for _, prefix := range prefixes { // they may be revoked all the same
			t.s.apiKeys.forget(prefix)
		}
		return nil, 0, err
	}
	return &out, revoked, nil
}

// sameTime reports whether a and b are the same instant, or both none.
func sameTime(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Equal(*b)
}

// utcTime is t in UTC, nil for nil: the store keeps UTC times.
func utcTime(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}
