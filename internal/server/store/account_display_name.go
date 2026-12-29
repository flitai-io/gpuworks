package store

import (
	"context"
	"time"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/server/displayname"
)

// MaxDisplayName is the longest display name in characters (ADR 0135
// decision 2), for the refusals that name the limit.
const MaxDisplayName = displayname.MaxRunes

// ErrDisplayNameInvalid: a display name is not valid UTF-8, is longer than
// MaxDisplayName characters once trimmed, or holds a control character.
var ErrDisplayNameInvalid = displayname.ErrInvalid

// SetUserDisplayName sets the display name of the tenant's account id, as an
// administrator asks: any account, administrators and linked accounts
// included. "" (after trimming) clears it. A value outside the rule is
// ErrDisplayNameInvalid; an account of another tenant is ErrNotFound. Setting
// the name it has changes nothing and leaves no audit event.
func (t *TenantStore) SetUserDisplayName(a Audit, id uint, displayName string) (*User, error) {
	clean, err := displayname.Clean(displayName)
	if err != nil {
		return nil, err
	}
	var u *User
	err = t.s.auditedTx(context.Background(), a, txOn(t.db()), func(tx *gorm.DB, rec *auditTx) error {
		var changed bool
		if u, changed, err = t.setDisplayNameTx(tx, id, clean); err != nil {
			return err
		}
		if !changed {
			rec.unchanged()
			return nil
		}
		return rec.ok(UserAuditObject(u))
	})
	if err != nil {
		return nil, err
	}
	return u, nil
}

// setDisplayNameTx sets the display name of the account id to clean in tx, and
// says whether that changed it.
func (t *TenantStore) setDisplayNameTx(tx *gorm.DB, id uint, clean string) (*User, bool, error) {
	var u User
	if err := t.users(tx).First(&u, id).Error; err != nil {
		return nil, false, sessionLookupError(err)
	}
	changed := u.DisplayName != clean
	return &u, changed, t.writeDisplayNameTx(tx, &u, clean)
}

// SetLinkedAccountDisplayName sets the display name of the account linked to
// (source, subject), as a connector's directory sync asks (ADR 0135 decision
// 3). An administrator is ErrProtectedAccount, as for a rename, read in the
// writing transaction; an unchanged value is not written and leaves no audit
// event.
func (t *TenantStore) SetLinkedAccountDisplayName(a Audit, source, subject, displayName string) (*User, error) {
	clean, err := displayname.Clean(displayName)
	if err != nil {
		return nil, err
	}
	var out *User
	err = t.s.auditedTx(context.Background(), a, txOn(t.db()), func(tx *gorm.DB, rec *auditTx) error {
		u, err := t.linkedAccountTx(tx, source, subject)
		if err != nil {
			return err
		}
		out = u
		changed := u.DisplayName != clean
		if err := t.writeDisplayNameTx(tx, u, clean); err != nil {
			return err
		}
		if !changed {
			rec.unchanged()
			return nil
		}
		return rec.ok(UserAuditObject(u))
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// writeDisplayNameTx writes clean, already through displayname.Clean, as u's
// display name in tx, and nothing when it is u's already.
func (t *TenantStore) writeDisplayNameTx(tx *gorm.DB, u *User, clean string) error {
	if u.DisplayName == clean {
		return nil
	}
	if err := t.updateUserTx(tx, u, map[string]any{"display_name": clean}, time.Now().UTC()); err != nil {
		return err
	}
	u.DisplayName = clean
	return nil
}
