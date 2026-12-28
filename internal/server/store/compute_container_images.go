package store

import "gorm.io/gorm"

// deleteSavedImagesTx forgets whose the images imageIDs were, with their
// catalog rows: a saved image is listed by that row.
func deleteSavedImagesTx(tx *gorm.DB, imageIDs []uint) error {
	return inChunks(imageIDs, func(chunk []uint) error {
		return acrossTenants(tx).db.Where("image_id IN ?", chunk).Delete(&ComputeContainerImage{}).Error
	})
}
