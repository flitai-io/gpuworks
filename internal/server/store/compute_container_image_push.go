package store

import (
	"errors"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
)

// Pushing a saved image to the site's registry (ADR 0173): the row asks for it,
// the leader has a node do it and notes the outcome.

// pushSavedImage is the write of the method of that name.
func (t *TenantStore) pushSavedImage(by *Audit, id uint, repository string) error {
	return t.s.computeContainerWrite(by, t.db(), func(tx *gorm.DB, w *written) error {
		row, image, err := t.savedImage(t.mark(tx), id)
		if err != nil {
			return err
		}
		loaded, err := loadSavedImages(tx, []ComputeContainerImage{row})
		if err != nil {
			return err
		}
		if len(loaded) == 0 {
			return ccrow.ErrNotFound
		}
		target := loaded[0].PushTarget(repository)
		if target == "" {
			return ccrow.ErrState
		}
		w.changed(SavedImageAuditObject(ccrow.SavedImage{ID: id, TenantID: uint(t.id), Name: image.Name}))
		w.then(func() { t.s.publishOwned(t.id, ccrow.TopicFiles, uintKey(id), ccrow.ChangeUpdated) })
		return t.savedImages(t.mark(tx)).Where("image_id = ?", id).
			Updates(map[string]any{"registry_ref": target, "push_state": ccrow.ImagePushing, "push_message": ""}).Error
	})
}

// EndSavedImagePush notes how the push of saved image id to target went. One
// that was asked for anew, elsewhere, is left alone.
func (t *TenantStore) EndSavedImagePush(id uint, target string, state ccrow.ImagePushState, message string) error {
	return t.s.computeContainerWrite(nil, t.db(), func(tx *gorm.DB, _ *written) error {
		return t.savedImages(t.mark(tx)).Where("image_id = ? AND registry_ref = ? AND push_state = ?", id, target, ccrow.ImagePushing).
			Updates(map[string]any{"push_state": state, "push_message": message}).Error
	})
}

// SavedImageInRegistry is where any node can pull the saved image ref from, ""
// for one that was not pushed.
func (t *TenantStore) SavedImageInRegistry(ref string) (string, error) {
	db := t.reader()
	var image Image
	err := db.Select("id").Where("image_ref = ?", ref).First(&image).Error
	if err == nil {
		var row ComputeContainerImage
		if err = t.savedImages(t.mark(db)).Where("image_id = ? AND push_state = ?", image.ID, ccrow.ImagePushed).First(&row).Error; err == nil {
			return row.RegistryRef, nil
		}
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", nil
	}
	return "", err
}

// PushingSavedImagesAcrossTenants are the saved images that are to be pushed.
func (s *Store) PushingSavedImagesAcrossTenants() ([]ccrow.SavedImage, error) {
	db := s.reader()
	var rows []ComputeContainerImage
	if err := acrossTenants(db).db.Where("push_state = ? AND NOT deleting", ccrow.ImagePushing).Order("image_id").Find(&rows).Error; err != nil {
		return nil, err
	}
	return loadSavedImages(db, rows)
}
