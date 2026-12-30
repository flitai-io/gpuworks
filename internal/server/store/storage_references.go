package store

import (
	"slices"

	"gorm.io/gorm"
)

// StorageModelReferences contains persisted sources and references; callers
// decide which models should survive storage removal.
type StorageModelReferences struct {
	ModelIDs      []uint
	OtherModelIDs []uint
	ModelUsers    []Deployment
	DirectUsers   StorageUserIDs
}

// storageModelIDs is the set of user registrations on a storage. Neither
// borrowed directories nor individual peer shards are complete registrations.
func storageModelIDs(db *gorm.DB, storageID uint) *gorm.DB {
	return db.Model(&ModelFile{}).
		Where("storage_id = ? AND model_id NOT IN (SELECT rank_model_id FROM local_rank_links)", storageID).
		Distinct("model_id")
}

func (s *Store) StorageModelReferences(storageID uint, excludedStates []string) (StorageModelReferences, error) {
	db := s.reader()
	var refs StorageModelReferences
	target := storageModelIDs(acrossTenants(db).db, storageID)
	if err := target.Order("model_id").Pluck("model_id", &refs.ModelIDs).Error; err != nil {
		return refs, err
	}
	if len(refs.ModelIDs) > 0 {
		if err := storageModelsWithOtherSources(db, storageID, excludedStates).
			Where("id IN ?", refs.ModelIDs).Order("id").Pluck("id", &refs.OtherModelIDs).Error; err != nil {
			return refs, err
		}
		if err := acrossTenants(db).db.Select("id", "model_id").Where("model_id IN ?", refs.ModelIDs).Find(&refs.ModelUsers).Error; err != nil {
			return refs, err
		}
	}
	var err error
	refs.DirectUsers, err = storageDirectUsers(db, storageID)
	return refs, err
}

// StorageUsers reads only service references, without collecting every model
// on the storage. The caller supplies the same source-state policy as deletion.
func (s *Store) StorageUsers(storageID uint, excludedStates []string) (StorageUserIDs, error) {
	db := s.reader()
	users, err := storageDirectUsers(db, storageID)
	if err != nil {
		return users, err
	}
	target := acrossTenants(db).db.Model(&ModelFile{}).Select("1").
		Where("model_id = deployments.model_id AND storage_id = ?", storageID)
	other := storageModelsWithOtherSources(acrossTenants(db).db, storageID, excludedStates).
		Select("1").Where("models.id = deployments.model_id")
	var modelUsers []uint
	if err := acrossTenants(db).db.Model(&Deployment{}).Where("EXISTS (?) AND NOT EXISTS (?)", target, other).
		Pluck("id", &modelUsers).Error; err != nil {
		return users, err
	}
	users.DeploymentIDs = sortedUnique(append(users.DeploymentIDs, modelUsers...))
	return users, nil
}

func storageModelsWithOtherSources(db *gorm.DB, storageID uint, excludedStates []string) *gorm.DB {
	other := db.Model(&ModelFile{}).Select("1").
		Where("model_id = models.id").
		Where("COALESCE(state, '') NOT IN ?", excludedStates).Session(&gorm.Session{})
	// Two index ranges skip the target storage's per-node replicas entirely.
	return db.Model(&Model{}).Where("EXISTS (?) OR EXISTS (?)",
		other.Where("storage_id < ?", storageID), other.Where("storage_id > ?", storageID))
}

func storageDirectUsers(db *gorm.DB, storageID uint) (StorageUserIDs, error) {
	var users StorageUserIDs
	var readers []struct {
		DeploymentID uint
		UUID         string
	}
	mounted := acrossTenants(db).db.Table("instance_model_files").
		Joins("JOIN instances ON instances.id = instance_model_files.instance_id").
		Joins("JOIN model_files ON model_files.id = instance_model_files.model_file_id").
		Where("model_files.storage_id = ?", storageID).
		Select("instances.deployment_id, instances.uuid")
	linked := localRankStorageUsers(db, storageID).Select("deployments.id AS deployment_id, '' AS uuid")
	if err := acrossTenants(db).db.Raw("? UNION ? ORDER BY deployment_id, uuid", mounted, linked).Scan(&readers).Error; err != nil {
		return users, err
	}
	for _, reader := range readers {
		users.DeploymentIDs = append(users.DeploymentIDs, reader.DeploymentID)
		if reader.UUID != "" {
			users.InstanceUUIDs = append(users.InstanceUUIDs, reader.UUID)
		}
	}
	var err error
	users.DeploymentIDs, err = includeStoragePins(db, storageID, users.DeploymentIDs)
	slices.Sort(users.InstanceUUIDs)
	users.InstanceUUIDs = slices.Compact(users.InstanceUUIDs)
	return users, err
}

func deploymentsUsingStorage(db *gorm.DB, storageID uint, readers []uint) ([]uint, error) {
	var linked []uint
	if err := localRankStorageUsers(db, storageID).Distinct("deployments.id").Pluck("deployments.id", &linked).Error; err != nil {
		return nil, err
	}
	return includeStoragePins(db, storageID, append(linked, readers...))
}

// Sources of ranks running elsewhere can be in use even with no live
// instance on this storage.
func localRankStorageUsers(db *gorm.DB, storageID uint) *gorm.DB {
	return acrossTenants(db).db.Model(&Deployment{}).
		Joins("JOIN local_rank_links l ON l.rank_model_id = deployments.model_id").
		Joins("JOIN model_files f ON f.id = l.source_file_id").
		Where("f.storage_id = ?", storageID)
}
