package store

import (
	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/proto"
)

// discardLocalRanks only forgets derived records. It never sends a delete
// request to a node: the source directories belong to the registered root.
// A file replacement also invalidates all target caches of that generation.
func discardLocalRanks(tx *gorm.DB, roots []uint) error {
	if len(roots) == 0 {
		return nil
	}
	var ids []uint
	if err := tx.Model(&LocalRankLink{}).Where("root_model_id IN ?", roots).Distinct("rank_model_id").Pluck("rank_model_id", &ids).Error; err != nil {
		return err
	}
	if len(ids) == 0 {
		return nil
	}
	var n int64
	if err := acrossTenants(tx).db.Model(&Deployment{}).Where("model_id IN ?", ids).Count(&n).Error; err != nil {
		return err
	}
	if n != 0 {
		return ErrStateChanged
	}
	if err := tx.Model(&ModelFile{}).Where("model_id IN ? AND state IN ?", ids, modelTransferStates).Count(&n).Error; err != nil {
		return err
	}
	if n != 0 {
		return ErrStateChanged
	}
	for _, entity := range []any{&ModelFile{}, &Profile{}} {
		if err := tx.Where("model_id IN ?", ids).Delete(entity).Error; err != nil {
			return err
		}
	}
	if err := tx.Where("rank_model_id IN ?", ids).Delete(&LocalRankLink{}).Error; err != nil {
		return err
	}
	return tx.Where("id IN ?", ids).Delete(&Model{}).Error
}

// A source file ID is stable across path changes, so a link must be retired
// before its registered row can name different bytes. Scope this to the
// linked source: replacing another copy of the model must not retire it.
func detachLocalRankSources(tx *gorm.DB, files *gorm.DB) error {
	var roots []uint
	if err := tx.Model(&LocalRankLink{}).Where("source_file_id IN (?)", files).Distinct("root_model_id").Pluck("root_model_id", &roots).Error; err != nil {
		return err
	}
	return discardLocalRanks(tx, roots)
}

func rankFileLink(db *gorm.DB, id uint) (LocalRankLink, error) {
	var link LocalRankLink
	err := db.Where("rank_file_id = ? OR source_file_id = ?", id, id).Limit(1).Find(&link).Error
	return link, err
}

func detachLocalRankSource(tx *gorm.DB, id uint) error {
	link, err := rankFileLink(tx, id)
	if err != nil {
		return err
	}
	if link.RootModelID == 0 {
		return nil
	}
	if link.RankFileID == id {
		// A borrowed directory is never a writable destination.
		return ErrStateChanged
	}
	return discardLocalRanks(tx, []uint{link.RootModelID})
}

func replaceLocalRankSource(tx *gorm.DB, file *ModelFile, path string, size int64) error {
	if file.ID == 0 || file.NodeID == 0 || (file.Path == path && file.SizeBytes == size) {
		return nil
	}
	return detachLocalRankSource(tx, file.ID)
}

// A transfer cannot replace the registered source or one of its read-only
// subdirectories, even if an agent has reported the directory absent.
func writableModelFiles(db *gorm.DB) *gorm.DB {
	return db.Where("NOT EXISTS (SELECT 1 FROM local_rank_links WHERE rank_file_id = model_files.id OR source_file_id = model_files.id)")
}

// A reconnect reports MFPresent and the entire byte count for every
// registered directory. A borrowed directory is already counted at its
// root. Keep its location and size pinned and carry only availability.
func (s *Store) reportLocalRankSource(file *ModelFile, st proto.ModelFileStatus) (bool, error) {
	link, err := rankFileLink(s.reader(), file.ID)
	if err != nil || link.RankFileID != file.ID {
		return false, err
	}
	if st.Acquisition != proto.ModelAcquireRegistered || (st.Path != "" && st.Path != file.Path) {
		return true, nil
	}
	state := proto.MFAbsent
	if proto.ModelFileStateReady(st.State) && (st.BytesTotal == 0 || st.BytesTotal == file.SizeBytes) {
		state = proto.MFRegistered
	} else if !proto.ModelFileStateReady(st.State) && st.State != proto.MFAbsent {
		return true, nil
	}
	if state == file.State {
		return true, nil
	}
	res := s.db.Model(&ModelFile{}).Where("id = ? AND state = ?", file.ID, file.State).
		Updates(map[string]any{"state": state, "message": st.Message})
	if res.Error == nil && res.RowsAffected > 0 {
		s.publishModelFile(file.ID, state)
	}
	return true, res.Error
}

// Include deployments using derived ranks in file-level removal checks.
// One link per (source file, rank model) makes this a bounded set query.
func localRankSourceUsers(db *gorm.DB, ids []uint, out map[uint][]uint) error {
	var rows []struct {
		SourceFileID uint
		DeploymentID uint
	}
	err := acrossTenants(db).db.Model(&Deployment{}).
		Select("local_rank_links.source_file_id, deployments.id AS deployment_id").
		Joins("JOIN local_rank_links ON local_rank_links.rank_model_id = deployments.model_id").
		Where("local_rank_links.source_file_id IN ?", ids).Scan(&rows).Error
	if err != nil {
		return err
	}
	for _, r := range rows {
		out[r.SourceFileID] = append(out[r.SourceFileID], r.DeploymentID)
	}
	return nil
}
