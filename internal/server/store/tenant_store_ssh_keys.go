package store

import (
	"time"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/server/sshkeys"
)

func (r UserSSHKey) key() sshkeys.Key {
	return sshkeys.Key{ID: r.ID, TenantID: uint(r.TenantID), UserID: r.UserID, Name: r.Name,
		PublicKey: r.PublicKey, Fingerprint: r.Fingerprint, CreatedAt: r.CreatedAt}
}

// addSSHKey is the write of AuditedTenantComputeContainers.AddSSHKey.
func (t *TenantStore) addSSHKey(by *Audit, k sshkeys.Key) (sshkeys.Key, error) {
	row := UserSSHKey{TenantID: t.id, UserID: k.UserID, Name: k.Name, PublicKey: k.PublicKey,
		Fingerprint: k.Fingerprint, CreatedAt: time.Now().UTC()}
	err := t.s.computeContainerWrite(by, t.db(), func(tx *gorm.DB, w *written) error {
		var accounts, same, all int64
		if err := t.users(t.mark(tx)).Where("id = ?", k.UserID).Count(&accounts).Error; err != nil {
			return err
		}
		if accounts == 0 {
			return ErrNotFound
		}
		if err := t.sshKeys(t.mark(tx)).Where("user_id = ? AND fingerprint = ?", k.UserID, k.Fingerprint).Count(&same).Error; err != nil {
			return err
		}
		if same > 0 {
			return sshkeys.ErrTaken
		}
		if err := t.sshKeys(t.mark(tx)).Where("user_id = ?", k.UserID).Count(&all).Error; err != nil {
			return err
		}
		if all >= sshkeys.MaxPerAccount {
			return sshkeys.ErrTooMany
		}
		if err := t.mark(tx).Create(&row).Error; err != nil {
			return sshKeyWriteError(err)
		}
		w.changed(SSHKeyAuditObject(t.id, row.ID, row.Name))
		w.then(func() { t.s.publishOwned(t.id, sshkeys.Topic, uintKey(k.UserID), "added") })
		return nil
	})
	if err != nil {
		return sshkeys.Key{}, err
	}
	return row.key(), nil
}

func sshKeyWriteError(err error) error {
	if isUniqueConstraint(err) {
		return sshkeys.ErrTaken
	}
	return err
}

// SSHKeys lists the keys of account userID.
func (t *TenantStore) SSHKeys(userID uint) ([]sshkeys.Key, error) {
	var rows []UserSSHKey
	if err := t.sshKeys(t.reader()).Where("user_id = ?", userID).Order("id").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]sshkeys.Key, len(rows))
	for i, r := range rows {
		out[i] = r.key()
	}
	return out, nil
}

// removeSSHKey is the write of AuditedTenantComputeContainers.RemoveSSHKey.
func (t *TenantStore) removeSSHKey(by *Audit, userID, id uint) error {
	return t.s.computeContainerWrite(by, t.db(), func(tx *gorm.DB, w *written) error {
		var rows []UserSSHKey
		if err := t.sshKeys(t.mark(tx)).Where("id = ? AND user_id = ?", id, userID).Find(&rows).Error; err != nil {
			return err
		}
		if len(rows) == 0 {
			return sshkeys.ErrMissing
		}
		w.changed(SSHKeyAuditObject(t.id, id, rows[0].Name))
		opened, err := openedBySSHKeys(tx, []uint{id})
		if err != nil {
			return err
		}
		w.then(func() {
			t.s.publishOwned(t.id, sshkeys.Topic, uintKey(userID), "removed")
			for _, cc := range opened {
				t.s.computeContainerChanged(cc.TenantID, cc.ID, true)
			}
		})
		return deleteSSHKeysTx(tx, []uint{id})
	})
}
