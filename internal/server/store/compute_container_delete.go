package store

import "gorm.io/gorm"

// deleteComputeContainersTx removes the compute containers ids and their rows,
// leaf to root, with one statement per table per chunk. Their volumes and saved
// images stay. It is every tenant's: a node's deletion takes compute containers
// of many.
func deleteComputeContainersTx(tx *gorm.DB, ids []string) error {
	return inChunks(ids, func(chunk []string) error {
		for _, model := range []any{&ComputeContainerArg{}, &ComputeContainerEnv{}, &ComputeContainerSetEnv{}, &ComputeContainerMount{}, &ComputeContainerPort{}, &ComputeContainerSSHKey{}, &ComputeContainerNetwork{}, &ComputeContainerBoundCard{}, &CardClaim{}} {
			if err := computeContainerChildren(acrossTenants(tx).db, chunk).Delete(model).Error; err != nil {
				return err
			}
		}
		if err := handVolumesOn(tx, chunk); err != nil {
			return err
		}
		return acrossTenants(tx).db.Where("id IN ?", chunk).Delete(&ComputeContainer{}).Error
	})
}

// handVolumesOn gives the volume that a set shares, which its first member has, to
// the next one when that member goes: while one is left, it is in use.
func handVolumesOn(tx *gorm.DB, leaving []string) error {
	var rows []ComputeContainer
	if err := acrossTenants(tx).db.Select("id", "set_id", "volume_id").Where("id IN ? AND set_id <> '' AND volume_id <> ''", leaving).Find(&rows).Error; err != nil {
		return err
	}
	for _, r := range rows {
		var next []ComputeContainer
		// Members with a volume each keep their own.
		if err := acrossTenants(tx).db.Select("id").Where("set_id = ? AND volume_id = '' AND id NOT IN ?", r.SetID, leaving).Order("set_pos").Limit(1).Find(&next).Error; err != nil {
			return err
		}
		if len(next) == 0 {
			continue
		}
		// One row at a time has it.
		for _, to := range []struct{ id, volume string }{{r.ID, ""}, {next[0].ID, r.VolumeID}} {
			if err := acrossTenants(tx).db.Model(&ComputeContainer{}).Where("id = ?", to.id).Update("volume_id", to.volume).Error; err != nil {
				return err
			}
		}
	}
	return nil
}
