package store

import (
	"errors"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
)

// Images saved from compute containers (ADR 0173): a row that says whose it
// is, the image catalog's row, and the node that holds it.

// SavedImages are the images account userID saved from its compute containers,
// newest first; those of all the tenant's accounts for 0.
func (t *TenantStore) SavedImages(userID uint) ([]ccrow.SavedImage, error) {
	db := t.reader()
	owned := t.savedImages(t.mark(db))
	if userID != 0 {
		owned = owned.Where("user_id = ?", userID)
	}
	var rows []ComputeContainerImage
	if err := owned.Order("image_id DESC").Find(&rows).Error; err != nil {
		return nil, err
	}
	return loadSavedImages(db, rows)
}

// SavedImagesAcrossTenants are the images saved from the compute containers of
// every tenant, newest first.
func (s *Store) SavedImagesAcrossTenants() ([]ccrow.SavedImage, error) {
	db := s.reader()
	var rows []ComputeContainerImage
	if err := acrossTenants(db).db.Order("image_id DESC").Find(&rows).Error; err != nil {
		return nil, err
	}
	return loadSavedImages(db, rows)
}

// DeletingSavedImagesAcrossTenants are the saved images whose files are still
// to be removed. One that is still copied to a node waits until that has ended,
// which leaves no files nobody knows of.
func (s *Store) DeletingSavedImagesAcrossTenants() ([]ccrow.SavedImage, error) {
	db := s.reader()
	var rows []ComputeContainerImage
	if err := acrossTenants(db).db.Where("deleting AND NOT EXISTS (SELECT 1 FROM image_nodes WHERE image_nodes.image_version_id = compute_container_images.image_id AND image_nodes.state = ?)", ImageStateSyncing).Order("image_id").Find(&rows).Error; err != nil {
		return nil, err
	}
	return loadSavedImages(db, rows)
}

// requireSavedImage is ccrow.ErrImageMissing for the reference of a saved image
// that is gone, being deleted or another tenant's; any other reference is fine.
func (t *TenantStore) requireSavedImage(tx *gorm.DB, ref string) error {
	if !proto.IsComputeContainerImage(ref) {
		return nil
	}
	var listed []Image
	if err := tx.Select("id").Where("image_ref = ?", ref).Limit(1).Find(&listed).Error; err != nil {
		return err
	}
	if len(listed) == 0 {
		return ccrow.ErrImageMissing
	}
	var usable int64
	if err := t.savedImages(t.mark(tx)).Where("image_id = ? AND NOT deleting", listed[0].ID).Count(&usable).Error; err != nil {
		return err
	}
	if usable == 0 {
		return ccrow.ErrImageMissing
	}
	return nil
}

// loadSavedImages adds to rows what the image catalog says of them. One the
// catalog does not list any more is left out.
func loadSavedImages(db *gorm.DB, rows []ComputeContainerImage) ([]ccrow.SavedImage, error) {
	ids := make([]uint, len(rows))
	for i, row := range rows {
		ids[i] = row.ImageID
	}
	images, nodes := map[uint]Image{}, map[uint][]uint{}
	err := inChunks(ids, func(chunk []uint) error {
		var listed []Image
		if err := db.Select("id", "name", "image_ref", "size_bytes").Where("id IN ?", chunk).Find(&listed).Error; err != nil {
			return err
		}
		for _, image := range listed {
			images[image.ID] = image
		}
		var held []ImageNode
		if err := db.Select("image_version_id", "node_id").Where("image_version_id IN ? AND state = ?", chunk, ImageStatePresent).Order("id").Find(&held).Error; err != nil {
			return err
		}
		for _, row := range held {
			nodes[row.ImageVersionID] = append(nodes[row.ImageVersionID], row.NodeID)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	out := make([]ccrow.SavedImage, 0, len(rows))
	for _, row := range rows {
		image, listed := images[row.ImageID]
		if !listed {
			continue
		}
		out = append(out, ccrow.SavedImage{ID: row.ImageID, TenantID: uint(row.TenantID), UserID: row.UserID, ComputeContainerID: row.ComputeContainerID,
			Name: image.Name, Ref: image.ImageRef, SizeBytes: image.SizeBytes, NodeIDs: nodes[row.ImageID], Deleting: row.Deleting,
			RegistryRef: row.RegistryRef, PushState: ccrow.ImagePushState(row.PushState), PushMessage: row.PushMessage, CreatedAt: row.CreatedAt})
	}
	return out, nil
}

// savedImage reads saved image id of the tenant with its catalog row.
func (t *TenantStore) savedImage(db *gorm.DB, id uint) (row ComputeContainerImage, image Image, err error) {
	if err = t.savedImages(db).Where("image_id = ?", id).First(&row).Error; err == nil {
		err = db.First(&image, id).Error
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		err = ccrow.ErrNotFound
	}
	return row, image, err
}

// deleteSavedImage is the write of the method of that name.
func (t *TenantStore) deleteSavedImage(by *Audit, id uint) error {
	return t.s.computeContainerWrite(by, t.db(), func(tx *gorm.DB, w *written) error {
		row, image, err := t.savedImage(t.mark(tx), id)
		if err != nil || row.Deleting {
			return err
		}
		w.changed(SavedImageAuditObject(ccrow.SavedImage{ID: id, TenantID: uint(t.id), Name: image.Name}))
		return t.discardSavedImage(tx, w, image)
	})
}

// discardSavedImage has the nodes remove the files of a saved image, unless
// something was made from it (*InUseError).
func (t *TenantStore) discardSavedImage(tx *gorm.DB, w *written, image Image) error {
	kinds, err := imageReferenceKinds(tx, []string{image.ImageRef})
	if err != nil {
		return err
	}
	if refused := imageInUse(kinds); refused != nil {
		return refused
	}
	w.then(func() { t.s.publishOwned(t.id, ccrow.TopicFiles, uintKey(image.ID), ccrow.ChangeUpdated) })
	return t.savedImages(t.mark(tx)).Where("image_id = ?", image.ID).Update("deleting", true).Error
}

// RemoveSavedImage forgets a saved image that was being deleted, whose files
// are gone, with its catalog row.
func (t *TenantStore) RemoveSavedImage(id uint) error {
	return t.s.computeContainerWrite(nil, t.db(), func(tx *gorm.DB, w *written) error {
		row, image, err := t.savedImage(t.mark(tx), id)
		if err != nil {
			return err
		}
		if !row.Deleting {
			return ccrow.ErrState
		}
		w.then(func() { t.s.Bus.PublishChange("image", image.ImageRef, "deleted") })
		return deleteImageTx(tx, &image)
	})
}

// deleteSavedImagesTx forgets whose the images imageIDs were, with their
// catalog rows: a saved image is listed by that row.
func deleteSavedImagesTx(tx *gorm.DB, imageIDs []uint) error {
	return inChunks(imageIDs, func(chunk []uint) error {
		return acrossTenants(tx).db.Where("image_id IN ?", chunk).Delete(&ComputeContainerImage{}).Error
	})
}
