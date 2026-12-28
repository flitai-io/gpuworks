package store

import "gorm.io/gorm"

// deleteComputeContainerQuotasTx removes the overrides of the accounts userIDs,
// which the caller read.
func deleteComputeContainerQuotasTx(tx *gorm.DB, userIDs []uint) error {
	return inChunks(userIDs, func(chunk []uint) error {
		return acrossTenants(tx).db.Where("user_id IN ?", chunk).Delete(&UserComputeContainerQuota{}).Error
	})
}
