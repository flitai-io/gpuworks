package store

import (
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"gpuworks.ai/gpuworks/internal/proto"

	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
)

// ComputeContainerQuotaTopic is the bus topic of quota overrides; the key is the
// account's ID.
const ComputeContainerQuotaTopic = "compute_container_quota"

// ComputeContainerQuota is the override of account userID; ok is false when the
// account has the site's default.
func (t *TenantStore) ComputeContainerQuota(userID uint) (ccrow.Quota, bool, error) {
	db := t.reader()
	if err := t.requireAccount(db, userID); err != nil {
		return ccrow.Quota{}, false, err
	}
	var rows []UserComputeContainerQuota
	if err := quotaOf(db, userID).Find(&rows).Error; err != nil || len(rows) == 0 {
		return ccrow.Quota{}, false, err
	}
	return ccrow.Quota{MaxCards: rows[0].MaxCards, MaxComputeContainers: rows[0].MaxComputeContainers}, true, nil
}

// setComputeContainerQuota is the write of the method of that name.
func (t *TenantStore) setComputeContainerQuota(by *Audit, userID uint, quota *ccrow.Quota) error {
	return t.s.computeContainerWrite(by, t.db(), func(tx *gorm.DB, w *written) error {
		account, err := t.account(tx, userID)
		if err != nil {
			return err
		}
		w.changed(UserAuditObject(&account))
		w.then(func() { t.s.publishOwned(t.id, ComputeContainerQuotaTopic, uintKey(userID), ccrow.ChangeUpdated) })
		if quota == nil {
			return deleteComputeContainerQuotasTx(tx, []uint{userID})
		}
		return t.mark(tx).Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "user_id"}}, UpdateAll: true}).
			Create(&UserComputeContainerQuota{UserID: userID, MaxCards: quota.MaxCards, MaxComputeContainers: quota.MaxComputeContainers}).Error
	})
}

// ComputeContainerUsage is what account userID takes of its quota: the cards its
// compute containers hold and the compute containers it keeps. The members of
// sets are not among them: their module limits those.
func (t *TenantStore) ComputeContainerUsage(userID uint) (cards, computeContainers int, err error) {
	db := t.reader()
	var rows []ComputeContainer
	if err := t.computeContainers(db).Select("id", "desired").Where("user_id = ? AND set_module = ''", userID).Find(&rows).Error; err != nil {
		return 0, 0, err
	}
	ids := make([]string, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r.ID)
		if r.Desired != proto.ComputeContainerDesiredDeleted {
			computeContainers++
		}
	}
	var held int64
	if len(ids) > 0 {
		err = computeContainerChildren(db, ids).Model(&CardClaim{}).Where("held").Count(&held).Error
	}
	return int(held), computeContainers, err
}
