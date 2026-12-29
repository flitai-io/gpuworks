package store

import (
	"context"
	"errors"
	"slices"
	"time"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/sshkeys"
)

// deleteSSHKeysTx removes the keys ids, which the caller read.
func deleteSSHKeysTx(tx *gorm.DB, ids []uint) error {
	return inChunks(ids, func(chunk []uint) error {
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

// SSHKeysOfAccountsAcrossTenants are the keys of the accounts userIDs, by
// account.
func (s *Store) SSHKeysOfAccountsAcrossTenants(userIDs []uint) (map[uint][]sshkeys.Key, error) {
	out := map[uint][]sshkeys.Key{}
	err := inChunks(sortedUnique(userIDs), func(chunk []uint) error {
		var rows []UserSSHKey
		if err := acrossTenants(s.reader()).db.Where("user_id IN ?", chunk).Order("user_id, id").Find(&rows).Error; err != nil {
			return err
		}
		for _, r := range rows {
			out[r.UserID] = append(out[r.UserID], r.key())
		}
		return nil
	})
	return out, err
}

// AdministratorSSHKeysAcrossTenants are the keys of the administrators who may
// sign in now, by tenant: the site's (the default tenant's) under 0, another
// tenant's under its id.
func (s *Store) AdministratorSSHKeysAcrossTenants() (map[uint][]sshkeys.Key, error) {
	var admins []User
	// The role is written into the condition as idx_users_admins states it.
	if err := acrossTenants(s.reader()).users().Where("role = '" + auth.RoleAdmin + "'").Order("tenant_id, id").Find(&admins).Error; err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	ids := make([]uint, 0, len(admins))
	admins = slices.DeleteFunc(admins, func(u User) bool {
		return s.TenantRefusal(u.TenantID) != nil || AccountRefusal(&u, AccountUseManagementSession, now) != nil
	})
	for _, u := range admins {
		ids = append(ids, u.ID)
	}
	keys, err := s.SSHKeysOfAccountsAcrossTenants(ids)
	if err != nil {
		return nil, err
	}
	out := map[uint][]sshkeys.Key{}
	for _, u := range admins {
		tenant := uint(u.TenantID)
		if u.TenantID == DefaultTenantID {
			tenant = 0
		}
		out[tenant] = append(out[tenant], keys[u.ID]...)
	}
	return out, nil
}
