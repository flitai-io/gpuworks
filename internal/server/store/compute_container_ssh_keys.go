package store

import (
	"slices"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
	"gpuworks.ai/gpuworks/internal/server/sshkeys"
)

// Which keys log in to which compute container. A key is always its own
// account's; that account may be an administrator of another tenant than the
// container's, so keys are read by id, whichever tenant they are of.

// addSSHKeysTo gives the compute containers out their keys, which attached
// names; at is where each is in out.
func addSSHKeysTo(db *gorm.DB, out []ccrow.ComputeContainer, at map[string]int, attached []ComputeContainerSSHKey) error {
	ids := make([]uint, 0, len(attached))
	for _, a := range attached {
		ids = append(ids, a.SSHKeyID)
	}
	keys := map[uint]sshkeys.Key{}
	err := inChunks(sortedUnique(ids), func(chunk []uint) error {
		var rows []UserSSHKey
		if err := acrossTenants(db).db.Where("id IN ?", chunk).Find(&rows).Error; err != nil {
			return err
		}
		for _, r := range rows {
			keys[r.ID] = r.key()
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, a := range attached {
		if key, ok := keys[a.SSHKeyID]; ok {
			cc := &out[at[a.ComputeContainerID]]
			cc.Keys = append(cc.Keys, key)
		}
	}
	return nil
}

// attachSSHKeys adds the keys ids, whosever they are, to compute container id.
func (t *TenantStore) attachSSHKeys(tx *gorm.DB, id string, ids []uint) error {
	if len(ids) == 0 {
		return nil
	}
	rows := make([]ComputeContainerSSHKey, 0, len(ids))
	for _, key := range sortedUnique(ids) {
		rows = append(rows, ComputeContainerSSHKey{ComputeContainerID: id, SSHKeyID: key})
	}
	return t.mark(tx).Create(&rows).Error
}

// ownSSHKeys refuses (sshkeys.ErrMissing) ids that account userID has not.
func ownSSHKeys(tx *gorm.DB, userID uint, ids []uint) error {
	if len(ids) == 0 {
		return nil
	}
	own, err := accountSSHKeyIDs(tx, userID)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if !slices.Contains(own, id) {
			return sshkeys.ErrMissing
		}
	}
	return nil
}

func sshKeyIDs(keys []sshkeys.Key) []uint {
	ids := make([]uint, 0, len(keys))
	for _, k := range keys {
		ids = append(ids, k.ID)
	}
	return ids
}

func accountSSHKeyIDs(tx *gorm.DB, userID uint) ([]uint, error) {
	var ids []uint
	err := acrossTenants(tx).db.Model(&UserSSHKey{}).Where("user_id = ?", userID).Order("id").Pluck("id", &ids).Error
	return ids, err
}

// setComputeContainerSSHKeys is the write of
// AuditedTenantComputeContainers.SetComputeContainerSSHKeys.
func (t *TenantStore) setComputeContainerSSHKeys(by *Audit, id string, userID uint, ids []uint) (ccrow.ComputeContainer, error) {
	return t.changeComputeContainer(by, id, func(tx *gorm.DB, _ *ComputeContainer) (computeContainerChange, error) {
		if err := ownSSHKeys(tx, userID, ids); err != nil {
			return unchanged, err
		}
		own, err := accountSSHKeyIDs(tx, userID)
		if err != nil {
			return unchanged, err
		}
		if err := computeContainerChildren(t.mark(tx), []string{id}).Where("ssh_key_id IN ?", own).Delete(&ComputeContainerSSHKey{}).Error; err != nil {
			return unchanged, err
		}
		return bodyChanged, t.attachSSHKeys(tx, id, ids)
	})
}

// openedBySSHKeys are the compute containers, of any tenant, the keys ids log
// in to.
func openedBySSHKeys(tx *gorm.DB, ids []uint) ([]ComputeContainer, error) {
	var out []ComputeContainer
	err := acrossTenants(tx).db.Select("id", "tenant_id").
		Where("id IN (?)", acrossTenants(tx).db.Model(&ComputeContainerSSHKey{}).Select("compute_container_id").Where("ssh_key_id IN ?", ids)).
		Order("id").Find(&out).Error
	return out, err
}
