package store

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/server/auth"
)

// deleteSSHKeysTx removes the keys ids, which the caller read, also from the
// compute containers they log in to.
func deleteSSHKeysTx(tx *gorm.DB, ids []uint) error {
	return inChunks(ids, func(chunk []uint) error {
		if err := acrossTenants(tx).db.Where("ssh_key_id IN ?", chunk).Delete(&ComputeContainerSSHKey{}).Error; err != nil {
			return err
		}
		return acrossTenants(tx).db.Where("id IN ?", chunk).Delete(&UserSSHKey{}).Error
	})
}

// SSHLoginsByFingerprintAcrossTenants are the accounts that registered the key
// with fingerprint and may sign in now: a key is not unique across accounts,
// and a disabled or locked account's key, or one of a disabled tenant, lets
// nobody in.
func (s *Store) SSHLoginsByFingerprintAcrossTenants(fingerprint string) ([]auth.Claims, error) {
	var rows []UserSSHKey
	if err := acrossTenants(s.reader()).db.Where("fingerprint = ?", fingerprint).Order("id").Find(&rows).Error; err != nil {
		return nil, err
	}
	var out []auth.Claims
	now := time.Now().UTC()
	for _, r := range rows {
		if s.TenantRefusal(r.TenantID) != nil {
			continue
		}
		t := s.InTenant(r.TenantID)
		var users []User
		if err := t.users(t.reader()).Where("id = ?", r.UserID).Find(&users).Error; err != nil {
			return nil, err
		}
		if len(users) == 1 && AccountRefusal(&users[0], AccountUseManagementSession, now) == nil {
			u := users[0]
			out = append(out, auth.Claims{UserID: u.ID, Username: u.Username, DisplayName: u.DisplayName, Role: u.Role, TenantID: uint(u.TenantID)})
		}
	}
	return out, nil
}

// ConsoleLoginAcrossTenants is the account signed in to the console with the
// session hash names, false once it is signed out or may not sign in.
func (s *Store) ConsoleLoginAcrossTenants(ctx context.Context, hash string) (auth.Claims, bool, error) {
	u, _, err := s.ManagementSessionByHashContext(ctx, hash)
	switch {
	case err == nil:
		return auth.Claims{UserID: u.ID, Username: u.Username, DisplayName: u.DisplayName, Role: u.Role, TenantID: uint(u.TenantID)}, true, nil
	case errors.Is(err, ErrNotFound), errors.Is(err, ErrUserDisabled), errors.Is(err, ErrAccountLocked), errors.Is(err, ErrTenantDisabled):
		return auth.Claims{}, false, nil
	}
	return auth.Claims{}, false, err
}
