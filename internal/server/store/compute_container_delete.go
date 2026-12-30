package store

import "gorm.io/gorm"

// deleteComputeContainersTx removes the compute containers ids and their rows,
// leaf to root, with one statement per table per chunk. Their volumes and saved
// images stay. It is every tenant's: a node's deletion takes compute containers
// of many.
func deleteComputeContainersTx(tx *gorm.DB, ids []string) error {
	return inChunks(ids, func(chunk []string) error {
		for _, model := range []any{&ComputeContainerArg{}, &ComputeContainerEnv{}, &ComputeContainerMount{}, &ComputeContainerPort{}, &ComputeContainerSSHKey{}, &ComputeContainerNetwork{}, &ComputeContainerBoundCard{}, &CardClaim{}} {
			if err := computeContainerChildren(acrossTenants(tx).db, chunk).Delete(model).Error; err != nil {
				return err
			}
		}
		return acrossTenants(tx).db.Where("id IN ?", chunk).Delete(&ComputeContainer{}).Error
	})
}
